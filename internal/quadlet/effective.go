package quadlet

import (
	"strings"

	"go.podman.io/podman/v6/pkg/systemd/parser"
)

// Effective is every directive of file by section and key, with the values
// Quadlet and systemd read: drop-ins merged in (see Load and Merge),
// continued lines joined, spaces around a value trimmed, and an empty value
// resetting the ones before it. A key that takes one value takes the last,
// and a key an empty value reset has none. Comments are left out.
func Effective(file *parser.UnitFile) map[string]map[string][]string {
	effective := map[string]map[string][]string{}

	for _, section := range file.ListGroups() {
		keys := map[string][]string{}

		for _, key := range file.ListKeys(section) {
			values := file.LookupAll(section, key)
			for i, value := range values {
				values[i] = strings.TrimSpace(value)
			}

			keys[key] = values
		}

		effective[section] = keys
	}

	return effective
}

// Merge parses the Quadlet named name from content, and merges in the
// drop-ins, in the order given, as Quadlet applies them in the order of
// their names. A drop-in that can't be parsed is left out, as Load leaves
// it out. A Quadlet that can't be parsed is an error.
func Merge(name, content string, dropins []string) (*parser.UnitFile, error) {
	file := parser.NewUnitFile()
	file.Filename = name

	if err := file.Parse(content); err != nil {
		return nil, err
	}

	for _, dropin := range dropins {
		parsed := parser.NewUnitFile()
		if parsed.Parse(dropin) == nil {
			file.Merge(parsed)
		}
	}

	return file, nil
}
