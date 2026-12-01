// Package systemd reads units through systemctl, in the scope the Quadlets
// run in: the user's own manager, or the system's as root.
//
// It runs systemctl rather than talking to systemd over D-Bus, so the test
// stand-in for systemctl answers it too (see #59).
package systemd

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/runner"
)

// Client runs systemctl and loginctl.
type Client struct {
	// Systemctl is the command, with "--user" for the user's manager.
	Systemctl []string
	Run       runner.Func
}

// New returns a Client for the system's manager as root, which runs the
// rootful Quadlets, and else for the user's own.
func New(rootful bool, run runner.Func) Client {
	if rootful {
		return Client{Systemctl: []string{"systemctl"}, Run: run}
	}

	return Client{Systemctl: []string{"systemctl", "--user"}, Run: run}
}

// Unit is the properties "systemctl show" printed for one unit, such as
// unit["ActiveState"].
type Unit map[string]string

// Show runs "systemctl show" for units, and returns their properties in the
// order systemctl printed them. It always asks for Id, so a Unit can be
// told apart from the others. The unit names come after "--", so one that
// starts with "-" isn't read as an option.
func (c Client) Show(ctx context.Context, units []string, properties ...string) ([]Unit, error) {
	if len(units) == 0 {
		return nil, nil
	}

	args := append([]string{}, c.Systemctl[1:]...)
	args = append(args, "show", "--property="+strings.Join(append([]string{"Id"}, properties...), ","), "--timestamp=unix", "--")
	args = append(args, units...)

	out, err := c.Run(ctx, c.Systemctl[0], args...)
	if err != nil {
		return nil, err
	}

	return parseShow(string(out)), nil
}

// Act runs "systemctl start", "stop" or "restart" for units. With wait,
// systemctl waits for systemd to finish the job, and else it returns once
// the job is queued (--no-block). The unit names come after "--".
func (c Client) Act(ctx context.Context, action string, wait bool, units ...string) error {
	args := append([]string{}, c.Systemctl[1:]...)
	if !wait {
		args = append(args, "--no-block")
	}

	args = append(append(args, action, "--"), units...)

	_, err := c.Run(ctx, c.Systemctl[0], args...)
	if err == nil || !strings.Contains(err.Error(), "A dependency job for") {
		return err
	}

	// systemd only says that a unit it needs failed, so the error names
	// them, which saves a search through the journal...
	failed := c.failedNeeds(ctx, units)
	if len(failed) == 0 {
		return err
	}

	return fmt.Errorf("%w The units it needs that failed: %s", err, strings.Join(failed, ", "))
}

// startNeeds are the properties of "systemctl show" that name the units a
// unit needs to start: its start fails when one of theirs does.
var startNeeds = []string{"Requires", "Requisite", "BindsTo"}

// failedNeeds returns the units that units need to start, and those need in
// turn, that failed, with their Result, such as "demo-build.service
// (exit-code)". It looks three units deep at most, and returns none when
// systemctl can't say.
func (c Client) failedNeeds(ctx context.Context, units []string) []string {
	var failed []string

	seen := map[string]bool{}
	for _, unit := range units {
		seen[unit] = true
	}

	for depth, next := 0, units; depth < 3 && len(next) > 0; depth++ {
		shown, err := c.Show(ctx, next, append([]string{"ActiveState", "Result"}, startNeeds...)...)
		if err != nil {
			return failed
		}

		next = nil

		for _, unit := range shown {
			if depth > 0 && unit["ActiveState"] == "failed" {
				failed = append(failed, unit["Id"]+" ("+unit["Result"]+")")
			}

			for _, property := range startNeeds {
				for _, need := range strings.Fields(unit[property]) {
					if !seen[need] {
						seen[need] = true
						next = append(next, need)
					}
				}
			}
		}
	}

	return failed
}

// systemctl runs systemctl with args, in the Client's scope.
func (c Client) systemctl(ctx context.Context, args ...string) error {
	_, err := c.Run(ctx, c.Systemctl[0], append(append([]string{}, c.Systemctl[1:]...), args...)...)

	return err
}

// DaemonReload runs "systemctl daemon-reload", so systemd reads the units
// and drop-ins again.
func (c Client) DaemonReload(ctx context.Context) error {
	return c.systemctl(ctx, "daemon-reload")
}

// EnableNow runs "systemctl enable --now" for units: they start now, and
// at every boot.
func (c Client) EnableNow(ctx context.Context, units ...string) error {
	return c.systemctl(ctx, append([]string{"enable", "--now", "--"}, units...)...)
}

// Enable runs "systemctl enable" for units, so they start at every boot,
// without starting them now.
func (c Client) Enable(ctx context.Context, units ...string) error {
	return c.systemctl(ctx, append([]string{"enable", "--"}, units...)...)
}

// DisableNow runs "systemctl disable --now" for units: they stop now, and
// no longer start at boot.
func (c Client) DisableNow(ctx context.Context, units ...string) error {
	return c.systemctl(ctx, append([]string{"disable", "--now", "--"}, units...)...)
}

// TryRestart runs "systemctl try-restart" for units: the ones that run
// restart, and the others stay as they are.
func (c Client) TryRestart(ctx context.Context, units ...string) error {
	return c.systemctl(ctx, append([]string{"try-restart", "--"}, units...)...)
}

