// Package doctor implements "lpod doctor [--json]": it checks the host for
// what rootless Quadlets need, and says how to fix what's missing, without
// changing anything itself, since most fixes need root.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// timeout is how long the checks wait for podman, systemctl and loginctl.
const timeout = 30 * time.Second

// The statuses of a check.
const (
	OK   = "ok"
	Warn = "warn"
	Fail = "fail"
)

// cgroup2Magic is the file system type of the unified cgroup hierarchy.
const cgroup2Magic = 0x63677270

// Machine is what the checks read: the host lpod runs on, or a fake one in
// tests.
type Machine struct {
	Podman  podman.Client
	Systemd systemd.Client
	// Rootful is lpod running as root, which skips a user's checks.
	Rootful bool
	UID     int
	// Username is the user lpod runs as.
	Username string
	Getenv   func(string) string
	// ReadFile reads a file, such as /etc/subuid.
	ReadFile func(string) ([]byte, error)
	// Stat says what a path is, after following symlinks.
	Stat func(string) (os.FileInfo, error)
	// FileSystem is the type of the file system path is on, as statfs says
	// it.
	FileSystem func(path string) (int64, error)
	// LookPath finds a command on the PATH.
	LookPath func(string) (string, error)
	// Owner is the UID that owns a path.
	Owner func(os.FileInfo) (int, bool)
	// Script is the bash script lpod hands commands to, or "" when it has
	// none, which only needs jq while it's there.
	Script string
}

// Check runs every check, for "lpod doctor", in the order they're shown.
func Check(ctx context.Context, m Machine, lpod string) contract.Doctor {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var checks []contract.DoctorCheck

	add := func(status, id, message, fix string) {
		if status == OK {
			fix = ""
		}

		checks = append(checks, contract.DoctorCheck{ID: id, Status: status, Message: message, Fix: fix})
	}

	checkPodman(ctx, m, add)
	checkCgroups(m, add)
	checkStorage(ctx, m, add)
	checkCommands(m, add)
	checkSystemd(ctx, m, add)

	if !m.Rootful {
		checkUser(ctx, m, add)
	}

	checkFailed(ctx, m, add)

	report := contract.Doctor{Contract: contract.Current, Lpod: lpod, Checks: checks}

	for _, check := range checks {
		switch check.Status {
		case Fail:
			report.Failures++
		case Warn:
			report.Warnings++
		}
	}

	return report
}

// checkPodman checks that Podman runs, and is 6.0 or newer, with Quadlet.
func checkPodman(ctx context.Context, m Machine, add func(string, string, string, string)) {
	out, err := m.Podman.Run(ctx, m.Podman.Binary, "version", "--format", "{{.Client.Version}}")
	version := strings.TrimSpace(string(out))

	if err != nil || version == "" {
		add(Fail, "podman", "Podman isn't installed, or doesn't run", "Install podman from your distribution's packages.")

		return
	}

	major, _ := strconv.Atoi(strings.SplitN(version, ".", 2)[0])
	_, quadletErr := m.Podman.Run(ctx, m.Podman.Binary, "quadlet", "--help")

	if major < 6 || quadletErr != nil {
		add(Fail, "podman", "Podman "+version+" is older than 6.0", "Upgrade to Podman 6.0 or newer.")

		return
	}

	add(OK, "podman", "Podman "+version+" with Quadlet", "")
}

// checkCgroups checks for the unified cgroup hierarchy, which Quadlet only
// runs on.
func checkCgroups(m Machine, add func(string, string, string, string)) {
	if kind, err := m.FileSystem("/sys/fs/cgroup"); err == nil && kind == cgroup2Magic {
		add(OK, "cgroups", "cgroup v2 is in use, which Quadlet needs", "")

		return
	}

	add(Fail, "cgroups", "The host doesn't use cgroup v2, which Quadlet needs", "Boot with systemd.unified_cgroup_hierarchy=1 on the kernel command line, which current distributions do by default.")
}

