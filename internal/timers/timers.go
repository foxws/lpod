// Package timers implements "lpod APP timers --json": the systemd timers
// "lpod APP timers set" wrote to start containers of an application on a
// schedule, with their state.
package timers

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/marker"
	"github.com/foxws/lpod/internal/systemd"
)

// timeout is how long List waits for systemctl.
const timeout = 10 * time.Second

// prefix starts the line of a timer with the settings it was written with.
const prefix = "# lpod-timer: "

// Stored is a timer's settings, as "lpod APP timers set" stores them.
type Stored struct {
	App        string   `json:"app"`
	Name       string   `json:"name"`
	Container  string   `json:"container"`
	Service    string   `json:"service"`
	OnCalendar calendar `json:"on_calendar"`
	// Persistent, RandomizedDelaySec and TimeoutStartSec are null when
	// they weren't set.
	Persistent         *bool   `json:"persistent"`
	RandomizedDelaySec *string `json:"randomized_delay_sec"`
	TimeoutStartSec    *string `json:"timeout_start_sec"`
}

// calendar is the OnCalendar= of a timer: a list, or one event as a
// string, as a timer written by hand may have it.
type calendar []string

// UnmarshalJSON reads a list, or a string as a list of one.
func (c *calendar) UnmarshalJSON(data []byte) error {
	var one string
	if err := json.Unmarshal(data, &one); err == nil {
		*c = calendar{one}

		return nil
	}

	return json.Unmarshal(data, (*[]string)(c))
}

// Unit is the timer of the stored settings for the application app.
func (s Stored) Unit(app string) string {
	return app + "-" + s.Name + ".timer"
}

// Read returns the stored settings of every timer of the application app
// in the unit directory dir (systemd.UnitDir), sorted by name. A timer is
// "APP-NAME.timer", so "demo-x-backup.timer" may be the application
// demo-x's, which its settings tell. A timer without settings, such as
// one lpod didn't write, is left out.
func Read(dir, app string) ([]Stored, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return []Stored{}, nil
	} else if err != nil {
		return nil, err
	}

	stored := []Stored{}

	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasPrefix(name, app+"-") || filepath.Ext(name) != ".timer" || entry.IsDir() {
			continue
		}

		line, err := marker.Read(filepath.Join(dir, name), prefix)
		if err != nil || line == "" {
			continue
		}

		var timer Stored
		if err := json.Unmarshal([]byte(line), &timer); err != nil {
			return nil, fmt.Errorf("lpod can't read the settings of %s: %w", filepath.Join(dir, name), err)
		}

		if timer.App != app || timer.Name == "" {
			continue
		}

		stored = append(stored, timer)
	}

	slices.SortStableFunc(stored, func(a, b Stored) int { return cmp.Compare(a.Name, b.Name) })

	return stored, nil
}

// List reads the timers of the application app, for "lpod APP timers
// --json". Without systemd's state, a timer shows as disabled and never
// run.
func List(ctx context.Context, client systemd.Client, dir, app string) (contract.AppTimers, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stored, err := Read(dir, app)
	if err != nil {
		return contract.AppTimers{}, err
	}

	var units []string
	for _, timer := range stored {
		for _, unit := range []string{timer.Unit(app), timer.Service} {
			if unit != "" && !slices.Contains(units, unit) {
				units = append(units, unit)
			}
		}
	}

	states, _ := client.Show(ctx, units, "ActiveState", "NextElapseUSecRealtime", "LastTriggerUSec", "Result")

	return Build(app, stored, states), nil
}

// Build is the payload of the stored timers of app, with the states of
// their timers and services.
func Build(app string, stored []Stored, states []systemd.Unit) contract.AppTimers {
	payload := contract.AppTimers{Contract: contract.Current, Timers: []contract.AppTimer{}}

	for _, timer := range stored {
		state := systemd.ByID(states, timer.Unit(app))
		service := systemd.ByID(states, timer.Service)

		item := contract.AppTimer{
			Name:               timer.Name,
			Unit:               timer.Unit(app),
			Container:          timer.Container,
			Service:            timer.Service,
			OnCalendar:         append([]string{}, timer.OnCalendar...),
			Persistent:         timer.Persistent,
			RandomizedDelaySec: timer.RandomizedDelaySec,
			TimeoutStartSec:    timer.TimeoutStartSec,
			Enabled:            state["ActiveState"] == "active",
			Running:            slices.Contains([]string{"active", "activating", "reloading"}, service["ActiveState"]),
			NextRun:            contract.Time{Time: systemd.Timestamp(state["NextElapseUSecRealtime"])},
			LastRun:            contract.Time{Time: systemd.Timestamp(state["LastTriggerUSec"])},
		}

		// The result is of the last run, so there's none before the first,
		// nor while it runs again...
		if result, ok := service["Result"]; ok && !item.LastRun.IsZero() && !slices.Contains([]string{"active", "activating"}, service["ActiveState"]) {
			item.LastResult = &result
		}

		payload.Timers = append(payload.Timers, item)
	}

	return payload
}
