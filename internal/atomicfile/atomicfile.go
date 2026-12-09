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
	return WriteMode(path, []byte(content), 0o644)
}

// WriteMode is Write with the file's mode, such as 0600 for one only its
// owner reads.
//
// The file next to it is hidden (".lpod-write.*"), so neither systemd nor
// Quadlet's generator reads it as a unit or drop-in, and new with a name
// nobody can guess, so a symlink or file put there before can't redirect
// the write. It's synced before it replaces path, so a crash leaves the old
// file or the new one, never an empty one.
func WriteMode(path string, content []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), ".lpod-write.*")
	if err != nil {
		return err
	}

	// Once renamed, there's nothing left to remove...
	defer func() { _ = os.Remove(temporary.Name()) }()

	if err := write(temporary, content, mode); err != nil {
		return err
	}

	return os.Rename(temporary.Name(), path)
}

// write writes content to file with mode, syncs and closes it.
func write(file *os.File, content []byte, mode os.FileMode) error {
	_, err := file.Write(content)

	if err == nil {
		err = file.Chmod(mode)
	}

	if err == nil {
		err = file.Sync()
	}

	if closeErr := file.Close(); err == nil {
		err = closeErr
	}

	return err
}
