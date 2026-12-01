package proxy

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"go.podman.io/podman/v6/pkg/systemd/parser"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/marker"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

// settingsPrefix starts the Caddyfile's line with the settings "proxy
// settings set" stored.
const settingsPrefix = "# lpod-proxy: "

// DNSSecret is the Podman secret with the API token of the proxy's DNS
// provider, and DNSImage the wildcard mode's image: Caddy with the DNS
// plugins, which caddy:2 doesn't have.
const (
	DNSSecret = "pods-proxy-dns-token"
	DNSImage  = "ghcr.io/foxws/pods-proxy:main"
)

// dnsEnv is the environment variable each DNS provider's plugin reads its
// token from.
var dnsEnv = map[string]string{"cloudflare": "CLOUDFLARE_API_TOKEN"}

// stored is what "proxy settings set" stored, of what "proxy settings"
// shows.
type stored struct {
	Mode        *string `json:"mode"`
	Email       *string `json:"email"`
	Domain      *string `json:"domain"`
	DNSProvider *string `json:"dns_provider"`
	Resolvers   *string `json:"resolvers"`
	Image       *string `json:"image"`
}

// Settings reads how the proxy gets its certificates, its ports and its
// image, for "lpod proxy settings --json": the settings lpod stored on the
// Caddyfile it wrote, or else what can be read from the Caddyfile and the
// proxy's Quadlet, so a form can start from them.
func Settings(ctx context.Context, host Host) (contract.ProxySettings, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	state, installed, err := host.state(ctx)
	if err != nil {
		return contract.ProxySettings{}, err
	}

	var unit *quadlet.Unit
	if installed != nil {
		loaded := quadlet.Load([]podman.Quadlet{*installed}, host.SearchDirs)[0]
		unit = &loaded
	}

	caddyfile := host.caddyfile()
	settings := contract.ProxyCertificates{}

	if line := marker.Find(caddyfile, settingsPrefix); line != "" {
		var s stored
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			return contract.ProxySettings{}, fmt.Errorf("lpod can't read the proxy's settings in its Caddyfile: %w", err)
		}

		settings = contract.ProxyCertificates{Managed: true, Mode: s.Mode, Email: s.Email, Domain: s.Domain, DNSProvider: s.DNSProvider, Resolvers: s.Resolvers, Image: s.Image}
	} else {
		settings = Detect(caddyfile, unit)
	}

	if unit != nil {
		settings.HTTPPort = PublishedPort(*unit, 80)
		settings.HTTPSPort = PublishedPort(*unit, 443)
	}

	provider := "cloudflare"
	if settings.DNSProvider != nil {
		provider = *settings.DNSProvider
	}

	settings.DNSToken = host.Podman.SecretExists(ctx, DNSSecret) || (unit != nil && passesSecret(*unit, dnsEnv[provider]))

	payload := contract.ProxySettings{
		Contract: contract.Current,
		Proxy:    state,
		Settings: settings,
		Host:     contract.ProxyHost{Scope: "rootless"},
	}

	if host.Rootful {
		payload.Host.Scope = "rootful"
	} else {
		payload.Host.UnprivilegedPortStart = portStart(host.ReadFile)
	}

	return payload, nil
}

// The lines of a Caddyfile that Detect reads.
var (
	autoHTTPSOff = regexp.MustCompile(`(?m)^[ \t]*auto_https[ \t]+off`)
	localCerts   = regexp.MustCompile(`(?m)^[ \t]*(local_certs|cert_issuer[ \t]+internal)([ \t]|\r?$)`)
	email        = regexp.MustCompile(`(?m)^[ \t]*email[ \t]+(\S+)`)
	acmeDNS      = regexp.MustCompile(`(?m)^[ \t]*acme_dns[ \t]+([a-z0-9_]+)`)
	resolvers    = regexp.MustCompile(`(?m)^[ \t]*resolvers[ \t]+([^{}\n]+[^\s{}])`)
)

