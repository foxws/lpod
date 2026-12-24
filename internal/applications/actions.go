package applications

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/images"
	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/ondemand"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/suspend"
	"github.com/foxws/lpod/internal/systemd"
)

// actTimeout is how long an action waits for systemd: a unit can take a
// while to start, such as one that pulls its image first.
const actTimeout = 15 * time.Minute

// forceWait is how long "down --force" waits for the units to go down after
// killing them, and forcePoll how often it looks.
const (
	forceWait = 10 * time.Second
	forcePoll = 500 * time.Millisecond
)

// Actor runs the actions of an application: "lpod APP up|down|restart|
// redeploy".
type Actor struct {
	Podman  podman.Client
	Systemd systemd.Client
	// UnitDir is where the on-demand socket and suspend's units are
	// (systemd.UnitDir).
	UnitDir string
	// SuspendDir is where suspend keeps what it paused (suspend.StateDir),
	// which "down" forgets. None is forgotten when it's "".
	SuspendDir string
	// Executable is lpod's own path, which the transient unit of "redeploy
	// --no-block" runs.
	Executable string
	// Sleep waits between the looks of "down --force". It's time.Sleep
	// when it's nil.
	Sleep func(time.Duration)
	// Journal reads what a reload that failed logged. Without its Run,
	// the error is systemd's alone.
	Journal journal.Reader
	// Now is the time a reload starts, for the journal. It's time.Now
	// when it's nil.
	Now func() time.Time
}

// reloadLines are how many of the lines a reload that failed logged its
// error gives, the last ones.
const reloadLines = 10

// Start starts the application app's main unit, for "lpod APP up". An
// on-demand application's main unit has StopWhenUnneeded=yes, so started on
// its own it would stop again right away: its proxy starts instead, which
// needs the app and keeps it up until the idle timeout passes, as a
// connection would. With wait, it waits for systemd.
func (a Actor) Start(ctx context.Context, app Resolved, wait bool) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()

	return a.startMain(ctx, app, "start", wait)
}

// Restart restarts the application app's main unit, for "lpod APP
// restart". An on-demand application that sleeps is woken instead, as Start
// wakes it, and one that's awake restarts.
func (a Actor) Restart(ctx context.Context, app Resolved, wait bool) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()

	return a.startMain(ctx, app, "restart", wait)
}

// startMain starts or restarts the main unit, or the on-demand proxy.
func (a Actor) startMain(ctx context.Context, app Resolved, action string, wait bool) error {
	settings, err := ondemand.Read(a.UnitDir, app.Name)
	if err != nil {
		return err
	}

	if settings != nil {
		awake := false

		if action == "restart" {
			states, err := a.Systemd.Show(ctx, []string{app.Main}, "ActiveState")
			if err != nil {
				return err
			}

			awake = systemd.Active(states, app.Main)
		}

		if !awake {
			return a.Systemd.Act(ctx, "start", wait, ondemand.ProxyUnit(app.Name))
		}
	}

	return a.Systemd.Act(ctx, action, wait, app.Main)
}

// Reload reloads the application app's main unit, for "lpod APP reload
// --json": systemd runs its ExecReload=, which a Quadlet's ReloadCmd= or
// ReloadSignal= gives it, such as "caddy reload" for a proxy, so a tool
// such as Pods reloads any application the same way. A unit without one,
// or that isn't running, fails with systemd's message. With wait, it waits
// for the reload, and when that fails, the error has what the unit logged
// since the reload started, such as caddy's own error: systemd's only says
// to look in the journal.
func (a Actor) Reload(ctx context.Context, app Resolved, wait bool) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()

	now := a.Now
	if now == nil {
		now = time.Now
	}

	started := now()

	err := a.Systemd.Act(ctx, "reload", wait, app.Main)
	if err == nil || !wait || a.Journal.Run == nil {
		return err
	}

	// journalctl reads "@SECONDS" as a time, so a line from the second
	// before the reload may come along...
	entries, journalErr := a.Journal.Read(ctx, "--unit="+app.Main, "--since=@"+strconv.FormatInt(started.Unix(), 10), "--lines="+strconv.Itoa(reloadLines))

	var logged []string
	for _, entry := range entries {
		if message := strings.TrimSpace(entry.Message); message != "" {
			logged = append(logged, message)
		}
	}

	if journalErr != nil || len(logged) == 0 {
		return err
	}

	return fmt.Errorf("%w\n%s logged:\n%s", err, app.Main, strings.Join(logged, "\n"))
}

// Stop stops every service of the application app, for "lpod APP down",
// not only the main one, since the others don't always stop with it.
func (a Actor) Stop(ctx context.Context, app Resolved, wait bool) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()

	units, unlock, err := a.forgetSuspend(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()

	return a.Systemd.Act(ctx, "stop", wait, units...)
}