// checkStorage warns about the vfs driver, which copies every image layer.
func checkStorage(ctx context.Context, m Machine, add func(string, string, string, string)) {
	info, err := m.Podman.Info(ctx)
	driver := info.Store.GraphDriverName

	switch {
	case err != nil || driver == "":
		return
	case driver == "vfs":
		add(Warn, "storage", "Podman stores images with the vfs driver, which copies every layer, so it's slow and takes far more disk space",
			"Set driver = \"overlay\" under [storage] in storage.conf (~/.config/containers/storage.conf when rootless), then run: podman system reset\nThat removes every container, image and volume, so export what you need first.")
	default:
		add(OK, "storage", "Podman stores images with the "+driver+" driver", "")
	}
}

// checkCommands checks for the commands lpod runs: jq while the bash
// script is there, git for repositories, and curl or wget for upgrades.
func checkCommands(m Machine, add func(string, string, string, string)) {
	found := func(name string) bool {
		_, err := m.LookPath(name)

		return err == nil
	}

	if m.Script != "" {
		if found("jq") {
			add(OK, "jq", "jq is installed, for the commands the bash script still answers (contract "+strconv.Itoa(contract.Current)+")", "")
		} else {
			add(Warn, "jq", "jq isn't installed, so the commands the bash script still answers don't work", "Install jq from your distribution's packages.")
		}
	}

	if found("git") {
		add(OK, "git", "git is installed, for installing and updating from Git repositories", "")
	} else {
		add(Warn, "git", "git isn't installed, so applications can't be installed or updated from Git repositories", "Install git from your distribution's packages.")
	}

	if found("curl") || found("wget") {
		add(OK, "download", "curl or wget is installed, for lpod self-update", "")
	} else {
		add(Warn, "download", "Neither curl nor wget is installed, so lpod self-update can't download a release", "Install curl from your distribution's packages.")
	}
}

// checkSystemd checks that the systemd manager that runs the Quadlets'
// units answers.
func checkSystemd(ctx context.Context, m Machine, add func(string, string, string, string)) {
	scope := "user"
	if m.Rootful {
		scope = "system"
	}

	if _, err := m.Systemd.Run(ctx, m.Systemd.Systemctl[0], append(append([]string{}, m.Systemd.Systemctl[1:]...), "show-environment")...); err == nil {
		add(OK, "systemd", "The systemd "+scope+" manager is reachable", "")

		return
	}

	add(Fail, "systemd", "The systemd "+scope+" manager isn't reachable", "Log in through a real session (not \"su\" or \"sudo -u\"), or use \"machinectl shell "+m.Username+"@\".")
}

