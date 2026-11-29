package volumes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/foxws/lpod/internal/podman"
)

// switchboard records the applications it stops and starts, in order.
type switchboard struct {
	events  []string
	failing string
}

func (s *switchboard) Stop(_ context.Context, app string) error {
	s.events = append(s.events, "stop "+app)

	return nil
}

func (s *switchboard) Start(_ context.Context, app string) error {
	s.events = append(s.events, "start "+app)

	if app == s.failing {
		return errors.New("systemctl start: Job failed")
	}

	return nil
}

// exportClient answers volume inspect with options, ps with containers of
// demo and glance, and exports with archive, or fails with exportErr.
func exportClient(options string, exportErr string, events *[]string) podman.Client {
	return podman.Client{
		Binary: "podman",
		Run: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			switch strings.Join(args, " ") {
			case "volume inspect -- demo-data":
				return []byte(`[{"Name": "demo-data", "Options": ` + options + `}]`), nil
			case "ps --filter volume=demo-data --format json":
				return []byte(`[{"Names": ["demo-app"], "Labels": {"PODMAN_SYSTEMD_UNIT": "demo-app.service"}}, {"Names": ["glance"], "Labels": {"PODMAN_SYSTEMD_UNIT": "glance.service"}}, {"Names": ["scratch"]}]`), nil
			case "quadlet list --format json":
				return []byte(`[{"Name": "demo-app.container", "UnitName": "demo-app.service", "App": "demo"}, {"Name": "glance.container", "UnitName": "glance.service"}]`), nil
			}

			return nil, errors.New("podman volume: Error: no such volume")
		},
		Stream: func(_ context.Context, _ io.Reader, stdout, stderr io.Writer, _ string, args ...string) (int, error) {
			*events = append(*events, strings.Join(args, " "))

			if exportErr != "" {
				_, _ = io.WriteString(stderr, exportErr+"\n")

				return 125, nil
			}

			_, _ = io.WriteString(stdout, "tar of demo-data\n")

			return 0, nil
		},
	}
}

func TestExportStreamsTheArchive(t *testing.T) {
	var events []string
	var out bytes.Buffer

	if err := Export(context.Background(), exportClient(`{}`, "", &events), "demo-data", nil, &out); err != nil {
		t.Fatal(err)
	}

	if out.String() != "tar of demo-data\n" || strings.Join(events, ",") != "volume export -- demo-data" {
		t.Errorf("got %q after %q", out.String(), events)
	}
}

func TestExportStopsTheApplicationsAndStartsThemAgain(t *testing.T) {
	apps := &switchboard{}

	if err := Export(context.Background(), exportClient(`{}`, "", &apps.events), "demo-data", apps, io.Discard); err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(apps.events, ", "); got != "stop demo, stop glance, volume export -- demo-data, start demo, start glance" {
		t.Errorf("got %s", got)
	}
}

func TestExportStartsThemAgainWhenItFails(t *testing.T) {
	apps := &switchboard{}

	err := Export(context.Background(), exportClient(`{}`, "Error: no space left on device", &apps.events), "demo-data", apps, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Couldn't export demo-data: podman volume export: Error: no space left on device") {
		t.Errorf("got %v", err)
	}

	if !strings.HasSuffix(strings.Join(apps.events, ", "), "start demo, start glance") {
		t.Errorf("got %q", apps.events)
	}
}

func TestExportFailsWhenAnApplicationDoesntStartAgain(t *testing.T) {
	apps := &switchboard{failing: "demo"}

	err := Export(context.Background(), exportClient(`{}`, "", &apps.events), "demo-data", apps, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "Couldn't start demo again") {
		t.Errorf("got %v", err)
	}

	if !strings.HasSuffix(strings.Join(apps.events, ", "), "start demo, start glance") {
		t.Errorf("didn't start glance after demo failed: %q", apps.events)
	}
}

func TestExportStartsThemAgainAfterACancel(t *testing.T) {
	apps := &switchboard{}
	ctx, cancel := context.WithCancel(context.Background())

	client := exportClient(`{}`, "", &apps.events)
	client.Stream = func(context.Context, io.Reader, io.Writer, io.Writer, string, ...string) (int, error) {
		cancel()

		return -1, errors.New("podman: signal: killed")
	}

	if err := Export(ctx, client, "demo-data", apps, io.Discard); err == nil {
		t.Error("got no error")
	}

	if !strings.HasSuffix(strings.Join(apps.events, ", "), "start demo, start glance") {
		t.Errorf("got %q", apps.events)
	}
}

func TestExportRefuses(t *testing.T) {
	var events []string

	for name, want := range map[string]string{
		"--all": "Invalid name: --all.",
		"../x":  "Invalid name: ../x.",
		"ghost": "No volume named ghost.",
	} {
		if err := Export(context.Background(), exportClient(`{}`, "", &events), name, nil, io.Discard); err == nil || err.Error() != want {
			t.Errorf("%s: got %v", name, err)
		}
	}

	err := Export(context.Background(), exportClient(`{"device": "/srv/media", "o": "bind"}`, "", &events), "demo-data", &switchboard{}, io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), "demo-data is backed by /srv/media, outside Podman's storage") {
		t.Errorf("got %v", err)
	}

	if len(events) != 0 {
		t.Errorf("exported %q", events)
	}
}

// closingWriter records when it's closed among the switchboard's events.
type closingWriter struct {
	bytes.Buffer
	events *[]string
}

func (w *closingWriter) Close() error {
	*w.events = append(*w.events, "close")

	return nil
}

func TestExportClosesStdoutBeforeTheApplicationsStart(t *testing.T) {
	apps := &switchboard{}
	out := &closingWriter{events: &apps.events}

	if err := Export(context.Background(), exportClient(`{}`, "", &apps.events), "demo-data", apps, out); err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(apps.events, ", "); got != "stop demo, stop glance, volume export -- demo-data, close, start demo, start glance" {
		t.Errorf("got %s", got)
	}
}
