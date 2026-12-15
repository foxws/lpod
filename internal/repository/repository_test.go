package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeGit answers git as a clone of the repository build makes in the
// clone's directory, with the commit abc1234, and ls-remote with refs.
type fakeGit struct {
	build func(t *testing.T, dir string)
	refs  string
	calls []string
	t     *testing.T
}

func (f *fakeGit) client() Client {
	return Client{Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		f.calls = append(f.calls, call)

		switch {
		case strings.Contains(call, " clone "):
			if strings.Contains(call, "missing") {
				return nil, errors.New("git clone: fatal: repository 'https://example.test/missing.git' not found")
			}

			dir := args[len(args)-1]
			if err := os.MkdirAll(dir, 0o755); err != nil {
				f.t.Fatal(err)
			}

			f.build(f.t, dir)

			return nil, nil
		case strings.Contains(call, " rev-parse "):
			return []byte("abc1234\n"), nil
		case strings.Contains(call, " ls-remote "):
			return []byte(f.refs), nil
		}

		return nil, errors.New("unexpected call: " + call)
	}}
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, path string) {
	t.Helper()

	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func TestFetch(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret"), "the host's own file\n")

	f := &fakeGit{t: t, build: func(t *testing.T, dir string) {
		write(t, filepath.Join(dir, "pods.yml"), "name: root\n")
		write(t, filepath.Join(dir, "demo", "demo.container"), "[Container]\n")
		write(t, filepath.Join(dir, "demo", ".env"), "hidden\n")
		write(t, filepath.Join(dir, "demo", "evil\nname.container"), "newline\n")
		write(t, filepath.Join(dir, "demo", "big.container"), strings.Repeat("#", MaxFile))
		write(t, filepath.Join(dir, "demo", "sub", "x.container"), "not of demo\n")
		symlink(t, filepath.Join(outside, "secret"), filepath.Join(dir, "demo", "pods.yml"))
		symlink(t, filepath.Join(outside, "secret"), filepath.Join(dir, "demo", "linked.container"))
		symlink(t, outside, filepath.Join(dir, "linked"))
		write(t, filepath.Join(dir, "nested", ".keep"), "")
		symlink(t, "../demo", filepath.Join(dir, "nested", "demo"))
	}}

	payload, err := f.client().Fetch(context.Background(), "https://example.test/apps.git", "main", "demo/")
	if err != nil {
		t.Fatal(err)
	}

	if payload.Commit != "abc1234" || len(payload.Files) != 1 || payload.Files[0].Name != "demo.container" {
		t.Errorf("got %+v", payload)
	}

	if payload.Manifest == nil || *payload.Manifest != "name: root\n" || *payload.ManifestPath != "" {
		t.Errorf("got the manifest %v in %v", payload.Manifest, payload.ManifestPath)
	}

	if out, _ := json.Marshal(payload.Files[0]); string(out) != `{"name":"demo.container","content":"[Container]\n","effective":{"Container":{}}}` {
		t.Errorf("got the file %s, want only its name, content and effective directives, without a path", out)
	}

	if !strings.HasPrefix(f.calls[0], "env GIT_TERMINAL_PROMPT=0 GIT_LFS_SKIP_SMUDGE=1 git -c protocol.ext.allow=never -c protocol.file.allow=never clone --quiet --depth 1 --branch main -- https://example.test/apps.git /") {
		t.Errorf("ran %q", f.calls[0])
	}

	for _, dir := range []string{"linked", "nested/demo", "goodbye", "demo/demo.container"} {
		if _, err := f.client().Fetch(context.Background(), "https://example.test/apps.git", "main", dir); err == nil || err.Error() != dir+" is not a directory in the repository." {
			t.Errorf("%s: got %v", dir, err)
		}
	}
}

func TestFetchKeepsFiftyFiles(t *testing.T) {
	f := &fakeGit{t: t, build: func(t *testing.T, dir string) {
		for i := 1; i <= 60; i++ {
			write(t, filepath.Join(dir, "many", fmt.Sprintf("app-%02d.container", i)), "[Container]\n")
		}
	}}

	payload, err := f.client().Fetch(context.Background(), "https://example.test/apps.git", "main", "many")
	if err != nil || len(payload.Files) != MaxFiles || payload.Files[49].Name != "app-50.container" || payload.Manifest != nil || payload.ManifestPath != nil {
		t.Errorf("got %d files, %v", len(payload.Files), err)
	}
}

func TestFetchDropins(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, "secret.conf"), "[Container]\n")

	f := &fakeGit{t: t, build: func(t *testing.T, dir string) {
		app := filepath.Join(dir, "stry")
		write(t, filepath.Join(app, "stry.container"), "[Container]\n")
		write(t, filepath.Join(app, "stry.container-x.env"), "A=1\n")
		write(t, filepath.Join(app, "stry.container.d", "memory.conf"), "[Container]\nMemory=1G\n")
		write(t, filepath.Join(app, "stry.container.d", "10-env.conf"), "[Container]\nEnvironment=A=1\n")
		write(t, filepath.Join(app, "stry.container.d", "lpod-timer.conf"), "[Unit]\n")
		write(t, filepath.Join(app, "stry.container.d", "notes.txt"), "not a drop-in\n")
		write(t, filepath.Join(app, "stry.container.d", ".hidden.conf"), "[Container]\n")
		write(t, filepath.Join(app, "stry.container.d", "deeper", "x.conf"), "[Container]\n")
		write(t, filepath.Join(app, "stry.container.d", "deeper.conf", "y.conf"), "[Container]\n")
		symlink(t, filepath.Join(outside, "secret.conf"), filepath.Join(app, "stry.container.d", "linked.conf"))
		write(t, filepath.Join(app, "stry.volume"), "[Volume]\n")
		symlink(t, outside, filepath.Join(app, "stry.volume.d"))
		write(t, filepath.Join(app, "orphan.container.d", "memory.conf"), "[Container]\n")
		write(t, filepath.Join(app, "README.md"), "# stry\n")
		write(t, filepath.Join(app, "README.md.d", "x.conf"), "not a Quadlet's\n")
	}}

	payload, err := f.client().Fetch(context.Background(), "https://example.test/apps.git", "main", "stry")
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, file := range payload.Files {
		names = append(names, file.Name)
	}

	want := "README.md stry.container stry.container.d/10-env.conf stry.container.d/memory.conf stry.container-x.env stry.volume"
	if got := strings.Join(names, " "); got != want {
		t.Errorf("got %s, want %s", got, want)
	}

	if payload.Files[3].Content != "[Container]\nMemory=1G\n" {
		t.Errorf("got the drop-in %+v", payload.Files[3])
	}

	// Only a Quadlet has its effective directives, with its own drop-ins
	// that were fetched...
	effective := map[string]string{}
	for _, file := range payload.Files {
		got, _ := json.Marshal(file.Effective)
		effective[file.Name] = string(got)
	}

	for name, want := range map[string]string{
		"README.md":                    "null",
		"stry.container":               `{"Container":{"Environment":["A=1"],"Memory":["1G"]}}`,
		"stry.container.d/memory.conf": "null",
		"stry.container-x.env":         "null",
		"stry.volume":                  `{"Volume":{}}`,
	} {
		if effective[name] != want {
			t.Errorf("%s: got %s, want %s", name, effective[name], want)
		}
	}
}

