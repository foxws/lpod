package volumes

import (
	"context"

	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
)

// Remove removes the volume name, for "lpod volume rm NAME --json". Podman
// refuses a volume a container uses.
func Remove(ctx context.Context, client podman.Client, name string) error {
	if err := names.Valid(name); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return client.Remove(ctx, "volume", name)
}
