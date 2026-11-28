package timers

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// setHost is a user's unit directory and Quadlets, whose systemctl calls
// are recorded, and whose systemd-analyze takes "daily", "*:0/15", "5min"
// and "1h" only.
type setHost struct {
	dir, quadlets string
	calls         []string
}

func newSetHost(t *testing.T) *setHost {
	t.Helper()

	return &setHost{dir: t.TempDir(), quadlets: t.TempDir()}
}

func (h *setHost) machine() Machine {
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		if name == "systemd-analyze" {
			switch args[len(args)-1] {
			case "daily", "*:0/15", "5min", "1h":
				return nil, nil
			}

			return nil, errors.New("systemd-analyze: Failed to parse")
		}

		h.calls = append(h.calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	}

	return Machine{Systemd: systemd.New(false, run), Dir: h.dir}
}

func (h *setHost) demo() []podman.Quadlet {
	return []podman.Quadlet{
		{Name: "demo-app.container", UnitName: "demo-app.service", Path: filepath.Join(h.quadlets, "demo-app.container"), App: "demo"},
		{Name: "demo-valkey.container", UnitName: "demo-valkey.service", Path: filepath.Join(h.quadlets, "demo-valkey.container"), App: "demo"},
		{Name: "glance.container", UnitName: "glance.service", Path: filepath.Join(h.quadlets, "glance.container")},
	}
}

const twoTimers = `{"timers": [
	{"name": "backup", "container": "demo-app", "on_calendar": ["daily"], "persistent": true, "randomized_delay_sec": "5min", "timeout_start_sec": "1h"},
	{"name": "warm", "container": "demo-valkey", "on_calendar": "*:0/15"}
]}`

func TestSetWritesTheTimersAndTheirDropins(t *testing.T) {
	h := newSetHost(t)

	if err := h.machine().Set(context.Background(), "demo", h.demo(), strings.NewReader(twoTimers)); err != nil {
		t.Fatal(err)
	}

	backup, _ := os.ReadFile(filepath.Join(h.dir, "demo-backup.timer"))
	want := `# Written by "lpod demo timers set". See "Timers" in lpod's docs/commands.md.
# lpod-timer: {"app":"demo","name":"backup","container":"demo-app","service":"demo-app.service","on_calendar":["daily"],"persistent":true,"randomized_delay_sec":"5min","timeout_start_sec":"1h"}
[Unit]
Description=demo backup timer

[Timer]
Unit=demo-app.service
OnCalendar=daily
Persistent=true
RandomizedDelaySec=5min

[Install]
WantedBy=timers.target
`
	if string(backup) != want {
		t.Errorf("wrote\n%s", backup)
	}

	if dropin, _ := os.ReadFile(filepath.Join(h.quadlets, "demo-app.container.d", "lpod-timer.conf")); !strings.HasSuffix(string(dropin), "[Service]\nTimeoutStartSec=1h\n") {
		t.Errorf("wrote the drop-in %q", dropin)
	}

	if _, err := os.Stat(filepath.Join(h.quadlets, "demo-valkey.container.d")); err == nil {
		t.Error("wrote a drop-in without a timeout")
	}

	wantCalls := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable -- demo-backup.timer demo-warm.timer",
		"systemctl --user restart -- demo-backup.timer demo-warm.timer",
	}
	if strings.Join(h.calls, "\n") != strings.Join(wantCalls, "\n") {
		t.Errorf("ran\n%s", strings.Join(h.calls, "\n"))
	}
}

func TestSetReplacesAndRemoveRemoves(t *testing.T) {
	h := newSetHost(t)
	m := h.machine()

	_ = m.Set(context.Background(), "demo", h.demo(), strings.NewReader(twoTimers))
	h.calls = nil

	if err := m.Set(context.Background(), "demo", h.demo(), strings.NewReader(`{"timers": [{"name": "warm", "container": "demo-valkey", "on_calendar": "daily"}]}`)); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(filepath.Join(h.dir, "demo-backup.timer")); err == nil {
		t.Error("kept demo-backup.timer")
	}

	if _, err := os.Stat(filepath.Join(h.quadlets, "demo-app.container.d")); err == nil {
		t.Error("kept the drop-in's directory")
	}

	if h.calls[0] != "systemctl --user disable --now -- demo-backup.timer" {
		t.Errorf("ran %q first", h.calls[0])
	}

	if err := m.Remove(context.Background(), "demo", h.demo()); err != nil {
		t.Fatal(err)
	}

	if stored, _ := Read(h.dir, "demo"); len(stored) != 0 {
		t.Errorf("kept %+v", stored)
	}

	h.calls = nil
	if err := m.Set(context.Background(), "demo", h.demo(), strings.NewReader(`{"timers": []}`)); err != nil || strings.Join(h.calls, " ") != "systemctl --user daemon-reload" {
		t.Errorf("got %v after %q", err, h.calls)
	}
}

