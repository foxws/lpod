package mounts

import (
	"reflect"
	"testing"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
)

var testSpecifiers = Specifiers{Home: "/home/blue", RuntimeDir: "/run/user/1000", User: "blue", UID: 1000}

func TestBinds(t *testing.T) {
	unit := quadlet.Parse(podman.Quadlet{Name: "proxy.container", Path: "/quadlets/proxy/proxy.container"}, `[Container]
Volume=%h/.config/proxy:/etc/caddy:rw,z
Volume=proxy-data.volume:/data
Volume=proxy-cache:/cache
Volume=/anonymous
Volume=./certs:/certs:ro,Z
Volume=%t/socket:/run/socket
Volume=/srv/%U-%u/100%%:/srv/percent
Volume=%E/state:/state
Mount=type=bind,src=/opt/assets,dst=/assets,readonly
Mount=type=bind,source=/opt/share,target=/share/,ro=false
Mount=type=volume,source=named,destination=/named
Mount=type=tmpfs,destination=/tmp
`)

	want := []Bind{
		{Source: "/home/blue/.config/proxy", Destination: "/etc/caddy"},
		{Source: "/quadlets/proxy/certs", Destination: "/certs", ReadOnly: true},
		{Source: "/run/user/1000/socket", Destination: "/run/socket"},
		{Source: "/srv/1000-blue/100%", Destination: "/srv/percent"},
		{Source: "/opt/assets", Destination: "/assets", ReadOnly: true},
		{Source: "/opt/share", Destination: "/share"},
	}

	if got := Binds(unit, testSpecifiers); !reflect.DeepEqual(got, want) {
		t.Errorf("Binds() = %+v, want %+v", got, want)
	}
}

func TestBindsResetByAnEmptyVolume(t *testing.T) {
	unit := quadlet.Parse(podman.Quadlet{Name: "proxy.container", Path: "/quadlets/proxy.container"}, "[Container]\nVolume=/old:/etc/caddy\nVolume=\nVolume=/new:/etc/caddy\n")

	want := []Bind{{Source: "/new", Destination: "/etc/caddy"}}

	if got := Binds(unit, testSpecifiers); !reflect.DeepEqual(got, want) {
		t.Errorf("Binds() = %+v, want %+v", got, want)
	}
}

func TestExpand(t *testing.T) {
	tests := map[string]struct {
		value string
		want  string
		ok    bool
	}{
		"no specifier":      {value: "/srv/app", want: "/srv/app", ok: true},
		"home":              {value: "%h/app", want: "/home/blue/app", ok: true},
		"percent":           {value: "/100%%", want: "/100%", ok: true},
		"unknown specifier": {value: "%E/app"},
		"trailing percent":  {value: "/app%"},
	}

	// A missing value leaves the mount out, rather than %t/app being /app...
	for value, specifiers := range map[string]Specifiers{
		"%t/app": {Home: "/home/blue", User: "blue"},
		"%h/app": {RuntimeDir: "/run/user/1000", User: "blue"},
		"/%u":    {Home: "/home/blue", RuntimeDir: "/run/user/1000"},
	} {
		if got, ok := expand(value, specifiers); ok {
			t.Errorf("expand(%q) without its value = %q, want it refused", value, got)
		}
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, ok := expand(test.value, testSpecifiers)
			if got != test.want || ok != test.ok {
				t.Errorf("expand(%q) = %q, %v, want %q, %v", test.value, got, ok, test.want, test.ok)
			}
		})
	}
}
