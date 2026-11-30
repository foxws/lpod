// Package suspend pauses an application's background containers, such as
// its queue worker, Horizon or Vite, when it's quiet, and starts them again
// on the next visit (#102). The website, its database and cache keep
// running, so a visitor never waits for the application to start.
//
// This file has the settings, decide.go the decision, and state.go what
// suspend paused.
package suspend

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/names"
)

// MaxContainers is how many containers an application may pause.
const MaxContainers = 20

// Settings are what "lpod APP suspend enable" is given, the same as a
// pods.yml's suspend block.
type Settings struct {
	// Containers are the container Quadlets of the application that may
	// pause, by their names without ".container", such as "shop-horizon".
	Containers []string `json:"containers"`
	// After is how long without a visit counts as quiet, such as "15min".
	After string `json:"after"`
	// IdleCommand, when there is one, says whether there's work left.
	IdleCommand *IdleCommand `json:"idle_command"`
	// Visits is the file the proxy writes a line to for each visit to the
	// application, whose time of change is the last visit.
	Visits string `json:"visits"`
	// ID is what "suspend enable" names this suspend with (NewID), which
	// the state keeps too, so a state from before, such as of an
	// application removed without lpod and installed again, is ignored.
	ID string `json:"id,omitempty"`
}

// NewID returns a new random 128-bit ID for a suspend's settings and
// state, as systemd-id128 makes its IDs.
func NewID() (string, error) {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return "", err
	}

	return hex.EncodeToString(id), nil
}

// IdleCommand is a command that exits 0 when the application has no work
// left, such as laravel-podman's "php artisan podman:idle", run with "sh
// -c" in Container, a container Quadlet of the application.
type IdleCommand struct {
	Container string `json:"container"`
	Command   string `json:"command"`
}

// Check checks the settings for an application whose container Quadlets
// are containers, by name without ".container", and whose main unit's
// container is main, which never pauses.
func (s Settings) Check(containers []string, main string) error {
	if len(s.Containers) == 0 || len(s.Containers) > MaxContainers {
		return fmt.Errorf("containers names the containers that may pause: from 1 to %d.", MaxContainers) //nolint:staticcheck // printed as it is
	}

	for i, container := range s.Containers {
		switch {
		case names.Valid(container) != nil || !slices.Contains(containers, container):
			return fmt.Errorf("%s isn't a container Quadlet of the application.", container) //nolint:staticcheck // printed as it is
		case container == main:
			return fmt.Errorf("%s is the application's main container, which keeps running.", container) //nolint:staticcheck // printed as it is
		case slices.Contains(s.Containers[:i], container):
			return fmt.Errorf("%s is in containers twice.", container) //nolint:staticcheck // printed as it is
		}
	}

	if _, err := ParseDuration(s.After); err != nil {
		return err
	}

	if s.IdleCommand != nil {
		command := s.IdleCommand

		if names.Valid(command.Container) != nil || !slices.Contains(containers, command.Container) {
			return fmt.Errorf("%s, the idle command's container, isn't a container Quadlet of the application.", command.Container) //nolint:staticcheck // printed as it is
		}

		if strings.TrimSpace(command.Command) == "" || len(command.Command) > 1024 || strings.ContainsAny(command.Command, "\r\n\x00") {
			return errors.New("The idle command is one line, of at most 1024 characters.") //nolint:staticcheck // printed as it is
		}
	}

	if !filepath.IsAbs(s.Visits) || filepath.Clean(s.Visits) != s.Visits || strings.ContainsAny(s.Visits, "\r\n\x00%") {
		return fmt.Errorf("visits is the absolute path of the file the proxy writes a line to for each visit, not %q.", s.Visits) //nolint:staticcheck // printed as it is
	}

	return nil
}

// CheckRequired refuses a container in required, which a unit of the
// application that keeps running needs (such as with Requires= or
// BindsTo=), by what needs it: systemd would stop that with it. Enable asks
// systemd for them once Check passed.
func (s Settings) CheckRequired(required map[string]string) error {
	for _, container := range s.Containers {
		if needer, ok := required[container]; ok {
			return fmt.Errorf("%s is a container %s needs (such as with Requires= or BindsTo=), so pausing it would stop the application.", container, needer) //nolint:staticcheck // printed as it is
		}
	}

	return nil
}

// durationPart is one part of a time span, such as "15min" or "1 h".
var durationPart = regexp.MustCompile(`^([0-9]+)\s*(s|sec|second|seconds|m|min|minute|minutes|h|hr|hour|hours|d|day|days)$`)

// units are what each unit of a time span is.
var units = map[string]time.Duration{
	"s": time.Second, "sec": time.Second, "second": time.Second, "seconds": time.Second,
	"m": time.Minute, "min": time.Minute, "minute": time.Minute, "minutes": time.Minute,
	"h": time.Hour, "hr": time.Hour, "hour": time.Hour, "hours": time.Hour,
	"d": 24 * time.Hour, "day": 24 * time.Hour, "days": 24 * time.Hour,
}

// ParseDuration reads a time span as systemd writes them, such as "15min",
// "1h 30min" or "90s", from one minute, the timer's own step, to 30 days.
func ParseDuration(s string) (time.Duration, error) {
	invalid := fmt.Errorf("after is a time span from 1min to 30d, such as 15min or 1h 30min, not %q.", s) //nolint:staticcheck // printed as it is

	parts := strings.Fields(s)
	if len(parts) == 0 || len(parts) > 4 {
		return 0, invalid
	}

	var total time.Duration

	for _, part := range parts {
		match := durationPart.FindStringSubmatch(part)
		if match == nil {
			return 0, invalid
		}

		n, err := strconv.Atoi(match[1])
		if err != nil || n > 1000000 {
			return 0, invalid
		}

		total += time.Duration(n) * units[match[2]]
	}

	if total < time.Minute || total > 30*24*time.Hour {
		return 0, invalid
	}

	return total, nil
}
