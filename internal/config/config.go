// Package config reads lpod.conf, lpod's own config file. For now it only
// says which destructive commands lpod refuses ("protect"), as a guard
// against mistakes, such as a misclick in Pods. It isn't a security
// boundary: whoever can run lpod can run Podman as the same user.
package config

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Categories are what "protect" takes, each a kind of thing lpod refuses
// to remove, in the order lpod lists them.
var Categories = []string{"apps", "volumes", "images", "containers", "networks", "secrets", "files"}

// Config is what lpod.conf says.
type Config struct {
	// Path is the file it was read from, which may not exist.
	Path string
	// Protect are the categories lpod refuses to remove, in the order of
	// Categories.
	Protect []string
}

// Path is the config file: LPOD_CONFIG when it's set, /etc/lpod/lpod.conf
// as root, and lpod/lpod.conf in the user's XDG config directory
// otherwise. The XDG base directory spec ignores a relative
// XDG_CONFIG_HOME, and so does lpod.
func Path(getenv func(string) string, rootful bool) string {
	if path := getenv("LPOD_CONFIG"); path != "" {
		return path
	}

	if rootful {
		return "/etc/lpod/lpod.conf"
	}

	dir := getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(getenv("HOME"), ".config")
	}

	return filepath.Join(dir, "lpod", "lpod.conf")
}

// Load reads the config file Path names. A file that isn't there is an
// empty config, which protects nothing. A line lpod doesn't understand is
// an error that names it, so a typo can't quietly protect nothing.
func Load(getenv func(string) string, rootful bool) (Config, error) {
	config := Config{Path: Path(getenv, rootful), Protect: []string{}}

	file, err := os.Open(config.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return config, nil
	}

	if err != nil {
		return config, err
	}

	defer func() { _ = file.Close() }()

	protect := map[string]bool{}
	lines := bufio.NewScanner(file)
	number := 0

	for lines.Scan() {
		number++
		line := strings.TrimSpace(lines.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key, value, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)

		switch {
		case !ok:
			return config, fmt.Errorf("%s, line %d: expected KEY = VALUE.", config.Path, number) //nolint:staticcheck // printed as it is
		case key != "protect":
			return config, fmt.Errorf("%s, line %d: unknown setting %q.", config.Path, number, key) //nolint:staticcheck // printed as it is
		}

		// "protect" takes categories, separated by spaces or commas, and
		// each line of it adds to the ones before...
		for _, category := range strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			if !slices.Contains(Categories, category) {
				return config, fmt.Errorf("%s, line %d: protect takes %s, not %q.", config.Path, number, strings.Join(Categories, ", "), category) //nolint:staticcheck // printed as it is
			}

			protect[category] = true
		}
	}

	if err := lines.Err(); err != nil {
		return config, err
	}

	for _, category := range Categories {
		if protect[category] {
			config.Protect = append(config.Protect, category)
		}
	}

	return config, nil
}

// Protects says whether lpod refuses to remove category.
func (c Config) Protects(category string) bool {
	return slices.Contains(c.Protect, category)
}
