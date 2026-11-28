package settings

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/foxws/lpod/internal/systemd"
)

// timer is the unit that runs podman auto-update.
const timer = "podman-auto-update.timer"

// ScheduleDropin is the drop-in "lpod settings set --schedule" writes,
// which replaces the timer's OnCalendar=.
func ScheduleDropin(rootful bool, getenv func(string) string) string {
	return filepath.Join(systemd.UnitDir(rootful, getenv), "podman-auto-update.timer.d", "lpod-schedule.conf")
}

// Options are the settings "lpod settings set" changes. A nil one, or an
// empty Schedule, stays as it is.
type Options struct {
	AutoUpdate *bool
	// Schedule is an OnCalendar= expression, such as "daily" or
	// "Mon..Fri 04:00".
	Schedule string
	Rollback *bool
	// Linger only applies to a user: as root, it's left as it is.
	Linger *bool
}

// errSchedule is the message for a schedule systemd doesn't take.
var errSchedule = errors.New(`--schedule takes a systemd OnCalendar expression, such as daily or "Mon..Fri 04:00".`) //nolint:staticcheck // printed as it is

// Set changes the settings options gives, for "lpod settings set --json":
// it checks them all first, then writes the drop-ins, reloads systemd once,
// turns the timer on or off, and changes lingering. podman is the podman
// the rollback drop-in runs, as an absolute path.
func Set(ctx context.Context, m Machine, options Options, podman string) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// The schedule goes into a unit file, so it's one line systemd itself
	// takes as an OnCalendar expression...
	if options.Schedule != "" {
		if strings.HasPrefix(options.Schedule, "-") || strings.ContainsAny(options.Schedule, "\n\r%") || m.Systemd.ValidCalendar(ctx, options.Schedule) != nil {
			return errSchedule
		}
	}

	if options.Rollback != nil && !*options.Rollback && !filepath.IsAbs(podman) {
		return fmt.Errorf("can't find podman to run without rollback: %s", podman)
	}

	reload := false

	if options.Schedule != "" {
		if err := writeFile(ScheduleDropin(m.Rootful, m.Getenv), "[Timer]\nOnCalendar=\nOnCalendar="+options.Schedule+"\n"); err != nil {
			return err
		}

		reload = true
	}

	if options.Rollback != nil {
		changed, err := setRollback(RollbackDropin(m.Rootful, m.Getenv), *options.Rollback, podman)
		if err != nil {
			return err
		}

		reload = reload || changed
	}

	if reload {
		if err := m.Systemd.DaemonReload(ctx); err != nil {
			return err
		}
	}

	if options.AutoUpdate != nil {
		turn := m.Systemd.DisableNow
		if *options.AutoUpdate {
			turn = m.Systemd.EnableNow
		}

		if err := turn(ctx, timer); err != nil {
			return err
		}
	}

	// A running timer only picks up a new schedule when it restarts, and a
	// stopped one stays stopped...
	if options.Schedule != "" && (options.AutoUpdate == nil || *options.AutoUpdate) {
		if err := m.Systemd.TryRestart(ctx, timer); err != nil {
			return err
		}
	}

	if options.Linger != nil && !m.Rootful {
		name, err := m.Username()
		if err != nil {
			return err
		}

		if err := m.Systemd.SetLinger(ctx, name, *options.Linger); err != nil {
			return err
		}
	}

	return nil
}

// setRollback writes the drop-in at path that runs podman auto-update
// without rolling back, or removes it to roll back again, and says whether
// that changed anything.
func setRollback(path string, rollback bool, podman string) (bool, error) {
	if rollback {
		err := os.Remove(path)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}

		return err == nil, err
	}

	return true, writeFile(path, "[Service]\nExecStart=\nExecStart="+podman+" auto-update --rollback=false\n")
}

// writeFile writes content to path, with its directory, through a file
// next to it that replaces it, so systemd never reads half of it.
func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	temporary := path + ".lpod-new"
	if err := os.WriteFile(temporary, []byte(content), 0o644); err != nil {
		return err
	}

	if err := os.Rename(temporary, path); err != nil {
		_ = os.Remove(temporary)

		return err
	}

	return nil
}

// OnOff reads an on or off value of the option name, such as --rollback.
func OnOff(name, value string) (*bool, error) {
	switch value {
	case "on":
		on := true

		return &on, nil
	case "off":
		off := false

		return &off, nil
	}

	return nil, fmt.Errorf("%s takes on or off.", name) //nolint:staticcheck // printed as it is
}
