package quadlet

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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

// errNoFiles is the message for a document without files.
var errNoFiles = errors.New(`Pass {"files": [{"name": ..., "content": ...}]} on stdin.`) //nolint:staticcheck // printed as it is

// ReadFiles reads the '{"files": [{"name", "content"}]}' document on r, and
// checks every name before anything is written.
func ReadFiles(r io.Reader) ([]File, error) {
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
		if !filePattern.MatchString(file.Name) {
			return nil, fmt.Errorf("Invalid Quadlet file name: %s.", file.Name) //nolint:staticcheck // printed as it is
		}

		if seen[file.Name] {
			return nil, fmt.Errorf("%s is on stdin twice.", file.Name) //nolint:staticcheck // printed as it is
		}

		seen[file.Name] = true
	}

	return document.Files, nil
}

// WriteFiles writes files into dir, byte for byte, as new files only.
func WriteFiles(dir string, files []File) error {
	for _, file := range files {
		// The names were checked, so each one is a file right in dir...
		out, err := os.OpenFile(filepath.Join(dir, file.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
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
