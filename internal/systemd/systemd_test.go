package systemd

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// recorder returns a Run that records its call and prints out.
func recorder(call *string, out string) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		*call = strings.Join(append([]string{name}, args...), " ")

		return []byte(out), nil
	}
}

func TestNewPicksTheScope(t *testing.T) {
	if got := New(false, nil).Systemctl; strings.Join(got, " ") != "systemctl --user" {
		t.Errorf("got %q for a user, want systemctl --user", got)
	}

	if got := New(true, nil).Systemctl; strings.Join(got, " ") != "systemctl" {
		t.Errorf("got %q for root, want systemctl", got)
	}
}

func TestShow(t *testing.T) {
	var call string
	client := New(false, recorder(&call, "Id=a.service\nActiveState=active\n\nId=b.timer\nActiveState=inactive\nNextElapseUSecRealtime=@1795003600\n"))

	units, err := client.Show(context.Background(), []string{"a.service", "b.timer"}, "ActiveState", "NextElapseUSecRealtime")
	if err != nil {
		t.Fatal(err)
	}

	if call != "systemctl --user show --property=Id,ActiveState,NextElapseUSecRealtime --timestamp=unix -- a.service b.timer" {
		t.Errorf("ran %q", call)
	}

	if len(units) != 2 || units[0]["ActiveState"] != "active" || ByID(units, "b.timer")["NextElapseUSecRealtime"] != "@1795003600" {
		t.Errorf("got %v", units)
	}

	if ByID(units, "c.service") != nil {
		t.Error("found a unit systemctl didn't print")
	}
}

func TestShowPassesUnitsAfterDashes(t *testing.T) {
	var call string
	client := New(false, recorder(&call, ""))

	if _, err := client.Show(context.Background(), []string{"--host=evil.service"}); err != nil {
		t.Fatal(err)
	}

	if !strings.HasSuffix(call, " -- --host=evil.service") {
		t.Errorf("ran %q, want the unit after --", call)
	}
}

func TestShowRunsNothingForNoUnits(t *testing.T) {
	client := New(false, func(context.Context, string, ...string) ([]byte, error) {
		t.Error("ran systemctl")

		return nil, nil
	})

	if units, err := client.Show(context.Background(), nil); units != nil || err != nil {
		t.Errorf("got %v and %v", units, err)
	}
}

func TestShowKeepsAnEqualsSignInAValue(t *testing.T) {
	units := parseShow("Id=a.timer\nTimersCalendar={ OnCalendar=*-*-* 03:00:00 ; next_elapse=@1 }\n")

	if got := units[0]["TimersCalendar"]; got != "{ OnCalendar=*-*-* 03:00:00 ; next_elapse=@1 }" {
		t.Errorf("got %q", got)
	}
}

func TestTimestamp(t *testing.T) {
	if got := Timestamp("@1795003600"); !got.Equal(time.Unix(1795003600, 0)) || got.Location() != time.UTC {
		t.Errorf("got %v", got)
	}

	for _, none := range []string{"", "n/a", "0", "@0", "soon"} {
		if got := Timestamp(none); !got.IsZero() {
			t.Errorf("Timestamp(%q) = %v, want none", none, got)
		}
	}
}

func TestLinger(t *testing.T) {
	var call string

	for out, want := range map[string]bool{"yes\n": true, "no\n": false} {
		got, err := New(false, recorder(&call, out)).Linger(context.Background(), "blue")
		if err != nil || got != want {
			t.Errorf("%q: got %v and %v, want %v", out, got, err, want)
		}
	}

	if call != "loginctl show-user --property=Linger --value -- blue" {
		t.Errorf("ran %q", call)
	}

	if _, err := New(false, recorder(&call, "")).Linger(context.Background(), "blue"); !errors.Is(err, ErrUnknown) {
		t.Errorf("got %v, want ErrUnknown", err)
	}
}

func TestUnitDir(t *testing.T) {
	env := map[string]string{"HOME": "/home/blue"}
	getenv := func(name string) string { return env[name] }

	if got := UnitDir(true, getenv); got != "/etc/systemd/system" {
		t.Errorf("got %s as root", got)
	}

	if got := UnitDir(false, getenv); got != "/home/blue/.config/systemd/user" {
		t.Errorf("got %s", got)
	}

	env["XDG_CONFIG_HOME"] = "/srv/config"
	if got := UnitDir(false, getenv); got != "/srv/config/systemd/user" {
		t.Errorf("got %s with XDG_CONFIG_HOME", got)
	}
}

func TestAct(t *testing.T) {
	var call string
	client := New(false, func(_ context.Context, name string, args ...string) ([]byte, error) {
		call = strings.Join(append([]string{name}, args...), " ")

		return nil, nil
	})

	if err := client.Act(context.Background(), "stop", false, "demo-app.service", "--host=evil.service"); err != nil || call != "systemctl --user --no-block stop -- demo-app.service --host=evil.service" {
		t.Errorf("ran %q, %v", call, err)
	}

	if err := client.Act(context.Background(), "start", true, "demo-app.service"); err != nil || call != "systemctl --user start -- demo-app.service" {
		t.Errorf("ran %q, %v", call, err)
	}

	if err := client.Kill(context.Background(), "SIGKILL", "a.service", "b.service"); err != nil || call != "systemctl --user kill --signal=SIGKILL -- a.service b.service" {
		t.Errorf("ran %q, %v", call, err)
	}

	if err := client.ResetFailed(context.Background(), "a.service"); err != nil || call != "systemctl --user reset-failed -- a.service" {
		t.Errorf("ran %q, %v", call, err)
	}
}

