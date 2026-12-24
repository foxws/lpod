package suspend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/atomicfile"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/marker"
	"github.com/foxws/lpod/internal/ondemand"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// timeout is how long a command waits for Podman and systemd, which
// includes stopping and starting containers.
const timeout = 5 * time.Minute

// prefix starts the line of the timer with the settings.
const prefix = "# lpod-suspend: "

// Application is what suspend needs of an application: its name, its main
// unit, and its container Quadlets by their names without ".container",
// with their units.
type Application struct {
	Name string
	Main string
	// MainContainer is the main unit's container Quadlet, which never
	// pauses, or "" for a pod's or a kube's.
	MainContainer string
	Containers    map[string]string
	// Quadlets are the paths of its Quadlets, whose drop-ins on-demand's
	// removal looks at.
	Quadlets []string
}

// Machine runs suspend on the host.
type Machine struct {
	Podman  podman.Client
	Systemd systemd.Client
	// UnitDir is where the units go (systemd.UnitDir), and StateDir where
	// the state does (StateDir).
	UnitDir  string
	StateDir string
	// Executable is lpod's own path, which the units run.
	Executable string
	Now        func() time.Time
}

// The units of an application's suspend.
func timerUnit(app string) string   { return app + "-suspend.timer" }
func serviceUnit(app string) string { return app + "-suspend.service" }
func wakeUnit(app string) string    { return app + "-suspend-wake.service" }

// PathUnit is the unit that watches the visits file while suspend paused
// something, which "lpod APP down" stops.
func PathUnit(app string) string { return app + "-suspend.path" }

// Services are the units that run a tick or a wake, which "lpod APP down
// --force" kills.
func Services(app string) []string { return []string{serviceUnit(app), wakeUnit(app)} }

// allUnits are all of an application's suspend units.
func allUnits(app string) []string {
	return []string{timerUnit(app), serviceUnit(app), wakeUnit(app), PathUnit(app)}
}

// Read returns the settings of the application app's suspend, or nil when
// it's off.
func (m Machine) Read(app string) (*Settings, error) {
	line, err := marker.Read(filepath.Join(m.UnitDir, timerUnit(app)), prefix)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && line == "") {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	var settings Settings
	if err := json.Unmarshal([]byte(line), &settings); err != nil {
		return nil, fmt.Errorf("lpod can't read the settings of %s: %w", timerUnit(app), err)
	}

	return &settings, nil
}

// Enable turns suspend on for the application app with the settings on r,
// for "lpod APP suspend enable --stdin --json". It checks them, names them
// with a new ID, writes the units and starts the timer. When suspend was on
// already, what it paused starts again first, and its state goes.
func (m Machine) Enable(ctx context.Context, app Application, r io.Reader) error {
	data, err := io.ReadAll(io.LimitReader(r, 64*1024+1))
	if err != nil {
		return err
	}

	var settings Settings
	if len(data) > 64*1024 || json.Unmarshal(data, &settings) != nil {
		return errors.New(`Pass {"containers": [...], "after": ..., "visits": ...} on stdin.`) //nolint:staticcheck // printed as it is
	}

	bases := make([]string, 0, len(app.Containers))
	for base := range app.Containers {
		bases = append(bases, base)
	}

	if err := settings.Check(bases, app.MainContainer); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	required, err := m.required(ctx, app, settings.Containers)
	if err != nil {
		return err
	}

	if err := settings.CheckRequired(required); err != nil {
		return err
	}

	if settings.ID, err = NewID(); err != nil {
		return err
	}

	unlock, err := m.lock(ctx, app.Name)
	if err != nil {
		return err
	}
	defer unlock()

	// Suspend replaces on-demand (#102): an application that's on demand,
	// such as from Pods 1.x, runs all the time again first...
	removed, err := ondemand.Remove(ctx, m.Systemd, m.UnitDir, app.Name, app.Main, app.Quadlets)
	if err != nil {
		return fmt.Errorf("%s couldn't be taken off on-demand: %w", app.Name, err)
	}

	// Once on-demand is gone, a retry no longer sees it, so the error says
	// that the application runs all the time without suspend...
	if err := m.enable(ctx, app, settings); err != nil {
		if removed {
			return fmt.Errorf("%s is off on-demand and runs all the time now, but suspend couldn't be turned on: %w", app.Name, err)
		}

		return err
	}

	return nil
}