func TestFetchLeavesOutTheEffectiveDirectivesOfAQuadletThatCantBeParsed(t *testing.T) {
	f := &fakeGit{t: t, build: func(t *testing.T, dir string) {
		write(t, filepath.Join(dir, "broken.container"), "[Container\nImage=web\n")
	}}

	payload, err := f.client().Fetch(context.Background(), "https://example.test/apps.git", "main", "")
	if err != nil {
		t.Fatal(err)
	}

	if len(payload.Files) != 1 || payload.Files[0].Effective != nil {
		t.Errorf("got %+v", payload.Files)
	}
}

func TestFetchCountsDropins(t *testing.T) {
	f := &fakeGit{t: t, build: func(t *testing.T, dir string) {
		for i := 1; i <= 30; i++ {
			name := fmt.Sprintf("app-%02d.container", i)
			write(t, filepath.Join(dir, "many", name), "[Container]\n")
			write(t, filepath.Join(dir, "many", name+".d", "memory.conf"), "[Container]\n")
		}
	}}

	payload, err := f.client().Fetch(context.Background(), "https://example.test/apps.git", "main", "many")
	if err != nil || len(payload.Files) != MaxFiles {
		t.Fatalf("got %d files, %v", len(payload.Files), err)
	}

	// 25 Quadlets with a drop-in each, and app-26 and later left out with
	// their drop-ins...
	if payload.Files[48].Name != "app-25.container" || payload.Files[49].Name != "app-25.container.d/memory.conf" {
		t.Errorf("ends with %s and %s", payload.Files[48].Name, payload.Files[49].Name)
	}
}

func TestFetchRefusesBeforeCloning(t *testing.T) {
	for _, c := range [][3]string{
		{"file:///etc", "main", ""}, {"/etc", "main", ""}, {"ext::sh", "main", ""}, {"--upload-pack=touch", "main", ""},
		{"https://example.test/a.git", "--upload-pack=touch", ""}, {"https://example.test/a.git", "main..x", ""},
		{"https://example.test/a.git", "main", "../etc"}, {"https://example.test/a.git", "main", "demo/../.."}, {"https://example.test/a.git", "main", "/etc"},
	} {
		f := &fakeGit{t: t}

		if _, err := f.client().Fetch(context.Background(), c[0], c[1], c[2]); err == nil || len(f.calls) != 0 {
			t.Errorf("%q: got %v after %q", c, err, f.calls)
		}
	}
}

