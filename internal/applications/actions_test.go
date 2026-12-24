package applications

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/ondemand"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/suspend"
	"github.com/foxws/lpod/internal/systemd"
)

// fakeActor records every command, and answers "systemctl show" with the
// units in active, podman ps with ps, and a pull of a "missing" image with
// an error.
type fakeActor struct {
	calls  []string
	active map[string]bool
	ps     string
}

func (f *fakeActor) run(_ context.Context, name string, args ...string) ([]byte, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)

	switch {
	case strings.Contains(call, " show "):
		// show takes every unit after "--"...
		var out strings.Builder

		for _, unit := range args[slices.Index(args, "--")+1:] {
			state := "inactive"
			if f.active[unit] {
				state = "active"
			}

			fmt.Fprintf(&out, "Id=%s\nActiveState=%s\n\n", unit, state)
		}

		return []byte(out.String()), nil
	case strings.HasPrefix(call, "podman ps"):
		return []byte(f.ps), nil
	case strings.Contains(call, "missing"):
		return nil, errors.New("podman pull: Error: manifest unknown")
	}

	return nil, nil
}

func (f *fakeActor) actor(t *testing.T) Actor {
	t.Helper()

	return Actor{
		Podman:     podman.Client{Binary: "podman", Run: f.run},
		Systemd:    systemd.Client{Systemctl: []string{"systemctl", "--user"}, Run: f.run},
		UnitDir:    t.TempDir(),
		Executable: "/usr/local/bin/lpod",
		Sleep:      func(time.Duration) {},
	}
}

var shop = Resolved{Name: "shop", Main: "shop.service", Services: []string{"shop.service", "shop-queue.service"}}

func TestStartAndRestartActOnTheMainUnit(t *testing.T) {
	f := &fakeActor{}
	a := f.actor(t)

	_ = a.Start(context.Background(), shop, true)
	_ = a.Restart(context.Background(), shop, false)

	want := []string{"systemctl --user start -- shop.service", "systemctl --user --no-block restart -- shop.service"}
	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran %q", f.calls)
	}
}

func TestStartAndRestartWakeAnOnDemandApplicationThatSleeps(t *testing.T) {
	f := &fakeActor{active: map[string]bool{}}
	a := f.actor(t)

	if err := os.WriteFile(ondemand.SocketPath(a.UnitDir, "shop"), []byte("# lpod-ondemand: {\"port\": 8000}\n[Socket]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_ = a.Start(context.Background(), shop, true)
	_ = a.Restart(context.Background(), shop, true)

	f.active["shop.service"] = true
	_ = a.Restart(context.Background(), shop, true)

	want := []string{
		"systemctl --user start -- shop-ondemand.service",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service",
		"systemctl --user start -- shop-ondemand.service",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service",
		"systemctl --user restart -- shop.service",
	}

	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(f.calls, "\n"))
	}
}

func TestReloadReloadsTheMainUnit(t *testing.T) {
	f := &fakeActor{}
	a := f.actor(t)

	_ = a.Reload(context.Background(), shop, true)
	_ = a.Reload(context.Background(), shop, false)

	want := []string{"systemctl --user reload -- shop.service", "systemctl --user --no-block reload -- shop.service"}
	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran %q", f.calls)
	}
}

func TestAReloadThatFailedSaysWhatTheUnitLogged(t *testing.T) {
	failed := errors.New("systemctl reload: Job for shop.service failed because the control process exited with error code.")

	var calls []string

	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		if name == "journalctl" {
			return []byte(`{"__REALTIME_TIMESTAMP": "1795000000000000", "_SYSTEMD_USER_UNIT": "shop.service", "PRIORITY": "3", "MESSAGE": "Error: adapting config using caddyfile: unrecognized directive: reverse_proxi\n"}` + "\n" +
				`{"__REALTIME_TIMESTAMP": "1795000000000001", "_SYSTEMD_USER_UNIT": "shop.service", "PRIORITY": "3", "MESSAGE": "  "}` + "\n"), nil
		}

		return nil, failed
	}

	a := Actor{
		Systemd: systemd.Client{Systemctl: []string{"systemctl", "--user"}, Run: run},
		Journal: journal.Reader{User: true, Run: run},
		Now:     func() time.Time { return time.Unix(1795000000, 0) },
	}

	err := a.Reload(context.Background(), shop, true)
	if !errors.Is(err, failed) || err.Error() != failed.Error()+"\nshop.service logged:\nError: adapting config using caddyfile: unrecognized directive: reverse_proxi" {
		t.Errorf("got %v", err)
	}

	if want := "journalctl --user --unit=shop.service --since=@1795000000 --lines=10 --output=json --no-pager"; calls[1] != want {
		t.Errorf("ran %q, want %q", calls[1], want)
	}

	// Without waiting, systemd can't say how the reload went...
	calls = nil

	if err := a.Reload(context.Background(), shop, false); !errors.Is(err, failed) || err.Error() != failed.Error() || len(calls) != 1 {
		t.Errorf("got %v after %q", err, calls)
	}
}

func TestStopStopsEveryService(t *testing.T) {
	f := &fakeActor{}

	_ = f.actor(t).Stop(context.Background(), shop, false)

	if strings.Join(f.calls, "\n") != "systemctl --user --no-block stop -- shop.service shop-queue.service" {
		t.Errorf("ran %q", f.calls)
	}
}

