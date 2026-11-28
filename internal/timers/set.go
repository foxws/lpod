package timers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/atomicfile"
	"github.com/foxws/lpod/internal/marker"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// setTimeout is how long Set, Remove and Run wait for systemd.
const setTimeout = time.Minute

// MaxTimers is how many timers an application has at most.
const MaxTimers = 20

// MaxDocument is the most "lpod APP timers set --stdin" reads.
const MaxDocument = 64 * 1024

// dropin is the drop-in Set writes next to a container's Quadlet for the
// timer's TimeoutStartSec=.
const dropin = "lpod-timer.conf"

// reserved is a timer name lpod's on-demand takes for its idle check.
const reserved = "idle"

var (
	// namePattern is a timer's name, which goes into the timer's unit
	// name, APP-NAME.timer.
	namePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	// spanPattern is a time span as the timers take it, before systemd
	// checks it.
	spanPattern = regexp.MustCompile(`^[0-9A-Za-z. ]{1,32}$`)
)

// Machine is what Set, Remove and Run change: the units in Dir
// (systemd.UnitDir) through Systemd.
type Machine struct {
	Systemd systemd.Client
	Dir     string
}

// Path is the timer file of the timer name of the application app.
func (m Machine) Path(app, name string) string {
	return filepath.Join(m.Dir, app+"-"+name+".timer")
}

// errStdin is the message for a set without --stdin.
var errStdin = errors.New("Pass the timers on stdin, with --stdin.") //nolint:staticcheck // printed as it is

// errDocument is the message for stdin that isn't a timers document.
var errDocument = errors.New(`Pass {"timers": [{"name": ..., "container": ..., "on_calendar": ...}]} on stdin.`) //nolint:staticcheck // printed as it is

// RequireStdin refuses a set whose timers don't come on stdin.
func RequireStdin(stdin bool) error {
	if !stdin {
		return errStdin
	}

	return nil
}

// Set replaces the timers of the application app with the ones on r, for
// "lpod APP timers set --stdin --json": {"timers": [{"name", "container",
// "on_calendar", "persistent", "randomized_delay_sec",
// "timeout_start_sec"}]}, where container is a container Quadlet of the
// application, without .container, among quadlets, and the other keys are
// the [Timer] and [Service] directives of the same name. Each becomes
// APP-NAME.timer, which starts the container's service, and a
// TimeoutStartSec= goes into a drop-in for that container.
//
// Every timer is checked first, systemd checks every calendar event and
// time span, and a timer file lpod didn't write is never replaced: until
// then nothing changes. Then the old timers go, the new ones are written,
// and systemd reloads once, and enables and restarts them.
func (m Machine) Set(ctx context.Context, app string, quadlets []podman.Quadlet, r io.Reader) error {
	ctx, cancel := context.WithTimeout(ctx, setTimeout)
	defer cancel()

	timers, err := parse(r, app, quadlets)
	if err != nil {
		return err
	}

	for _, timer := range timers {
		for _, event := range timer.OnCalendar {
			if strings.HasPrefix(event, "-") || m.Systemd.ValidCalendar(ctx, event) != nil {
				return fmt.Errorf("%s isn't a systemd calendar event (see systemd.time(7)).", event) //nolint:staticcheck // printed as it is
			}
		}

		for _, span := range []*string{timer.RandomizedDelaySec, timer.TimeoutStartSec} {
			if span != nil && *span != "infinity" && m.Systemd.ValidTimespan(ctx, *span) != nil {
				return fmt.Errorf("%s isn't a systemd time span (see systemd.time(7)).", *span) //nolint:staticcheck // printed as it is
			}
		}

		// A timer of another command, such as the on-demand scheduler's,
		// isn't replaced...
		if line, err := marker.Read(m.Path(app, timer.Name), prefix); err == nil && line == "" {
			return fmt.Errorf("%s is already there, and lpod timers didn't write it.", timer.Unit(app)) //nolint:staticcheck // printed as it is
		}
	}

	if err := m.removeAll(ctx, app, quadlets); err != nil {
		return err
	}

	units := make([]string, 0, len(timers))

	for _, timer := range timers {
		if err := atomicfile.Write(m.Path(app, timer.Name), Unit(app, timer)); err != nil {
			return err
		}

		if timer.TimeoutStartSec != nil {
			quadlet := containerQuadlet(quadlets, app, timer.Container)
			content := "# Written by \"lpod " + app + " timers set\". See \"Timers\" in lpod's docs/commands.md.\n[Service]\nTimeoutStartSec=" + *timer.TimeoutStartSec + "\n"

			if err := atomicfile.Write(filepath.Join(quadlet.Path+".d", dropin), content); err != nil {
				return err
			}
		}

		units = append(units, timer.Unit(app))
	}

	if err := m.Systemd.DaemonReload(ctx); err != nil {
		return err
	}

	if len(units) == 0 {
		return nil
	}

	if err := m.Systemd.Enable(ctx, units...); err != nil {
		return err
	}

	return m.Systemd.Act(ctx, "restart", true, units...)
}