func TestCatalog(t *testing.T) {
	outside := t.TempDir()
	write(t, filepath.Join(outside, "pods.yml"), "name: host\n")

	f := &fakeGit{t: t, build: func(t *testing.T, dir string) {
		write(t, filepath.Join(dir, "pods.yml"), "name: root\n")
		write(t, filepath.Join(dir, "jellyfin", "pods.yml"), "name: jellyfin\n")
		write(t, filepath.Join(dir, "mariadb", "pods.yml"), "name: mariadb\n")
		write(t, filepath.Join(dir, "empty", "x.container"), "")
		write(t, filepath.Join(dir, ".github", "pods.yml"), "name: hidden\n")
		write(t, filepath.Join(dir, "big", "pods.yml"), strings.Repeat("#", MaxManifest+1))
		symlink(t, outside, filepath.Join(dir, "linked"))
		write(t, filepath.Join(dir, "file-link", ".keep"), "")
		symlink(t, filepath.Join(outside, "pods.yml"), filepath.Join(dir, "file-link", "pods.yml"))
	}}

	payload, err := f.client().Catalog(context.Background(), "https://example.test/quadlets.git", "v3")
	if err != nil {
		t.Fatal(err)
	}

	var paths []string
	for _, app := range payload.Applications {
		paths = append(paths, app.Path)
	}

	if payload.Commit != "abc1234" || strings.Join(paths, " ") != "jellyfin mariadb" || payload.Applications[0].Manifest != "name: jellyfin\n" {
		t.Errorf("got %+v", payload)
	}
}

func TestHead(t *testing.T) {
	f := &fakeGit{t: t, refs: "c41e9a2d7f0b6e3a9c85d1f4b2e7a6c3d9f08e15\trefs/heads/main\n"}

	payload, err := f.client().Head(context.Background(), "https://example.test/quadlets.git", "main")
	if err != nil || payload.Commit == nil || *payload.Commit != "c41e9a2d7f0b6e3a9c85d1f4b2e7a6c3d9f08e15" || payload.Branch != "main" {
		t.Errorf("got %+v, %v", payload, err)
	}

	if f.calls[0] != "env GIT_TERMINAL_PROMPT=0 GIT_LFS_SKIP_SMUDGE=1 git -c protocol.ext.allow=never -c protocol.file.allow=never ls-remote --heads -- https://example.test/quadlets.git refs/heads/main" {
		t.Errorf("ran %q", f.calls[0])
	}

	f.refs = ""
	if payload, err := f.client().Head(context.Background(), "https://example.test/quadlets.git", "v3.2.0"); err != nil || payload.Commit != nil {
		t.Errorf("got %+v, %v, want a null commit", payload, err)
	}

	if _, err := f.client().Head(context.Background(), "https://example.test/quadlets.git", ""); err != errNoBranch {
		t.Errorf("got %v", err)
	}
}

func TestTags(t *testing.T) {
	f := &fakeGit{t: t, refs: strings.Join([]string{
		"1111111aaaaaaa\trefs/tags/v3.0.0",
		"2222222bbbbbbb\trefs/tags/v3.2.0",
		"c41e9a2ccccccc\trefs/tags/v3.2.0^{}",
		"8b03d17ddddddd\trefs/tags/v3.2.0-rc.1",
		"a41f9c2eeeeeee\trefs/tags/v3.10.0",
		"0000000fffffff\trefs/tags/--upload-pack",
		"0000000fffffff\trefs/tags/a..b",
	}, "\n")}

	payload, err := f.client().Tags(context.Background(), "https://example.test/quadlets.git")
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, tag := range payload.Tags {
		got = append(got, tag.Name+"="+tag.Commit)
	}

	if strings.Join(got, " ") != "v3.10.0=a41f9c2 v3.2.0=c41e9a2 v3.2.0-rc.1=8b03d17 v3.0.0=1111111" {
		t.Errorf("got %s", strings.Join(got, " "))
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"v1.2.0", "v1.10.0", -1},
		{"v1.2.0~rc.1", "v1.2.0", -1},
		{"v1.2.0~rc.1", "v1.2.0~rc.2", -1},
		{"1.0", "1.0", 0},
		{"1.0a", "1.0", 1},
		{"1.0", "1.0.1", -1},
		{"v01", "v1", 0},
	} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
		}
	}
}
