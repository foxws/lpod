// Package prune implements "lpod images|containers|volumes|networks prune
// --json": what Podman's own prunes remove, and for images, the bytes they
// took.
package prune

import (
	"context"
	"regexp"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
)

// timeout is how long a prune waits for Podman, which removes every file of
// what it prunes.
const timeout = 10 * time.Minute

// fullID is a 64-character ID, which Podman prints for the images and
// containers it removes.
var fullID = regexp.MustCompile(`^[a-f0-9]{64}$`)

// Images removes every image no container uses, for "lpod images prune
// --json". The images are read first, so the bytes reclaimed are the sizes
// of the ones it removed.
func Images(ctx context.Context, client podman.Client) (contract.Prune, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	images, err := client.Images(ctx)
	if err != nil {
		return contract.Prune{}, err
	}

	removed, err := client.Prune(ctx, "image")
	if err != nil {
		return contract.Prune{}, err
	}

	reclaimed := Reclaimed(images, removed)

	return contract.Prune{Contract: contract.Current, Removed: shortIDs(removed), Reclaimed: &reclaimed}, nil
}

// Reclaimed is the bytes of the images whose IDs are among removed. An
// image Podman didn't give a size counts as none.
func Reclaimed(images []podman.Image, removed []string) int64 {
	gone := map[string]bool{}
	for _, id := range removed {
		gone[id] = true
	}

	var total int64

	for _, image := range images {
		if gone[image.ID] && image.Size != nil {
			total += *image.Size
		}
	}

	return total
}

// Containers removes every stopped container, for "lpod containers prune
// --json". Quadlet creates its containers again when their units start.
func Containers(ctx context.Context, client podman.Client) (contract.Prune, error) {
	return run(ctx, client, "container", true)
}

// Volumes removes every volume no container uses, with its data, for "lpod
// volumes prune --json". A volume keeps its whole name, which for an
// anonymous one is 64 characters.
func Volumes(ctx context.Context, client podman.Client) (contract.Prune, error) {
	return run(ctx, client, "volume", false)
}

// Networks removes every network no container uses, for "lpod networks
// prune --json".
func Networks(ctx context.Context, client podman.Client) (contract.Prune, error) {
	return run(ctx, client, "network", false)
}

// run prunes kind, with what it removed as short IDs when ids, and without
// the bytes reclaimed, which Podman doesn't print.
func run(ctx context.Context, client podman.Client, kind string, ids bool) (contract.Prune, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	removed, err := client.Prune(ctx, kind)
	if err != nil {
		return contract.Prune{}, err
	}

	if ids {
		removed = shortIDs(removed)
	}

	if removed == nil {
		removed = []string{}
	}

	return contract.Prune{Contract: contract.Current, Removed: removed}, nil
}

// shortIDs is ids with each full ID cut to 12 characters, as Podman shows
// them.
func shortIDs(ids []string) []string {
	short := make([]string, 0, len(ids))

	for _, id := range ids {
		if fullID.MatchString(id) {
			id = id[:12]
		}

		short = append(short, id)
	}

	return short
}
