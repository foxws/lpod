package suspend

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/foxws/lpod/internal/atomicfile"
	"github.com/foxws/lpod/internal/names"
)

// State is what suspend keeps between its runs, for an application: what it
// paused, and its last decision, which "suspend status" shows.
type State struct {
	// ID is the ID of the settings it was made for (Settings.ID).
	ID       string    `json:"id"`
	Paused   []string  `json:"paused"`
	PausedAt time.Time `json:"paused_at"`
	// PausedInvocation is the main unit's InvocationID when it paused, so
	// a restart since, such as for a redeploy, wakes them.
	PausedInvocation string `json:"paused_invocation"`
	// Stuck says why these settings never pause again, once pausing their
	// containers stopped the main unit: suspend started it again.
	Stuck string `json:"stuck,omitempty"`
	// Last is the last decision, and LastAt when it was made.
	Last   *Decision `json:"last"`
	LastAt time.Time `json:"last_at"`
}

// StateDir is where suspend keeps its state: ~/.local/state/lpod/suspend
// in home, or /var/lib/lpod/suspend as root. It's never XDG_STATE_HOME,
// since the timer's lpod runs in the user's systemd manager and Pods' over
// SSH, and the two may not have the same: both must find the same file.
func StateDir(rootful bool, home string) string {
	if rootful {
		return "/var/lib/lpod/suspend"
	}

	return filepath.Join(home, ".local", "state", "lpod", "suspend")
}

// StatePath is the state file of the application app in dir. app must be a
// plain name, so the file is always right in dir.
func StatePath(dir, app string) (string, error) {
	if err := names.Valid(app); err != nil {
		return "", err
	}

	return filepath.Join(dir, app+".json"), nil
}

// LoadState reads the state at path, for the settings with the ID id.
// There's none before suspend's first run, and a state for other settings,
// such as of an application removed without lpod and installed again, is
// ignored: both are an empty State, so suspend never wakes what it didn't
// pause.
func LoadState(path, id string) (State, error) {
	empty := State{ID: id, Paused: []string{}}

	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return empty, nil
	} else if err != nil {
		return State{}, err
	}

	var state State
	if err := json.Unmarshal(content, &state); err != nil {
		return State{}, err
	}

	if state.ID != id || id == "" {
		return empty, nil
	}

	if state.Paused == nil {
		state.Paused = []string{}
	}

	return state, nil
}

// Save writes the state to path, through a file that replaces it, which
// only its owner reads.
func (s State) Save(path string) error {
	content, err := json.Marshal(s)
	if err != nil {
		return err
	}

	return atomicfile.WriteMode(path, append(content, '\n'), 0o600)
}

// Record keeps decision, made at now while the main unit's InvocationID is
// invocation, and what it changed: the containers it paused, or that none
// is paused once it woke them.
func (s State) Record(decision Decision, now time.Time, invocation string) State {
	s.Last, s.LastAt = &decision, now

	switch decision.Action {
	case Pause:
		s.Paused, s.PausedAt, s.PausedInvocation = append([]string{}, decision.Containers...), now, invocation
	case Wake:
		s.Paused, s.PausedAt, s.PausedInvocation = []string{}, time.Time{}, ""
	}

	return s
}

// Clear forgets what suspend paused, for "lpod APP down", "APP remove" and
// "suspend disable", so a later visit doesn't start what the user stopped,
// with the lock of its ticks.
func Clear(path string) error {
	for _, file := range []string{path, path + ".lock"} {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}

	return nil
}
