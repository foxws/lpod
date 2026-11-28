// Package ondemand reads the on-demand settings of an application, which
// "lpod APP ondemand enable" stores on the "# lpod-ondemand:" line of the
// socket it writes.
package ondemand

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/marker"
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
		Awake:            active(states, main),
		OnDemandSettings: contract.OnDemandSettings{Workers: []string{}},
	}

	if settings != nil {
		status.Listening = active(states, SocketUnit(app))
		status.OnDemandSettings = settings.Contract()
	}

	return contract.AppOnDemand{Contract: contract.Current, OnDemand: status}, nil
}

// active says whether the unit id is active, as "systemctl is-active"
// says it: while it reloads too.
func active(states []systemd.Unit, id string) bool {
	return slices.Contains([]string{"active", "reloading", "refreshing"}, systemd.ByID(states, id)["ActiveState"])
}
