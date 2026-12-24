package suspend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// fakeHost is a user's unit and state directories, with the units systemd
// says are active, the units each unit needs (Requires=, BindsTo=, …), and
// the containers Podman runs. Every systemctl and podman call is recorded.
type fakeHost struct {
	units, state string
	active       map[string]bool
	invocation   string
	idleCode     int
	idleOut      string
	idleErr      string
	needs        map[string]map[string]string
	// stops are the units systemd stops with a unit, when it stops.
	stops map[string][]string
	// startFails is what systemctl says when it can't start the units.
	startFails string
	calls      []string
	now        time.Time
}

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()

	return &fakeHost{
		units:      t.TempDir(),
		state:      t.TempDir(),
		active:     map[string]bool{"demo-app.service": true, "demo-horizon.service": true, "demo-vite.service": true},
		invocation: "aaaa",
		now:        time.Unix(1795010000, 0).UTC(),
	}
}

var demo = Application{
	Name:          "demo",
	Main:          "demo-app.service",
	MainContainer: "demo-app",
	Containers:    map[string]string{"demo-app": "demo-app.service", "demo-horizon": "demo-horizon.service", "demo-vite": "demo-vite.service"},
}

func (h *fakeHost) machine() Machine {
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		h.calls = append(h.calls, strings.Join(append([]string{name}, args...), " "))

		if name == "podman" && args[0] == "ps" {
			return []byte(`[{"Names":["demo-horizon"],"State":"running","Labels":{"PODMAN_SYSTEMD_UNIT":"demo-horizon.service"}}]`), nil
		}

		// systemctl start and stop change what's active, with the units
		// that stop along...
		if dashes := slices.Index(args, "--"); name == "systemctl" && dashes > 0 && args[dashes-1] == "start" && h.startFails != "" {
			return nil, errors.New(h.startFails)
		}

		if dashes := slices.Index(args, "--"); name == "systemctl" && dashes > 0 && (args[dashes-1] == "start" || args[dashes-1] == "stop") {
			for _, unit := range args[dashes+1:] {
				h.active[unit] = args[dashes-1] == "start"
				if args[dashes-1] == "stop" {
					for _, other := range h.stops[unit] {
						h.active[other] = false
					}
				}
			}
		}

		if name != "systemctl" || args[1] != "show" {
			return nil, nil
		}

		var out strings.Builder

		for _, unit := range args[5:] {
			state := "inactive"
			if h.active[unit] {
				state = "active"
			}

			fmt.Fprintf(&out, "Id=%s\nActiveState=%s\nInvocationID=%s\nActiveEnterTimestamp=@1795000000\n", unit, state, h.invocation)

			for _, property := range needs {
				fmt.Fprintf(&out, "%s=%s\n", property, h.needs[unit][property])
			}

			out.WriteString("\n")
		}

		return []byte(out.String()), nil
	}

	stream := func(_ context.Context, _ io.Reader, stdout, stderr io.Writer, name string, args ...string) (int, error) {
		h.calls = append(h.calls, strings.Join(append([]string{name}, args...), " "))
		_, _ = io.WriteString(stdout, h.idleOut)
		_, _ = io.WriteString(stderr, h.idleErr)

		return h.idleCode, nil
	}

	return Machine{
		Podman:     podman.Client{Binary: "podman", Run: run, Stream: stream},
		Systemd:    systemd.New(false, run),
		UnitDir:    h.units,
		StateDir:   h.state,
		Executable: "/home/me/.local/bin/lpod",
		Now:        func() time.Time { return h.now },
	}
}

func (h *fakeHost) visits() string {
	return filepath.Join(h.state, "demo.log")
}

func (h *fakeHost) enable(t *testing.T, settings string) {
	t.Helper()

	settings = strings.ReplaceAll(settings, "VISITS", h.visits())

	if err := h.machine().Enable(context.Background(), demo, strings.NewReader(settings)); err != nil {
		t.Fatal(err)
	}

	h.calls = nil
}

