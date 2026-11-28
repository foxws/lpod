package prune

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
)

// answer returns a client that answers each podman command from outputs.
func answer(outputs map[string]string) podman.Client {
	return podman.Client{Binary: "podman", Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")

		out, ok := outputs[call]
		if !ok {
			return nil, errors.New("unexpected call: " + call)
		}

		return []byte(out), nil
	}}
}

var (
	unused = strings.Repeat("e5", 32)
	other  = strings.Repeat("f6", 32)
)

func TestImages(t *testing.T) {
	client := answer(map[string]string{
		"podman images --all --format json": `[
			{"Id": "` + unused + `", "Size": 8000000},
			{"Id": "` + other + `", "Size": 4000000},
			{"Id": "` + strings.Repeat("a1", 32) + `", "Size": 50000000},
			{"Id": "` + strings.Repeat("b2", 32) + `"}
		]`,
		"podman image prune --all --force": unused + "\n" + other + "\n" + strings.Repeat("b2", 32) + "\n",
	})

	payload, err := Images(context.Background(), client)
	if err != nil {
		t.Fatal(err)
	}

	out, _ := json.Marshal(payload)
	if string(out) != `{"contract":1,"removed":["e5e5e5e5e5e5","f6f6f6f6f6f6","b2b2b2b2b2b2"],"reclaimed":12000000}` {
		t.Errorf("got %s", out)
	}
}

func TestImagesWithNothingToRemove(t *testing.T) {
	client := answer(map[string]string{"podman images --all --format json": `[]`, "podman image prune --all --force": ""})

	out, _ := json.Marshal(must(Images(context.Background(), client)))
	if string(out) != `{"contract":1,"removed":[],"reclaimed":0}` {
		t.Errorf("got %s", out)
	}
}

func TestContainersVolumesAndNetworks(t *testing.T) {
	anonymous := strings.Repeat("9c", 32)
	client := answer(map[string]string{
		"podman container prune --force": strings.Repeat("ab", 32) + "\n",
		"podman volume prune --force":    "demo-cache\n" + anonymous + "\n",
		"podman network prune --force":   "",
	})

	cases := []struct {
		prune func(context.Context, podman.Client) (any, error)
		want  string
	}{
		{wrap(Containers), `{"contract":1,"removed":["abababababab"],"reclaimed":null}`},
		{wrap(Volumes), `{"contract":1,"removed":["demo-cache","` + anonymous + `"],"reclaimed":null}`},
		{wrap(Networks), `{"contract":1,"removed":[],"reclaimed":null}`},
	}

	for _, c := range cases {
		payload, err := c.prune(context.Background(), client)
		if err != nil {
			t.Fatal(err)
		}

		if out, _ := json.Marshal(payload); string(out) != c.want {
			t.Errorf("got  %s\nwant %s", out, c.want)
		}
	}
}

func TestAPruneFailsWhenPodmanDoes(t *testing.T) {
	failure := errors.New("podman volume: Error: database is locked")
	client := podman.Client{Binary: "podman", Run: func(context.Context, string, ...string) ([]byte, error) { return nil, failure }}

	if _, err := Volumes(context.Background(), client); !errors.Is(err, failure) {
		t.Errorf("got %v, want %v", err, failure)
	}

	if _, err := Images(context.Background(), client); !errors.Is(err, failure) {
		t.Errorf("got %v, want %v", err, failure)
	}
}

// wrap turns a prune into one that returns any.
func wrap[T any](prune func(context.Context, podman.Client) (T, error)) func(context.Context, podman.Client) (any, error) {
	return func(ctx context.Context, client podman.Client) (any, error) { return prune(ctx, client) }
}

// must is payload, for a test where the prune can't fail.
func must[T any](payload T, err error) T {
	if err != nil {
		panic(err)
	}

	return payload
}