// enable writes and starts the units of suspend for the application app
// with settings, after what it paused before starts again.
func (m Machine) enable(ctx context.Context, app Application, settings Settings) error {
	// What suspend paused before starts again, so new settings start from
	// what the user has...
	if err := m.wakeAll(ctx, app); err != nil {
		return err
	}

	for name, content := range Units(app.Name, settings, m.Executable) {
		if err := atomicfile.Write(filepath.Join(m.UnitDir, name), content); err != nil {
			return err
		}
	}

	if err := m.Systemd.DaemonReload(ctx); err != nil {
		return err
	}

	return m.Systemd.EnableNow(ctx, timerUnit(app.Name))
}

// Disable turns suspend off for the application app, for "lpod APP suspend
// disable --json": what it paused starts again, and its units and state go.
func (m Machine) Disable(ctx context.Context, app Application) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	unlock, err := m.lock(ctx, app.Name)
	if err != nil {
		return err
	}
	defer unlock()

	if err := m.wakeAll(ctx, app); err != nil {
		return err
	}

	return m.remove(ctx, app.Name)
}

// lock is Lock for the application app.
func (m Machine) lock(ctx context.Context, app string) (func(), error) {
	path, err := StatePath(m.StateDir, app)
	if err != nil {
		return nil, err
	}

	return Lock(ctx, path)
}

// Remove removes the units and the state of the application app's
// suspend, without starting anything, for "lpod APP remove".
func (m Machine) Remove(ctx context.Context, app string) error {
	unlock, err := m.lock(ctx, app)
	if err != nil {
		return err
	}
	defer unlock()

	return m.remove(ctx, app)
}

