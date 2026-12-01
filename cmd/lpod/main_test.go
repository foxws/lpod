package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"
)

func TestRunPrintsTheVersion(t *testing.T) {
	for _, args := range [][]string{{"--version"}, {"-v"}, {"version"}, {"version", "--short"}} {
		var stdout, stderr bytes.Buffer

		code, ported := run(context.Background(), args, &stdout, &stderr)

		if !ported || code != 0 {
			t.Errorf("%q: got ported %v and code %d (%s), want the version", args, ported, code, stderr.String())
		}

		if stdout.String() != "lpod dev\n" {
			t.Errorf("%q: got %q, want lpod dev", args, stdout.String())
		}
	}
}

func TestRunHandsOffWhatIsntPorted(t *testing.T) {
	for _, args := range [][]string{{}, {"demo", "remove"}, {"demo", "restart"}, {"demo", "version"}, {"container", "demo-app", "pause", "--json"}, {"container", "demo-app", "restart"}, {"container", "demo-app", "exec", "--", "echo", "--json"}, {"help"}, {"completion"}, {"--help"}} {
		var stdout, stderr bytes.Buffer

		if _, ported := run(context.Background(), args, &stdout, &stderr); ported {
			t.Errorf("%q: ported, want it handed to the bash script", args)
		}

		if stdout.Len() != 0 {
			t.Errorf("%q: printed %q, want nothing", args, stdout.String())
		}
	}
}

func TestIsPorted(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{[]string{"version", "--json"}, true},
		{[]string{"host"}, true},
		{[]string{"host", "--json"}, true},
		{[]string{"--json", "version"}, false},
		{[]string{"hosts"}, false},
		{[]string{"demo", "host"}, false},
		{[]string{"images", "--json"}, true},
		{[]string{"images"}, false},
		{[]string{"images", "status", "--json"}, false},
		{[]string{"images", "prune", "--json"}, true},
		{[]string{"images", "prune"}, false},
		{[]string{"image", "pull", "docker.io/library/valkey:9", "--json"}, true},
		{[]string{"image", "pull", "--all-tags", "--json"}, true},
		{[]string{"image", "pull", "docker.io/library/valkey:9"}, false},
		{[]string{"image", "rm", "e5e5e5e5e5e5", "--json"}, true},
		{[]string{"image", "--json"}, true},
		{[]string{"image", "push", "x", "--json"}, false},
		{[]string{"image", "status", "--json"}, false},
		{[]string{"containers", "--json"}, true},
		{[]string{"containers", "prune", "--json"}, true},
		{[]string{"pods", "--json"}, true},
		{[]string{"pods", "status", "--json"}, false},
		{[]string{"volumes", "--json"}, true},
		{[]string{"volumes", "sizes", "--json"}, true},
		{[]string{"volumes", "sizes"}, false},
		{[]string{"volumes", "prune", "--json"}, true},
		{[]string{"networks", "--json"}, true},
		{[]string{"networks", "prune", "--json"}, true},
		{[]string{"events", "--json"}, true},
		{[]string{"events", "--since", "1h", "--limit", "5", "--json"}, true},
		{[]string{"events", "--since=1h", "--json"}, true},
		{[]string{"events", "--since", "1h"}, false},
		{[]string{"events", "--bogus", "--json"}, true},
		{[]string{"journal", "--lines", "10", "--since", "boot", "--json"}, true},
		{[]string{"journal", "status", "--json"}, false},
		{[]string{"settings", "--json"}, true},
		{[]string{"apps"}, true},
		{[]string{"apps", "--json"}, true},
		{[]string{"settings", "set", "--auto-update", "on", "--json"}, true},
		{[]string{"settings", "set", "--auto-update", "on"}, false},
		{[]string{"secret", "create", "db-password", "--stdin", "--json"}, true},
		{[]string{"secret", "create", "db-password", "--stdin"}, true},
		{[]string{"secret", "rm", "db-password", "--json"}, true},
		{[]string{"secret", "rm", "--all", "--json"}, true},
		{[]string{"volume", "rm", "demo-data", "--json"}, true},
		{[]string{"volume", "export", "demo-data", "--json"}, true},
		{[]string{"volume", "export", "demo-data", "--stop", "--json"}, true},
		{[]string{"volume", "export", "demo-data"}, false},
		{[]string{"network", "rm", "-f", "--json"}, true},
		{[]string{"network", "rm", "iot"}, false},
		{[]string{"quadlet", "check", "--stdin", "--json"}, true},
		{[]string{"quadlet", "install", "hello", "--start", "--stdin", "--json"}, true},
		{[]string{"quadlet", "install", "-rf", "--stdin", "--json"}, true},
		{[]string{"quadlet", "fetch", "https://github.com/foxws/quadlets", "--ref", "main", "--json"}, true},
		{[]string{"quadlet", "catalog", "https://github.com/foxws/quadlets", "--ref", "main", "--json"}, true},
		{[]string{"quadlet", "tags", "https://github.com/foxws/quadlets", "--json"}, true},
		{[]string{"quadlet", "head", "https://github.com/foxws/quadlets", "--ref", "main", "--json"}, true},
		{[]string{"quadlet", "fetch", "https://github.com/foxws/quadlets", "--ref", "main"}, false},
		{[]string{"quadlet", "check", "--stdin"}, false},
		{[]string{"auto-update", "--dry-run", "--json"}, true},
		{[]string{"auto-update", "--json"}, true},
		{[]string{"auto-update", "--dry-run"}, false},
		{[]string{"secrets", "--json"}, true},
		{[]string{"self-update"}, true},
		{[]string{"self-update", "v4.3.0", "--json"}, true},
		{[]string{"self-upgrade", "main"}, true},
		{[]string{"upgrade", "--json"}, true},
		{[]string{"secrets"}, true},
		{[]string{"secrets", "status", "--json"}, true},
		{[]string{"list"}, true},
		{[]string{"install", "demo.container", "--replace"}, true},
		{[]string{"reload"}, true},
	}

	for _, c := range cases {
		if got := isPorted(newRoot(&bytes.Buffer{}), c.args); got != c.want {
			t.Errorf("isPorted(%q) = %v, want %v", c.args, got, c.want)
		}
	}
}

