package doctor

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// fakeInfo is a FileInfo of mode.
type fakeInfo struct{ mode os.FileMode }

func (f fakeInfo) Name() string       { return "x" }
func (f fakeInfo) Size() int64        { return 0 }
func (f fakeInfo) Mode() os.FileMode  { return f.mode }
func (f fakeInfo) ModTime() time.Time { return time.Time{} }
func (f fakeInfo) IsDir() bool        { return f.mode.IsDir() }
func (f fakeInfo) Sys() any           { return nil }

// healthy is a rootless host where every check is ok, which a test changes
// through answers, files and paths.
func healthy(answers map[string]string, files map[string]string, paths map[string]os.FileMode) Machine {
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")

		if out, ok := answers[call]; ok {
			if out == "FAIL" {
				return nil, errors.New(call + ": failed")
			}

			return []byte(out), nil
		}

		switch call {
		case "podman version --format {{.Client.Version}}":
			return []byte("6.2.0\n"), nil
		case "podman info --format json":
			return []byte(`{"store": {"graphDriverName": "overlay"}}`), nil
		case "podman quadlet list --format json":
			return []byte(`[{"Name": "glance.container", "UnitName": "glance.service"}, {"Name": "demo-app.container", "UnitName": "demo-app.service", "App": "demo"}]`), nil
		case "loginctl show-user --property=Linger --value -- blue":
			return []byte("yes\n"), nil
		}

		return nil, nil
	}

	base := map[string]string{
		"/sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/cgroup.controllers": "cpuset cpu io memory pids\n",
		"/etc/subuid": "blue:100000:65536\n",
		"/etc/subgid": "1000:100000:65536\n",
		"/proc/sys/net/ipv4/ip_unprivileged_port_start": "80\n",
	}
	for name, content := range files {
		base[name] = content
	}

	modes := map[string]os.FileMode{"/run/user/1000": os.ModeDir | 0o700, "/run/user/1000/bus": os.ModeSocket}
	for path, mode := range paths {
		modes[path] = mode
	}

	return Machine{
		Podman:   podman.Client{Binary: "podman", Run: run},
		Systemd:  systemd.New(false, run),
		UID:      1000,
		Username: "blue",
		Getenv: func(name string) string {
			if name == "XDG_RUNTIME_DIR" {
				return "/run/user/1000"
			}

			return ""
		},
		ReadFile: func(name string) ([]byte, error) {
			if content, ok := base[name]; ok && content != "MISSING" {
				return []byte(content), nil
			}

			return nil, fs.ErrNotExist
		},
		Stat: func(path string) (os.FileInfo, error) {
			if mode, ok := modes[path]; ok && mode != 0 {
				return fakeInfo{mode}, nil
			}

			return nil, fs.ErrNotExist
		},
		FileSystem: func(string) (int64, error) { return cgroup2Magic, nil },
		LookPath: func(name string) (string, error) {
			if name == "wget" {
				return "", errors.New("not found")
			}

			return "/usr/bin/" + name, nil
		},
		Owner: func(os.FileInfo) (int, bool) { return 1000, true },
	}
}

func statuses(report contract.Doctor) string {
	var out []string
	for _, check := range report.Checks {
		out = append(out, check.ID+"="+check.Status)
	}

	return strings.Join(out, " ")
}

