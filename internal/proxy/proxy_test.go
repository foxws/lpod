package proxy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

func TestLayoutAndWildcardDomain(t *testing.T) {
	for _, test := range []struct {
		caddyfile, layout, domain string
	}{
		{"", "sites", ""},
		{"import sites/*.Caddyfile\n", "sites", ""},
		{"*.Home.Example.com {\n\timport sites/*.caddy\n}\n", "handlers", "home.example.com"},
		{"*.home.example.com, home.example.com {\r\n  import sites/*.caddy\r\n}\r\n", "handlers", "home.example.com"},
		// A commented import isn't one...
		{"# import sites/*.caddy\n", "sites", ""},
	} {
		if got := Layout([]byte(test.caddyfile)); got != test.layout {
			t.Errorf("Layout(%q) = %q, want %q", test.caddyfile, got, test.layout)
		}

		if got := WildcardDomain([]byte(test.caddyfile)); got != test.domain {
			t.Errorf("WildcardDomain(%q) = %q, want %q", test.caddyfile, got, test.domain)
		}
	}
}

func unit(t *testing.T, content string) quadlet.Unit {
	t.Helper()

	return quadlet.Parse(podman.Quadlet{Name: Quadlet}, content)
}

func TestPublishedPortIsTheLastTCPOne(t *testing.T) {
	proxy := unit(t, "[Container]\nPublishPort=80:80\nPublishPort=127.0.0.1:8080:80\nPublishPort=[::]:8443:443\nPublishPort=9443:443/udp\nPublishPort=443\n")

	if got := PublishedPort(proxy, 80); got == nil || *got != 8080 {
		t.Errorf("PublishedPort(80) = %v, want 8080", got)
	}

	if got := PublishedPort(proxy, 443); got == nil || *got != 8443 {
		t.Errorf("PublishedPort(443) = %v, want 8443", got)
	}

	if got := PublishedPort(unit(t, "[Container]\nPublishPort=8080:80\nPublishPort=\n"), 80); got != nil {
		t.Errorf("PublishedPort after an empty PublishPort= = %d, want nil", *got)
	}
}

func TestPassesSecretIgnoresLpodsOwn(t *testing.T) {
	if passesSecret(unit(t, "[Container]\nSecret=pods-proxy-dns-token,type=env,target=CLOUDFLARE_API_TOKEN\n"), "CLOUDFLARE_API_TOKEN") {
		t.Error("lpod's own secret counts as passed elsewhere")
	}

	if !passesSecret(unit(t, "[Container]\nSecret=cf,type=env,target=CLOUDFLARE_API_TOKEN\n"), "CLOUDFLARE_API_TOKEN") {
		t.Error("another secret with the target doesn't count")
	}
}

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, Quadlet)

	if err := os.WriteFile(path, []byte("[Container]\nImage=docker.io/library/caddy:2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	own := quadlet.Load([]podman.Quadlet{{Name: Quadlet, Path: path}}, nil)[0]
	dns := quadlet.Parse(podman.Quadlet{Name: Quadlet, Path: path}, "[Container]\nImage="+DNSImage+"\nEnvironment=PROXY_SCHEME=http\n")

	for _, test := range []struct {
		name      string
		caddyfile string
		unit      *quadlet.Unit
		want      contract.ProxyCertificates
	}{
		{"no Caddyfile", "", nil, contract.ProxyCertificates{}},
		{"letsencrypt", "{\n\temail you@example.test\n}\n", &own, contract.ProxyCertificates{Mode: contract.String("letsencrypt"), Email: contract.String("you@example.test")}},
		{"local", "{\n\tlocal_certs\n}\n", nil, contract.ProxyCertificates{Mode: contract.String("local")}},
		{"http from the unit", "{\n}\n", &dns, contract.ProxyCertificates{Mode: contract.String("http"), Image: contract.String(DNSImage)}},
		{"wildcard", "{\n\tacme_dns cloudflare {env.CLOUDFLARE_API_TOKEN}\n\tresolvers 1.1.1.1 8.8.8.8 {\n}\n*.home.example.com {\n\timport sites/*.caddy\n}\n", &dns, contract.ProxyCertificates{
			Mode: contract.String("wildcard"), Domain: contract.String("home.example.com"), DNSProvider: contract.String("cloudflare"), Resolvers: contract.String("1.1.1.1 8.8.8.8"),
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := Detect([]byte(test.caddyfile), test.unit); !reflect.DeepEqual(got, test.want) {
				t.Errorf("Detect = %s, want %s", show(got), show(test.want))
			}
		})
	}
}

func TestSiteApplications(t *testing.T) {
	dir := t.TempDir()

	for _, name := range []string{"b.caddy", "a.Caddyfile", "b.Caddyfile", "notes.txt", "-x.caddy"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Mkdir(filepath.Join(dir, "c.caddy"), 0o700); err != nil {
		t.Fatal(err)
	}

	apps, err := siteApplications(dir)
	if err != nil {
		t.Fatal(err)
	}

	if !reflect.DeepEqual(apps, []string{"a", "b"}) {
		t.Errorf("siteApplications = %v, want [a b]", apps)
	}

	if apps, err := siteApplications(filepath.Join(dir, "missing")); err != nil || apps != nil {
		t.Errorf("siteApplications of a missing directory = %v, %v", apps, err)
	}
}

func show(settings contract.ProxyCertificates) string {
	out, _ := json.Marshal(settings)

	return string(out)
}
