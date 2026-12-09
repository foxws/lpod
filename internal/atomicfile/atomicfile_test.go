package atomicfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unit.d", "lpod-x.conf")

	for _, content := range []string{"[Service]\n", "[Service]\nTimeoutStartSec=1h\n"} {
		if err := Write(path, content); err != nil {
			t.Fatal(err)
		}

		if got, _ := os.ReadFile(path); string(got) != content {
			t.Errorf("wrote %q", got)
		}
	}

	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("left %d files", len(entries))
	}
}

func TestWriteModeKeepsAnyoneElseOut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")

	if err := WriteMode(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("got %v, %v, want 0600", info.Mode(), err)
	}
}

func TestWriteDoesntFollowALinkLeftWhereItsTemporaryFileWas(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "elsewhere")
	path := filepath.Join(dir, "unit.service")

	// lpod wrote through "unit.service.lpod-new" before, so a symlink there
	// redirected the write...
	if err := os.Symlink(target, path+".lpod-new"); err != nil {
		t.Fatal(err)
	}

	if err := Write(path, "[Service]\n"); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Errorf("wrote through the symlink: %v", err)
	}
}
