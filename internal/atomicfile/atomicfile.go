// Package atomicfile writes files that systemd reads, such as units and
// drop-ins, so it never reads half of one.
package atomicfile

import (
	"os"
	"path/filepath"
)

// Write writes content to path, with its directory, through a file next
// to it that replaces it, readable by everyone, as units are.
func Write(path, content string) error {
	return WriteMode(path, content, 0o644)
}

// WriteMode is Write with the file's mode, such as 0600 for one only its
// owner reads.
func WriteMode(path, content string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	temporary := path + ".lpod-new"

	// A file that's there from before keeps its mode in WriteFile, so it's
	// removed first...
	_ = os.Remove(temporary)

	if err := os.WriteFile(temporary, []byte(content), mode); err != nil {
		return err
	}

	if err := os.Chmod(temporary, mode); err != nil {
		_ = os.Remove(temporary)

		return err
	}

	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)

		return err
	}

	return nil
}
