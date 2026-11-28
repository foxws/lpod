package timers

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/systemd"
)

func writeTimer(t *testing.T, dir, name, content string) {
	t.Helper()

	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReadKeepsOnlyTheApplicationsOwnTimers(t *testing.T) {
	dir := t.TempDir()
	writeTimer(t, dir, "demo-warm.timer", `# lpod-timer: {"app": "demo", "name": "warm", "container": "demo-valkey", "service": "demo-valkey.service", "on_calendar": ["*:0/15", "daily"]}`+"\n[Timer]\n")
	writeTimer(t, dir, "demo-backup.timer", "# Written by lpod.\n"+`# lpod-timer: {"app": "demo", "name": "backup", "container": "demo-app", "service": "demo-app.service", "on_calendar": "daily", "persistent": true}`+"\n")
	writeTimer(t, dir, "demo-x-other.timer", `# lpod-timer: {"app": "demo-x", "name": "other", "container": "demo-x", "service": "demo-x.service", "on_calendar": ["daily"]}`+"\n")
	writeTimer(t, dir, "demo-idle.timer", "[Timer]\nOnUnitActiveSec=1min\n")
	writeTimer(t, dir, "other-backup.timer", `# lpod-timer: {"app": "demo", "name": "elsewhere"}`+"\n")

	stored, err := Read(dir, "demo")
	if err != nil {
		t.Fatal(err)
	}

	if len(stored) != 2 || stored[0].Name != "backup" || stored[1].Name != "warm" {
		t.Fatalf("got %+v", stored)
	}

	if strings.Join(stored[0].OnCalendar, "|") != "daily" || strings.Join(stored[1].OnCalendar, "|") != "*:0/15|daily" {
		t.Errorf("got %q and %q", stored[0].OnCalendar, stored[1].OnCalendar)
	}
}

func TestReadRefusesSettingsItCantRead(t *testing.T) {
	dir := t.TempDir()
	writeTimer(t, dir, "demo-backup.timer", "# lpod-timer: {\"app\": \"demo\",\n")

	if _, err := Read(dir, "demo"); err == nil || !strings.Contains(err.Error(), "demo-backup.timer") {
		t.Errorf("got %v, want an error that names the timer", err)
	}
}

func TestReadWithoutTheDirectoryIsNoTimers(t *testing.T) {
	stored, err := Read(filepath.Join(t.TempDir(), "gone"), "demo")
	if err != nil || len(stored) != 0 {
		t.Errorf("got %v and %v", stored, err)
	}
}

func TestBuildAddsTheStateOfTheTimerAndItsService(t *testing.T) {
	yes := true
	delay := "30s"
	stored := []Stored{
		{App: "demo", Name: "backup", Container: "demo-app", Service: "demo-app.service", OnCalendar: calendar{"daily"}, Persistent: &yes, RandomizedDelaySec: &delay},
		{App: "demo", Name: "warm", Container: "demo-valkey", Service: "demo-valkey.service"},
		{App: "demo", Name: "never", Container: "demo-cron", Service: "demo-cron.service", OnCalendar: calendar{"yearly"}},
	}
	states := []systemd.Unit{
		{"Id": "demo-backup.timer", "ActiveState": "active", "NextElapseUSecRealtime": "@1795003600", "LastTriggerUSec": "@1794990000", "Result": "success"},
		{"Id": "demo-app.service", "ActiveState": "inactive", "Result": "exit-code"},
		{"Id": "demo-warm.timer", "ActiveState": "active", "LastTriggerUSec": "@1794990000"},
		{"Id": "demo-valkey.service", "ActiveState": "activating", "Result": "success"},
		{"Id": "demo-never.timer", "ActiveState": "inactive", "LastTriggerUSec": "n/a"},
		{"Id": "demo-cron.service", "ActiveState": "inactive", "Result": "success"},
	}

	var out bytes.Buffer
	if err := json.NewEncoder(&out).Encode(Build("demo", stored, states)); err != nil {
		t.Fatal(err)
	}

	want := `{"contract":1,"timers":[` +
		`{"name":"backup","unit":"demo-backup.timer","container":"demo-app","service":"demo-app.service","on_calendar":["daily"],"persistent":true,"randomized_delay_sec":"30s","timeout_start_sec":null,"enabled":true,"running":false,"next_run":"2026-11-18T12:06:40+00:00","last_run":"2026-11-18T08:20:00+00:00","last_result":"exit-code"},` +
		`{"name":"warm","unit":"demo-warm.timer","container":"demo-valkey","service":"demo-valkey.service","on_calendar":[],"persistent":null,"randomized_delay_sec":null,"timeout_start_sec":null,"enabled":true,"running":true,"next_run":null,"last_run":"2026-11-18T08:20:00+00:00","last_result":null},` +
		`{"name":"never","unit":"demo-never.timer","container":"demo-cron","service":"demo-cron.service","on_calendar":["yearly"],"persistent":null,"randomized_delay_sec":null,"timeout_start_sec":null,"enabled":false,"running":false,"next_run":null,"last_run":null,"last_result":null}]}` + "\n"

	if out.String() != want {
		t.Errorf("got  %s\nwant %s", out.String(), want)
	}
}