// checkUser checks what rootless services need: lingering, the runtime
// directory and the user's D-Bus, delegated cgroup controllers, subordinate
// IDs, and the ports rootless containers may publish.
func checkUser(ctx context.Context, m Machine, add func(string, string, string, string)) {
	if linger, err := m.Systemd.Linger(ctx, m.Username); err == nil && linger {
		add(OK, "linger", "Linger is on, so services start at boot", "")
	} else {
		add(Warn, "linger", "Linger is off, so services stop when you log out and don't start at boot", "loginctl enable-linger "+m.Username)
	}

	// Rootless Podman and the user manager keep their sockets in the
	// runtime directory, which a login session sets up...
	runtimeDir := m.Getenv("XDG_RUNTIME_DIR")
	info, err := m.Stat(runtimeDir)
	owner, owned := 0, false

	if err == nil {
		owner, owned = m.Owner(info)
	}

	if runtimeDir != "" && err == nil && info.IsDir() && owned && owner == m.UID {
		add(OK, "runtime-dir", "XDG_RUNTIME_DIR is "+runtimeDir, "")

		if bus, err := m.Stat(runtimeDir + "/bus"); err == nil && bus.Mode()&os.ModeSocket != 0 {
			add(OK, "user-bus", "The user's D-Bus is running", "")
		} else {
			add(Warn, "user-bus", "The user's D-Bus isn't running (there's no "+runtimeDir+"/bus), which tools that talk to systemd over D-Bus need", "On Debian and Ubuntu, install dbus-user-session, then log in again.")
		}
	} else {
		add(Fail, "runtime-dir", "XDG_RUNTIME_DIR isn't set to a directory you own, so rootless Podman and systemd can't find their sockets",
			fmt.Sprintf("Log in through SSH or a desktop session, which sets it to /run/user/%d, not with \"su\" or \"sudo -u\".", m.UID))
	}

	// Memory and process limits, and their stats, need these controllers
	// delegated to the user's manager...
	uid := strconv.Itoa(m.UID)

	if controllers, err := m.ReadFile("/sys/fs/cgroup/user.slice/user-" + uid + ".slice/user@" + uid + ".service/cgroup.controllers"); err == nil {
		present := strings.Fields(string(controllers))
		var missing []string

		for _, controller := range []string{"memory", "pids"} {
			if !contains(present, controller) {
				missing = append(missing, controller)
			}
		}

		if len(missing) == 0 {
			add(OK, "cgroup-delegation", "The memory and pids cgroup controllers are delegated to your user", "")
		} else {
			add(Warn, "cgroup-delegation", "The "+strings.Join(missing, " ")+" cgroup controller(s) aren't delegated to your user, so memory and process limits don't apply, and their stats are missing",
				"sudo mkdir -p /etc/systemd/system/user@.service.d\nprintf '[Service]\\nDelegate=cpu cpuset io memory pids\\n' | sudo tee /etc/systemd/system/user@.service.d/delegate.conf\nsudo systemctl daemon-reload\nThen restart your user manager, which stops your services until it's back:\nsudo systemctl restart user@"+uid+".service")
		}
	}

	// Rootless containers map their users onto subordinate IDs...
	var missingIDs []string

	for _, file := range []string{"/etc/subuid", "/etc/subgid"} {
		if !hasSubIDs(m.ReadFile, file, m.Username, uid) {
			missingIDs = append(missingIDs, file)
		}
	}

	if len(missingIDs) == 0 {
		add(OK, "subids", "Subordinate user and group IDs are set up", "")
	} else {
		add(Fail, "subids", m.Username+" has no entry in "+strings.Join(missingIDs, " "), "sudo usermod --add-subuids 100000-165535 --add-subgids 100000-165535 "+m.Username+"\npodman system migrate")
	}

	// A proxy publishes ports 80 and 443, which are privileged by default...
	start, err := m.ReadFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	first, parseErr := strconv.Atoi(strings.TrimSpace(string(start)))

	if err != nil || parseErr != nil || first <= 80 {
		add(OK, "ports", "Rootless containers may publish ports 80 and 443", "")
	} else {
		add(Warn, "ports", "Rootless containers can't publish ports below "+strconv.Itoa(first)+", which a proxy's 80 and 443 are", "echo 'net.ipv4.ip_unprivileged_port_start=80' | sudo tee /etc/sysctl.d/99-lpod.conf\nsudo sysctl --system")
	}
}

// hasSubIDs says whether file has a line for the user name or its uid.
func hasSubIDs(readFile func(string) ([]byte, error), file, name, uid string) bool {
	content, err := readFile(file)
	if err != nil {
		return false
	}

	for line := range strings.SplitSeq(string(content), "\n") {
		if owner, _, ok := strings.Cut(line, ":"); ok && (owner == name || owner == uid) {
			return true
		}
	}

	return false
}

// autoUpdate is the service podman-auto-update.timer runs, whose schedule
// and rollback "lpod settings set" changes.
const autoUpdate = "podman-auto-update.service"

