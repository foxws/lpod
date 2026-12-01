// Package routes implements "lpod APP routes --json": the hostnames the
// Pods proxy sends to an application, which "lpod APP routes set" stores
// on the "# lpod-routes:" line of the application's site.
package routes

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/marker"
	"github.com/foxws/lpod/internal/ondemand"
)

// prefix starts the line of a site with the routes it was written with.
const prefix = "# lpod-routes: "

// via is the only "via" a route can have: the main route.
const via = "main"

// SitesDir is where the Pods proxy reads the sites of the applications,
// in the home directory home.
func SitesDir(home string) string {
	return filepath.Join(home, ".config", "pods-proxy", "sites")
}

// Stored is a route as "lpod APP routes set" stores it.
type Stored struct {
	Role     string  `json:"role"`
	Host     string  `json:"host"`
	Upstream string  `json:"upstream"`
	Main     bool    `json:"main"`
	Via      *string `json:"via"`
}

// Read returns the stored routes of the application app in the sites
// directory dir (SitesDir), or none. The proxy's layout decides whether
// the site is "APP.caddy" or "APP.Caddyfile", and either is read, so
// switching layouts keeps the routes.
func Read(dir, app string) ([]Stored, error) {
	for _, name := range []string{app + ".caddy", app + ".Caddyfile"} {
		path := filepath.Join(dir, name)

		line, err := marker.Read(path, prefix)
		if errors.Is(err, fs.ErrNotExist) || (err == nil && line == "") {
			continue
		} else if err != nil {
			return nil, err
		}

		var stored []Stored
		if err := json.Unmarshal([]byte(line), &stored); err != nil {
			return nil, fmt.Errorf("lpod can't read the routes in %s: %w", path, err)
		}

		return stored, nil
	}

	return []Stored{}, nil
}

// List reads the routes of the application app, for "lpod APP routes
// --json", with its on-demand settings from the unit directory units
// (systemd.UnitDir).
func List(sites, units, app string) (contract.AppRoutes, error) {
	stored, err := Read(sites, app)
	if err != nil {
		return contract.AppRoutes{}, err
	}

	settings, err := ondemand.Read(units, app)
	if err != nil {
		return contract.AppRoutes{}, err
	}

	return contract.AppRoutes{Contract: contract.Current, Routes: Build(stored, settings)}, nil
}

// loopback is a listen address on the host only, which the proxy's
// container can't reach.
var loopback = regexp.MustCompile(`^(127\.|::1$)`)

// Build is the routes of stored with the target each one goes to. The main
// route of an on-demand application goes to its socket on the host, so a
// request wakes it, and a route via the main one goes where it goes. A
// socket on a loopback address can't be reached from the proxy's
// container, so the main route goes to the container then: it works while
// the application is awake, and gets a 502 while it sleeps.
func Build(stored []Stored, settings *ondemand.Settings) []contract.AppRoute {
	var main *string

	for _, route := range stored {
		if route.Main {
			target := route.Upstream
			if settings != nil && (settings.Listen == nil || !loopback.MatchString(*settings.Listen)) {
				target = "host.containers.internal:" + strconv.Itoa(settings.Port)
			}

			main = &target

			break
		}
	}

	routes := []contract.AppRoute{}

	for _, route := range stored {
		item := contract.AppRoute{Role: route.Role, Host: route.Host, Upstream: route.Upstream, Main: route.Main, Via: route.Via}

		if route.Main || (route.Via != nil && *route.Via == via) {
			item.Target = main
		} else {
			item.Target = &route.Upstream
		}

		routes = append(routes, item)
	}

	return routes
}

// DropIn is the proxy's drop-in that "lpod APP routes set" wrote for the
// application app, in the Quadlet directory dir (quadlet.Dir), which joins
// the proxy to the application's networks.
func DropIn(dir, app string) string {
	return filepath.Join(dir, "pods-proxy.container.d", "lpod-routes-"+app+".conf")
}

// Remove removes the routes lpod kept for the application app, for "lpod
// APP routes remove": its site in the sites directory sites, in either
// layout, and its drop-in of the proxy in the Quadlet directory quadlets.
// Pods 2.0 delivers routes itself, and restarts or reloads the proxy, so
// Remove doesn't. It says whether the drop-in was there, which systemd
// then needs to reload.
func Remove(sites, quadlets, app string) (bool, error) {
	for _, name := range []string{app + ".caddy", app + ".Caddyfile"} {
		if err := os.Remove(filepath.Join(sites, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}

	err := os.Remove(DropIn(quadlets, app))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}

	return err == nil, err
}
