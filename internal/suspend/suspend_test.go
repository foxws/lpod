package suspend

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var now = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

// quiet is an application that started an hour ago, last visited 20
// minutes ago, with a quiet time of 15 minutes and both workers running.
func quiet() Host {
	return Host{
		Now:        now,
		MainActive: true,
		MainSince:  now.Add(-time.Hour),
		Running:    []string{"shop-horizon", "shop-vite"},
		LastVisit:  now.Add(-20 * time.Minute),
		After:      15 * time.Minute,
	}
}

func TestDecide(t *testing.T) {
	yes, no := true, false

	cases := []struct {
		name   string
		change func(*Host)
		want   Decision
	}{
		{"quiet, without an idle command", func(*Host) {}, Decision{Pause, []string{"shop-horizon", "shop-vite"}, "no visit for 15m0s", time.Time{}}},
		{"the application isn't running", func(h *Host) { h.MainActive = false }, Decision{Keep, []string{}, "the application isn't running", time.Time{}}},
		{"paused, and a visit since", func(h *Host) {
			h.Paused, h.PausedAt, h.LastVisit = []string{"shop-horizon"}, now.Add(-10*time.Minute), now.Add(-time.Minute)
		},
			Decision{Wake, []string{"shop-horizon"}, "a visit since they were paused", time.Time{}}},
		{"paused, and no visit since", func(h *Host) {
			h.Paused, h.PausedAt, h.PausedInvocation, h.MainInvocation = []string{"shop-horizon"}, now.Add(-10*time.Minute), "a1", "a1"
		}, Decision{Keep, []string{}, "still quiet", time.Time{}}},
		{"paused, and the application restarted since", func(h *Host) {
			h.Paused, h.PausedAt, h.PausedInvocation, h.MainInvocation = []string{"shop-horizon"}, now.Add(-10*time.Minute), "a1", "b2"
		}, Decision{Wake, []string{"shop-horizon"}, "the application restarted since they were paused", time.Time{}}},
		{"paused, without the InvocationID then", func(h *Host) {
			h.Paused, h.PausedAt, h.MainInvocation = []string{"shop-horizon"}, now.Add(-10*time.Minute), "b2"
		}, Decision{Keep, []string{}, "still quiet", time.Time{}}},
		{"none of the containers runs", func(h *Host) { h.Running = nil }, Decision{Keep, []string{}, "none of the containers runs", time.Time{}}},
		{"a visit a while ago, but less than After", func(h *Host) { h.LastVisit = now.Add(-5 * time.Minute) }, Decision{Keep, []string{}, "a visit 5m0s ago", time.Time{}}},
		{"started less than After ago, without a visit", func(h *Host) { h.MainSince, h.LastVisit = now.Add(-2*time.Minute), time.Time{} },
			Decision{Keep, []string{}, "started 2m0s ago", time.Time{}}},
		{"started after the last visit", func(h *Host) { h.MainSince, h.LastVisit = now.Add(-30*time.Second), now.Add(-time.Hour) },
			Decision{Keep, []string{}, "started 30s ago", time.Time{}}},
		{"quiet, with an idle command that hasn't answered", func(h *Host) { h.HasIdleCommand = true },
			Decision{CheckIdle, []string{}, "quiet, so the idle command says whether there's work left", time.Time{}}},
		{"quiet, and the idle command says there's work", func(h *Host) { h.HasIdleCommand, h.Idle, h.IdleReason = true, &no, "queue: 3 jobs on default" },
			Decision{Keep, []string{}, "work in progress: queue: 3 jobs on default", time.Time{}}},
		{"quiet, and the idle command says there's none", func(h *Host) { h.HasIdleCommand, h.Idle = true, &yes },
			Decision{Pause, []string{"shop-horizon", "shop-vite"}, "no visit for 15m0s", time.Time{}}},
		{"only the containers that run pause", func(h *Host) { h.Running = []string{"shop-vite"} }, Decision{Pause, []string{"shop-vite"}, "no visit for 15m0s", time.Time{}}},
	}

	for _, c := range cases {
		h := quiet()
		c.change(&h)

		got := Decide(h)
		if got.Action != c.want.Action || strings.Join(got.Containers, " ") != strings.Join(c.want.Containers, " ") || got.Reason != c.want.Reason {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestStateRecordsWhatItPausedAndForgetsItOnWake(t *testing.T) {
	path, _ := StatePath(t.TempDir(), "shop")

	state, err := LoadState(path, "a1b2")
	if err != nil || len(state.Paused) != 0 {
		t.Fatalf("got %+v, %v before the first run", state, err)
	}

	state = state.Record(Decision{Pause, []string{"shop-horizon"}, "no visit for 15m0s", time.Time{}}, now, "a1")
	if err := state.Save(path); err != nil {
		t.Fatal(err)
	}

	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("wrote it as %v, %v", info.Mode(), err)
	}

	loaded, err := LoadState(path, "a1b2")
	if err != nil || loaded.ID != "a1b2" || loaded.PausedInvocation != "a1" || strings.Join(loaded.Paused, " ") != "shop-horizon" || !loaded.PausedAt.Equal(now) || loaded.Last.Action != Pause {
		t.Errorf("got %+v, %v", loaded, err)
	}

	// Keeping changes only the last decision...
	kept := loaded.Record(Decision{Keep, []string{}, "still quiet", time.Time{}}, now.Add(time.Minute), "a1")
	if strings.Join(kept.Paused, " ") != "shop-horizon" || kept.PausedInvocation != "a1" || kept.Last.Reason != "still quiet" {
		t.Errorf("got %+v", kept)
	}

	woken := kept.Record(Decision{Wake, []string{"shop-horizon"}, "a visit", time.Time{}}, now.Add(2*time.Minute), "a1")
	if len(woken.Paused) != 0 || !woken.PausedAt.IsZero() || woken.PausedInvocation != "" {
		t.Errorf("got %+v", woken)
	}

	if err := Clear(path); err != nil {
		t.Fatal(err)
	}

	if cleared, _ := LoadState(path, "a1b2"); len(cleared.Paused) != 0 || cleared.Last != nil {
		t.Errorf("got %+v after clearing", cleared)
	}

	if err := Clear(path); err != nil {
		t.Errorf("clearing twice: %v", err)
	}
}

func TestStateOfOtherSettingsIsIgnored(t *testing.T) {
	path, _ := StatePath(t.TempDir(), "shop")

	old := State{ID: "0ld"}.Record(Decision{Pause, []string{"shop-horizon"}, "no visit", time.Time{}}, now, "a1")
	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}

	// The application was removed without lpod, installed again, and
	// suspend enabled with new settings...
	state, err := LoadState(path, "n3w")
	if err != nil || state.ID != "n3w" || len(state.Paused) != 0 || state.Last != nil {
		t.Errorf("got %+v, %v, want an empty state", state, err)
	}

	if state, _ := LoadState(path, ""); len(state.Paused) != 0 {
		t.Errorf("got %+v without an ID", state)
	}
}

func TestStateDir(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/elsewhere")

	if got := StateDir(false, "/home/blue"); got != "/home/blue/.local/state/lpod/suspend" {
		t.Errorf("got %s", got)
	}

	if got := StateDir(true, "/home/blue"); got != "/var/lib/lpod/suspend" {
		t.Errorf("got %s as root", got)
	}

	if got, err := StatePath("/s", "shop"); err != nil || got != filepath.Join("/s", "shop.json") {
		t.Errorf("got %s, %v", got, err)
	}

	for _, app := range []string{"../shop", "a/b", "", ".hidden", "--all"} {
		if _, err := StatePath("/s", app); err == nil {
			t.Errorf("StatePath(%q) took it", app)
		}
	}
}

func TestNewID(t *testing.T) {
	a, errA := NewID()
	b, errB := NewID()

	if errA != nil || errB != nil || len(a) != 32 || a == b {
		t.Errorf("got %q and %q, %v, %v", a, b, errA, errB)
	}
}

func TestParseDuration(t *testing.T) {
	for s, want := range map[string]time.Duration{"15min": 15 * time.Minute, "1h 30min": 90 * time.Minute, "90s": 90 * time.Second, "2d": 48 * time.Hour, "1m": time.Minute} {
		if got, err := ParseDuration(s); err != nil || got != want {
			t.Errorf("ParseDuration(%q) = %v, %v", s, got, err)
		}
	}

	for _, s := range []string{"", "30s", "31d", "15", "15 min", "-5min", "1h; rm", "a b c d e"} {
		if _, err := ParseDuration(s); err == nil {
			t.Errorf("ParseDuration(%q) took it", s)
		}
	}
}

func TestCheck(t *testing.T) {
	containers := []string{"shop", "shop-db", "shop-horizon", "shop-vite"}
	good := func() Settings {
		return Settings{Containers: []string{"shop-horizon", "shop-vite"}, After: "15min", IdleCommand: &IdleCommand{Container: "shop-horizon", Command: "php artisan podman:idle"}, Visits: "/home/blue/.local/share/pods-proxy/visits/shop.log"}
	}

	if err := good().Check(containers, "shop"); err != nil {
		t.Fatal(err)
	}

	for want, change := range map[string]func(*Settings){
		"containers names the containers that may pause": func(s *Settings) { s.Containers = nil },
		"ghost isn't a container Quadlet":                func(s *Settings) { s.Containers = []string{"ghost"} },
		"--all isn't a container Quadlet":                func(s *Settings) { s.Containers = []string{"--all"} },
		"shop is the application's main container":       func(s *Settings) { s.Containers = []string{"shop"} },
		"shop-vite is in containers twice":               func(s *Settings) { s.Containers = []string{"shop-vite", "shop-vite"} },
		"after is a time span":                           func(s *Settings) { s.After = "soon" },
		"ghost, the idle command's container":            func(s *Settings) { s.IdleCommand.Container = "ghost" },
		"The idle command is one line":                   func(s *Settings) { s.IdleCommand.Command = "true\nrm -rf /" },
		"visits is the absolute path":                    func(s *Settings) { s.Visits = "visits/shop.log" },
	} {
		s := good()
		change(&s)

		if err := s.Check(containers, "shop"); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}

	// Without an idle command, quiet only means no visits...
	s := good()
	s.IdleCommand = nil

	if err := s.Check(containers, "shop"); err != nil {
		t.Error(err)
	}
}

func TestCheckRequired(t *testing.T) {
	s := Settings{Containers: []string{"shop-horizon", "shop-db"}}

	if err := s.CheckRequired(map[string]string{"shop-db": "the application's main unit"}); err == nil || !strings.HasPrefix(err.Error(), "shop-db is a container the application's main unit needs") {
		t.Errorf("got %v", err)
	}

	if err := s.CheckRequired(map[string]string{"shop-db": "shop-web"}); err == nil || !strings.HasPrefix(err.Error(), "shop-db is a container shop-web needs") {
		t.Errorf("got %v for a pod's container", err)
	}

	if err := s.CheckRequired(nil); err != nil {
		t.Error(err)
	}
}

func TestDecideKeepsWhatGotStuck(t *testing.T) {
	h := Host{MainActive: true, Running: []string{"shop-horizon"}, After: time.Minute, Now: time.Unix(1795010000, 0), Stuck: "pausing shop-horizon stopped the application"}

	if decision := Decide(h); decision.Action != Keep || decision.Reason != h.Stuck {
		t.Errorf("decision %+v", decision)
	}
}
