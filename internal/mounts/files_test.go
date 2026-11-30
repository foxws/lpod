package mounts

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

// newFiles is a container proxy that mounts a config folder at /etc/caddy,
// a read-only one at /certs, and a nested one at /etc/caddy/extra.
func newFiles(t *testing.T) (Files, string) {
	t.Helper()

	dir := t.TempDir()

	for _, folder := range []string{"config", "certs", "extra"} {
		if err := os.MkdirAll(filepath.Join(dir, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return Files{Container: "proxy", Binds: []Bind{
		{Source: filepath.Join(dir, "config"), Destination: "/etc/caddy"},
		{Source: filepath.Join(dir, "certs"), Destination: "/certs", ReadOnly: true},
		{Source: filepath.Join(dir, "extra"), Destination: "/etc/caddy/extra"},
	}}, dir
}

func TestWriteThenRead(t *testing.T) {
	files, dir := newFiles(t)

	written, err := files.Write("/etc/caddy/sites/hello.Caddyfile", strings.NewReader("hello.home.arpa {\n}\n"))
	if err != nil {
		t.Fatal(err)
	}

	host := filepath.Join(dir, "config", "sites", "hello.Caddyfile")
	if written.Path != "/etc/caddy/sites/hello.Caddyfile" || written.Host != host {
		t.Errorf("Write() = %+v", written)
	}

	if info, err := os.Stat(host); err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("the written file's mode = %v, %v, want 0644", info, err)
	}

	read, err := files.Read("/etc/caddy/sites/hello.Caddyfile")
	if err != nil || read == nil || read.Content != "hello.home.arpa {\n}\n" || read.Host != host {
		t.Errorf("Read() = %+v, %v", read, err)
	}

	entries, _ := os.ReadDir(filepath.Join(dir, "config", "sites"))
	if len(entries) != 1 {
		t.Errorf("the folder holds %d files, want only the one written", len(entries))
	}
}

func TestWriteKeepsTheMode(t *testing.T) {
	files, dir := newFiles(t)
	host := filepath.Join(dir, "config", "Caddyfile")

	if err := os.WriteFile(host, []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := files.Write("/etc/caddy/Caddyfile", strings.NewReader("new\n")); err != nil {
		t.Fatal(err)
	}

	if info, _ := os.Stat(host); info.Mode().Perm() != 0o600 {
		t.Errorf("the mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestTheMostSpecificMountWins(t *testing.T) {
	files, dir := newFiles(t)

	written, err := files.Write("/etc/caddy/extra/a.conf", strings.NewReader("a"))
	if err != nil || written.Host != filepath.Join(dir, "extra", "a.conf") {
		t.Errorf("Write() = %+v, %v", written, err)
	}
}

func TestReadWithoutAFile(t *testing.T) {
	files, _ := newFiles(t)

	if file, err := files.Read("/etc/caddy/Caddyfile"); file != nil || err != nil {
		t.Errorf("Read() = %+v, %v, want nil, nil", file, err)
	}
}

func TestRefusedPaths(t *testing.T) {
	files, dir := newFiles(t)

	if err := os.MkdirAll(filepath.Join(dir, "outside"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(dir, "outside"), filepath.Join(dir, "config", "linked")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(filepath.Join(dir, "outside", "x"), filepath.Join(dir, "config", "file-link")); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dir, "config", "folder"), 0o755); err != nil {
		t.Fatal(err)
	}

	tests := map[string]struct {
		path string
		want string
	}{
		"relative":             {path: "etc/caddy/x", want: "isn't an absolute, clean path"},
		"with ..":              {path: "/etc/caddy/../passwd", want: "isn't an absolute, clean path"},
		"not clean":            {path: "/etc/caddy//x", want: "isn't an absolute, clean path"},
		"outside every mount":  {path: "/etc/passwd", want: "isn't in a folder proxy bind-mounts"},
		"a prefix of a mount":  {path: "/etc/caddyfile", want: "isn't in a folder proxy bind-mounts"},
		"the mount itself":     {path: "/etc/caddy", want: "is the mount itself"},
		"through a symlink":    {path: "/etc/caddy/linked/x", want: "goes through a symlink"},
		"a symlink":            {path: "/etc/caddy/file-link", want: "goes through a symlink"},
		"a folder, not a file": {path: "/etc/caddy/folder", want: "isn't a file"},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := files.Write(test.path, strings.NewReader("x"))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("Write(%q) = %v, want %q", test.path, err, test.want)
			}
		})
	}

	if entries, _ := os.ReadDir(filepath.Join(dir, "outside")); len(entries) != 0 {
		t.Errorf("a file was written outside the mount, through a symlink")
	}
}

// TestReadOnlyMountsCanBeChanged: ro is the container's view, and the
// safer way to give it config, so lpod writes, renames and removes there.
func TestReadOnlyMountsCanBeChanged(t *testing.T) {
	files, dir := newFiles(t)

	if _, err := files.Write("/certs/.root.crt.new", strings.NewReader("cert")); err != nil {
		t.Fatal(err)
	}

	if err := files.Rename("/certs/.root.crt.new", "/certs/root.crt"); err != nil {
		t.Fatal(err)
	}

	if file, err := files.Read("/certs/root.crt"); err != nil || file == nil || file.Content != "cert" {
		t.Errorf("Read() = %+v, %v", file, err)
	}

	if removed, err := files.Remove([]string{"/certs/root.crt"}); err != nil || len(removed) != 1 {
		t.Errorf("Remove() = %v, %v", removed, err)
	}

	if entries, _ := os.ReadDir(filepath.Join(dir, "certs")); len(entries) != 0 {
		t.Errorf("left %d files", len(entries))
	}
}

// TestASwappedSymlinkNeverLeadsOutside: the container swaps a folder of
// its mount for a symlink to one outside it, again and again, while lpod
// writes, renames, reads and removes in it. Nothing outside is touched.
func TestASwappedSymlinkNeverLeadsOutside(t *testing.T) {
	files, dir := newFiles(t)
	outside := filepath.Join(dir, "outside")
	sites := filepath.Join(dir, "config", "sites")

	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	var stop atomic.Bool

	done := make(chan struct{})

	go func() {
		defer close(done)

		for !stop.Load() {
			_ = os.RemoveAll(sites)
			_ = os.Mkdir(sites, 0o755)
			_ = os.RemoveAll(sites)
			_ = os.Symlink(outside, sites)
		}
	}()

	for range 5000 {
		_, _ = files.Write("/etc/caddy/sites/new", strings.NewReader("x"))
		_ = files.Rename("/etc/caddy/sites/new", "/etc/caddy/sites/moved")
		_, _ = files.Remove([]string{"/etc/caddy/sites/secret", "/etc/caddy/sites/moved"})

		if file, _ := files.Read("/etc/caddy/sites/secret"); file != nil {
			t.Fatalf("read %q from outside the mount", file.Content)
		}
	}

	stop.Store(true)
	<-done

	if entries, _ := os.ReadDir(outside); len(entries) != 1 || entries[0].Name() != "secret" {
		t.Errorf("the folder outside the mount changed: %v", entries)
	}
}

func TestReadRefusesAFIFO(t *testing.T) {
	files, dir := newFiles(t)

	if err := syscall.Mkfifo(filepath.Join(dir, "config", "Caddyfile"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := files.Read("/etc/caddy/Caddyfile"); err == nil || !strings.Contains(err.Error(), "isn't a file") {
		t.Errorf("Read() = %v, want a FIFO refused", err)
	}
}

func TestWriteNeverKeepsWriteForOthers(t *testing.T) {
	files, dir := newFiles(t)
	host := filepath.Join(dir, "config", "Caddyfile")

	if err := os.WriteFile(host, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Chmod(host, 0o666); err != nil {
		t.Fatal(err)
	}

	if _, err := files.Write("/etc/caddy/Caddyfile", strings.NewReader("new\n")); err != nil {
		t.Fatal(err)
	}

	if info, _ := os.Stat(host); info.Mode().Perm() != 0o644 {
		t.Errorf("the mode = %v, want 0644", info.Mode().Perm())
	}
}

func TestAMissingMountFolder(t *testing.T) {
	files := Files{Container: "proxy", Binds: []Bind{{Source: filepath.Join(t.TempDir(), "gone"), Destination: "/etc/caddy"}}}

	if _, err := files.Write("/etc/caddy/Caddyfile", strings.NewReader("x")); err == nil || !strings.Contains(err.Error(), "isn't on the host") {
		t.Errorf("Write() = %v, want the folder to be missing", err)
	}
}

func TestSizeLimits(t *testing.T) {
	files, dir := newFiles(t)

	if _, err := files.Write("/etc/caddy/big", strings.NewReader(strings.Repeat("#", MaxFile))); err != nil {
		t.Errorf("Write() of %d bytes = %v", MaxFile, err)
	}

	if _, err := files.Write("/etc/caddy/bigger", strings.NewReader(strings.Repeat("#", MaxFile+1))); err == nil {
		t.Error("Write() took a file over the limit")
	}

	if _, err := os.Stat(filepath.Join(dir, "config", "bigger")); !os.IsNotExist(err) {
		t.Error("a file over the limit was written")
	}
}

func TestRename(t *testing.T) {
	files, dir := newFiles(t)

	for name, content := range map[string]string{"new": "new\n", "Caddyfile": "old\n"} {
		if err := os.WriteFile(filepath.Join(dir, "config", name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if err := files.Rename("/etc/caddy/new", "/etc/caddy/Caddyfile"); err != nil {
		t.Fatal(err)
	}

	if content, _ := os.ReadFile(filepath.Join(dir, "config", "Caddyfile")); string(content) != "new\n" {
		t.Errorf("the Caddyfile = %q, want the new one", content)
	}

	if _, err := os.Stat(filepath.Join(dir, "config", "new")); !os.IsNotExist(err) {
		t.Error("the renamed file is still there")
	}

	if err := files.Rename("/etc/caddy/gone", "/etc/caddy/x"); err == nil || !strings.Contains(err.Error(), "isn't there") {
		t.Errorf("Rename() of a missing file = %v", err)
	}

	if err := os.WriteFile(filepath.Join(dir, "config", "a"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := files.Rename("/etc/caddy/a", "/etc/caddy/extra/a"); err == nil || !strings.Contains(err.Error(), "different mounts") {
		t.Errorf("Rename() across mounts = %v", err)
	}
}

func TestRemove(t *testing.T) {
	files, dir := newFiles(t)

	if err := os.MkdirAll(filepath.Join(dir, "config", "sites"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, "config", "sites", "hello.caddy"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := files.Remove([]string{"/etc/caddy/sites/hello.caddy", "/etc/passwd"}); err == nil {
		t.Error("Remove() took a path outside the mounts")
	}

	if _, err := os.Stat(filepath.Join(dir, "config", "sites", "hello.caddy")); err != nil {
		t.Error("a refused Remove() removed a file")
	}

	removed, err := files.Remove([]string{"/etc/caddy/sites/hello.caddy", "/etc/caddy/sites/hello.Caddyfile"})
	if err != nil || !reflect.DeepEqual(removed, []string{"/etc/caddy/sites/hello.caddy"}) {
		t.Errorf("Remove() = %v, %v, want only the file that was there", removed, err)
	}

	if _, err := files.Remove(nil); err == nil {
		t.Error("Remove() took no paths")
	}
}
