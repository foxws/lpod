package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// env returns a getenv that answers from values.
func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestPath(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		rootful bool
		want    string
	}{
		{"home", map[string]string{"HOME": "/home/me"}, false, "/home/me/.config/lpod/lpod.conf"},
		{"xdg", map[string]string{"HOME": "/home/me", "XDG_CONFIG_HOME": "/xdg"}, false, "/xdg/lpod/lpod.conf"},
		{"relative xdg", map[string]string{"HOME": "/home/me", "XDG_CONFIG_HOME": "xdg"}, false, "/home/me/.config/lpod/lpod.conf"},
		{"root", map[string]string{"HOME": "/root"}, true, "/etc/lpod/lpod.conf"},
		{"override", map[string]string{"HOME": "/home/me", "LPOD_CONFIG": "/tmp/lpod.conf"}, true, "/tmp/lpod.conf"},
	}

	for _, c := range cases {
		if got := Path(env(c.env), c.rootful); got != c.want {
			t.Errorf("%s: Path() = %q, want %q", c.name, got, c.want)
		}
	}
}

// load writes content to a config file and loads it.
func load(t *testing.T, content string) (Config, error) {
	t.Helper()

	path := filepath.Join(t.TempDir(), "lpod.conf")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return Load(env(map[string]string{"LPOD_CONFIG": path}), false)
}

func TestLoadMissing(t *testing.T) {
	config, err := Load(env(map[string]string{"LPOD_CONFIG": filepath.Join(t.TempDir(), "none.conf")}), false)
	if err != nil {
		t.Fatal(err)
	}

	if config.Protect == nil || len(config.Protect) != 0 || config.Protects("volumes") {
		t.Errorf("Protect = %#v, want an empty list", config.Protect)
	}
}

func TestLoadProtect(t *testing.T) {
	config, err := load(t, "# keep my data\n\n  protect = volumes,images  apps\nprotect=volumes secrets\n")
	if err != nil {
		t.Fatal(err)
	}

	// In the order of Categories, once each...
	if want := []string{"apps", "volumes", "images", "secrets"}; !slices.Equal(config.Protect, want) {
		t.Errorf("Protect = %v, want %v", config.Protect, want)
	}

	if !config.Protects("volumes") || config.Protects("networks") {
		t.Errorf("Protects is wrong for %v", config.Protect)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]string{
		"protect volumes\n":       "line 1: expected KEY = VALUE",
		"\npaths = ~/Code\n":      `line 2: unknown setting "paths"`,
		"protect = volume\n":      `not "volume"`,
		"protect = volumes all\n": `not "all"`,
	}

	for content, want := range cases {
		_, err := load(t, content)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Load(%q) = %v, want an error with %q", content, err, want)
		}
	}
}