// checkFailed lists the applications' units that failed, which stay down
// until someone looks: their Quadlets' services, and the on-demand and
// suspend units lpod writes. A failed podman auto-update is a check of its
// own. Other failed units, such as a desktop's, are only counted. Without
// the Quadlets, every failed unit counts.
func checkFailed(ctx context.Context, m Machine, add func(string, string, string, string)) {
	args := append(append([]string{}, m.Systemd.Systemctl[1:]...), "list-units", "--failed", "--plain", "--no-legend", "--type=service,socket")
	out, _ := m.Systemd.Run(ctx, m.Systemd.Systemctl[0], args...)

	journal := "journalctl --user"
	if m.Rootful {
		journal = "journalctl"
	}

	var failed []string
	autoUpdateFailed := false

	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)

		switch {
		case len(fields) == 0:
		case fields[0] == autoUpdate:
			autoUpdateFailed = true
		default:
			failed = append(failed, fields[0])
		}
	}

	if autoUpdateFailed {
		add(Warn, "auto-update", "podman auto-update failed on its last run, so some containers may not be on their newest image", "See why with: "+journal+" -u "+autoUpdate+" -e")
	} else {
		add(OK, "auto-update", "podman auto-update didn't fail on its last run", "")
	}

	own, others := failed, []string(nil)

	if quadlets, err := m.Podman.Quadlets(ctx); err == nil {
		own = nil

		for _, unit := range failed {
			if ofApplication(unit, quadlets) {
				own = append(own, unit)
			} else {
				others = append(others, unit)
			}
		}
	}

	suffix := ""
	if len(others) > 0 {
		suffix = fmt.Sprintf(" (%d other unit(s) failed: %s)", len(others), strings.Join(others, " "))
	}

	if len(own) == 0 {
		add(OK, "failed-services", "No applications' services have failed"+suffix, "")

		return
	}

	add(Warn, "failed-services", "These applications' services have failed: "+strings.Join(own, " ")+suffix, "See why with: "+journal+" -u SERVICE -e")
}

// ofApplication says whether unit is a Quadlet's service, or a unit lpod
// writes for an application: on-demand's or suspend's.
func ofApplication(unit string, quadlets []podman.Quadlet) bool {
	for _, quadlet := range quadlets {
		app := quadlet.Application()

		if unit == quadlet.UnitName || contains([]string{app + "-ondemand.socket", app + "-ondemand.service", app + "-idle.service", app + "-suspend.service"}, unit) {
			return true
		}
	}

	return false
}

// contains says whether values has value.
func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}

	return false
}

// Text writes report as "lpod doctor" prints it, with colors when colors
// is set.
func Text(w io.Writer, report contract.Doctor, colors bool) error {
	paint := func(code, text string) string {
		if !colors {
			return text
		}

		return "\x1b[" + code + "m" + text + "\x1b[0m"
	}

	var out strings.Builder
	out.WriteString(paint("1", "lpod "+report.Lpod+" doctor") + "\n\n")

	for _, check := range report.Checks {
		mark := map[string]string{OK: paint("32", "✓"), Warn: paint("33", "!"), Fail: paint("31", "✗")}[check.Status]
		out.WriteString("  " + mark + " " + check.Message + "\n")

		if check.Fix != "" {
			for line := range strings.SplitSeq(check.Fix, "\n") {
				out.WriteString("      " + line + "\n")
			}
		}
	}

	out.WriteString("\n")

	switch {
	case report.Failures > 0:
		fmt.Fprintf(&out, "%d problem(s) and %d warning(s) found.\n", report.Failures, report.Warnings)
	case report.Warnings > 0:
		fmt.Fprintf(&out, "No problems, %d warning(s) found.\n", report.Warnings)
	default:
		out.WriteString("Everything looks good.\n")
	}

	_, err := io.WriteString(w, out.String())

	return err
}

// ErrProblems is what "lpod doctor" fails with when a check failed, after
// it printed them all.
var ErrProblems = errors.New("lpod doctor found problems")
