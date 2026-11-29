package suspend

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/foxws/lpod/internal/atomicfile"
)

// State is what suspend keeps between its runs, for an application: what it
// paused, and its last decision, which "suspend status" shows.
type State struct {
	Paused   []string  `json:"paused"`
	PausedAt time.Time `json:"paused_at"`
	// Last is the last decision, and LastAt when it was made.
	Last   *Decision `json:"last"`
	LastAt time.Time `json:"last_at"`
}

// StateDir is where suspend keeps its state: the user's state directory, or
// /var/lib/lpod as root.
func StateDir(rootful bool, getenv func(string) string) string {
	if rootful {
		return "/var/lib/lpod/suspend"
	}

	// The XDG spec says to ignore a relative XDG_STATE_HOME...
	state := getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(state) {
		state = filepath.Join(getenv("HOME"), ".local", "state")
	}

	return filepath.Join(state, "lpod", "suspend")
}

// StatePath is the state file of the application app in dir.
func StatePath(dir, app string) string {
	return filepath.Join(dir, app+".json")
}

// LoadState reads the state at path. There's none before suspend's first
// run, which is an empty State.
func LoadState(path string) (State, error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return State{Paused: []string{}}, nil
	} else if err != nil {
		return State{}, err
	}

	var state State
	if err := json.Unmarshal(content, &state); err != nil {
		return State{}, err
	}

	if state.Paused == nil {
		state.Paused = []string{}
	}

	return state, nil
}

// Save writes the state to path, through a file that replaces it.
func (s State) Save(path string) error {
	content, err := json.Marshal(s)
	if err != nil {
		return err
	}

	return atomicfile.Write(path, string(content)+"\n")
}

// Record keeps decision, made at now, and what it changed: the containers
// it paused, or that none is paused once it woke them.
func (s State) Record(decision Decision, now time.Time) State {
	s.Last, s.LastAt = &decision, now

	switch decision.Action {
	case Pause:
		s.Paused, s.PausedAt = append([]string{}, decision.Containers...), now
	case Wake:
		s.Paused, s.PausedAt = []string{}, time.Time{}
	}

	return s
}

// Clear forgets what suspend paused, for "lpod APP down", "APP remove" and
// "suspend disable", so a later visit doesn't start what the user stopped.
func Clear(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	return nil
}