// Unit is the timer file of timer for the application app. Its "#
// lpod-timer:" line holds the settings it was written with, so "timers"
// and "timers remove" know what's there.
func Unit(app string, timer Stored) string {
	timer.App = app

	var settings bytes.Buffer
	encoder := json.NewEncoder(&settings)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(timer)

	var unit strings.Builder
	unit.WriteString("# Written by \"lpod " + app + " timers set\". See \"Timers\" in lpod's docs/commands.md.\n")
	unit.WriteString(prefix + strings.TrimSuffix(settings.String(), "\n") + "\n")
	unit.WriteString("[Unit]\nDescription=" + app + " " + timer.Name + " timer\n\n")
	unit.WriteString("[Timer]\nUnit=" + timer.Service + "\n")

	for _, event := range timer.OnCalendar {
		unit.WriteString("OnCalendar=" + event + "\n")
	}

	if timer.Persistent != nil {
		fmt.Fprintf(&unit, "Persistent=%t\n", *timer.Persistent)
	}

	if timer.RandomizedDelaySec != nil {
		unit.WriteString("RandomizedDelaySec=" + *timer.RandomizedDelaySec + "\n")
	}

	unit.WriteString("\n[Install]\nWantedBy=timers.target\n")

	return unit.String()
}

// Remove removes every timer of the application app and their drop-ins,
// for "lpod APP timers remove --json", and reloads systemd.
func (m Machine) Remove(ctx context.Context, app string, quadlets []podman.Quadlet) error {
	ctx, cancel := context.WithTimeout(ctx, setTimeout)
	defer cancel()

	if err := m.removeAll(ctx, app, quadlets); err != nil {
		return err
	}

	return m.Systemd.DaemonReload(ctx)
}

