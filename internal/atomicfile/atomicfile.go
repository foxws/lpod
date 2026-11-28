// Package atomicfile writes files that systemd reads, such as units and
// drop-ins, so it never reads half of one.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write writes content to path, with its directory, through a file next
// to it that replaces it.
func Write(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	temporary := path + ".lpod-new"
	if err := os.WriteFile(temporary, []byte(content), 0o644); err != nil {
		return err
	}

	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)

		return err
	}

	return nil
}
