// Package proxy reads what lpod 4.x kept for the Pods proxy (pods-proxy, a
// Caddy Quadlet), for "lpod proxy routes --json" and "lpod proxy settings
// --json": every application's routes, and how the proxy gets its
// certificates. Pods 2.0 imports them once, and keeps them itself from
// then on, so lpod only reads them.
package proxy

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/ondemand"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/routes"
	"github.com/foxws/lpod/internal/systemd"
)

// Quadlet is the proxy's Quadlet, and Unit its service.
const (
	Quadlet = "pods-proxy.container"
	Unit    = "pods-proxy.service"
)

// timeout is how long a read waits for podman and systemctl.
const timeout = 30 * time.Second

// Dir is the proxy's configuration in the home directory home: its
// Caddyfile, and the sites directory (routes.SitesDir).
func Dir(home string) string {
	return filepath.Join(home, ".config", "pods-proxy")
}

// Host is where the proxy's state is read from.
type Host struct {
	Podman  podman.Client
	Systemd systemd.Client
	// Home is the home directory, which has the proxy's configuration.
	Home string
	// UnitDir is where on-demand's sockets are (systemd.UnitDir).
	UnitDir string
	// SearchDirs are the directories Quadlet reads drop-ins from
	// (quadlet.SearchDirs).
	SearchDirs []string
	Rootful    bool
	// ReadFile reads net.ipv4.ip_unprivileged_port_start, which tests
	// replace.
	ReadFile func(string) ([]byte, error)
}

func (h Host) caddyfile() []byte {
	content, _ := os.ReadFile(filepath.Join(Dir(h.Home), "Caddyfile"))

	return content
}

// state reads whether the proxy is installed and running, with its
// Quadlet, or nil when it isn't installed.
func (h Host) state(ctx context.Context) (contract.ProxyState, *podman.Quadlet, error) {
	quadlets, err := h.Podman.Quadlets(ctx)
	if err != nil {
		return contract.ProxyState{}, nil, err
	}

	units, err := h.Systemd.Show(ctx, []string{Unit}, "ActiveState")
	if err != nil {
		return contract.ProxyState{}, nil, err
	}

	state := contract.ProxyState{Running: systemd.Active(units, Unit)}

	index := slices.IndexFunc(quadlets, func(q podman.Quadlet) bool { return q.Name == Quadlet })
	if index < 0 {
		return state, nil, nil
	}

	state.Installed = true

	return state, &quadlets[index], nil
}

// Routes reads the proxy and the routes of every application, for "lpod
// proxy routes --json".
func Routes(ctx context.Context, host Host) (contract.ProxyRoutes, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	state, _, err := host.state(ctx)
	if err != nil {
		return contract.ProxyRoutes{}, err
	}

	caddyfile := host.caddyfile()
	payload := contract.ProxyRoutes{
		Contract: contract.Current,
		Proxy:    contract.ProxyLayout{ProxyState: state, Layout: Layout(caddyfile)},
		Routes:   []contract.ProxyRoute{},
	}

	if payload.Proxy.Layout == "handlers" {
		payload.Proxy.Domain = contract.String(WildcardDomain(caddyfile))
	}

	apps, err := siteApplications(routes.SitesDir(host.Home))
	if err != nil {
		return contract.ProxyRoutes{}, err
	}

	for _, app := range apps {
		stored, err := routes.Read(routes.SitesDir(host.Home), app)
		if err != nil {
			return contract.ProxyRoutes{}, err
		}

		settings, err := ondemand.Read(host.UnitDir, app)
		if err != nil {
			return contract.ProxyRoutes{}, err
		}

		for _, route := range routes.Build(stored, settings) {
			payload.Routes = append(payload.Routes, contract.ProxyRoute{Application: app, AppRoute: route})
		}
	}

	return payload, nil
}

// siteApplications are the applications with a site in the sites directory
// dir, in either layout, each once, in the order of their names.
func siteApplications(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	var apps []string

	for _, entry := range entries {
		ext := filepath.Ext(entry.Name())
		app := strings.TrimSuffix(entry.Name(), ext)

		// A file that isn't an application's site, such as the user's own
		// sites/extra.conf, is left alone...
		if !entry.Type().IsRegular() || (ext != ".caddy" && ext != ".Caddyfile") || names.Valid(app) != nil || slices.Contains(apps, app) {
			continue
		}

		apps = append(apps, app)
	}

	slices.Sort(apps)

	return apps, nil
}

// handlers matches the import of a wildcard site's handlers.
var handlers = regexp.MustCompile(`(?m)^[ \t]*import[ \t]+sites/\*\.caddy([ \t]|\r?$)`)

// Layout is how the Caddyfile caddyfile takes routes: "handlers" when it
// imports sites/*.caddy inside a wildcard site (*.home.example.com, with a
// certificate through a DNS challenge), or else "sites", a site per
// hostname from sites/*.Caddyfile.
func Layout(caddyfile []byte) string {
	if handlers.Match(caddyfile) {
		return "handlers"
	}

	return "sites"
}

// wildcard matches a wildcard site's address, such as
// "*.home.example.com {".
var wildcard = regexp.MustCompile(`(?m)^[ \t]*\*\.([A-Za-z0-9.-]+)([ \t]*,[^{\n]*)?[ \t]*\{[ \t]*\r?$`)

// WildcardDomain is the domain of the Caddyfile's first wildcard site, such
// as "home.example.com" for "*.home.example.com {", or "".
func WildcardDomain(caddyfile []byte) string {
	match := wildcard.FindSubmatch(caddyfile)
	if match == nil {
		return ""
	}

	return string(bytes.ToLower(match[1]))
}