// remove is Remove for a caller that has the lock.
func (m Machine) remove(ctx context.Context, app string) error {
	path, err := StatePath(m.StateDir, app)
	if err != nil {
		return err
	}

	settings, err := m.Read(app)
	if err != nil {
		return err
	}

	if settings == nil {
		return forget(path)
	}

	// A unit systemd doesn't know any more has nothing to stop...
	_ = m.Systemd.DisableNow(ctx, timerUnit(app), PathUnit(app))

	for _, unit := range allUnits(app) {
		if err := os.Remove(filepath.Join(m.UnitDir, unit)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	if err := forget(path); err != nil {
		return err
	}

	if err := m.Systemd.DaemonReload(ctx); err != nil {
		return err
	}

	// systemd keeps a unit that failed, such as a wake, after its file
	// went, until its failed state is cleared. One it doesn't know has
	// nothing to clear...
	_ = m.Systemd.ResetFailed(ctx, allUnits(app)...)

	return nil
}

// wakeAll starts what suspend paused for the application app, when it's
// on and paused something, and forgets it.
func (m Machine) wakeAll(ctx context.Context, app Application) error {
	settings, err := m.Read(app.Name)
	if err != nil || settings == nil {
		return err
	}

	path, err := StatePath(m.StateDir, app.Name)
	if err != nil {
		return err
	}

	state, err := LoadState(path, settings.ID)
	if err != nil {
		return err
	}

	if len(state.Paused) > 0 {
		if err := m.act(ctx, app, Decision{Action: Wake, Containers: state.Paused}); err != nil {
			return err
		}
	}

	return Clear(path)
}

// Tick decides what to do now for the application app, and does it, for
// "lpod APP suspend tick", which its timer runs every minute. With visited,
// as from "lpod APP suspend wake", it decides as if there was a visit now.
//
// It has the lock but while the idle command runs, which can take long: a
// visit or a command of the user goes first then. So it reads everything
// again after it, and decides with that.
func (m Machine) Tick(ctx context.Context, app Application, visited bool) (Decision, error) {
	off := Decision{Action: Keep, Containers: []string{}, Reason: "suspend isn't on"}

	// Without suspend, there's no lock to make a file for...
	if settings, err := m.Read(app.Name); err != nil {
		return Decision{}, err
	} else if settings == nil {
		return off, nil
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	path, err := StatePath(m.StateDir, app.Name)
	if err != nil {
		return Decision{}, err
	}

	unlock, err := Lock(ctx, path)
	if err != nil {
		return Decision{}, err
	}
	defer func() { unlock() }()

	// It may have been turned off while this waited...
	settings, err := m.Read(app.Name)
	if err != nil {
		return Decision{}, err
	} else if settings == nil {
		return off, nil
	}

	if err := m.refresh(ctx, app.Name, *settings); err != nil {
		return Decision{}, err
	}

	state, err := LoadState(path, settings.ID)
	if err != nil {
		return Decision{}, err
	}

	host, err := m.host(ctx, app, *settings, state)
	if err != nil {
		return Decision{}, err
	}

	if visited {
		host.LastVisit = host.Now
	}

	decision := Decide(host)

	if decision.Action == CheckIdle {
		unlock()

		idle, reason := m.idle(ctx, app, *settings.IdleCommand)

		again, err := Lock(ctx, path)
		if err != nil {
			return Decision{}, err
		}

		unlock = again

		// The answer is for the settings it was asked for...
		now, err := m.Read(app.Name)
		if err != nil {
			return Decision{}, err
		} else if now == nil {
			return off, nil
		} else if now.ID != settings.ID {
			return Decision{Action: Keep, Containers: []string{}, Reason: "suspend was enabled again while the idle command ran"}, nil
		}

		if state, err = LoadState(path, settings.ID); err != nil {
			return Decision{}, err
		}

		if host, err = m.host(ctx, app, *settings, state); err != nil {
			return Decision{}, err
		}

		host.Idle, host.IdleReason = &idle, reason
		decision = Decide(host)
	}

	// What the units that keep running need can change after enable, such
	// as with a new Quadlet, and settings from before lpod checked it can
	// name one, so it's asked again before anything pauses...
	if decision.Action == Pause {
		if decision, err = m.keepWhatOthersNeed(ctx, app, *settings, decision); err != nil {
			return decision, err
		}
	}

	decision.At = host.Now

	if err := m.act(ctx, app, decision); err != nil {
		// The decision is the last one with why it failed, so status shows
		// it, and what's paused stays paused, so the next visit wakes it
		// again...
		decision.Reason = map[Action]string{Pause: "couldn't pause them: ", Wake: "couldn't wake them: "}[decision.Action] + err.Error()
		state.Last, state.LastAt = &decision, host.Now

		if saveErr := state.Save(path); saveErr != nil {
			return decision, errors.Join(err, saveErr)
		}

		return decision, err
	}

	// A wake that failed before, which left its unit failed, no longer
	// matters once one works. A unit systemd doesn't know has nothing to
	// clear...
	if decision.Action == Wake {
		_ = m.Systemd.ResetFailed(ctx, wakeUnit(app.Name))
	}

	if decision.Action != Pause {
		return decision, state.Record(decision, host.Now, host.MainInvocation).Save(path)
	}

	// Pausing them can stop a unit that keeps running with them, such as the
	// main unit or a pod's server, through a dependency the check before
	// doesn't see. Then it all starts again right away, and these settings
	// never pause again, so the application isn't down until a visit, nor
	// every time it's quiet...
	stopped, err := m.stopped(ctx, host.Up)
	if err != nil || len(stopped) == 0 {
		if err == nil {
			err = state.Record(decision, host.Now, host.MainInvocation).Save(path)
		}

		return decision, err
	}

	names := make([]string, 0, len(stopped))
	for _, unit := range stopped {
		if unit == app.Main {
			names = append(names, "the application")
		} else {
			names = append(names, app.describe(unit))
		}
	}

	paused := decision.Containers
	decision = Decision{
		Action:     Keep,
		Containers: []string{},
		Reason:     "pausing " + strings.Join(paused, ", ") + " stopped " + strings.Join(names, ", ") + ", so they started again, and suspend needs enabling again without the one it needs",
		At:         host.Now,
	}

	state = state.Record(decision, host.Now, host.MainInvocation)
	state.Stuck = decision.Reason

	if err := state.Save(path); err != nil {
		return decision, err
	}

	return decision, m.restart(ctx, app, paused, stopped)
}

// refresh writes the units of the application app's suspend again when
// they aren't what Units writes for settings now, such as ones an older
// lpod wrote, or that run lpod from a path it moved from, and reloads
// systemd. Only "suspend enable" wrote them before, so the timer's tick
// keeps them up to date. While nothing changes, it only reads them.
func (m Machine) refresh(ctx context.Context, app string, settings Settings) error {
	// Units that run lpod from nowhere would never tick again...
	if m.Executable == "" {
		return nil
	}

	changed := false

	for name, content := range Units(app, settings, m.Executable) {
		path := filepath.Join(m.UnitDir, name)

		if current, err := os.ReadFile(path); err == nil && string(current) == content {
			continue
		}

		if err := atomicfile.Write(path, content); err != nil {
			return err
		}

		changed = true
	}

	if !changed {
		return nil
	}

	return m.Systemd.DaemonReload(ctx)
}

// stopped returns the units of up, which ran before a pause, that are down
// after it: inactive, failed, or on their way there.
func (m Machine) stopped(ctx context.Context, up []string) ([]string, error) {
	if len(up) == 0 {
		return nil, nil
	}

	shown, err := m.Systemd.Show(ctx, up, "ActiveState")
	if err != nil {
		return nil, err
	}

	var stopped []string
	for _, unit := range up {
		if !systemd.Active(shown, unit) {
			stopped = append(stopped, unit)
		}
	}

	return stopped, nil
}

// restart starts the containers paused again, then the units of the
// application app that the pause stopped.
func (m Machine) restart(ctx context.Context, app Application, paused, stopped []string) error {
	if err := m.act(ctx, app, Decision{Action: Wake, Containers: paused}); err != nil {
		return err
	}

	return m.Systemd.Act(ctx, "start", true, stopped...)
}

// host reads what Decide looks at.
func (m Machine) host(ctx context.Context, app Application, settings Settings, state State) (Host, error) {
	after, err := ParseDuration(settings.After)
	if err != nil {
		return Host{}, err
	}

	// Every unit of the application, so a pause can tell whether it stopped
	// one that keeps running...
	staying := app.staying(settings.Containers)
	asked := slices.Clone(staying)

	for _, base := range settings.Containers {
		if unit := app.Containers[base]; unit != "" && !slices.Contains(asked, unit) {
			asked = append(asked, unit)
		}
	}

	shown, err := m.Systemd.Show(ctx, asked, "ActiveState", "InvocationID", "ActiveEnterTimestamp")
	if err != nil {
		return Host{}, err
	}

	main := systemd.ByID(shown, app.Main)

	host := Host{
		Now:              m.Now(),
		MainActive:       systemd.Active(shown, app.Main),
		MainSince:        systemd.Timestamp(main["ActiveEnterTimestamp"]),
		MainInvocation:   main["InvocationID"],
		After:            after,
		HasIdleCommand:   settings.IdleCommand != nil,
		Paused:           state.Paused,
		PausedAt:         state.PausedAt,
		PausedInvocation: state.PausedInvocation,
		Stuck:            state.Stuck,
	}

	for _, base := range settings.Containers {
		if systemd.Active(shown, app.Containers[base]) {
			host.Running = append(host.Running, base)
		}
	}

	for _, unit := range staying {
		if systemd.Active(shown, unit) {
			host.Up = append(host.Up, unit)
		}
	}

	if info, err := os.Stat(settings.Visits); err == nil {
		host.LastVisit = info.ModTime()
	}

	return host, nil
}

// idle runs the idle command in its container, and says whether it said
// there's no work left, with the first line it printed when there is. A
// container that doesn't run has no work to do, and a command that can't
// run says there's work, so suspend errs on the side of running.
func (m Machine) idle(ctx context.Context, app Application, command IdleCommand) (bool, string) {
	unit := app.Containers[command.Container]

	containers, err := m.Podman.Containers(ctx)
	if err != nil {
		return false, "can't read the containers: " + err.Error()
	}

	name := ""
	for _, container := range containers {
		if container.Unit() == unit && container.State == "running" && len(container.Names) > 0 {
			name = container.Names[0]
		}
	}

	if name == "" {
		return true, ""
	}

	var stdout, stderr bytes.Buffer

	code, err := m.Podman.Exec(ctx, podman.Exec{Container: name, Command: []string{"sh", "-c", command.Command}}, nil, &stdout, &stderr)
	if err != nil || podman.IsExecError(code, stderr.String()) {
		return false, "the idle command didn't run: " + firstLine(stderr.String(), fmt.Sprint(err))
	}

	if code == 0 {
		return true, firstLine(stdout.String(), "")
	}

	// A command that failed without saying why on stdout usually did on
	// stderr, such as a user it couldn't switch to...
	exited := fmt.Sprintf("it exited with %d", code)
	if reason := firstLine(stderr.String(), ""); reason != "" {
		exited += ": " + reason
	}

	return false, firstLine(stdout.String(), exited)
}

// firstLine is the first line of s, or otherwise when s has none.
func firstLine(s, otherwise string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if line == "" {
		return otherwise
	}

	return line
}

// act does what decision says: it stops the containers to pause and starts
// watching the visits file, or starts the ones to wake and stops watching
// it, waiting for systemd.
func (m Machine) act(ctx context.Context, app Application, decision Decision) error {
	var containers []string
	for _, base := range decision.Containers {
		if unit := app.Containers[base]; unit != "" {
			containers = append(containers, unit)
		}
	}

	switch decision.Action {
	case Pause:
		if err := m.Systemd.Act(ctx, "stop", true, containers...); err != nil {
			return err
		}

		return m.Systemd.Act(ctx, "start", false, PathUnit(app.Name))
	case Wake:
		// Stop watching first: a visit while they start is one too many...
		_ = m.Systemd.Act(ctx, "stop", false, PathUnit(app.Name))

		if len(containers) == 0 {
			return nil
		}

		return m.Systemd.Act(ctx, "start", true, containers...)
	}

	return nil
}

// Units are the units of the application app's suspend with settings,
// which run lpod at executable, by their file names. The services log at
// notice and above only, which drops systemd's "Starting" and "Finished"
// lines, every minute: tick and wake print a decision they act on with
// "<5>", and anything else they print, such as an error, is an error.
func Units(app string, settings Settings, executable string) map[string]string {
	stored, _ := json.Marshal(settings)
	header := "# Written by \"lpod " + app + " suspend enable\". See \"Suspend\" in lpod's docs/commands.md.\n"
	lpod := systemdWord(executable) + " " + app + " suspend "
	logging := "LogLevelMax=notice\nSyslogLevel=err\n"

	return map[string]string{
		timerUnit(app): header + prefix + string(stored) + "\n" +
			"[Unit]\nDescription=" + app + " suspend check\n\n" +
			"[Timer]\nOnCalendar=minutely\nUnit=" + serviceUnit(app) + "\n\n" +
			"[Install]\nWantedBy=timers.target\n",
		serviceUnit(app): header +
			"[Unit]\nDescription=" + app + " suspend check\n\n" +
			"[Service]\nType=oneshot\nExecStart=" + lpod + "tick --json\n" + logging,
		wakeUnit(app): header +
			"[Unit]\nDescription=" + app + " suspend wake\n\n" +
			"[Service]\nType=oneshot\nExecStart=" + lpod + "wake --json\n" + logging,
		PathUnit(app): header +
			"[Unit]\nDescription=" + app + " suspend visits\n\n" +
			"[Path]\nPathModified=" + settings.Visits + "\nUnit=" + wakeUnit(app) + "\n",
	}
}

// systemdWord quotes word for a command line of a unit, where "%" starts a
// specifier and "$" a variable.
func systemdWord(word string) string {
	word = strings.ReplaceAll(word, `\`, `\\`)
	word = strings.ReplaceAll(word, `"`, `\"`)
	word = strings.ReplaceAll(word, "%", "%%")
	word = strings.ReplaceAll(word, "$", "$$")

	return `"` + word + `"`
}

// Status is what "lpod APP suspend status --json" prints: whether it's
// on, its settings, what it paused and when, and its last decision.
func (m Machine) Status(app string) (contract.AppSuspend, error) {
	payload := contract.AppSuspend{Contract: contract.Current, Suspend: contract.SuspendStatus{Containers: []string{}, Paused: []string{}}}

	settings, err := m.Read(app)
	if err != nil || settings == nil {
		return payload, err
	}

	path, err := StatePath(m.StateDir, app)
	if err != nil {
		return payload, err
	}

	state, err := LoadState(path, settings.ID)
	if err != nil {
		return payload, err
	}

	status := &payload.Suspend
	status.Enabled, status.Containers = true, settings.Containers
	status.After, status.Visits = &settings.After, &settings.Visits

	if settings.IdleCommand != nil {
		status.IdleCommand = &contract.SuspendIdleCommand{Container: settings.IdleCommand.Container, Command: settings.IdleCommand.Command}
	}

	status.Paused, status.PausedAt = state.Paused, contract.Time{Time: state.PausedAt}

	if state.Last != nil {
		containers := state.Last.Containers
		if containers == nil {
			containers = []string{}
		}

		status.Last = &contract.SuspendDecision{Action: string(state.Last.Action), Containers: containers, Reason: state.Last.Reason, At: contract.Time{Time: state.LastAt}}
	}

	return payload, nil
}

// needs are the properties of "systemctl show" that name the units a unit
// needs: systemd stops it when one of them stops.
var needs = []string{"Requires", "Requisite", "BindsTo", "PartOf", "StopPropagatedFrom"}

// Containers returns the containers of the application app that suspend
// can pause, for "lpod APP suspend containers --json": its container
// Quadlets but the main unit's, by name, each with the units of the
// application that need it, as systemd shows them in needs, with the
// Quadlets' drop-ins and the dependencies Quadlet adds itself. Only what
// needs one directly is listed: enable refuses a container whose units
// that keep running need it, so it can pause when everything in its
// needed_by pauses too, and so on.
func (m Machine) Containers(ctx context.Context, app Application) (contract.AppSuspendContainers, error) {
	payload := contract.AppSuspendContainers{Contract: contract.Current, Containers: []contract.SuspendContainer{}}

	units := []string{app.Main}
	byUnit := map[string]*contract.SuspendContainer{}

	bases := make([]string, 0, len(app.Containers))
	for base := range app.Containers {
		bases = append(bases, base)
	}

	slices.Sort(bases)

	for _, base := range bases {
		unit := app.Containers[base]
		if unit != app.Main {
			units = append(units, unit)
			payload.Containers = append(payload.Containers, contract.SuspendContainer{Name: base, Unit: unit, NeededBy: []string{}})
		}
	}

	for i := range payload.Containers {
		byUnit[payload.Containers[i].Unit] = &payload.Containers[i]
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	shown, err := m.Systemd.Show(ctx, units, needs...)
	if err != nil {
		return contract.AppSuspendContainers{}, err
	}

	for _, unit := range shown {
		for _, property := range needs {
			for _, dependency := range strings.Fields(unit[property]) {
				container, ok := byUnit[dependency]
				if !ok || dependency == unit["Id"] || slices.Contains(container.NeededBy, unit["Id"]) {
					continue
				}

				container.NeededBy = append(container.NeededBy, unit["Id"])
			}
		}
	}

	for i := range payload.Containers {
		slices.Sort(payload.Containers[i].NeededBy)
	}

	return payload, nil
}

// staying returns the units of the application app that keep running while
// the containers paused don't: its main unit first, then its other
// containers, by unit name. For a pod's or a kube's application, the main
// unit doesn't need its containers, but its server does need its database.
func (app Application) staying(paused []string) []string {
	units := []string{app.Main}

	var others []string
	for base, unit := range app.Containers {
		if unit != app.Main && !slices.Contains(paused, base) {
			others = append(others, unit)
		}
	}

	slices.Sort(others)

	return append(units, others...)
}

// describe names the unit of the application app for a message: "the
// application's main unit", or a container by its name.
func (app Application) describe(unit string) string {
	if unit == app.Main {
		return "the application's main unit"
	}

	for base, containerUnit := range app.Containers {
		if containerUnit == unit {
			return base
		}
	}

	return unit
}

// required returns the containers in paused that a unit of the application
// app that keeps running needs, by name without ".container", with what
// needs each: the ones those units name in needs, such as Requires= or
// BindsTo=, and the ones those need in turn. systemd stops a unit when one
// it needs stops, so pausing any of them would stop that unit too, such as
// a pod's server with its database. systemd resolves the Quadlets' unit
// names and their drop-ins. Only the application's containers are
// followed: a pod's, a network's or a volume's unit doesn't need its
// containers.
func (m Machine) required(ctx context.Context, app Application, paused []string) (map[string]string, error) {
	bases := make(map[string]string, len(app.Containers))
	for base, unit := range app.Containers {
		bases[unit] = base
	}

	required := map[string]string{}
	staying := app.staying(paused)

	// root is the unit that keeps running whose needs led to each unit...
	root := make(map[string]string, len(staying))
	for _, unit := range staying {
		root[unit] = unit
	}

	for next := staying; len(next) > 0; {
		units, err := m.Systemd.Show(ctx, next, needs...)
		if err != nil {
			return nil, err
		}

		next = nil

		for _, unit := range units {
			for _, property := range needs {
				for _, dependency := range strings.Fields(unit[property]) {
					base, ok := bases[dependency]
					if _, seen := root[dependency]; !ok || seen {
						continue
					}

					// The unit was asked for by the name it has in root, which
					// is the Id systemd shows for it, or else its own...
					from, found := root[unit["Id"]]
					if !found {
						from = unit["Id"]
					}

					root[dependency] = from
					next = append(next, dependency)

					if slices.Contains(paused, base) {
						required[base] = app.describe(root[dependency])
					}
				}
			}
		}
	}

	return required, nil
}

// keepWhatOthersNeed turns decision, a pause, into a keep when it would
// pause a container that a unit of the application that keeps running
// needs, with a reason that says which, as status shows it. All of the
// settings' containers count as paused, as the ones that don't run already
// are.
func (m Machine) keepWhatOthersNeed(ctx context.Context, app Application, settings Settings, decision Decision) (Decision, error) {
	required, err := m.required(ctx, app, settings.Containers)
	if err != nil {
		return decision, err
	}

	var needed []string
	for _, container := range decision.Containers {
		if needer, ok := required[container]; ok {
			needed = append(needed, container+" (which "+needer+" needs)")
		}
	}

	if len(needed) == 0 {
		return decision, nil
	}

	return Decision{
		Action:     Keep,
		Containers: []string{},
		Reason:     strings.Join(needed, ", ") + " can't pause, so suspend needs enabling again without it",
	}, nil
}