func TestCheckOnAHealthyHost(t *testing.T) {
	report := Check(context.Background(), healthy(nil, nil, nil), "4.3.0")

	want := "podman=ok cgroups=ok storage=ok git=ok download=ok systemd=ok linger=ok runtime-dir=ok user-bus=ok cgroup-delegation=ok subids=ok ports=ok auto-update=ok failed-services=ok"
	if got := statuses(report); got != want || report.Failures != 0 || report.Warnings != 0 || report.Lpod != "4.3.0" {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	for _, check := range report.Checks {
		if check.Fix != "" {
			t.Errorf("%s is ok with a fix", check.ID)
		}
	}

	if report.Checks[0].Message != "Podman 6.2.0 with Quadlet" {
		t.Errorf("got %q", report.Checks[0].Message)
	}
}

func TestCheckFindsProblems(t *testing.T) {
	m := healthy(map[string]string{
		"podman info --format json":                                                      `{"store": {"graphDriverName": "vfs"}}`,
		"loginctl show-user --property=Linger --value -- blue":                           "no\n",
		"systemctl --user list-units --failed --plain --no-legend --type=service,socket": "glance.service loaded failed failed Glance\ndemo-ondemand.socket loaded failed failed x\ndemo-suspend-wake.service loaded failed failed w\napp-nvidia.service loaded failed failed y\npodman-auto-update.service loaded failed failed z\n",
	}, map[string]string{
		"/sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/cgroup.controllers": "cpu io\n",
		"/etc/subgid": "someone:100000:65536\n",
		"/proc/sys/net/ipv4/ip_unprivileged_port_start": "1024\n",
	}, map[string]os.FileMode{"/run/user/1000/bus": 0})
	m.FileSystem = func(string) (int64, error) { return 0x1021994, nil }

	report := Check(context.Background(), m, "4.3.0")

	want := "podman=ok cgroups=fail storage=warn git=ok download=ok systemd=ok linger=warn runtime-dir=ok user-bus=warn cgroup-delegation=warn subids=fail ports=warn auto-update=warn failed-services=warn"
	if got := statuses(report); got != want || report.Failures != 2 || report.Warnings != 7 {
		t.Errorf("got  %s (%d, %d)\nwant %s", got, report.Failures, report.Warnings, want)
	}

	for _, check := range report.Checks {
		switch check.ID {
		case "failed-services":
			if check.Message != "These applications' services have failed: glance.service demo-ondemand.socket demo-suspend-wake.service (1 other unit(s) failed: app-nvidia.service)" || check.Fix != "See why with: journalctl --user -u SERVICE -e" {
				t.Errorf("got %+v", check)
			}
		case "subids":
			if check.Message != "blue has no entry in /etc/subgid" {
				t.Errorf("got %q", check.Message)
			}
		case "cgroup-delegation":
			if !strings.HasPrefix(check.Message, "The memory pids cgroup controller(s)") {
				t.Errorf("got %q", check.Message)
			}
		case "auto-update":
			if check.Fix != "See why with: journalctl --user -u podman-auto-update.service -e" {
				t.Errorf("got %+v", check)
			}
		case "linger":
			if check.Fix != "loginctl enable-linger blue" {
				t.Errorf("got %q", check.Fix)
			}
		}
	}
}

func TestCheckWithoutPodmanOrRuntimeDir(t *testing.T) {
	m := healthy(map[string]string{"podman version --format {{.Client.Version}}": "FAIL", "systemctl --user show-environment": "FAIL"}, nil, map[string]os.FileMode{"/run/user/1000": 0})

	report := Check(context.Background(), m, "4.3.0")
	got := statuses(report)

	for _, want := range []string{"podman=fail", "systemd=fail", "runtime-dir=fail"} {
		if !strings.Contains(got, want) {
			t.Errorf("got %s, want %s", got, want)
		}
	}

	if strings.Contains(got, "user-bus") {
		t.Errorf("checked the bus without a runtime directory: %s", got)
	}
}

func TestCheckRefusesAnOldPodman(t *testing.T) {
	report := Check(context.Background(), healthy(map[string]string{"podman version --format {{.Client.Version}}": "5.4.1\n"}, nil, nil), "4.3.0")

	if report.Checks[0].Status != Fail || report.Checks[0].Message != "Podman 5.4.1 is older than 6.0" {
		t.Errorf("got %+v", report.Checks[0])
	}
}

func TestCheckAsRootSkipsTheUsersChecks(t *testing.T) {
	m := healthy(nil, nil, nil)
	m.Rootful = true
	m.Systemd = systemd.New(true, m.Podman.Run)

	got := statuses(Check(context.Background(), m, "4.3.0"))
	if strings.Contains(got, "linger") || strings.Contains(got, "subids") || !strings.Contains(got, "systemd=ok") {
		t.Errorf("got %s", got)
	}
}

func TestText(t *testing.T) {
	report := contract.Doctor{Lpod: "4.3.0", Failures: 1, Warnings: 1, Checks: []contract.DoctorCheck{
		{ID: "podman", Status: OK, Message: "Podman 6.2.0 with Quadlet"},
		{ID: "linger", Status: Warn, Message: "Linger is off", Fix: "loginctl enable-linger blue"},
		{ID: "subids", Status: Fail, Message: "blue has no entry", Fix: "sudo usermod …\npodman system migrate"},
	}}

	var out bytes.Buffer
	if err := Text(&out, report, false); err != nil {
		t.Fatal(err)
	}

	want := "lpod 4.3.0 doctor\n\n  ✓ Podman 6.2.0 with Quadlet\n  ! Linger is off\n      loginctl enable-linger blue\n  ✗ blue has no entry\n      sudo usermod …\n      podman system migrate\n\n1 problem(s) and 1 warning(s) found.\n"
	if out.String() != want {
		t.Errorf("got\n%s", out.String())
	}
}
