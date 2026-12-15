package containers

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
)

func TestActGoesThroughTheUnitOfAQuadletContainer(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{"systemctl --user --no-block restart -- demo-app.service": ""}}

	if err := Act(context.Background(), f.sources(), "demo-app", "restart"); err != nil {
		t.Fatal(err)
	}

	for _, call := range f.calls {
		if strings.HasPrefix(call, "podman restart") {
			t.Errorf("ran %s", call)
		}
	}
}

func TestActRunsPodmanForAContainerOutsideQuadlet(t *testing.T) {
	f := &fakeHost{outputs: map[string]string{"podman stop -- scratch": "scratch\n"}}

	if err := Act(context.Background(), f.sources(), "333333333333", "stop"); err != nil {
		t.Fatal(err)
	}

	if last := f.calls[len(f.calls)-1]; last != "podman stop -- scratch" {
		t.Errorf("ran %s last", last)
	}
}

// streaming returns a client whose podman exec writes out and err, and
// exits with code, and records the call and its stdin.
func streaming(call *string, stdin *string, out, err string, code int) podman.Client {
	f := &fakeHost{}
	client := f.sources().Podman

	client.Stream = func(_ context.Context, in io.Reader, stdout, stderr io.Writer, name string, args ...string) (int, error) {
		*call = strings.Join(append([]string{name}, args...), " ")

		if in != nil {
			read, _ := io.ReadAll(in)
			*stdin = string(read)
		}

		_, _ = io.WriteString(stdout, out)
		_, _ = io.WriteString(stderr, err)

		return code, nil
	}

	return client
}

func TestExecRunsInTheContainerOfAQuadlet(t *testing.T) {
	var call, stdin string

	client := streaming(&call, &stdin, "", "", 0)

	// demo-app.container runs the container demo-app...
	if _, err := Exec(context.Background(), client, "demo-app.container", []string{"true"}, ExecOptions{Quadlet: true}, nil); err != nil {
		t.Fatal(err)
	}

	if !strings.HasSuffix(call, " -- demo-app true") {
		t.Errorf("ran %s", call)
	}

	// glance.container's container doesn't run...
	if _, err := Exec(context.Background(), client, "glance.container", []string{"true"}, ExecOptions{Quadlet: true}, nil); err == nil || err.Error() != "glance.container isn't running, so nothing can run in it." {
		t.Errorf("got %v", err)
	}
}

func TestExec(t *testing.T) {
	var call, stdin string
	client := streaming(&call, &stdin, "out\n", "err\n", 3)

	payload, err := Exec(context.Background(), client, "demo-app", []string{"sh", "-c", "exit 3"}, ExecOptions{User: "www-data"}, strings.NewReader("p4ss"))
	if err != nil {
		t.Fatal(err)
	}

	if payload.ExitCode != 3 || payload.Stdout != "out\n" || payload.Stderr != "err\n" {
		t.Errorf("got %+v", payload)
	}

	if call != "podman exec --user=www-data -- demo-app sh -c exit 3" || stdin != "" {
		t.Errorf("ran %q with stdin %q", call, stdin)
	}

	if _, err := Exec(context.Background(), client, "demo-app", []string{"cat"}, ExecOptions{Stdin: true}, strings.NewReader("p4ss")); err != nil || stdin != "p4ss" {
		t.Errorf("got %v and stdin %q, want it passed on", err, stdin)
	}
}

func TestExecKeepsTheEndOfTheOutput(t *testing.T) {
	var call, stdin string
	client := streaming(&call, &stdin, strings.Repeat("a", ExecLimit)+"end", "", 0)

	payload, err := Exec(context.Background(), client, "demo-app", []string{"true"}, ExecOptions{}, nil)
	if err != nil || len(payload.Stdout) != ExecLimit || !strings.HasSuffix(payload.Stdout, "end") {
		t.Errorf("got %d bytes, %v", len(payload.Stdout), err)
	}
}

func TestExecFailsOnPodmansOwnError(t *testing.T) {
	var call, stdin string

	// Podman 6.2 exits with -1 for an unknown user, after setting up the
	// exec session...
	for _, code := range []int{podman.ExecError, podman.ExecSessionError} {
		client := streaming(&call, &stdin, "", "Error: unable to find user ghost: no matching entries in passwd file\n", code)

		if _, err := Exec(context.Background(), client, "demo-app", []string{"true"}, ExecOptions{User: "ghost"}, nil); err == nil || err.Error() != "Error: unable to find user ghost: no matching entries in passwd file" {
			t.Errorf("%d: got %v", code, err)
		}
	}
}

func TestExecReportsACommandThatExitsWith255(t *testing.T) {
	var call, stdin string
	client := streaming(&call, &stdin, "", "ssh: connect to host db port 22: Connection refused\n", podman.ExecSessionError)

	payload, err := Exec(context.Background(), client, "demo-app", []string{"ssh", "db"}, ExecOptions{}, nil)
	if err != nil || payload.ExitCode != 255 {
		t.Errorf("got %+v and %v, want the command's exit code", payload, err)
	}
}

func TestExecRefusesAStoppedContainerAndNoCommand(t *testing.T) {
	var call, stdin string
	client := streaming(&call, &stdin, "", "", 0)

	if _, err := Exec(context.Background(), client, "scratch", []string{"true"}, ExecOptions{}, nil); err == nil || err.Error() != "scratch isn't running, so nothing can run in it." {
		t.Errorf("got %v", err)
	}

	if _, err := Exec(context.Background(), client, "demo-app", nil, ExecOptions{}, nil); err != errExecUsage {
		t.Errorf("got %v", err)
	}

	if call != "" {
		t.Errorf("ran %q", call)
	}
}

func TestTail(t *testing.T) {
	kept := &tail{limit: 4}

	for _, part := range []string{"ab", "cdef", "g"} {
		_, _ = kept.Write([]byte(part))
	}

	if kept.String() != "defg" {
		t.Errorf("got %q", kept.String())
	}

	var short bytes.Buffer
	short.WriteString("ab")

	if (&tail{limit: 4, data: short.Bytes()}).String() != "ab" {
		t.Error("cut a short output")
	}
}