func TestAsAppCommand(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"demo", "status", "--json"}, []string{"_app", "status", "demo", "--json"}},
		{[]string{"pods", "status", "--json"}, []string{"_app", "status", "pods", "--json"}},
		{[]string{"demo", "status"}, nil},
		{[]string{"demo", "logs", "--lines", "5", "--json"}, []string{"_app", "logs", "demo", "--lines", "5", "--json"}},
		{[]string{"demo", "files", "--json"}, []string{"_app", "files", "--json", "--", "demo"}},
		{[]string{"demo", "files", "write", "demo.container.d/a.conf", "--stdin", "--json"}, []string{"_app", "files", "write", "demo.container.d/a.conf", "--stdin", "--json", "--", "demo"}},
		{[]string{"demo", "files", "remove", "demo.container.d/a.conf", "--json"}, []string{"_app", "files", "remove", "demo.container.d/a.conf", "--json", "--", "demo"}},
		{[]string{"demo", "secret", "add", "demo-key", "--target", "APP_KEY", "--json"}, []string{"_app", "secret", "add", "demo-key", "--target", "APP_KEY", "--json", "--", "demo"}},
		{[]string{"write", "files", "--json"}, []string{"_app", "files", "--json", "--", "write"}},
		{[]string{"demo", "timers", "--json"}, []string{"_app", "timers", "--json", "--", "demo"}},
		{[]string{"demo", "timers", "set", "--stdin", "--json"}, []string{"_app", "timers", "set", "--stdin", "--json", "--", "demo"}},
		{[]string{"demo", "timers", "run", "backup", "--json"}, []string{"_app", "timers", "run", "backup", "--json", "--", "demo"}},
		{[]string{"demo", "timers", "remove", "--json"}, []string{"_app", "timers", "remove", "--json", "--", "demo"}},
		{[]string{"run", "timers", "--json"}, []string{"_app", "timers", "--json", "--", "run"}},
		{[]string{"demo", "routes", "--json"}, []string{"_app", "routes", "--json", "--", "demo"}},
		{[]string{"demo", "logs"}, nil},
		{[]string{"demo", "restart", "--json"}, []string{"_app", "restart", "demo", "--json"}},
		{[]string{"demo", "up", "--no-block", "--json"}, []string{"_app", "up", "demo", "--no-block", "--json"}},
		{[]string{"demo", "down", "--force", "--json"}, []string{"_app", "down", "demo", "--force", "--json"}},
		{[]string{"pods", "redeploy", "--no-block", "--json"}, []string{"_app", "redeploy", "pods", "--no-block", "--json"}},
		{[]string{"demo", "remove", "--volumes", "--json"}, []string{"_app", "remove", "demo", "--volumes", "--json"}},
		{[]string{"pods-proxy", "reload", "--json"}, []string{"_app", "reload", "pods-proxy", "--json"}},
		{[]string{"reload", "status", "--json"}, nil},
		{[]string{"list", "logs", "--json"}, nil},
		{[]string{"doctor", "status", "--json"}, nil},
		{[]string{"host", "status", "--json"}, nil},
		{[]string{"auto-update", "status", "--json"}, nil},
		{[]string{"status", "--json"}, nil},
		{[]string{"container", "logs", "--json"}, nil},
		{[]string{"volume", "status", "--json"}, nil},
		{[]string{"network", "logs", "--json"}, nil},
		{[]string{"quadlet", "files", "--json"}, nil},
		{[]string{"proxy", "status", "--json"}, nil},
		{[]string{"image", "status", "--json"}, nil},
		{[]string{"shop", "ondemand", "status", "--json"}, []string{"_app", "ondemand", "status", "shop", "--json"}},
		{[]string{"pods", "ondemand", "status", "--json"}, []string{"_app", "ondemand", "status", "pods", "--json"}},
		{[]string{"shop", "ondemand", "--json"}, nil},
		{[]string{"shop", "ondemand", "enable", "--port", "8080", "--json"}, nil},
		{[]string{"shop", "ondemand", "disable", "--json"}, []string{"_app", "ondemand", "disable", "shop", "--json"}},
		{[]string{"demo", "routes", "remove", "--json"}, []string{"_app", "routes", "remove", "--json", "--", "demo"}},
		{[]string{"set", "routes", "--json"}, []string{"_app", "routes", "--json", "--", "set"}},
		{[]string{"demo", "routes", "set", "--stdin", "--json"}, nil},
		{[]string{"shop", "ondemand", "status"}, nil},
	}

	for _, c := range cases {
		got, ok := asAppCommand(newRoot(&bytes.Buffer{}), c.args)

		if ok != (c.want != nil) || (ok && strings.Join(got, " ") != strings.Join(c.want, " ")) {
			t.Errorf("asAppCommand(%q) = %q, %v, want %q", c.args, got, ok, c.want)
		}
	}
}

