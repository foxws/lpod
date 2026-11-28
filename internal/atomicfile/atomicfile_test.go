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
