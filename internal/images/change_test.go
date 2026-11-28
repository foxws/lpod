package images

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
)

func TestValidReference(t *testing.T) {
	for _, ref := range []string{"docker.io/library/valkey:9", "valkey", "valkey:9", "ghcr.io/foxws/pods:1.2.3", "localhost/stry-dev:latest", "quay.io/a/b@sha256:" + strings.Repeat("a", 64), "registry.example.com:5000/team/app:v1"} {
		if err := ValidReference(ref); err != nil {
			t.Errorf("ValidReference(%q) = %v", ref, err)
		}
	}

	for _, ref := range []string{"", "--all-tags", "-x", "../x", "/etc/passwd", "library/UPPER", "a b", "valkey:9:9", "valkey@sha256:short", "docker.io/library/valkey:9\n"} {
		if err := ValidReference(ref); err == nil || !strings.HasPrefix(err.Error(), "Invalid image reference: ") {
			t.Errorf("ValidReference(%q) = %v, want it refused", ref, err)
		}
	}
}

// record returns a Run that records each call and answers with err.
func record(calls *[]string, err error) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(append([]string{name}, args...), " "))

		return nil, err
	}
}

func TestPullRefusesAReferenceBeforePodmanRuns(t *testing.T) {
	var calls []string
	client := podman.Client{Binary: "podman", Run: record(&calls, nil)}

	if err := Pull(context.Background(), client, "../x"); err == nil || len(calls) != 0 {
		t.Errorf("got %v after %q", err, calls)
	}

	if err := Pull(context.Background(), client, "valkey:9"); err != nil || calls[0] != "podman pull --quiet -- valkey:9" {
		t.Errorf("got %v after %q", err, calls)
	}
}

func TestRemoveTakesOnlyAnID(t *testing.T) {
	var calls []string
	failure := errors.New("podman image: Error: image used by container")
	client := podman.Client{Binary: "podman", Run: record(&calls, failure)}

	for _, id := range []string{"demo", "--force", "e5e5e5", "E5E5E5E5E5E5", strings.Repeat("e", 65)} {
		if err := Remove(context.Background(), client, id); err == nil || err.Error() != "Remove an image by its ID." {
			t.Errorf("Remove(%q) = %v", id, err)
		}
	}

	if len(calls) != 0 {
		t.Errorf("ran %q", calls)
	}

	if err := Remove(context.Background(), client, "e5e5e5e5e5e5"); !errors.Is(err, failure) || calls[0] != "podman image rm -- e5e5e5e5e5e5" {
		t.Errorf("got %v after %q, want podman's error", err, calls)
	}
}