// Detect reads the settings of a Caddyfile lpod didn't write, as far as
// they can be read from it and the proxy's Quadlet unit, nil when it isn't
// installed. Without a Caddyfile, the mode is null.
func Detect(caddyfile []byte, unit *quadlet.Unit) contract.ProxyCertificates {
	settings := contract.ProxyCertificates{
		Email:       first(email, caddyfile),
		DNSProvider: first(acmeDNS, caddyfile),
		Resolvers:   first(resolvers, caddyfile),
	}

	switch {
	case len(caddyfile) == 0:
	case Layout(caddyfile) == "handlers":
		settings.Mode = contract.String("wildcard")
		settings.Domain = contract.String(WildcardDomain(caddyfile))
	case autoHTTPSOff.Match(caddyfile) || (unit != nil && environment(*unit)["PROXY_SCHEME"] == "http"):
		settings.Mode = contract.String("http")
	case localCerts.Match(caddyfile):
		settings.Mode = contract.String("local")
	default:
		settings.Mode = contract.String("letsencrypt")
	}

	// Only an image a drop-in sets is an override, and the wildcard mode's
	// own image isn't one...
	if unit != nil {
		image := unit.Last("Image")
		wildcardsOwn := settings.Mode != nil && *settings.Mode == "wildcard" && image == DNSImage

		if image != ownImage(*unit) && !wildcardsOwn {
			settings.Image = contract.String(image)
		}
	}

	return settings
}

// ownImage is the Image= of the unit's own file, without its drop-ins.
func ownImage(unit quadlet.Unit) string {
	file, err := parser.ParseUnitFile(unit.Path)
	if err != nil {
		return ""
	}

	image, _ := file.Lookup(unit.Section(), "Image")

	return image
}

// environment is the unit's Environment=, with its drop-ins.
func environment(unit quadlet.Unit) map[string]string {
	values := map[string]string{}
	all, _ := unit.File.LookupAllKeyVal(unit.Section(), "Environment")

	for key, value := range all {
		if value != nil {
			values[key] = *value
		}
	}

	return values
}

// PublishedPort is the host port the unit publishes its container's port
// on over TCP, the last one when there are more, or nil. A PublishPort=
// is [[IP:][HOST]:]CONTAINER[/PROTOCOL], and an IPv6 address is in
// brackets.
func PublishedPort(unit quadlet.Unit, port int) *int {
	var published *int

	for _, value := range unit.All("PublishPort") {
		value, protocol, _ := strings.Cut(value, "/")
		if protocol != "" && protocol != "tcp" {
			continue
		}

		rest, container, ok := cutLast(value, ":")
		if !ok || container != strconv.Itoa(port) {
			continue
		}

		_, hostPort, _ := cutLast(rest, ":")
		if number, err := strconv.Atoi(hostPort); err == nil && number > 0 {
			published = &number
		}
	}

	return published
}

// passesSecret says whether the unit passes a secret as the environment
// variable env, other than lpod's own, which SecretExists checks.
func passesSecret(unit quadlet.Unit, env string) bool {
	for _, value := range unit.All("Secret") {
		fields := strings.Split(value, ",")
		if fields[0] == DNSSecret {
			continue
		}

		for _, field := range fields[1:] {
			if field == "target="+env {
				return true
			}
		}
	}

	return false
}

// portStart reads the lowest port rootless containers may publish, or nil.
func portStart(readFile func(string) ([]byte, error)) *int {
	content, err := readFile("/proc/sys/net/ipv4/ip_unprivileged_port_start")
	if err != nil {
		return nil
	}

	port, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		return nil
	}

	return &port
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return "", s, false
	}

	return s[:i], s[i+len(sep):], true
}

func first(pattern *regexp.Regexp, content []byte) *string {
	match := pattern.FindSubmatch(content)
	if match == nil {
		return nil
	}

	return contract.String(string(match[1]))
}
