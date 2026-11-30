// Package mounts reads and writes files in the host folders a container
// bind-mounts, for "lpod APP mount read|write|rename|remove", such as a
// proxy's config in ~/.config/pods-proxy, which its container sees at
// /etc/caddy. lpod finds the folder through the container's Quadlet, so it
// works whether the container runs or not, and knows nothing about what
// the files are: it only keeps them inside the mount.
package mounts

import (
	"path/filepath"
	"strconv"
	"strings"

	"github.com/foxws/lpod/internal/quadlet"
)

// Bind is a host folder a container mounts.
type Bind struct {
	// Source is the folder on the host, absolute and clean.
	Source string
	// Destination is where the container sees it, absolute and clean.
	Destination string
	// ReadOnly is the container's view of it (ro): lpod still changes it.
	ReadOnly bool
}

// Specifiers are what the systemd specifiers in a Volume= or Mount= source
// stand for, since the service Quadlet generates resolves them when it
// starts: %h, %t, %u and %U, and %% for a percent sign.
type Specifiers struct {
	Home       string
	RuntimeDir string
	User       string
	UID        int
}

// Binds are the bind mounts of the container unit, from its Volume= and
// Mount= lines with its drop-ins, in the order Quadlet passes them on. A
// named or anonymous volume isn't a folder lpod can find, and a source with
// a specifier other than Specifiers' is left out, so a path under it is
// refused.
func Binds(unit quadlet.Unit, specifiers Specifiers) []Bind {
	dir := filepath.Dir(unit.Path)

	var binds []Bind

	for _, volume := range unit.All("Volume") {
		if bind, ok := parseVolume(volume, dir, specifiers); ok {
			binds = append(binds, bind)
		}
	}

	for _, mount := range unit.All("Mount") {
		if bind, ok := parseMount(mount, dir, specifiers); ok {
			binds = append(binds, bind)
		}
	}

	return binds
}

// parseVolume reads Volume=SOURCE:DESTINATION[:OPTIONS], where only a
// SOURCE that's a path is a bind mount: an absolute one, or one relative
// to the Quadlet's folder ("./config"), as Quadlet resolves it.
func parseVolume(value, dir string, specifiers Specifiers) (Bind, bool) {
	parts := strings.Split(value, ":")
	if len(parts) < 2 || len(parts) > 3 {
		return Bind{}, false
	}

	source, ok := hostPath(parts[0], dir, specifiers)
	if !ok {
		return Bind{}, false
	}

	destination, ok := containerPath(parts[1])
	if !ok {
		return Bind{}, false
	}

	readOnly := false

	if len(parts) == 3 {
		for _, option := range strings.Split(parts[2], ",") {
			if option == "ro" {
				readOnly = true
			}
		}
	}

	return Bind{Source: source, Destination: destination, ReadOnly: readOnly}, true
}

// parseMount reads Mount=type=bind,source=…,destination=…, with Podman's
// other names for the keys (src, dst, target) and its read-only options
// (ro, readonly, ro=true, readonly=true).
func parseMount(value, dir string, specifiers Specifiers) (Bind, bool) {
	var kind, source, destination string

	readOnly := false

	for _, field := range strings.Split(value, ",") {
		key, option, hasValue := strings.Cut(strings.TrimSpace(field), "=")

		switch key {
		case "type":
			kind = option
		case "source", "src":
			source = option
		case "destination", "dst", "target":
			destination = option
		case "ro", "readonly":
			if !hasValue {
				readOnly = true
			} else if parsed, err := strconv.ParseBool(option); err == nil {
				readOnly = parsed
			}
		}
	}

	if kind != "bind" {
		return Bind{}, false
	}

	hostSource, ok := hostPath(source, dir, specifiers)
	if !ok {
		return Bind{}, false
	}

	containerDestination, ok := containerPath(destination)
	if !ok {
		return Bind{}, false
	}

	return Bind{Source: hostSource, Destination: containerDestination, ReadOnly: readOnly}, true
}

// hostPath is source as a folder on the host, with its specifiers
// resolved, or false for a volume's name or a specifier lpod doesn't know.
func hostPath(source, dir string, specifiers Specifiers) (string, bool) {
	expanded, ok := expand(source, specifiers)

	switch {
	case !ok:
		return "", false
	case strings.HasPrefix(expanded, "/"):
		return filepath.Clean(expanded), true
	case strings.HasPrefix(expanded, "."):
		return filepath.Join(dir, expanded), true
	default:
		return "", false
	}
}

// containerPath is destination clean, or false when it isn't absolute.
func containerPath(destination string) (string, bool) {
	if !strings.HasPrefix(destination, "/") {
		return "", false
	}

	return filepath.Clean(destination), true
}

// expand resolves the systemd specifiers in value, or says false for one
// it doesn't know, or one whose value is missing, such as %t without
// XDG_RUNTIME_DIR, whose folder lpod can't tell: an empty %t would turn
// %t/app into /app.
func expand(value string, specifiers Specifiers) (string, bool) {
	var expanded strings.Builder

	for i := 0; i < len(value); i++ {
		if value[i] != '%' {
			expanded.WriteByte(value[i])

			continue
		}

		if i+1 == len(value) {
			return "", false
		}

		i++

		switch value[i] {
		case '%':
			expanded.WriteByte('%')
		case 'h':
			if !strings.HasPrefix(specifiers.Home, "/") {
				return "", false
			}

			expanded.WriteString(specifiers.Home)
		case 't':
			if !strings.HasPrefix(specifiers.RuntimeDir, "/") {
				return "", false
			}

			expanded.WriteString(specifiers.RuntimeDir)
		case 'u':
			if specifiers.User == "" || strings.Contains(specifiers.User, "/") {
				return "", false
			}

			expanded.WriteString(specifiers.User)
		case 'U':
			expanded.WriteString(strconv.Itoa(specifiers.UID))
		default:
			return "", false
		}
	}

	return expanded.String(), true
}