// removeAll stops and removes the timers of the application app, and the
// drop-ins they wrote for their containers, without reloading systemd.
func (m Machine) removeAll(ctx context.Context, app string, quadlets []podman.Quadlet) error {
	stored, err := Read(m.Dir, app)
	if err != nil {
		return err
	}

	for _, timer := range stored {
		// A timer systemd doesn't know any more has nothing to disable...
		_ = m.Systemd.DisableNow(ctx, timer.Unit(app))

		if err := os.Remove(m.Path(app, timer.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}

		if quadlet := containerQuadlet(quadlets, app, timer.Container); quadlet.Path != "" {
			if err := os.Remove(filepath.Join(quadlet.Path+".d", dropin)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}

			// The directory goes too when the drop-in was all it had...
			_ = os.Remove(quadlet.Path + ".d")
		}
	}

	return nil
}

// Run starts the service of the timer name of the application app now,
// without waiting for it, for "lpod APP timers run NAME --json".
func (m Machine) Run(ctx context.Context, app, name string) error {
	ctx, cancel := context.WithTimeout(ctx, setTimeout)
	defer cancel()

	stored, err := Read(m.Dir, app)
	if err != nil {
		return err
	}

	for _, timer := range stored {
		if timer.Name == name && name != "" && timer.Service != "" {
			return m.Systemd.Act(ctx, "start", false, timer.Service)
		}
	}

	return fmt.Errorf("%s has no timer named %s.", app, name) //nolint:staticcheck // printed as it is
}

// containerQuadlet is the container Quadlet base of the application app,
// or none.
func containerQuadlet(quadlets []podman.Quadlet, app, base string) podman.Quadlet {
	for _, quadlet := range quadlets {
		if quadlet.Application() == app && quadlet.Ext() == "container" && quadlet.Base() == base {
			return quadlet
		}
	}

	return podman.Quadlet{}
}

// parse reads and checks the timers on r, in the bash script's order: their
// number, each timer's keys, their containers, then the names and
// containers they share.
func parse(r io.Reader, app string, quadlets []podman.Quadlet) ([]Stored, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxDocument+1))
	if err != nil {
		return nil, err
	}

	var document struct {
		Timers *json.RawMessage `json:"timers"`
	}

	if len(data) > MaxDocument || json.Unmarshal(data, &document) != nil || document.Timers == nil {
		return nil, errDocument
	}

	var raw []json.RawMessage
	if err := json.Unmarshal(*document.Timers, &raw); err != nil {
		return nil, errors.New("timers must be a list.") //nolint:staticcheck // printed as it is
	}

	if len(raw) > MaxTimers {
		return nil, fmt.Errorf("At most %d timers.", MaxTimers) //nolint:staticcheck // printed as it is
	}

	timers := make([]Stored, 0, len(raw))

	for _, entry := range raw {
		timer, ok := parseTimer(entry)
		if !ok {
			return nil, fmt.Errorf("Invalid timer: name, container and on_calendar are needed, got %s.", compact(entry)) //nolint:staticcheck // printed as it is
		}

		timers = append(timers, timer)
	}

	names, containers := []string{}, []string{}

	for i, timer := range timers {
		quadlet := containerQuadlet(quadlets, app, timer.Container)
		if quadlet.Name == "" {
			return nil, fmt.Errorf("%s isn't a container Quadlet of %s.", timer.Container, app) //nolint:staticcheck // printed as it is
		}

		timers[i].Service = quadlet.UnitName
		if timers[i].Service == "" {
			timers[i].Service = timer.Container + ".service"
		}

		names, containers = append(names, timer.Name), append(containers, timer.Container)
	}

	switch {
	case hasDuplicates(names):
		return nil, errors.New("Each name can only have one timer.") //nolint:staticcheck // printed as it is
	case hasDuplicates(containers):
		return nil, errors.New("Each container can only have one timer. Give it more than one on_calendar instead.") //nolint:staticcheck // printed as it is
	case slices.Contains(names, reserved):
		return nil, errors.New("idle is taken by the idle check of on-demand.") //nolint:staticcheck // printed as it is
	}

	return timers, nil
}

// parseTimer reads one timer, and says whether it has a name, a container,
// one to ten calendar events of one line each, and settings of the right
// types.
func parseTimer(entry json.RawMessage) (Stored, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(entry, &fields) != nil || fields == nil {
		return Stored{}, false
	}

	var timer Stored

	if json.Unmarshal(fields["name"], &timer.Name) != nil || !namePattern.MatchString(timer.Name) {
		return Stored{}, false
	}

	if json.Unmarshal(fields["container"], &timer.Container) != nil {
		return Stored{}, false
	}

	if json.Unmarshal(fields["on_calendar"], &timer.OnCalendar) != nil || len(timer.OnCalendar) == 0 || len(timer.OnCalendar) > 10 {
		return Stored{}, false
	}

	for _, event := range timer.OnCalendar {
		if len(event) > 128 || strings.ContainsAny(event, "\r\n") {
			return Stored{}, false
		}
	}

	if !optional(fields["persistent"], &timer.Persistent, nil) ||
		!optional(fields["randomized_delay_sec"], &timer.RandomizedDelaySec, spanPattern) ||
		!optional(fields["timeout_start_sec"], &timer.TimeoutStartSec, spanPattern) {
		return Stored{}, false
	}

	return timer, true
}

// optional reads a setting that may be missing or null into to, and says
// whether it has the right type, and for a string, matches pattern.
func optional[T any](raw json.RawMessage, to **T, pattern *regexp.Regexp) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}

	var value T
	if json.Unmarshal(raw, &value) != nil {
		return false
	}

	if text, ok := any(value).(string); ok && pattern != nil && !pattern.MatchString(text) {
		return false
	}

	*to = &value

	return true
}

// hasDuplicates says whether a value is in values twice.
func hasDuplicates(values []string) bool {
	seen := map[string]bool{}

	for _, value := range values {
		if seen[value] {
			return true
		}

		seen[value] = true
	}

	return false
}

// compact is entry on one line, for a message.
func compact(entry json.RawMessage) string {
	var out bytes.Buffer
	if json.Compact(&out, entry) != nil {
		return string(entry)
	}

	return out.String()
}
