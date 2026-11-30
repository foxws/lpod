// Package ondemand reads the on-demand settings of an application, which
// "lpod APP ondemand enable" stores on the "# lpod-ondemand:" line of the
// socket it writes.
package ondemand

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/marker"
	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/systemd"
)

// prefix starts the line of the socket with the settings.
const prefix = "# lpod-ondemand: "

// Settings are what "lpod APP ondemand enable" was given, as it stores them
// (see contract.OnDemandSettings).
type Settings struct {
	// Port is the port the socket listens on, on the host.
	Port      int `json:"port"`
	LocalPort int `json:"local_port"`
	AppPort   int `json:"app_port"`
	// Listen is the address it listens on, or nil for every address.
	Listen      *string                     `json:"listen"`
	IdleTimeout string                      `json:"idle_timeout"`
	Workers     []string                    `json:"workers"`
	IdleCheck   *contract.OnDemandIdleCheck `json:"idle_check"`
	Schedule    *contract.OnDemandSchedule  `json:"schedule"`
}

// Contract is the settings as "lpod APP ondemand status" prints them.
func (s Settings) Contract() contract.OnDemandSettings {
	settings := contract.OnDemandSettings{
		Port:        &s.Port,
		LocalPort:   &s.LocalPort,
		AppPort:     &s.AppPort,
		Listen:      s.Listen,
		IdleTimeout: contract.String(s.IdleTimeout),
		Workers:     s.Workers,
		IdleCheck:   s.IdleCheck,
		Schedule:    s.Schedule,
	}

	if settings.Workers == nil {
		settings.Workers = []string{}
	}

	if s.Schedule != nil {
		schedule := *s.Schedule
		if schedule.At == nil {
			schedule.At = []string{}
		}

		if schedule.Environment == nil {
			schedule.Environment = map[string]string{}
		}

		settings.Schedule = &schedule
	}

	return settings
}

// SocketPath is the socket on-demand writes for the application app, in
// the unit directory dir (systemd.UnitDir).
func SocketPath(dir, app string) string {
	return filepath.Join(dir, app+"-ondemand.socket")
}

// Read returns the on-demand settings of the application app, or nil when
// on-demand is off: there's no socket, or it has no settings.
func Read(dir, app string) (*Settings, error) {
	line, err := marker.Read(SocketPath(dir, app), prefix)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && line == "") {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	var settings Settings
	if err := json.Unmarshal([]byte(line), &settings); err != nil {
		return nil, err
	}

	return &settings, nil
}

// timeout is how long Status waits for systemctl.
const timeout = 30 * time.Second

// SocketUnit is the socket unit of the application app.
func SocketUnit(app string) string {
	return app + "-ondemand.socket"
}

// Status reads whether the application app, whose main unit is main, is on
// demand, for "lpod APP ondemand status --json": its settings from its
// socket in the unit directory dir, and with one systemctl, whether the
// socket listens and the app is awake.
func Status(ctx context.Context, client systemd.Client, dir, app, main string) (contract.AppOnDemand, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	settings, err := Read(dir, app)
	if err != nil {
		return contract.AppOnDemand{}, err
	}

	units := []string{main}
	if settings != nil {
		units = append(units, SocketUnit(app))
	}

	states, err := client.Show(ctx, units, "ActiveState")
	if err != nil {
		return contract.AppOnDemand{}, err
	}

	status := contract.OnDemandStatus{
		Enabled:          settings != nil,
		Awake:            systemd.Active(states, main),
		OnDemandSettings: contract.OnDemandSettings{Workers: []string{}},
	}

	if settings != nil {
		status.Listening = systemd.Active(states, SocketUnit(app))
		status.OnDemandSettings = settings.Contract()
	}

	return contract.AppOnDemand{Contract: contract.Current, OnDemand: status}, nil
}

// ProxyUnit is the service of the application app that systemd starts on a
// connection to its socket, which starts the app and passes the
// connections on.
func ProxyUnit(app string) string {
	return app + "-ondemand.service"
}

// Remove takes the application app off on-demand, as suspend replaces it
// (#102): it stops and removes its socket, the socket's proxy service, the
// idle check and the scheduler's timer from the unit directory dir, and the
// lpod-ondemand.conf drop-ins next to its Quadlets (quadlets, their paths),
// then reloads systemd and restarts the main unit, which runs all the time
// again, with its own ports, and starts the workers the idle check stopped.
// A socket without settings counts too, so a half-removed on-demand goes as
// well. It says whether there was anything to remove.
func Remove(ctx context.Context, client systemd.Client, dir, app, main string, quadlets []string) (bool, error) {
	if _, err := os.Stat(SocketPath(dir, app)); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	// Without readable settings, there's no scheduler timer to remove and no
	// workers to start...
	settings, _ := Read(dir, app)

	units := []string{SocketUnit(app), ProxyUnit(app), app + "-idle.timer", app + "-idle.service"}
	var workers []string

	if settings != nil {
		// The names come from a file on disk, so one that isn't a name, such
		// as a path, is left alone...
		if timer := scheduleTimer(dir, settings); timer != "" {
			units = append(units, timer)
		}

		for _, worker := range settings.Workers {
			if names.Valid(worker) == nil {
				workers = append(workers, worker+".service")
			}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Units systemd doesn't know any more have nothing to stop...
	_ = client.DisableNow(ctx, SocketUnit(app))
	_ = client.Act(ctx, "stop", true, units...)

	for _, unit := range units {
		if err := os.Remove(filepath.Join(dir, unit)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true, err
		}
	}

	for _, quadlet := range quadlets {
		dropins := quadlet + ".d"

		if err := os.Remove(filepath.Join(dropins, "lpod-ondemand.conf")); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return true, err
		}

		// The folder goes when that was its only drop-in...
		_ = os.Remove(dropins)
	}

	if err := client.DaemonReload(ctx); err != nil {
		return true, err
	}

	_ = client.ResetFailed(ctx, main)

	// The main unit may still run with on-demand's ports, so it restarts, and
	// the idle check may have stopped the workers, which nothing else starts...
	if err := client.Act(ctx, "restart", false, main); err != nil {
		return true, err
	}

	if len(workers) == 0 {
		return true, nil
	}

	return true, client.Act(ctx, "start", false, workers...)
}

// scheduleTimer is the scheduler's timer on-demand wrote for settings in
// the unit directory dir, or "" without one. A timer of the same name that
// "lpod APP timers set" wrote isn't on-demand's, and stays.
func scheduleTimer(dir string, settings *Settings) string {
	if settings.Schedule == nil || names.Valid(settings.Schedule.Container) != nil {
		return ""
	}

	timer := settings.Schedule.Container + ".timer"

	if line, err := marker.Read(filepath.Join(dir, timer), "# lpod-timer: "); err == nil && line != "" {
		return ""
	}

	return timer
}
