package quadlet

import (
	"strings"

	"go.podman.io/podman/v6/pkg/specgenutilexternal"

	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
)

// serviceCommands are the [Service] keys whose commands systemd runs on the
// host, as the user, outside any container.
var serviceCommands = []string{"ExecCondition", "ExecStartPre", "ExecStart", "ExecStartPost", "ExecReload", "ExecStop", "ExecStopPost"}

// podmanArgs are the keys Quadlet passes to Podman without checking them,
// which can add mounts of their own, such as "PodmanArgs=-v /:/host", or
// load a containers.conf module that does.
var podmanArgs = []string{"PodmanArgs", "GlobalArgs", "ContainersConfModule"}

// HostAccess is what files reach on the host beyond their containers, for
// "lpod quadlet check": the host folders they bind-mount, the host devices
// a container gets, the commands they run on the host, the arguments
// Quadlet passes to Podman unchecked, and a kube's YAML or a build's
// Containerfile and context, whose own paths lpod doesn't read. A drop-in is
// read as its Quadlet's type, on its own, so what it adds is under its name,
// and what it resets still shows. Values are as the files write them, specifiers and all. It only shows
// them, so a tool such as Pods can ask before installing: lpod refuses
// none of them.
func HostAccess(files []File) []contract.HostAccess {
	access := []contract.HostAccess{}

	for _, file := range files {
		name := file.Name
		if quadlet, isDropin := dropinOf(name); isDropin {
			name = quadlet
		}

		unit := Parse(podman.Quadlet{Name: name}, file.Content)
		add := func(kind, key string, values []string) {
			for _, value := range values {
				if value != "" {
					access = append(access, contract.HostAccess{File: file.Name, Kind: kind, Key: key, Value: value})
				}
			}
		}

		switch unit.Ext() {
		case "container", "pod":
			add("bind", "Volume", filter(unit.All("Volume"), bindVolume))
			add("bind", "Mount", filter(unit.All("Mount"), bindMount))
			add("bind", "Rootfs", unit.All("Rootfs"))

			// Only a container takes AddDevice=, such as /dev/dri or a CDI
			// device like nvidia.com/gpu=all: Podman's [Pod] has no such
			// key...
			if unit.Ext() == "container" {
				add("device", "AddDevice", unit.All("AddDevice"))
			}
		case "volume":
			add("bind", "Device", filter(unit.All("Device"), hostSource))
		case "kube":
			add("kube", "Yaml", unit.All("Yaml"))
		case "build":
			add("bind", "Volume", filter(unit.All("Volume"), bindVolume))
			add("build", "File", unit.All("File"))
			add("build", "SetWorkingDirectory", unit.All("SetWorkingDirectory"))
		case "network", "image":
			// They have no paths of their own to show, only what every
			// Quadlet can have, below...
		default:
			// An .env or a kube's YAML isn't a Quadlet...
			continue
		}

		for _, key := range podmanArgs {
			add("podman_args", key, unit.All(key))
		}

		for _, key := range serviceCommands {
			add("command", key, unit.File.LookupAll("Service", key))
		}
	}

	return access
}

// filter is the values keep is true for.
func filter(values []string, keep func(string) bool) []string {
	var kept []string

	for _, value := range values {
		if keep(value) {
			kept = append(kept, value)
		}
	}

	return kept
}

// hostSource says whether source is a path on the host: absolute, relative
// to the Quadlet's folder ("./config"), or starting with a specifier, such
// as "%h/Code". Anything else is a volume's name.
func hostSource(source string) bool {
	return strings.HasPrefix(source, "/") || strings.HasPrefix(source, ".") || strings.HasPrefix(source, "%")
}

// bindVolume says whether Volume=SOURCE:DESTINATION[:OPTIONS] mounts a host
// folder. A lone path is an anonymous volume, inside the container.
func bindVolume(value string) bool {
	source, _, ok := strings.Cut(value, ":")

	return ok && hostSource(source)
}

// bindMount says whether Mount= mounts paths of the host: with type=bind, or
// type=glob, which bind-mounts each path that matches. Podman's own parser
// reads the type, quotes included, and a value it can't read counts too.
func bindMount(value string) bool {
	kind, _, err := specgenutilexternal.FindMountType(value)

	return err != nil || kind == "bind" || kind == "glob"
}