func TestForceStopKillsWaitsAndResets(t *testing.T) {
	f := &fakeActor{active: map[string]bool{"shop-queue.service": true}}
	a := f.actor(t)

	// The queue goes down on the third look...
	looks := 0
	a.Sleep = func(time.Duration) {
		looks++
		if looks == 2 {
			f.active["shop-queue.service"] = false
		}
	}

	if err := a.ForceStop(context.Background(), shop); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"systemctl --user --no-block stop -- shop.service shop-queue.service",
		"systemctl --user kill --signal=SIGKILL -- shop.service shop-queue.service",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service shop-queue.service",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service shop-queue.service",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service shop-queue.service",
		"systemctl --user reset-failed -- shop.service shop-queue.service",
	}

	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(f.calls, "\n"))
	}
}

func TestForceStopGivesUpAfterTenSeconds(t *testing.T) {
	f := &fakeActor{active: map[string]bool{"shop.service": true}}

	_ = f.actor(t).ForceStop(context.Background(), shop)

	shows := 0
	for _, call := range f.calls {
		if strings.Contains(call, " show ") {
			shows++
		}
	}

	if shows != 20 || !strings.HasSuffix(f.calls[len(f.calls)-1], "reset-failed -- shop.service shop-queue.service") {
		t.Errorf("looked %d times, then ran %q", shows, f.calls[len(f.calls)-1])
	}
}

// suspended is actor for shop with suspend on, whose lock is held until the
// returned func lets it go.
func (f *fakeActor) suspended(t *testing.T) (Actor, func()) {
	t.Helper()

	a := f.actor(t)
	a.SuspendDir = t.TempDir()

	if err := os.WriteFile(filepath.Join(a.UnitDir, suspend.PathUnit("shop")), []byte("[Path]\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	unlock, err := suspend.Lock(context.Background(), filepath.Join(a.SuspendDir, "shop.json"))
	if err != nil {
		t.Fatal(err)
	}

	return a, unlock
}

func TestStopWaitsForSuspend(t *testing.T) {
	f := &fakeActor{}
	a, unlock := f.suspended(t)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	if err := a.Stop(ctx, shop, true); err == nil || len(f.calls) != 0 {
		t.Errorf("didn't wait for the lock: %v, ran %q", err, f.calls)
	}

	unlock()

	if err := a.Stop(context.Background(), shop, true); err != nil {
		t.Fatal(err)
	}

	if strings.Join(f.calls, "\n") != "systemctl --user stop -- shop.service shop-queue.service shop-suspend.path" {
		t.Errorf("ran %q", f.calls)
	}
}

func TestForceStopKillsSuspendFirst(t *testing.T) {
	f := &fakeActor{}
	a, unlock := f.suspended(t)

	// The kill ends the tick that has the lock, which lets it go...
	run := a.Systemd.Run
	a.Systemd.Run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if slices.Contains(args, "shop-suspend.service") {
			unlock()
		}

		return run(ctx, name, args...)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := a.ForceStop(ctx, shop); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"systemctl --user kill --signal=SIGKILL -- shop-suspend.service shop-suspend-wake.service",
		"systemctl --user --no-block stop -- shop.service shop-queue.service shop-suspend.path",
	}

	if len(f.calls) < 2 || strings.Join(f.calls[:2], "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(f.calls, "\n"))
	}
}

const shopPS = `[
	{"Names": ["shop"], "Image": "ghcr.io/example/shop:4", "Labels": {"PODMAN_SYSTEMD_UNIT": "shop.service"}},
	{"Names": ["shop-queue"], "Image": "ghcr.io/example/shop:4", "Labels": {"PODMAN_SYSTEMD_UNIT": "shop-queue.service"}},
	{"Names": ["shop-dev"], "Image": "localhost/shop:dev", "Labels": {"PODMAN_SYSTEMD_UNIT": "shop.service"}},
	{"Names": ["shop-old"], "Image": "` + "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1" + `", "Labels": {"PODMAN_SYSTEMD_UNIT": "shop.service"}},
	{"Names": ["blog"], "Image": "docker.io/library/ghost:5", "Labels": {"PODMAN_SYSTEMD_UNIT": "blog.service"}},
	{"Names": ["scratch"], "Image": "docker.io/library/alpine:3", "Labels": {}}
]`

func TestRedeployPullsThenRestarts(t *testing.T) {
	f := &fakeActor{ps: shopPS}

	if err := f.actor(t).Redeploy(context.Background(), shop); err != nil {
		t.Fatal(err)
	}

	want := []string{"podman ps --all --pod --format json", "podman pull --quiet -- ghcr.io/example/shop:4", "systemctl --user restart -- shop.service"}
	if strings.Join(f.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(f.calls, "\n"))
	}
}

func TestRedeployStopsAtAFailedPull(t *testing.T) {
	f := &fakeActor{ps: strings.Replace(shopPS, "ghcr.io/example/shop:4", "docker.io/library/missing:1", 1)}

	if err := f.actor(t).Redeploy(context.Background(), shop); err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Errorf("got %v", err)
	}

	for _, call := range f.calls {
		if strings.HasPrefix(call, "systemctl") {
			t.Errorf("ran %s after the failed pull", call)
		}
	}
}

func TestRedeployInBackground(t *testing.T) {
	f := &fakeActor{}
	app := Resolved{Name: "pods-dev"}

	if err := f.actor(t).RedeployInBackground(context.Background(), app); err != nil {
		t.Fatal(err)
	}

	if f.calls[0] != `systemd-run --quiet --collect --no-block --user --unit lpod-redeploy-pods\x2ddev -- /usr/local/bin/lpod pods-dev redeploy --json` {
		t.Errorf("ran %q", f.calls)
	}

	a := f.actor(t)
	a.Executable = ""

	if err := a.RedeployInBackground(context.Background(), app); err != errNoExecutable {
		t.Errorf("got %v", err)
	}
}
