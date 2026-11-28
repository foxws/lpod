package secrets

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
)

func TestCreate(t *testing.T) {
	var calls []string
	client := podman.Client{Binary: "podman", Stream: func(_ context.Context, stdin io.Reader, _, _ io.Writer, name string, args ...string) (int, error) {
		read, _ := io.ReadAll(stdin)
		calls = append(calls, strings.Join(append([]string{name}, args...), " ")+" < "+string(read))

		return 0, nil
	}}

	if err := Create(context.Background(), client, "db-password", CreateOptions{Driver: "file", Stdin: true}, strings.NewReader("s3cret")); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name    string
		options CreateOptions
		want    string
	}{
		{"../db", CreateOptions{Driver: "file", Stdin: true}, `Invalid secret name: ../db. Use letters, digits, ".", "_" and "-".`},
		{"--all", CreateOptions{Driver: "file", Stdin: true}, `Invalid secret name: --all. Use letters, digits, ".", "_" and "-".`},
		{"db", CreateOptions{Driver: "vault", Stdin: true}, "Unknown driver: vault. Use file, pass or shell."},
		{"db", CreateOptions{Driver: "file"}, "Pass the secret's value on stdin, with --stdin."},
	} {
		if err := Create(context.Background(), client, c.name, c.options, strings.NewReader("x")); err == nil || err.Error() != c.want {
			t.Errorf("%s %+v: got %v", c.name, c.options, err)
		}
	}

	if len(calls) != 1 || calls[0] != "podman secret create --driver=file -- db-password - < s3cret" {
		t.Errorf("ran %q", calls)
	}
}

func TestRemove(t *testing.T) {
	var calls []string
	client := podman.Client{Binary: "podman", Run: func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	}}

	_ = Remove(context.Background(), client, "db-password")

	if err := Remove(context.Background(), client, "--all"); err == nil || err.Error() != "Usage: lpod secret rm NAME [--json]" {
		t.Errorf("got %v", err)
	}

	if strings.Join(calls, "\n") != "podman secret rm -- db-password" {
		t.Errorf("ran %q", calls)
	}
}
