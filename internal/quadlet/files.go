package quadlet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// MaxDocument is the most "lpod quadlet check|install --stdin" reads.
const MaxDocument = 4 << 20

// File is a file of a Quadlet application, as tools such as Pods send it.
type File struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

// filePattern is a plain Quadlet file name, or the name of a file that goes
// with Quadlets, such as an .env or a kube's YAML. It can't be a path, so a
// file never lands outside the directory it's written to.
var filePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,127}\.(container|pod|volume|network|kube|image|build|env|yaml|yml)$`)

// dropinPattern is a drop-in's file name, as "lpod APP files write" takes it.
var dropinPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}\.conf$`)

// dropinOf is the Quadlet that name is a drop-in of, when it's
// "QUADLET.d/FILE.conf", the name "lpod quadlet fetch" and "lpod APP files"
// give one. lpod's own drop-ins (lpod-*.conf) aren't, as only lpod writes
// them.
func dropinOf(name string) (string, bool) {
	quadlet, file, ok := strings.Cut(name, ".d/")
	if !ok || !filePattern.MatchString(quadlet) || !quadletExtension.MatchString(quadlet) {
		return "", false
	}

	return quadlet, dropinPattern.MatchString(file) && !strings.HasPrefix(file, "lpod-")
}

// errNoFiles is the message for a document without files.
var errNoFiles = errors.New(`Pass {"files": [{"name": ..., "content": ...}]} on stdin.`) //nolint:staticcheck // printed as it is

// ReadFiles reads the '{"files": [{"name", "content"}]}' document on r, and
// checks every name before anything is written. A drop-in is refused, since
// "podman quadlet install" doesn't install one.
func ReadFiles(r io.Reader) ([]File, error) {
	return readFiles(r, false)
}

// ReadFilesWithDropins is ReadFiles for "lpod quadlet check", which also
// takes the drop-ins of the Quadlets in the document (see dropinOf).
func ReadFilesWithDropins(r io.Reader) ([]File, error) {
	return readFiles(r, true)
}

// readFiles is ReadFiles, and with dropins, ReadFilesWithDropins.
func readFiles(r io.Reader, dropins bool) ([]File, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxDocument+1))
	if err != nil {
		return nil, err
	}

	if len(data) > MaxDocument {
		return nil, fmt.Errorf("The files on stdin take more than %d MiB.", MaxDocument>>20) //nolint:staticcheck // printed as it is
	}

	var document struct {
		Files []File `json:"files"`
	}

	if err := json.Unmarshal(data, &document); err != nil || len(document.Files) == 0 {
		return nil, errNoFiles
	}

	seen := map[string]bool{}

	for _, file := range document.Files {
		_, isDropin := dropinOf(file.Name)

		if !filePattern.MatchString(file.Name) && (!dropins || !isDropin) {
			return nil, fmt.Errorf("Invalid Quadlet file name: %s.", file.Name) //nolint:staticcheck // printed as it is
		}

		if seen[file.Name] {
			return nil, fmt.Errorf("%s is on stdin twice.", file.Name) //nolint:staticcheck // printed as it is
		}

		seen[file.Name] = true
	}

	for _, file := range document.Files {
		if quadlet, isDropin := dropinOf(file.Name); isDropin && !seen[quadlet] {
			return nil, fmt.Errorf("%s is a drop-in of %s, which isn't on stdin.", file.Name, quadlet) //nolint:staticcheck // printed as it is
		}
	}

	return document.Files, nil
}

// WriteFiles writes files into dir, byte for byte, as new files only, and
// a drop-in into its Quadlet's folder.
func WriteFiles(dir string, files []File) error {
	for _, file := range files {
		// The names were checked, so each one is a file right in dir, or in
		// the drop-in folder of a Quadlet there...
		path := filepath.Join(dir, file.Name)

		if _, isDropin := dropinOf(file.Name); isDropin {
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
		}

		out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}

		if _, err := io.WriteString(out, file.Content); err != nil {
			_ = out.Close()

			return err
		}

		if err := out.Close(); err != nil {
			return err
		}
	}

	return nil
}