// saved is the state suspend saved for demo.
func (h *fakeHost) saved(t *testing.T) State {
	t.Helper()

	settings, err := h.machine().Read("demo")
	if err != nil || settings == nil {
		t.Fatalf("settings %+v, %v", settings, err)
	}

	state, err := LoadState(filepath.Join(h.state, "demo.json"), settings.ID)
	if err != nil {
		t.Fatal(err)
	}

	return state
}

func (h *fakeHost) called(t *testing.T, want ...string) {
	t.Helper()

	if strings.Join(h.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s\nwant:\n%s", strings.Join(h.calls, "\n"), strings.Join(want, "\n"))
	}

	h.calls = nil
}

const horizonAndVite = `{"containers": ["demo-horizon", "demo-vite"], "after": "15min", "visits": "VISITS"}`

func TestEnableWritesTheUnitsAndStartsTheTimer(t *testing.T) {
	h := newFakeHost(t)

	if err := h.machine().Enable(context.Background(), demo, strings.NewReader(strings.ReplaceAll(horizonAndVite, "VISITS", h.visits()))); err != nil {
		t.Fatal(err)
	}

	h.called(t, "systemctl --user show --property=Id,Requires,Requisite,BindsTo,PartOf,StopPropagatedFrom --timestamp=unix -- demo-app.service", "systemctl --user daemon-reload", "systemctl --user enable --now -- demo-suspend.timer")

	for _, unit := range allUnits("demo") {
		if _, err := os.Stat(filepath.Join(h.units, unit)); err != nil {
			t.Error(err)
		}
	}

	settings, err := h.machine().Read("demo")
	if err != nil || settings == nil || len(settings.ID) != 32 || settings.After != "15min" {
		t.Fatalf("settings %+v, %v", settings, err)
	}

	service, _ := os.ReadFile(filepath.Join(h.units, "demo-suspend.service"))
	if !strings.Contains(string(service), "ExecStart=\"/home/me/.local/bin/lpod\" demo suspend tick --json\n") {
		t.Errorf("service:\n%s", service)
	}

	path, _ := os.ReadFile(filepath.Join(h.units, "demo-suspend.path"))
	if !strings.Contains(string(path), "PathModified="+h.visits()+"\nUnit=demo-suspend-wake.service\n") {
		t.Errorf("path:\n%s", path)
	}
}

func TestTickWritesUnitsThatAreOutOfDate(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	h.active["demo-horizon.service"], h.active["demo-vite.service"] = false, false

	service := filepath.Join(h.units, "demo-suspend.service")
	old := "[Service]\nType=oneshot\nExecStart=\"/old/lpod\" demo suspend tick --json\n"

	if err := os.WriteFile(service, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := h.machine().Tick(context.Background(), demo, false); err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(h.calls, "systemctl --user daemon-reload") {
		t.Errorf("calls: %v", h.calls)
	}

	written, _ := os.ReadFile(service)
	if !strings.Contains(string(written), "ExecStart=\"/home/me/.local/bin/lpod\" demo suspend tick --json\nLogLevelMax=notice\nSyslogLevel=err\n") {
		t.Errorf("service:\n%s", written)
	}

	// Once they're up to date, a tick only reads them...
	h.calls = nil

	if _, err := h.machine().Tick(context.Background(), demo, false); err != nil {
		t.Fatal(err)
	}

	if slices.Contains(h.calls, "systemctl --user daemon-reload") {
		t.Errorf("calls: %v", h.calls)
	}
}

func TestEnableRefusesWhatCheckRefuses(t *testing.T) {
	h := newFakeHost(t)

	for _, settings := range []string{
		`nonsense`,
		`{"containers": ["demo-app"], "after": "15min", "visits": "VISITS"}`,
		`{"containers": ["other"], "after": "15min", "visits": "VISITS"}`,
		`{"containers": ["demo-vite"], "after": "soon", "visits": "VISITS"}`,
		`{"containers": ["demo-vite"], "after": "15min", "visits": "relative.log"}`,
	} {
		settings = strings.ReplaceAll(settings, "VISITS", h.visits())

		if err := h.machine().Enable(context.Background(), demo, strings.NewReader(settings)); err == nil {
			t.Errorf("%s: no error", settings)
		}
	}

	if len(h.calls) > 0 {
		t.Errorf("calls: %v", h.calls)
	}
}

func TestEnableRefusesWhatTheMainUnitNeeds(t *testing.T) {
	h := newFakeHost(t)
	// demo-app needs demo-horizon, which needs demo-vite in turn, and a
	// mount that isn't the application's.
	h.needs = map[string]map[string]string{
		"demo-app.service":     {"Requires": "demo-horizon.service -.mount"},
		"demo-horizon.service": {"BindsTo": "demo-vite.service"},
	}

	// What needs a container is the unit that keeps running it was reached
	// from: demo-vite paused alone stops demo-horizon, and paused with it,
	// the main unit through demo-horizon...
	for containers, want := range map[string]string{
		`"demo-horizon"`:              "demo-horizon is a container the application's main unit needs",
		`"demo-vite"`:                 "demo-vite is a container demo-horizon needs",
		`"demo-vite", "demo-horizon"`: "demo-vite is a container the application's main unit needs",
	} {
		settings := strings.ReplaceAll(`{"containers": [CONTAINERS], "after": "15min", "visits": "VISITS"}`, "VISITS", h.visits())

		err := h.machine().Enable(context.Background(), demo, strings.NewReader(strings.ReplaceAll(settings, "CONTAINERS", containers)))
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: got %v", containers, err)
		}
	}

	if _, err := os.Stat(filepath.Join(h.units, "demo-suspend.timer")); !os.IsNotExist(err) {
		t.Error("suspend's timer was written")
	}
}

