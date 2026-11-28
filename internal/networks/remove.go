package networks

import (
	"context"

	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
)

// Remove removes the network name, for "lpod network rm NAME --json". Podman
// refuses a network a container uses.
func Remove(ctx context.Context, client podman.Client, name string) error {
	if err := names.Valid(name); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return client.Remove(ctx, "network", name)
}
