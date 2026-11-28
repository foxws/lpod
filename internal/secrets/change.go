package secrets

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
)

// Drivers are the secret drivers lpod creates secrets with.
var Drivers = []string{"file", "pass", "shell"}

// CreateOptions are the flags of "lpod secret create".
type CreateOptions struct {
	// Driver is one of Drivers.
	Driver  string
	Replace bool
	// Stdin says the value comes on stdin, which is the only way it comes.
	Stdin bool
}

// errStdin is the message for a secret without --stdin.
var errStdin = errors.New("Pass the secret's value on stdin, with --stdin.") //nolint:staticcheck // printed as it is

// Create creates the secret name from value, for "lpod secret create NAME
// --stdin --json". The value only comes from stdin, so it never shows in
// the process list or the shell's history.
func Create(ctx context.Context, client podman.Client, name string, options CreateOptions, value io.Reader) error {
	if !names.ValidSecret(name) {
		return fmt.Errorf(`Invalid secret name: %s. Use letters, digits, ".", "_" and "-".`, name) //nolint:staticcheck // printed as it is
	}

	if !slices.Contains(Drivers, options.Driver) {
		return fmt.Errorf("Unknown driver: %s. Use file, pass or shell.", options.Driver) //nolint:staticcheck // printed as it is
	}

	if !options.Stdin {
		return errStdin
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return client.CreateSecret(ctx, name, options.Driver, options.Replace, value)
}

// Remove removes the secret name, for "lpod secret rm NAME --json".
func Remove(ctx context.Context, client podman.Client, name string) error {
	if !names.ValidSecret(name) {
		return errors.New("Usage: lpod secret rm NAME [--json]") //nolint:staticcheck // printed as it is
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return client.Remove(ctx, "secret", name)
}