func TestEnableTakesTheApplicationOffOnDemandFirst(t *testing.T) {
	h := newFakeHost(t)
	_ = os.WriteFile(filepath.Join(h.units, "demo-ondemand.socket"), nil, 0o644)

	if err := h.machine().Enable(context.Background(), demo, strings.NewReader(strings.ReplaceAll(horizonAndVite, "VISITS", h.visits()))); err != nil {
		t.Fatalf("error: %v", err)
	}

	if _, err := os.Stat(filepath.Join(h.units, "demo-ondemand.socket")); !os.IsNotExist(err) {
		t.Error("on-demand's socket is still there")
	}

	if _, err := os.Stat(filepath.Join(h.units, "demo-suspend.timer")); err != nil {
		t.Error("suspend's timer wasn't written")
	}
}

func TestTickPausesWhatRunsOnceItsQuiet(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	h.active["demo-vite.service"] = false

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Pause || strings.Join(decision.Containers, ",") != "demo-horizon" || !decision.At.Equal(h.now) {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	h.called(t,
		"systemctl --user show --property=Id,ActiveState,InvocationID,ActiveEnterTimestamp --timestamp=unix -- demo-app.service demo-horizon.service demo-vite.service",
		"systemctl --user show --property=Id,Requires,Requisite,BindsTo,PartOf,StopPropagatedFrom --timestamp=unix -- demo-app.service",
		"systemctl --user stop -- demo-horizon.service",
		"systemctl --user --no-block start -- demo-suspend.path",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- demo-app.service",
	)

	state := h.saved(t)
	if strings.Join(state.Paused, ",") != "demo-horizon" || state.PausedInvocation != "aaaa" || !state.PausedAt.Equal(h.now) {
		t.Errorf("state %+v", state)
	}
}

func TestEnableRefusesWhatTheMainUnitIsPartOf(t *testing.T) {
	h := newFakeHost(t)
	h.needs = map[string]map[string]string{"demo-app.service": {"PartOf": "demo-horizon.service"}, "demo-horizon.service": {"StopPropagatedFrom": "demo-vite.service"}}

	// Paused alone, demo-vite stops demo-horizon, which keeps running...
	for container, needer := range map[string]string{"demo-horizon": "the application's main unit", "demo-vite": "demo-horizon"} {
		settings := strings.ReplaceAll(`{"containers": ["CONTAINER"], "after": "15min", "visits": "VISITS"}`, "VISITS", h.visits())

		err := h.machine().Enable(context.Background(), demo, strings.NewReader(strings.ReplaceAll(settings, "CONTAINER", container)))
		if err == nil || !strings.HasPrefix(err.Error(), container+" is a container "+needer+" needs") {
			t.Errorf("%s: got %v", container, err)
		}
	}
}

// A container the main unit came to need after enable, such as with a new
// Quadlet, keeps running, and so do the others.
func TestTickKeepsWhatTheMainUnitNeedsNow(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	h.needs = map[string]map[string]string{"demo-app.service": {"Requisite": "demo-vite.service"}}

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep || len(decision.Containers) != 0 || !strings.HasPrefix(decision.Reason, "demo-vite (which the application's main unit needs) can't pause") {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	for _, call := range h.calls {
		if strings.Contains(call, " stop ") {
			t.Errorf("stopped: %s", call)
		}
	}

	if state := h.saved(t); len(state.Paused) != 0 {
		t.Errorf("state %+v", state)
	}
}

// A pause that stops the main unit, through a dependency the check
// doesn't see, starts it all again, and the settings never pause again.
func TestTickStartsTheApplicationAgainWhenThePauseStoppedIt(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	h.stops = map[string][]string{"demo-vite.service": {"demo-app.service"}}

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep || len(decision.Containers) != 0 || !strings.HasPrefix(decision.Reason, "pausing demo-horizon, demo-vite stopped the application") {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	h.called(t,
		"systemctl --user show --property=Id,ActiveState,InvocationID,ActiveEnterTimestamp --timestamp=unix -- demo-app.service demo-horizon.service demo-vite.service",
		"systemctl --user show --property=Id,Requires,Requisite,BindsTo,PartOf,StopPropagatedFrom --timestamp=unix -- demo-app.service",
		"systemctl --user stop -- demo-horizon.service demo-vite.service",
		"systemctl --user --no-block start -- demo-suspend.path",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- demo-app.service",
		"systemctl --user --no-block stop -- demo-suspend.path",
		"systemctl --user start -- demo-horizon.service demo-vite.service",
		"systemctl --user start -- demo-app.service",
	)

	for _, unit := range []string{"demo-app.service", "demo-horizon.service", "demo-vite.service"} {
		if !h.active[unit] {
			t.Errorf("%s isn't active", unit)
		}
	}

	if state := h.saved(t); len(state.Paused) != 0 || state.Stuck != decision.Reason {
		t.Errorf("state %+v", state)
	}

	// Quiet again, it keeps them running, and says why...
	h.now = h.now.Add(time.Hour)

	decision, err = h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep || !strings.HasPrefix(decision.Reason, "pausing demo-horizon, demo-vite stopped") {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	for _, call := range h.calls {
		if strings.Contains(call, " stop ") {
			t.Errorf("stopped: %s", call)
		}
	}
}

func TestTickKeepsWhatRunsWhileItWasVisited(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	_ = os.WriteFile(h.visits(), nil, 0o644)
	_ = os.Chtimes(h.visits(), h.now.Add(-time.Minute), h.now.Add(-time.Minute))

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	if len(h.calls) != 1 {
		t.Errorf("calls: %v", h.calls)
	}
}

func TestTickWakesWhatItPausedOnAVisit(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	_, _ = h.machine().Tick(context.Background(), demo, false)
	h.active["demo-horizon.service"], h.active["demo-vite.service"] = false, false
	h.now = h.now.Add(time.Minute)
	h.calls = nil

	decision, err := h.machine().Tick(context.Background(), demo, true)
	if err != nil || decision.Action != Wake || strings.Join(decision.Containers, ",") != "demo-horizon,demo-vite" {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	h.called(t,
		"systemctl --user show --property=Id,ActiveState,InvocationID,ActiveEnterTimestamp --timestamp=unix -- demo-app.service demo-horizon.service demo-vite.service",
		"systemctl --user --no-block stop -- demo-suspend.path",
		"systemctl --user start -- demo-horizon.service demo-vite.service",
		"systemctl --user reset-failed -- demo-suspend-wake.service",
	)

	state := h.saved(t)
	if len(state.Paused) != 0 || state.Last == nil || state.Last.Action != Wake {
		t.Errorf("state %+v", state)
	}
}

func TestTickKeepsAWakeThatFailedAsTheLastDecision(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	_, _ = h.machine().Tick(context.Background(), demo, false)
	h.active["demo-horizon.service"], h.active["demo-vite.service"] = false, false
	h.now = h.now.Add(time.Minute)
	h.startFails = "systemctl --user: A dependency job for demo-horizon.service failed."

	if _, err := h.machine().Tick(context.Background(), demo, true); err == nil || !strings.Contains(err.Error(), "A dependency job") {
		t.Fatalf("got %v", err)
	}

	// What's paused stays paused, so the next visit wakes it, and the wake
	// unit stays failed until one works...
	state := h.saved(t)
	if strings.Join(state.Paused, ",") != "demo-horizon,demo-vite" || state.Last == nil || state.Last.Action != Wake ||
		state.Last.Reason != "couldn't wake them: systemctl --user: A dependency job for demo-horizon.service failed." ||
		strings.Join(state.Last.Containers, ",") != "demo-horizon,demo-vite" || !state.LastAt.Equal(h.now) {
		t.Errorf("state %+v", state)
	}

	for _, call := range h.calls {
		if strings.Contains(call, "reset-failed") {
			t.Errorf("ran %q", call)
		}
	}

	status, err := h.machine().Status("demo")
	if err != nil || status.Suspend.Last == nil || status.Suspend.Last.Action != "wake" || !strings.HasPrefix(status.Suspend.Last.Reason, "couldn't wake them: ") {
		t.Errorf("status %+v, %v", status.Suspend.Last, err)
	}

	h.startFails, h.calls = "", nil

	if decision, err := h.machine().Tick(context.Background(), demo, true); err != nil || decision.Action != Wake {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	if !slices.Contains(h.calls, "systemctl --user reset-failed -- demo-suspend-wake.service") {
		t.Errorf("calls: %v", h.calls)
	}
}

func TestTickAsksTheIdleCommand(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, `{"containers": ["demo-horizon"], "after": "15min", "idle_command": {"container": "demo-horizon", "command": "php artisan podman:idle"}, "visits": "VISITS"}`)
	h.idleCode, h.idleOut = 1, "2 jobs are waiting on the default queue\n"

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep || !strings.Contains(decision.Reason, "2 jobs are waiting") {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	// The command can take long, so the units are read again after it...
	h.called(t,
		"systemctl --user show --property=Id,ActiveState,InvocationID,ActiveEnterTimestamp --timestamp=unix -- demo-app.service demo-vite.service demo-horizon.service",
		"podman ps --all --pod --format json",
		"podman exec -- demo-horizon sh -c php artisan podman:idle",
		"systemctl --user show --property=Id,ActiveState,InvocationID,ActiveEnterTimestamp --timestamp=unix -- demo-app.service demo-vite.service demo-horizon.service",
	)

	h.idleCode, h.idleOut = 0, ""

	if decision, _ := h.machine().Tick(context.Background(), demo, false); decision.Action != Pause {
		t.Errorf("decision %+v", decision)
	}
}

func TestTickSaysWhyTheIdleCommandFailedWithoutOutput(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, `{"containers": ["demo-horizon"], "after": "15min", "idle_command": {"container": "demo-horizon", "command": "gosu docker php artisan podman:idle"}, "visits": "VISITS"}`)
	h.idleCode, h.idleErr = 1, "error: failed switching to \"docker\": operation not permitted\n"

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep || decision.Reason != `work in progress: it exited with 1: error: failed switching to "docker": operation not permitted` {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	// What the command prints on stdout stays the reason...
	h.idleOut = "2 jobs are waiting on the default queue\n"

	if decision, _ := h.machine().Tick(context.Background(), demo, false); decision.Reason != "work in progress: 2 jobs are waiting on the default queue" {
		t.Errorf("decision %+v", decision)
	}

	// Without either, it's the exit code...
	h.idleOut, h.idleErr = "", ""

	if decision, _ := h.machine().Tick(context.Background(), demo, false); decision.Reason != "work in progress: it exited with 1" {
		t.Errorf("decision %+v", decision)
	}
}

func TestDisableStartsWhatItPausedAndRemovesEverything(t *testing.T) {
	h := newFakeHost(t)
	h.enable(t, horizonAndVite)
	_, _ = h.machine().Tick(context.Background(), demo, false)
	h.calls = nil

	if err := h.machine().Disable(context.Background(), demo); err != nil {
		t.Fatal(err)
	}

	h.called(t,
		"systemctl --user --no-block stop -- demo-suspend.path",
		"systemctl --user start -- demo-horizon.service demo-vite.service",
		"systemctl --user disable --now -- demo-suspend.timer demo-suspend.path",
		"systemctl --user daemon-reload",
		"systemctl --user reset-failed -- demo-suspend.timer demo-suspend.service demo-suspend-wake.service demo-suspend.path",
	)

	entries, _ := os.ReadDir(h.units)
	states, _ := os.ReadDir(h.state)

	if len(entries) != 0 || len(states) != 0 {
		t.Errorf("left: %v %v", entries, states)
	}

	if settings, _ := h.machine().Read("demo"); settings != nil {
		t.Errorf("settings %+v", settings)
	}
}

func TestRemoveWithoutSuspendDoesNothing(t *testing.T) {
	h := newFakeHost(t)

	if err := h.machine().Remove(context.Background(), "demo"); err != nil {
		t.Fatal(err)
	}

	h.called(t)
}

func TestTickWithoutSuspendKeeps(t *testing.T) {
	h := newFakeHost(t)

	decision, err := h.machine().Tick(context.Background(), demo, false)
	if err != nil || decision.Action != Keep {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	h.called(t)
}

func TestSystemdWordEscapes(t *testing.T) {
	if got := systemdWord(`/opt/50%$x "lpod"`); got != `"/opt/50%%$$x \"lpod\""` {
		t.Errorf("got %s", got)
	}
}

func TestStatusSaysWhatItPausedAndWhy(t *testing.T) {
	h := newFakeHost(t)

	payload, err := h.machine().Status("demo")
	if err != nil || payload.Suspend.Enabled || payload.Suspend.After != nil || payload.Suspend.Paused == nil {
		t.Fatalf("payload %+v, %v", payload, err)
	}

	h.enable(t, horizonAndVite)
	_, _ = h.machine().Tick(context.Background(), demo, false)

	payload, err = h.machine().Status("demo")
	status := payload.Suspend

	if err != nil || !status.Enabled || *status.After != "15min" || *status.Visits != h.visits() || status.IdleCommand != nil {
		t.Fatalf("payload %+v, %v", payload, err)
	}

	if strings.Join(status.Paused, ",") != "demo-horizon,demo-vite" || !status.PausedAt.Equal(h.now) || status.Last == nil || status.Last.Action != "pause" || !status.Last.At.Equal(h.now) {
		t.Errorf("status %+v, last %+v", status, status.Last)
	}
}

// photos is an application in a pod, as Immich is: the pod's service is its
// main unit, which needs none of its containers, but its server needs its
// database.
var photos = Application{
	Name:       "photos",
	Main:       "photos-pod.service",
	Containers: map[string]string{"photos-server": "photos-server.service", "photos-db": "photos-db.service", "photos-ml": "photos-ml.service"},
}

func (h *fakeHost) enablePhotos(container string) error {
	settings := strings.ReplaceAll(`{"containers": ["CONTAINER"], "after": "15min", "visits": "VISITS"}`, "VISITS", h.visits())

	return h.machine().Enable(context.Background(), photos, strings.NewReader(strings.ReplaceAll(settings, "CONTAINER", container)))
}

func TestEnableRefusesWhatAPodsServerNeeds(t *testing.T) {
	h := newFakeHost(t)
	h.needs = map[string]map[string]string{"photos-server.service": {"Requires": "photos-db.service"}}

	if err := h.enablePhotos("photos-db"); err == nil || !strings.HasPrefix(err.Error(), "photos-db is a container photos-server needs") {
		t.Errorf("got %v", err)
	}

	if err := h.enablePhotos("photos-ml"); err != nil {
		t.Errorf("photos-ml: %v", err)
	}
}

// A pause that stops a container that keeps running, such as a pod's
// server, which the pod's service doesn't show, starts it all again.
func TestTickStartsWhatThePauseStoppedInAPod(t *testing.T) {
	h := newFakeHost(t)
	h.active = map[string]bool{"photos-pod.service": true, "photos-server.service": true, "photos-db.service": true, "photos-ml.service": true}
	h.stops = map[string][]string{"photos-ml.service": {"photos-server.service"}}

	if err := h.enablePhotos("photos-ml"); err != nil {
		t.Fatal(err)
	}

	h.calls = nil

	decision, err := h.machine().Tick(context.Background(), photos, false)
	if err != nil || decision.Action != Keep || !strings.HasPrefix(decision.Reason, "pausing photos-ml stopped photos-server") {
		t.Fatalf("decision %+v, %v", decision, err)
	}

	h.called(t,
		"systemctl --user show --property=Id,ActiveState,InvocationID,ActiveEnterTimestamp --timestamp=unix -- photos-pod.service photos-db.service photos-server.service photos-ml.service",
		"systemctl --user show --property=Id,Requires,Requisite,BindsTo,PartOf,StopPropagatedFrom --timestamp=unix -- photos-pod.service photos-db.service photos-server.service",
		"systemctl --user stop -- photos-ml.service",
		"systemctl --user --no-block start -- photos-suspend.path",
		"systemctl --user show --property=Id,ActiveState --timestamp=unix -- photos-pod.service photos-db.service photos-server.service",
		"systemctl --user --no-block stop -- photos-suspend.path",
		"systemctl --user start -- photos-ml.service",
		"systemctl --user start -- photos-server.service",
	)

	for _, unit := range []string{"photos-pod.service", "photos-server.service", "photos-db.service", "photos-ml.service"} {
		if !h.active[unit] {
			t.Errorf("%s isn't active", unit)
		}
	}
}

func TestContainersSaysWhatNeedsEachOneButTheMainUnits(t *testing.T) {
	h := newFakeHost(t)

	// demo-app needs demo-horizon twice over and a mount that isn't the
	// application's, demo-horizon needs demo-vite, and demo-vite itself...
	h.needs = map[string]map[string]string{
		"demo-app.service":     {"Requires": "demo-horizon.service -.mount", "BindsTo": "demo-horizon.service"},
		"demo-horizon.service": {"PartOf": "demo-vite.service"},
		"demo-vite.service":    {"Requires": "demo-vite.service"},
	}

	payload, err := h.machine().Containers(context.Background(), demo)
	if err != nil {
		t.Fatal(err)
	}

	got := fmt.Sprintf("%+v", payload.Containers)
	if want := "[{Name:demo-horizon Unit:demo-horizon.service NeededBy:[demo-app.service]} {Name:demo-vite Unit:demo-vite.service NeededBy:[demo-horizon.service]}]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}

	h.called(t, "systemctl --user show --property=Id,Requires,Requisite,BindsTo,PartOf,StopPropagatedFrom --timestamp=unix -- demo-app.service demo-horizon.service demo-vite.service")
}

func TestContainersOfAPodHasEveryContainer(t *testing.T) {
	h := newFakeHost(t)
	h.needs = map[string]map[string]string{"photos-server.service": {"Requires": "photos-db.service photos-pod.service"}}

	app := Application{Name: "photos", Main: "photos-pod.service", Containers: map[string]string{"photos-server": "photos-server.service", "photos-db": "photos-db.service"}}

	payload, err := h.machine().Containers(context.Background(), app)
	if err != nil {
		t.Fatal(err)
	}

	got := fmt.Sprintf("%+v", payload.Containers)
	if want := "[{Name:photos-db Unit:photos-db.service NeededBy:[photos-server.service]} {Name:photos-server Unit:photos-server.service NeededBy:[]}]"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
