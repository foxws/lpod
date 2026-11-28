package networks

import (
	"context"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
)

func TestRemove(t *testing.T) {
	var calls []string
	client := podman.Client{Binary: "podman", Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	}}

	_ = Remove(context.Background(), client, "demo-data")

	for _, name := range []string{"--all", "../demo", "-f"} {
		if err := Remove(context.Background(), client, name); err == nil || err.Error() != "Invalid name: "+name+"." {
			t.Errorf("Remove(%q) = %v", name, err)
		}
	}

	if strings.Join(calls, "\n") != "podman network rm -- demo-data" {
		t.Errorf("ran %q", calls)
	}
}