// SetLinger runs "loginctl enable-linger" or "disable-linger" for user, so
// systemd keeps their services running after they log out, or not.
func (c Client) SetLinger(ctx context.Context, user string, on bool) error {
	action := "disable-linger"
	if on {
		action = "enable-linger"
	}

	_, err := c.Run(ctx, "loginctl", action, "--", user)

	return err
}

// ValidCalendar says whether systemd takes expression as an OnCalendar=
// value, with "systemd-analyze calendar".
func (c Client) ValidCalendar(ctx context.Context, expression string) error {
	_, err := c.Run(ctx, "systemd-analyze", "calendar", "--", expression)

	return err
}

// ValidTimespan says whether systemd takes span as a time span, such as
// "5min" or "1h 30min", with "systemd-analyze timespan".
func (c Client) ValidTimespan(ctx context.Context, span string) error {
	_, err := c.Run(ctx, "systemd-analyze", "timespan", "--", span)

	return err
}

// Kill runs "systemctl kill" with signal, such as "SIGKILL", for units.
func (c Client) Kill(ctx context.Context, signal string, units ...string) error {
	args := append([]string{}, c.Systemctl[1:]...)
	args = append(append(args, "kill", "--signal="+signal, "--"), units...)

	_, err := c.Run(ctx, c.Systemctl[0], args...)

	return err
}

// ResetFailed runs "systemctl reset-failed" for units, which clears their
// failed state and their start limit.
func (c Client) ResetFailed(ctx context.Context, units ...string) error {
	args := append([]string{}, c.Systemctl[1:]...)
	args = append(append(args, "reset-failed", "--"), units...)

	_, err := c.Run(ctx, c.Systemctl[0], args...)

	return err
}

// RunTransient runs command in a transient service named unit, with
// systemd-run in the same scope, without waiting for it. Its output goes to
// the journal, and systemd forgets the unit once it's done (--collect).
func (c Client) RunTransient(ctx context.Context, unit string, command ...string) error {
	args := []string{"--quiet", "--collect", "--no-block"}
	if slices.Contains(c.Systemctl, "--user") {
		args = append(args, "--user")
	}

	args = append(append(args, "--unit", unit, "--"), command...)

	_, err := c.Run(ctx, "systemd-run", args...)

	return err
}

// Active says whether the unit id is active in units, as "systemctl
// is-active" says it: while it reloads too.
func Active(units []Unit, id string) bool {
	return slices.Contains([]string{"active", "reloading", "refreshing"}, ByID(units, id)["ActiveState"])
}

// plainInUnitName says whether systemd-escape leaves c as it is.
func plainInUnitName(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == ':' || c == '_' || c == '.'
}

// Escape escapes s for a unit name, as "systemd-escape" does: a "/" becomes
// "-", a leading "." and every character but ASCII letters, digits, ":",
// "_" and "." become "\xNN".
func Escape(s string) string {
	var escaped strings.Builder

	for i := 0; i < len(s); i++ {
		c := s[i]

		switch {
		case c == '/':
			escaped.WriteByte('-')
		case c == '.' && i == 0, !plainInUnitName(c):
			fmt.Fprintf(&escaped, "\\x%02x", c)
		default:
			escaped.WriteByte(c)
		}
	}

	return escaped.String()
}

// ByID returns the unit of units with the Id id, or nil.
func ByID(units []Unit, id string) Unit {
	for _, unit := range units {
		if unit["Id"] == id {
			return unit
		}
	}

	return nil
}

// parseShow reads "systemctl show" output: a "Key=value" line per property,
// and a blank line between units.
func parseShow(out string) []Unit {
	var units []Unit

	for block := range strings.SplitSeq(strings.TrimSpace(out), "\n\n") {
		unit := Unit{}

		for line := range strings.SplitSeq(block, "\n") {
			if key, value, ok := strings.Cut(line, "="); ok {
				unit[key] = value
			}
		}

		if unit["Id"] != "" {
			units = append(units, unit)
		}
	}

	return units
}

// Timestamp reads a time of "systemctl show --timestamp=unix", such as
// "@1795003600". It's the zero time when there's none, which systemctl
// prints as "", "n/a" or "0".
func Timestamp(value string) time.Time {
	seconds, err := strconv.ParseInt(strings.TrimPrefix(value, "@"), 10, 64)
	if err != nil || seconds <= 0 {
		return time.Time{}
	}

	return time.Unix(seconds, 0).UTC()
}

// ErrUnknown is what Linger returns when loginctl doesn't say.
var ErrUnknown = errors.New("loginctl didn't say")

// Linger says whether systemd keeps user's services running after they log
// out, which rootless Quadlets need to run without a login.
func (c Client) Linger(ctx context.Context, user string) (bool, error) {
	out, err := c.Run(ctx, "loginctl", "show-user", "--property=Linger", "--value", "--", user)
	if err != nil {
		return false, err
	}

	switch strings.TrimSpace(string(out)) {
	case "yes":
		return true, nil
	case "no":
		return false, nil
	}

	return false, ErrUnknown
}

// UnitDir is where lpod writes units and drop-ins of its own, such as
// podman-auto-update.timer.d/lpod-schedule.conf: the system's directory as
// root, and else the user's.
func UnitDir(rootful bool, getenv func(string) string) string {
	if rootful {
		return "/etc/systemd/system"
	}

	// The XDG spec says to ignore a relative XDG_CONFIG_HOME...
	config := getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(getenv("HOME"), ".config")
	}

	return filepath.Join(config, "systemd", "user")
}
