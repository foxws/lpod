package settings

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/systemd"
)

// setMachine is a user's machine in a temporary home, whose systemctl,
// loginctl and systemd-analyze calls are recorded. systemd-analyze takes
// "daily" and "Mon..Fri 04:00" only.
func setMachine(t *testing.T, calls *[]string) Machine {
	t.Helper()

	home := t.TempDir()
	getenv := func(name string) string {
		if name == "HOME" {
			return home
		}

		return ""
	}

	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")

		if name == "systemd-analyze" {
			if value := args[len(args)-1]; value != "daily" && value != "Mon..Fri 04:00" {
				return nil, errors.New("systemd-analyze calendar: Failed to parse")
			}

			return nil, nil
		}

		*calls = append(*calls, call)

		return nil, nil
	}

	return Machine{
		Systemd:  systemd.New(false, run),
		Getenv:   getenv,
		Username: func() (string, error) { return "blue", nil },
	}
}

func on() *bool  { v := true; return &v }
func off() *bool { v := false; return &v }

func TestSetWritesTheScheduleAndRestartsARunningTimer(t *testing.T) {
	var calls []string
	m := setMachine(t, &calls)

	if err := Set(context.Background(), m, Options{Schedule: "Mon..Fri 04:00"}, "/usr/bin/podman"); err != nil {
		t.Fatal(err)
	}

	content, err := os.ReadFile(ScheduleDropin(false, m.Getenv))
	if err != nil || string(content) != "[Timer]\nOnCalendar=\nOnCalendar=Mon..Fri 04:00\n" {
		t.Errorf("wrote %q, %v", content, err)
	}

	want := "systemctl --user daemon-reload\nsystemctl --user try-restart -- podman-auto-update.timer"
	if strings.Join(calls, "\n") != want {
		t.Errorf("ran\n%s", strings.Join(calls, "\n"))
	}
}

func TestSetRefusesABadScheduleBeforeChangingAnything(t *testing.T) {
	for _, schedule := range []string{"every tuesday", "-1", "daily\nExecStart=/bin/sh", "%H"} {
		var calls []string
		m := setMachine(t, &calls)

		err := Set(context.Background(), m, Options{Schedule: schedule, AutoUpdate: on(), Rollback: off()}, "/usr/bin/podman")
		if err != errSchedule {
			t.Errorf("%q: got %v", schedule, err)
		}

		if _, err := os.Stat(RollbackDropin(false, m.Getenv)); err == nil || len(calls) != 0 {
			t.Errorf("%q: changed something: %q", schedule, calls)
		}
	}
}

func TestSetRollback(t *testing.T) {
	var calls []string
	m := setMachine(t, &calls)

	if err := Set(context.Background(), m, Options{Rollback: off()}, "/usr/bin/podman"); err != nil {
		t.Fatal(err)
	}

	content, _ := os.ReadFile(RollbackDropin(false, m.Getenv))
	if string(content) != "[Service]\nExecStart=\nExecStart=/usr/bin/podman auto-update --rollback=false\n" {
		t.Errorf("wrote %q", content)
	}

	if err := Set(context.Background(), m, Options{Rollback: on()}, "/usr/bin/podman"); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(RollbackDropin(false, m.Getenv)); err == nil {
		t.Error("kept the drop-in")
	}

	// Rolling back when it already does changes nothing...
	calls = nil
	if err := Set(context.Background(), m, Options{Rollback: on()}, "/usr/bin/podman"); err != nil || len(calls) != 0 {
		t.Errorf("got %v after %q", err, calls)
	}

	if err := Set(context.Background(), m, Options{Rollback: off()}, "podman"); err == nil {
		t.Error("took a podman that isn't an absolute path")
	}
}

func TestSetTurnsTheTimerOnAndOff(t *testing.T) {
	var calls []string
	m := setMachine(t, &calls)

	_ = Set(context.Background(), m, Options{AutoUpdate: on(), Schedule: "daily"}, "/usr/bin/podman")
	_ = Set(context.Background(), m, Options{AutoUpdate: off(), Schedule: "daily"}, "/usr/bin/podman")

	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now -- podman-auto-update.timer",
		"systemctl --user try-restart -- podman-auto-update.timer",
		"systemctl --user daemon-reload",
		"systemctl --user disable --now -- podman-auto-update.timer",
	}

	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(calls, "\n"))
	}
}

func TestSetLingerOnlyForAUser(t *testing.T) {
	var calls []string
	m := setMachine(t, &calls)

	_ = Set(context.Background(), m, Options{Linger: on()}, "")

	m.Rootful = true
	_ = Set(context.Background(), m, Options{Linger: off()}, "")

	if strings.Join(calls, "\n") != "loginctl enable-linger -- blue" {
		t.Errorf("ran %q", calls)
	}
}

func TestOnOff(t *testing.T) {
	if v, err := OnOff("--rollback", "on"); err != nil || !*v {
		t.Errorf("got %v, %v", v, err)
	}

	if v, err := OnOff("--rollback", "off"); err != nil || *v {
		t.Errorf("got %v, %v", v, err)
	}

	if _, err := OnOff("--rollback", "yes"); err == nil || err.Error() != "--rollback takes on or off." {
		t.Errorf("got %v", err)
	}
}
