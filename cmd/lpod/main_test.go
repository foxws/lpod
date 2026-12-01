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

		if code := run(context.Background(), args, &stdout, &stderr); code != 0 {
			t.Errorf("%q: got code %d (%s), want the version", args, code, stderr.String())
		}

		if stdout.String() != "lpod dev\n" {
			t.Errorf("%q: got %q, want lpod dev", args, stdout.String())
		}
	}
}

func TestRunRefusesWhatLpodDoesntHave(t *testing.T) {
	for args, want := range map[string]string{
		"demo restart":                    `Run "lpod help"`,
		"demo artisan migrate":            `Run "lpod help"`,
		"container demo-app pause --json": "Usage: lpod container NAME",
		"container demo-app restart":      "Usage: lpod container NAME",
	} {
		var stdout, stderr bytes.Buffer

		if code := run(context.Background(), strings.Fields(args), &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), want) {
			t.Errorf("%q: got code %d and %q, want an error that points to lpod help", args, code, stderr.String())
		}

		if stdout.Len() != 0 {
			t.Errorf("%q: printed %q, want nothing", args, stdout.String())
		}
	}
}

func TestHelpListsTheActions(t *testing.T) {
	for _, args := range [][]string{{}, {"help"}, {"--help"}} {
		var stdout, stderr bytes.Buffer

		if code := run(context.Background(), args, &stdout, &stderr); code != 0 {
			t.Errorf("%q: got code %d (%s)", args, code, stderr.String())
		}

		for _, want := range []string{"  doctor ", "lpod APP status --json ", "lpod APP secret add NAME --json ", "lpod container NAME exec COMMAND [ARG...] --json "} {
			if !strings.Contains(stdout.String(), want) {
				t.Errorf("%q: the help lacks %q", args, want)
			}
		}
	}

	var stdout, stderr bytes.Buffer

	if run(context.Background(), []string{"version", "--help"}, &stdout, &stderr); strings.Contains(stdout.String(), "Application actions") {
		t.Error("a command's help lists the application actions")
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

	code := run(context.Background(), []string{"host", "extra"}, &stdout, &stderr)

	if code != 1 || !strings.Contains(stderr.String(), "unknown command") {
		t.Errorf("got code %d and %q, want an error", code, stderr.String())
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

func TestUnknownFlagsAreReportedAsUnknownOptions(t *testing.T) {
	for args, want := range map[string]string{
		"container demo-app exec --tty --json -- true": "Unknown option: --tty\n",
		"events -x --json": "Unknown option: -x\n",
	} {
		var stdout, stderr bytes.Buffer

		if code := run(context.Background(), strings.Fields(args), &stdout, &stderr); code != 1 || stderr.String() != want {
			t.Errorf("%s: got %d and %q, want %q", args, code, stderr.String(), want)
		}
	}
}

func TestRunRefusesAnApplicationNameThatLooksLikeAFlag(t *testing.T) {
	for _, name := range []string{"-rf", "--all", "../hello", ""} {
		var stdout, stderr bytes.Buffer

		code := run(context.Background(), []string{"quadlet", "install", name, "--stdin", "--json"}, &stdout, &stderr)
		if code != 1 || stderr.String() != "Invalid application name: "+name+".\n" {
			t.Errorf("%q: got %d and %q", name, code, stderr.String())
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

	code := run(context.Background(), []string{"install", "--replace", "demo.container"}, &stdout, &stderr)
	if code != 3 || stdout.String() != "podman quadlet install --replace demo.container\n" || stderr.Len() != 0 {
		t.Errorf("got %d, %q and %q", code, stdout.String(), stderr.String())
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

	if code := run(context.Background(), []string{"list"}, &stdout, &stderr); code != 128+13 || stderr.Len() != 0 {
		t.Errorf("got %d and %q, want 141 and nothing", code, stderr.String())
	}
}
