package quadlet

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHostAccess(t *testing.T) {
	files := []File{
		{Name: "web.container", Content: "[Container]\nImage=docker.io/library/nginx\n" +
			"Volume=web-data.volume:/data\nVolume=web-cache:/cache\nVolume=/tmp\n" +
			"Volume=%h/Code:/app:Z\nVolume=./config:/etc/nginx:ro\n" +
			"Mount=type=volume,source=x,target=/x\nMount=type=bind,source=/srv,target=/srv\n" +
			"AddDevice=/dev/dri\nAddDevice=nvidia.com/gpu=all\n" +
			"PodmanArgs=-v /:/host\n\n[Service]\nExecStartPre=/bin/sh -c 'mkdir -p %h/Code'\n"},
		{Name: "web-data.volume", Content: "[Volume]\nType=none\nOptions=bind\nDevice=%h/data\n"},
		{Name: "named.volume", Content: "[Volume]\n"},
		{Name: "web.pod", Content: "[Pod]\nAddDevice=/dev/dri\n"},
		{Name: "app.kube", Content: "[Kube]\nYaml=app.yaml\n"},
		{Name: "app.yaml", Content: "apiVersion: v1\n"},
		{Name: ".env", Content: "ExecStart=nothing\n"},
	}

	got, _ := json.Marshal(HostAccess(files))
	want := `[` +
		`{"file":"web.container","kind":"bind","key":"Volume","value":"%h/Code:/app:Z"},` +
		`{"file":"web.container","kind":"bind","key":"Volume","value":"./config:/etc/nginx:ro"},` +
		`{"file":"web.container","kind":"bind","key":"Mount","value":"type=bind,source=/srv,target=/srv"},` +
		`{"file":"web.container","kind":"device","key":"AddDevice","value":"/dev/dri"},` +
		`{"file":"web.container","kind":"device","key":"AddDevice","value":"nvidia.com/gpu=all"},` +
		`{"file":"web.container","kind":"podman_args","key":"PodmanArgs","value":"-v /:/host"},` +
		`{"file":"web.container","kind":"command","key":"ExecStartPre","value":"/bin/sh -c 'mkdir -p %h/Code'"},` +
		`{"file":"web-data.volume","kind":"bind","key":"Device","value":"%h/data"},` +
		`{"file":"app.kube","kind":"kube","key":"Yaml","value":"app.yaml"}]`

	if string(got) != want {
		t.Errorf("HostAccess() =\n%s\nwant\n%s", got, want)
	}
}

func TestHostAccessNone(t *testing.T) {
	got, _ := json.Marshal(HostAccess([]File{{Name: "hello.container", Content: "[Container]\nImage=docker.io/library/hello-world\n"}}))
	if string(got) != "[]" {
		t.Errorf("HostAccess() = %s, want []", got)
	}
}

// hostAccess is the kind, key and value of what the file name with content
// reaches on the host.
func hostAccess(name, content string) string {
	var lines []string
	for _, access := range HostAccess([]File{{Name: name, Content: content}}) {
		lines = append(lines, access.Kind+" "+access.Key+" "+access.Value)
	}

	return strings.Join(lines, "\n")
}

func TestHostAccessOfEveryType(t *testing.T) {
	for _, test := range []struct{ name, content, want string }{
		{"web.network", "[Network]\nPodmanArgs=--opt x\n[Service]\nExecStartPre=/bin/true\n", "podman_args PodmanArgs --opt x\ncommand ExecStartPre /bin/true"},
		{"web.image", "[Image]\nImage=nginx\nGlobalArgs=--log-level=debug\n[Service]\nExecStartPre=/bin/true\n", "podman_args GlobalArgs --log-level=debug\ncommand ExecStartPre /bin/true"},
		{"web.build", "[Build]\nImageTag=web\nFile=/srv/Containerfile\nSetWorkingDirectory=unit\nVolume=/srv:/srv\nVolume=cache:/cache\n", "bind Volume /srv:/srv\nbuild File /srv/Containerfile\nbuild SetWorkingDirectory unit"},
		{"web.container", "[Container]\nMount=type=glob,src=/srv/*,dst=/srv\n", "bind Mount type=glob,src=/srv/*,dst=/srv"},
		{"web.container", "[Container]\nMount=\"type=bind\",src=/srv,dst=/srv\n", `bind Mount "type=bind",src=/srv,dst=/srv`},
		{"web.container", "[Container]\nMount=src=data,dst=/srv\nMount=type=tmpfs,dst=/tmp\n", ""},
		{"web.container.d/local.conf", "[Container]\nVolume=/srv:/srv\n[Service]\nExecStartPre=/bin/true\n", "bind Volume /srv:/srv\ncommand ExecStartPre /bin/true"},
		{"web.network.d/local.conf", "[Service]\nExecStartPre=/bin/true\n", "command ExecStartPre /bin/true"},
	} {
		if got := hostAccess(test.name, test.content); got != test.want {
			t.Errorf("%s reaches:\n%s\nwant:\n%s", test.name, got, test.want)
		}
	}
}
