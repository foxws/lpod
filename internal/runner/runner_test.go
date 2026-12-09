package runner

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestExecReturnsStdout(t *testing.T) {
	out, err := Exec(context.Background(), "sh", "-c", "echo out; echo err >&2")
	if err != nil {
		t.Fatal(err)
	}

	if string(out) != "out\n" {
		t.Errorf("got %q, want out", out)
	}
}

func TestExecSaysWhyACommandFailed(t *testing.T) {
	_, err := Exec(context.Background(), "sh", "-c", "echo first >&2; echo 'Error: no such unit' >&2; exit 3")

	if err == nil || err.Error() != "sh -c: Error: no such unit" {
		t.Errorf("got %v, want the last line of stderr", err)
	}
}

func TestExecGivesTheExitCodeWithoutStderr(t *testing.T) {
	_, err := Exec(context.Background(), "sh", "-c", "exit 3")

	if err == nil || err.Error() != "sh -c exited with 3" {
		t.Errorf("got %v, want the exit code", err)
	}
}

func TestExecSaysWhenACommandIsMissing(t *testing.T) {
	_, err := Exec(context.Background(), "lpod-no-such-command")

	if err == nil || !strings.Contains(err.Error(), "lpod-no-such-command") {
		t.Errorf("got %v, want the missing command named", err)
	}
}

func TestCombinedReturnsStdoutAndStderrInOrder(t *testing.T) {
	out, err := Combined(context.Background(), "sh", "-c", "echo one; echo two >&2; echo three")
	if err != nil {
		t.Fatal(err)
	}

	if string(out) != "one\ntwo\nthree\n" {
		t.Errorf("got %q, want the three lines in order", out)
	}
}

func TestCombinedSaysWhyACommandFailed(t *testing.T) {
	_, err := Combined(context.Background(), "sh", "-c", "echo 'Error: no such container' >&2; exit 125")

	if err == nil || err.Error() != "sh -c: Error: no such container" {
		t.Errorf("got %v, want the last line it printed", err)
	}
}

func TestStreamPassesStdinAndReturnsTheExitCode(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code, err := Stream(context.Background(), strings.NewReader("p4ss"), &stdout, &stderr, "sh", "-c", "cat; echo err >&2; exit 3")
	if err != nil || code != 3 || stdout.String() != "p4ss" || stderr.String() != "err\n" {
		t.Errorf("got %d, %v, %q and %q", code, err, stdout.String(), stderr.String())
	}
}

func TestStreamWithoutStdinReadsNothing(t *testing.T) {
	var stdout bytes.Buffer

	if code, err := Stream(context.Background(), nil, &stdout, &bytes.Buffer{}, "cat"); err != nil || code != 0 || stdout.Len() != 0 {
		t.Errorf("got %d, %v and %q", code, err, stdout.String())
	}
}

func TestStreamFailsWhenTheCommandIsMissing(t *testing.T) {
	if _, err := Stream(context.Background(), nil, &bytes.Buffer{}, &bytes.Buffer{}, "lpod-no-such-command"); err == nil {
		t.Error("got no error")
	}
}

func TestExecNamesTheCommandEnvRuns(t *testing.T) {
	_, err := Exec(context.Background(), "env", "GIT_TERMINAL_PROMPT=0", "sh", "-c", "echo 'fatal: not found' >&2; exit 128")

	if err == nil || err.Error() != "sh -c: fatal: not found" {
		t.Errorf("got %v", err)
	}
}

func TestExitCode(t *testing.T) {
	_, err := Exec(context.Background(), "sh", "-c", "exit 3")
	if code := ExitCode(err); code != 3 {
		t.Errorf("ExitCode = %d, want 3 (%v)", code, err)
	}

	if err.Error() != "sh -c exited with 3" {
		t.Errorf("message = %q", err.Error())
	}

	if code := ExitCode(nil); code != 0 {
		t.Errorf("ExitCode(nil) = %d, want 0", code)
	}

	_, err = Exec(context.Background(), "lpod-no-such-command")
	if code := ExitCode(err); code != -1 {
		t.Errorf("ExitCode of a command that didn't run = %d, want -1", code)
	}
}

// shortWaitDelay shortens waitDelay for a test.
func shortWaitDelay(t *testing.T) {
	t.Helper()

	saved := waitDelay
	waitDelay = 100 * time.Millisecond

	t.Cleanup(func() { waitDelay = saved })
}

func TestExecDoesntHangOnAProcessThatHoldsItsOutput(t *testing.T) {
	shortWaitDelay(t)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// The shell is killed on the timeout, but the sleep it started keeps
	// stdout open...
	start := time.Now()
	_, err := Exec(ctx, "sh", "-c", "sleep 30 & wait")

	if err == nil || time.Since(start) > 5*time.Second {
		t.Errorf("got %v after %s, want it killed within a second", err, time.Since(start))
	}
}

func TestExecKeepsTheOutputOfACommandThatLeftAProcessBehind(t *testing.T) {
	shortWaitDelay(t)

	out, err := Exec(context.Background(), "sh", "-c", "echo out; sleep 30 &")
	if err != nil || string(out) != "out\n" {
		t.Errorf("got %q, %v, want its output and no error", out, err)
	}
}
