// Package names checks the names lpod is given before they reach Podman or
// systemd, as the bash script's valid_name does: a name can't be an option
// or a path.
package names

import (
	"fmt"
	"regexp"
)

// pattern is a Podman object name, such as a container, volume or
// network. Podman's own names and IDs are all of this form.
var pattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@-]{0,252}$`)

// secretPattern is a secret name, which Podman takes without "@".
var secretPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,252}$`)

// Valid checks name, and says "Invalid name: NAME." when it isn't one.
func Valid(name string) error {
	if !pattern.MatchString(name) {
		return fmt.Errorf("Invalid name: %s.", name) //nolint:staticcheck // printed as it is
	}

	return nil
}

// ValidSecret says whether name is a secret's name.
func ValidSecret(name string) bool {
	return secretPattern.MatchString(name)
}