func TestRunTransient(t *testing.T) {
	var call string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		call = strings.Join(append([]string{name}, args...), " ")

		return nil, nil
	}

	_ = New(false, run).RunTransient(context.Background(), "lpod-redeploy-demo", "/usr/local/bin/lpod", "demo", "redeploy", "--json")
	if call != "systemd-run --quiet --collect --no-block --user --unit lpod-redeploy-demo -- /usr/local/bin/lpod demo redeploy --json" {
		t.Errorf("ran %q", call)
	}

	_ = New(true, run).RunTransient(context.Background(), "lpod-redeploy-demo", "/usr/local/bin/lpod")
	if call != "systemd-run --quiet --collect --no-block --unit lpod-redeploy-demo -- /usr/local/bin/lpod" {
		t.Errorf("ran %q as root", call)
	}
}

func TestActive(t *testing.T) {
	units := []Unit{{"Id": "a.service", "ActiveState": "active"}, {"Id": "b.service", "ActiveState": "reloading"}, {"Id": "c.service", "ActiveState": "activating"}}

	if !Active(units, "a.service") || !Active(units, "b.service") || Active(units, "c.service") || Active(units, "d.service") {
		t.Error("got the wrong states")
	}
}

func TestEscape(t *testing.T) {
	for in, want := range map[string]string{
		"demo":       "demo",
		"pods-dev":   `pods\x2ddev`,
		"shop@2":     `shop\x402`,
		"a.b_c:d":    "a.b_c:d",
		".hidden":    `\x2ehidden`,
		"dir/name":   "dir-name",
		"with space": `with\x20space`,
	} {
		if got := Escape(in); got != want {
			t.Errorf("Escape(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUnitFileCommands(t *testing.T) {
	var calls []string
	client := New(false, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(append([]string{name}, args...), " "))

		return nil, nil
	})

	ctx := context.Background()
	_ = client.DaemonReload(ctx)
	_ = client.EnableNow(ctx, "podman-auto-update.timer")
	_ = client.DisableNow(ctx, "podman-auto-update.timer")
	_ = client.TryRestart(ctx, "podman-auto-update.timer")
	_ = client.SetLinger(ctx, "blue", true)
	_ = client.SetLinger(ctx, "blue", false)

	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable --now -- podman-auto-update.timer",
		"systemctl --user disable --now -- podman-auto-update.timer",
		"systemctl --user try-restart -- podman-auto-update.timer",
		"loginctl enable-linger -- blue",
		"loginctl disable-linger -- blue",
	}

	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran\n%s", strings.Join(calls, "\n"))
	}
}

func TestActNamesTheUnitsADependencyFailedFor(t *testing.T) {
	shown := map[string]string{
		"demo-horizon.service":      "Id=demo-horizon.service\nActiveState=inactive\nResult=success\nRequires=demo-build.service demo-db-volume.service\n",
		"demo-build.service":        "Id=demo-build.service\nActiveState=failed\nResult=exit-code\nRequires=demo-cache-volume.service\n",
		"demo-db-volume.service":    "Id=demo-db-volume.service\nActiveState=active\nResult=success\n",
		"demo-cache-volume.service": "Id=demo-cache-volume.service\nActiveState=failed\nResult=timeout\n",
	}

	var calls []string

	client := New(false, func(_ context.Context, _ string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))

		if args[1] == "start" {
			return nil, errors.New("systemctl --user: A dependency job for demo-horizon.service failed. See 'journalctl -xe' for details.")
		}

		var out []string
		for _, unit := range args[slices.Index(args, "--")+1:] {
			out = append(out, shown[unit])
		}

		return []byte(strings.Join(out, "\n")), nil
	})

	err := client.Act(context.Background(), "start", true, "demo-horizon.service")
	want := "systemctl --user: A dependency job for demo-horizon.service failed. See 'journalctl -xe' for details. The units it needs that failed: demo-build.service (exit-code), demo-cache-volume.service (timeout)"

	if err == nil || err.Error() != want {
		t.Errorf("got %v", err)
	}

	if len(calls) != 4 || calls[1] != "--user show --property=Id,ActiveState,Result,Requires,Requisite,BindsTo --timestamp=unix -- demo-horizon.service" {
		t.Errorf("calls: %q", calls)
	}
}

func TestActKeepsOtherErrors(t *testing.T) {
	calls := 0
	client := New(false, func(context.Context, string, ...string) ([]byte, error) {
		calls++

		return nil, errors.New("systemctl --user: Unit demo.service not found.")
	})

	if err := client.Act(context.Background(), "start", true, "demo.service"); err == nil || calls != 1 {
		t.Errorf("got %v after %d call(s)", err, calls)
	}
}
