package suspend

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// locked says whether another command has the lock of the state at path.
func locked(t *testing.T, path string) bool {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	unlock, err := Lock(ctx, path)
	if err != nil {
		return true
	}

	unlock()

	return false
}

func TestClearKeepsTheLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.json")

	unlock, err := Lock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	if err := Clear(path); err != nil {
		t.Fatal(err)
	}

	if !locked(t, path) {
		t.Error("the lock was free while it was held")
	}

	unlock()

	if locked(t, path) {
		t.Error("the lock wasn't free after it was let go")
	}
}

func TestLockOfARemovedFileIsTakenAgain(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.json")

	unlock, err := Lock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	waited := make(chan func(), 1)

	go func() {
		next, _ := Lock(context.Background(), path)
		waited <- next
	}()

	// The one that waits has the file open by now, or opens the new one:
	// either way it ends up with the lock of the file that's there...
	time.Sleep(100 * time.Millisecond)

	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}

	unlock()

	next := <-waited

	if !locked(t, path) {
		t.Error("two have the lock: the one that waited has the removed file's")
	}

	next()
}

func TestCommandsWaitForTheLock(t *testing.T) {
	for name, run := range map[string]func(context.Context, *fakeHost) error{
		"enable": func(ctx context.Context, h *fakeHost) error {
			return h.machine().Enable(ctx, demo, strings.NewReader(strings.ReplaceAll(horizonAndVite, "VISITS", h.visits())))
		},
		"disable": func(ctx context.Context, h *fakeHost) error { return h.machine().Disable(ctx, demo) },
		"remove":  func(ctx context.Context, h *fakeHost) error { return h.machine().Remove(ctx, "demo") },
	} {
		h := newFakeHost(t)
		h.enable(t, horizonAndVite)
		before, _ := h.machine().Read("demo")

		unlock, err := Lock(context.Background(), filepath.Join(h.state, "demo.json"))
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)

		if err := run(ctx, h); err == nil {
			t.Errorf("%s didn't wait for the lock", name)
		}

		cancel()

		if after, _ := h.machine().Read("demo"); after == nil || after.ID != before.ID {
			t.Errorf("%s changed the settings without the lock", name)
		}

		unlock()

		if err := run(context.Background(), h); err != nil {
			t.Errorf("%s with the lock free: %v", name, err)
		}
	}
}

// tickWhile runs a tick of demo, and during while its idle command runs,
// which says there's no work left.
func (h *fakeHost) tickWhile(t *testing.T, during func()) Decision {
	t.Helper()

	m := h.machine()
	m.Podman.Stream = func(context.Context, io.Reader, io.Writer, io.Writer, string, ...string) (int, error) {
		during()

		return 0, nil
	}

	decision, err := m.Tick(context.Background(), demo, false)
	if err != nil {
		t.Fatal(err)
	}

	return decision
}

const horizonIdle = `{"containers": ["demo-horizon"], "after": "15min", "idle_command": {"container": "demo-horizon", "command": "true"}, "visits": "VISITS"}`

func TestDisableDuringTheIdleCommandLeavesThemRunning(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonIdle)

	decision := h.tickWhile(t, func() {
		if err := h.machine().Disable(context.Background(), demo); err != nil {
			t.Error(err)
		}
	})

	if decision.Action != Keep || !h.active["demo-horizon.service"] {
		t.Errorf("decision %+v, horizon runs: %v", decision, h.active["demo-horizon.service"])
	}

	if left, _ := os.ReadDir(h.units); len(left) != 0 {
		t.Errorf("units left: %v", left)
	}
}

func TestEnableDuringTheIdleCommandLeavesTheDecisionToTheNextTick(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonIdle)

	decision := h.tickWhile(t, func() { h.enable(t, horizonAndVite) })

	if decision.Action != Keep || !h.active["demo-horizon.service"] {
		t.Errorf("decision %+v, horizon runs: %v", decision, h.active["demo-horizon.service"])
	}
}

func TestVisitDuringTheIdleCommandKeepsThemRunning(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonIdle)

	decision := h.tickWhile(t, func() {
		if err := os.WriteFile(h.visits(), []byte("GET /\n"), 0o600); err != nil {
			t.Error(err)
		}

		if err := os.Chtimes(h.visits(), h.now, h.now); err != nil {
			t.Error(err)
		}
	})

	if decision.Action != Keep || !h.active["demo-horizon.service"] {
		t.Errorf("decision %+v, horizon runs: %v", decision, h.active["demo-horizon.service"])
	}
}