func TestSetRefusesAndChangesNothing(t *testing.T) {
	for document, want := range map[string]string{
		`not json`:       `Pass {"timers": [{"name": ..., "container": ..., "on_calendar": ...}]} on stdin.`,
		`{"timers": {}}`: "timers must be a list.",
		`{"timers": [{"name": "Backup", "container": "demo-app", "on_calendar": "daily"}]}`:                                                               `Invalid timer: name, container and on_calendar are needed, got {"name":"Backup","container":"demo-app","on_calendar":"daily"}.`,
		`{"timers": [{"name": "backup", "container": "demo-app"}]}`:                                                                                       `Invalid timer: name, container and on_calendar are needed, got {"name":"backup","container":"demo-app"}.`,
		`{"timers": [{"name": "backup", "container": "demo-app", "on_calendar": "daily\nExecStart=/bin/sh"}]}`:                                            `Invalid timer: name, container and on_calendar are needed, got {"name":"backup","container":"demo-app","on_calendar":"daily\nExecStart=/bin/sh"}.`,
		`{"timers": [{"name": "backup", "container": "demo-app", "on_calendar": "daily", "persistent": "yes"}]}`:                                          `Invalid timer: name, container and on_calendar are needed, got {"name":"backup","container":"demo-app","on_calendar":"daily","persistent":"yes"}.`,
		`{"timers": [{"name": "backup", "container": "demo-app", "on_calendar": "daily", "timeout_start_sec": "1h; x"}]}`:                                 `Invalid timer: name, container and on_calendar are needed, got {"name":"backup","container":"demo-app","on_calendar":"daily","timeout_start_sec":"1h; x"}.`,
		`{"timers": [{"name": "backup", "container": "glance", "on_calendar": "daily"}]}`:                                                                 "glance isn't a container Quadlet of demo.",
		`{"timers": [{"name": "a", "container": "demo-app", "on_calendar": "daily"}, {"name": "a", "container": "demo-valkey", "on_calendar": "daily"}]}`: "Each name can only have one timer.",
		`{"timers": [{"name": "a", "container": "demo-app", "on_calendar": "daily"}, {"name": "b", "container": "demo-app", "on_calendar": "daily"}]}`:    "Each container can only have one timer. Give it more than one on_calendar instead.",
		`{"timers": [{"name": "idle", "container": "demo-app", "on_calendar": "daily"}]}`:                                                                 "idle is taken by the idle check of on-demand.",
		`{"timers": [{"name": "backup", "container": "demo-app", "on_calendar": "every tuesday"}]}`:                                                       "every tuesday isn't a systemd calendar event (see systemd.time(7)).",
		`{"timers": [{"name": "backup", "container": "demo-app", "on_calendar": "-h"}]}`:                                                                  "-h isn't a systemd calendar event (see systemd.time(7)).",
		`{"timers": [{"name": "backup", "container": "demo-app", "on_calendar": "daily", "randomized_delay_sec": "5parsecs"}]}`:                           "5parsecs isn't a systemd time span (see systemd.time(7)).",
		`{"timers": [{"name": "nightly", "container": "demo-app", "on_calendar": "daily"}]}`:                                                              "demo-nightly.timer is already there, and lpod timers didn't write it.",
	} {
		h := newSetHost(t)

		if err := os.WriteFile(filepath.Join(h.dir, "demo-nightly.timer"), []byte("[Timer]\nOnCalendar=daily\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := h.machine().Set(context.Background(), "demo", h.demo(), strings.NewReader(document)); err == nil || err.Error() != want {
			t.Errorf("%s:\ngot  %v\nwant %s", document, err, want)
		}

		if len(h.calls) != 0 {
			t.Errorf("%s: ran %q", document, h.calls)
		}
	}
}

func TestSetTakesAtMostTwentyTimers(t *testing.T) {
	h := newSetHost(t)

	var timers []string
	for i := range 21 {
		timers = append(timers, `{"name": "t`+string(rune('a'+i))+`", "container": "demo-app", "on_calendar": "daily"}`)
	}

	if err := h.machine().Set(context.Background(), "demo", h.demo(), strings.NewReader(`{"timers": [`+strings.Join(timers, ",")+`]}`)); err == nil || err.Error() != "At most 20 timers." {
		t.Errorf("got %v", err)
	}
}

func TestRun(t *testing.T) {
	h := newSetHost(t)
	m := h.machine()
	_ = m.Set(context.Background(), "demo", h.demo(), strings.NewReader(twoTimers))
	h.calls = nil

	if err := m.Run(context.Background(), "demo", "backup"); err != nil || strings.Join(h.calls, "\n") != "systemctl --user --no-block start -- demo-app.service" {
		t.Errorf("got %v after %q", err, h.calls)
	}

	for _, name := range []string{"ghost", ""} {
		if err := m.Run(context.Background(), "demo", name); err == nil || err.Error() != "demo has no timer named "+name+"." {
			t.Errorf("%q: got %v", name, err)
		}
	}
}