// forgetSuspend forgets what suspend paused for the application app, so a
// visit doesn't start what the user stops, and returns its services with
// suspend's path unit, which watches for that visit, when it has one. It
// has suspend's lock then, until the returned func lets it go: a tick that
// runs while they stop would take that for its own doing, and start them.
func (a Actor) forgetSuspend(ctx context.Context, app Resolved) ([]string, func(), error) {
	unlock := func() {}

	if a.SuspendDir == "" {
		return app.Services, unlock, nil
	}

	path, err := suspend.StatePath(a.SuspendDir, app.Name)
	if err != nil {
		return nil, nil, err
	}

	units := app.Services

	if a.suspends(app) {
		units = append(slices.Clone(units), suspend.PathUnit(app.Name))

		if unlock, err = suspend.Lock(ctx, path); err != nil {
			return nil, nil, err
		}
	}

	if err := suspend.Clear(path); err != nil {
		unlock()

		return nil, nil, err
	}

	return units, unlock, nil
}

// suspends says whether the application app has suspend's units.
func (a Actor) suspends(app Resolved) bool {
	if a.SuspendDir == "" {
		return false
	}

	_, err := os.Stat(filepath.Join(a.UnitDir, suspend.PathUnit(app.Name)))

	return err == nil
}

// ForceStop stops every service of the application app right away, for
// "lpod APP down --force": for one stuck starting, in a restart loop or
// slow to shut down. It queues the stop, so Restart= doesn't start them
// again, kills what's left with SIGKILL, waits up to forceWait for them to
// go down, and clears their failed state and start limit.
func (a Actor) ForceStop(ctx context.Context, app Resolved) error {
	ctx, cancel := context.WithTimeout(ctx, actTimeout)
	defer cancel()

	// A tick or wake of suspend can wait for the very container that's stuck,
	// so it's killed, which lets its lock go. One that doesn't run has nothing
	// to kill...
	if a.suspends(app) {
		_ = a.Systemd.Kill(ctx, "SIGKILL", suspend.Services(app.Name)...)
	}

	units, unlock, err := a.forgetSuspend(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()

	if err := a.Systemd.Act(ctx, "stop", false, units...); err != nil {
		return err
	}

	// A unit that already stopped has nothing to kill...
	_ = a.Systemd.Kill(ctx, "SIGKILL", app.Services...)

	sleep := a.Sleep
	if sleep == nil {
		sleep = time.Sleep
	}

	for waited := time.Duration(0); waited < forceWait; waited += forcePoll {
		states, err := a.Systemd.Show(ctx, app.Services, "ActiveState")
		if err != nil || !slices.ContainsFunc(app.Services, func(unit string) bool { return systemd.Active(states, unit) }) {
			break
		}

		sleep(forcePoll)
	}

	// A unit that never failed has no state to clear...
	_ = a.Systemd.ResetFailed(ctx, app.Services...)

	return nil
}

// Redeploy pulls every image the application app's containers run, and
// then restarts its main unit, for "lpod APP redeploy". It stops at the
// first pull that fails, before restarting anything.
func (a Actor) Redeploy(ctx context.Context, app Resolved) error {
	psCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	containers, err := a.Podman.Containers(psCtx)
	if err != nil {
		return err
	}

	for _, image := range RedeployImages(app, containers) {
		if err := images.Pull(ctx, a.Podman, image); err != nil {
			return err
		}
	}

	return a.Restart(ctx, app, true)
}

// RedeployImages are the images the application's containers run that a
// registry has: not the ones built on the host ("localhost/..."), which
// only a restart picks up, nor an image a container was created from by its
// ID, which has no name to pull.
func RedeployImages(app Resolved, containers []podman.Container) []string {
	var pulled []string

	for _, container := range containers {
		image := container.Image

		if !slices.Contains(app.Services, container.Unit()) || container.Unit() == "" || strings.HasPrefix(image, "localhost/") || images.ValidReference(image) != nil || slices.Contains(pulled, image) {
			continue
		}

		pulled = append(pulled, image)
	}

	slices.Sort(pulled)

	return pulled
}

// errNoExecutable is the message when lpod can't find its own path.
var errNoExecutable = errors.New("lpod can't find its own path to run redeploy in the background.") //nolint:staticcheck // printed as it is

// RedeployUnit is the transient unit "lpod APP redeploy --no-block" runs
// in, whose journal has what it did.
func RedeployUnit(app string) string {
	return "lpod-redeploy-" + systemd.Escape(app)
}

// RedeployInBackground hands "lpod APP redeploy" to a transient unit, for
// "lpod APP redeploy --no-block": pulling can take longer than a web
// request waits.
func (a Actor) RedeployInBackground(ctx context.Context, app Resolved) error {
	if a.Executable == "" {
		return errNoExecutable
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	return a.Systemd.RunTransient(ctx, RedeployUnit(app.Name), a.Executable, app.Name, "redeploy", "--json")
}