func TestRunRefusesArgumentsHostDoesntTake(t *testing.T) {
	var stdout, stderr bytes.Buffer

	code, ported := run(context.Background(), []string{"host", "extra"}, &stdout, &stderr)

	if !ported || code != 1 || !strings.Contains(stderr.String(), "unknown command") {
		t.Errorf("got ported %v, code %d and %q, want an error", ported, code, stderr.String())
	}
}

func TestAsContainerCommand(t *testing.T) {
	cases := []struct {
		args []string
		want []string
	}{
		{[]string{"container", "demo-app", "inspect", "--json"}, []string{"_container", "inspect", "--json", "--", "demo-app"}},
		{[]string{"container", "demo-app", "logs", "--lines", "5", "--json"}, []string{"_container", "logs", "--lines", "5", "--json", "--", "demo-app"}},
		{[]string{"container", "-rf", "stats", "--json"}, []string{"_container", "stats", "--json", "--", "-rf"}},
		{[]string{"container", "demo-app", "inspect"}, nil},
		{[]string{"container", "demo-app", "restart", "--json"}, []string{"_container", "restart", "--json", "--", "demo-app"}},
		{[]string{"container", "-rf", "restart", "--json"}, []string{"_container", "restart", "--json", "--", "-rf"}},
		{[]string{"container", "demo-app", "exec", "--user", "www-data", "--json", "--", "sh", "-c", "exit 3"}, []string{"_container", "exec", "--user", "www-data", "--json", "--", "demo-app", "sh", "-c", "exit 3"}},
		{[]string{"container", "demo-app", "exec", "--json"}, []string{"_container", "exec", "--json", "--", "demo-app"}},
		{[]string{"container", "demo-app", "exec", "--", "echo", "--json"}, nil},
		{[]string{"container", "demo-app", "pause", "--json"}, nil},
		{[]string{"container", "demo-app", "logs", "--json", "--", "x"}, nil},
		{[]string{"containers", "demo-app", "inspect", "--json"}, nil},
		{[]string{"container", "inspect", "--json"}, nil},
	}

	for _, c := range cases {
		got, ok := asContainerCommand(c.args)

		if ok != (c.want != nil) || (ok && strings.Join(got, " ") != strings.Join(c.want, " ")) {
			t.Errorf("asContainerCommand(%q) = %q, %v, want %q", c.args, got, ok, c.want)
		}
	}
}

