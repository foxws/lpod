package volumes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
)

// Applications stop and start the applications that use a volume, for
// "lpod volume export --stop".
type Applications interface {
	// Stop stops every unit of the application app, and waits for them.
	Stop(ctx context.Context, app string) error
	// Start starts the application app again, and waits for it, so a
	// start that fails is known.
	Start(ctx context.Context, app string) error
}

// Export writes the contents of the volume name to stdout as a tar
// archive, for "lpod volume export NAME [--stop] --json", and nothing
// else, so a tool can stream it into a file. A volume with a "device"
// option, bound to a folder of the host or an NFS share, is refused, since
// its archive would be the whole folder or share.
//
// With apps, the applications whose running containers use the volume stop
// first, for a consistent copy, and start again afterwards, also when the
// export fails or ctx is cancelled, such as by a signal. stdout is closed
// when it's a file, before they start, so its reader has the whole archive
// without waiting for them. A failed start fails the export.
func Export(ctx context.Context, client podman.Client, name string, apps Applications, stdout io.Writer) (err error) {
	if err := names.Valid(name); err != nil {
		return err
	}

	// The checks and the stops stop when ctx does, and the restarts don't...
	volume, inspectErr := client.Volume(ctx, name)
	if inspectErr != nil {
		return fmt.Errorf("No volume named %s.", name) //nolint:staticcheck // printed as it is
	}

	if device := volume.Options["device"]; device != "" {
		return fmt.Errorf("%s is backed by %s, outside Podman's storage, so lpod doesn't export it. Back that up on the host instead.", name, device) //nolint:staticcheck // printed as it is
	}

	var stopped []string

	defer func() {
		for _, app := range stopped {
			if startErr := apps.Start(context.WithoutCancel(ctx), app); startErr != nil {
				err = errors.Join(err, fmt.Errorf("Couldn't start %s again: %w", app, startErr)) //nolint:staticcheck // printed as it is
			}
		}
	}()

	if apps != nil {
		using, err := Using(ctx, client, name)
		if err != nil {
			return err
		}

		for _, app := range using {
			stopped = append(stopped, app)

			if err := apps.Stop(ctx, app); err != nil {
				return fmt.Errorf("Couldn't stop %s: %w", app, err) //nolint:staticcheck // printed as it is
			}
		}
	}

	exportErr := client.ExportVolume(ctx, name, stdout)

	if closer, ok := stdout.(io.Closer); ok {
		_ = closer.Close()
	}

	if exportErr != nil {
		return fmt.Errorf("Couldn't export %s: %w", name, exportErr) //nolint:staticcheck // printed as it is
	}

	return nil
}

// Using is the applications whose running containers mount the volume
// name, by the Quadlet each container's unit comes from, sorted.
func Using(ctx context.Context, client podman.Client, name string) ([]string, error) {
	containers, err := client.RunningWith(ctx, name)
	if err != nil {
		return nil, err
	}

	quadlets, err := client.Quadlets(ctx)
	if err != nil {
		return nil, err
	}

	units := podman.ByUnit(quadlets)
	var apps []string

	for _, container := range containers {
		if quadlet, ok := units[container.Unit()]; ok && container.Unit() != "" && !slices.Contains(apps, quadlet.Application()) {
			apps = append(apps, quadlet.Application())
		}
	}

	slices.Sort(apps)

	return apps, nil
}
