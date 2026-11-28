package images

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/distribution/reference"

	"github.com/foxws/lpod/internal/podman"
)

// pullTimeout is how long Pull waits for Podman: a large image on a slow
// line takes a while, but a pull that hangs doesn't hang Pods for ever.
const pullTimeout = 30 * time.Minute

// removeTimeout is how long Remove waits for Podman.
const removeTimeout = 5 * time.Minute

// ValidReference checks an image reference, such as
// "docker.io/library/valkey:9", "valkey" or one with a digest, with the
// parser Podman's own is a fork of. A reference can't start with "-", and
// can't be a path.
func ValidReference(ref string) error {
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("Invalid image reference: %s.", ref) //nolint:staticcheck // printed as it is
	}

	if _, err := reference.ParseNormalizedNamed(ref); err != nil {
		return fmt.Errorf("Invalid image reference: %s.", ref) //nolint:staticcheck // printed as it is
	}

	return nil
}

// Pull pulls the image ref, for "lpod image pull REF --json".
func Pull(ctx context.Context, client podman.Client, ref string) error {
	if err := ValidReference(ref); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()

	return client.Pull(ctx, ref)
}

// idPattern is an image ID, or the start of one, as Podman shows it.
var idPattern = regexp.MustCompile(`^[a-f0-9]{12,64}$`)

// Remove removes the image id, for "lpod image rm ID --json". Only an ID is
// taken, not a name, so the image removed is the one Pods showed.
func Remove(ctx context.Context, client podman.Client, id string) error {
	if !idPattern.MatchString(id) {
		return fmt.Errorf("Remove an image by its ID.") //nolint:staticcheck // printed as it is
	}

	ctx, cancel := context.WithTimeout(ctx, removeTimeout)
	defer cancel()

	return client.RemoveImage(ctx, id)
}