func TestUnknownFlagsAreReportedAsTheBashScriptDoes(t *testing.T) {
	for args, want := range map[string]string{
		"container demo-app exec --tty --json -- true": "Unknown option: --tty\n",
		"events -x --json": "Unknown option: -x\n",
	} {
		var stdout, stderr bytes.Buffer

		if code, _ := run(context.Background(), strings.Fields(args), &stdout, &stderr); code != 1 || stderr.String() != want {
			t.Errorf("%s: got %d and %q, want %q", args, code, stderr.String(), want)
		}
	}
}

func TestRunRefusesAnApplicationNameThatLooksLikeAFlag(t *testing.T) {
	for _, name := range []string{"-rf", "--all", "../hello", ""} {
		var stdout, stderr bytes.Buffer

		code, ported := run(context.Background(), []string{"quadlet", "install", name, "--stdin", "--json"}, &stdout, &stderr)
		if !ported || code != 1 || stderr.String() != "Invalid application name: "+name+".\n" {
			t.Errorf("%q: got %v, %d and %q", name, ported, code, stderr.String())
		}
	}
}

func TestPassThroughsKeepTheArgumentsAndTheExitCode(t *testing.T) {
	dir := t.TempDir()
	fake := dir + "/podman"

	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"podman $*\"\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("LPOD_PODMAN_BINARY", fake)

	var stdout, stderr bytes.Buffer

	code, ported := run(context.Background(), []string{"install", "--replace", "demo.container"}, &stdout, &stderr)
	if !ported || code != 3 || stdout.String() != "podman quadlet install --replace demo.container\n" || stderr.Len() != 0 {
		t.Errorf("got %v, %d, %q and %q", ported, code, stdout.String(), stderr.String())
	}
}

func TestPassThroughsExitQuietlyWhenASignalStopsTheCommand(t *testing.T) {
	dir := t.TempDir()
	fake := dir + "/podman"

	if err := os.WriteFile(fake, []byte("#!/bin/sh\nkill -PIPE $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("LPOD_PODMAN_BINARY", fake)

	var stdout, stderr bytes.Buffer

	if code, _ := run(context.Background(), []string{"list"}, &stdout, &stderr); code != 128+13 || stderr.Len() != 0 {
		t.Errorf("got %d and %q, want 141 and nothing", code, stderr.String())
	}
}
