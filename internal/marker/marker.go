// Package marker reads the settings lpod keeps in the files it writes, as
// JSON on a comment line such as "# lpod-timer: {…}", so the commands that
// read them back know what was written.
package marker

import (
	"bufio"
	"bytes"
	"os"
	"strings"
)

// Read returns what follows prefix, such as "# lpod-timer: ", on the first
// line of the file at path that starts with it, or "" when none does.
func Read(path, prefix string) (string, error) {
	content, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}

	return Find(content, prefix), nil
}

// Find is Read for the content of a file.
func Find(content []byte, prefix string) string {
	lines := bufio.NewScanner(bytes.NewReader(content))
	lines.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for lines.Scan() {
		if line, ok := strings.CutPrefix(lines.Text(), prefix); ok {
			return strings.TrimSuffix(line, "\r")
		}
	}

	return ""
}
