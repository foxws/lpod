// Package podman reads the host through the podman command, the same way a
// person would. Each method runs one podman command and decodes its JSON.
package podman

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"strconv"
	"strings"

	"github.com/foxws/lpod/internal/runner"
)

// Client runs podman. It's like a small service class in Laravel: the
// command it runs and the Run it runs it with are its dependencies.
type Client struct {
	// Binary is the podman to run, LPOD_PODMAN_BINARY or else "podman".
	Binary string
	Run    runner.Func
	// Combined runs the commands whose stdout and stderr are read
	// together, such as "podman logs". It's Run when it's nil.
	Combined runner.Func
	// Stream runs "podman exec", with its input and output.
	Stream runner.StreamFunc
	// UnitName names the unit Quadlet generates from a Quadlet of "podman
	// quadlet list", which reads ServiceName= from the file alone, while
	// Quadlet also reads it from the drop-ins. It's what Podman says when
	// it's nil.
	UnitName func(Quadlet) string
}

// New returns a Client for the podman that getenv names in
// LPOD_PODMAN_BINARY, or else the one on the PATH.
func New(getenv func(string) string, run runner.Func) Client {
	binary := getenv("LPOD_PODMAN_BINARY")
	if binary == "" {
		binary = "podman"
	}

	return Client{Binary: binary, Run: run, Combined: runner.Combined, Stream: runner.Stream}
}

// Info is the part of "podman info" lpod reads.
type Info struct {
	Host struct {
		NetworkBackend string `json:"networkBackend"`
	} `json:"host"`
	Store struct {
		GraphRoot       string `json:"graphRoot"`
		GraphDriverName string `json:"graphDriverName"`
	} `json:"store"`
}

// Container is the part of a container in "podman ps --all" lpod reads.
type Container struct {
	ID    string   `json:"Id"`
	Names []string `json:"Names"`
	// ImageID is the full ID of the image the container runs, which stays
	// the same when a pull moves the image's name to a newer one.
	ImageID string `json:"ImageID"`
	State   string `json:"State"`
	// Labels has PODMAN_SYSTEMD_UNIT, the unit of a container Quadlet
	// runs, and io.containers.autoupdate, its AutoUpdate= policy.
	Labels map[string]string `json:"Labels"`
	// IsInfra is a pod's infra container, which holds its namespaces.
	IsInfra bool `json:"IsInfra"`
	// Image is the reference the container was created from.
	Image string `json:"Image"`
	// Status is for people, such as "Up 2 hours (healthy)".
	Status   string `json:"Status"`
	ExitCode int    `json:"ExitCode"`
	// StartedAt is in seconds since the epoch, or 0.
	StartedAt int64 `json:"StartedAt"`
	// Pid is the container's main process on the host, or 0 when it
	// doesn't run.
	Pid int `json:"Pid"`
	// Pod is the ID of the container's pod, and PodName its name.
	Pod     string `json:"Pod"`
	PodName string `json:"PodName"`
	Ports   []Port `json:"Ports"`
	// Networks are the networks the container is attached to. A pod's
	// containers share its infra container's.
	Networks []string `json:"Networks"`
}

// Mount is a volume or a folder mounted into a container, from "podman
// container inspect".
type Mount struct {
	// Type is "volume" or "bind".
	Type string `json:"Type"`
	// Name is the volume's, and Source the folder or the volume's
	// mountpoint on the host.
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
	// RW is false for a read-only mount, and Options has "Z" or "z" for
	// one SELinux relabels.
	RW      bool     `json:"RW"`
	Options []string `json:"Options"`
}

// Inspected is the part of "podman container inspect" lpod reads.
type Inspected struct {
	ID     string  `json:"Id"`
	Name   string  `json:"Name"`
	Mounts []Mount `json:"Mounts"`
	// Created is a time such as "2026-11-17T10:00:00.123456789Z".
	Created string `json:"Created"`
	// ImageDigest is the digest of the image the container runs.
	ImageDigest string `json:"ImageDigest"`
	// RestartCount counts the restarts of Podman's own restart policy,
	// which a container systemd runs doesn't use.
	RestartCount int `json:"RestartCount"`
	Config       struct {
		User   string            `json:"User"`
		Labels map[string]string `json:"Labels"`
		// Env has the image's variables too, such as PATH.
		Env         []string     `json:"Env"`
		Healthcheck *Healthcheck `json:"Healthcheck"`
	} `json:"Config"`
	HostConfig struct {
		// Memory is the limit in bytes, or 0 for none.
		Memory        int64 `json:"Memory"`
		RestartPolicy struct {
			Name string `json:"Name"`
		} `json:"RestartPolicy"`
	} `json:"HostConfig"`
	State struct {
		Health *struct {
			Log []struct {
				// End is when the check finished, such as
				// "2026-11-15T12:21:55.123456789+01:00".
				End string `json:"End"`
			} `json:"Log"`
		} `json:"Health"`
	} `json:"State"`
	NetworkSettings struct {
		Networks map[string]struct {
			IPAddress string `json:"IPAddress"`
		} `json:"Networks"`
	} `json:"NetworkSettings"`
}

// Healthcheck is a container's health check.
type Healthcheck struct {
	// Test is the command, after "CMD" or "CMD-SHELL", or ["NONE"] for a
	// check that's turned off.
	Test []string `json:"Test"`
	// Interval is in nanoseconds.
	Interval int64 `json:"Interval"`
}

// Volume is a volume in "podman volume inspect --all".
type Volume struct {
	Name       string `json:"Name"`
	Driver     string `json:"Driver"`
	Mountpoint string `json:"Mountpoint"`
	// Options has "type" and "device" for a volume backed by a device or
	// an NFS share.
	Options   map[string]string `json:"Options"`
	Anonymous bool              `json:"Anonymous"`
}

// Network is a network in "podman network ls".
type Network struct {
	Name    string `json:"name"`
	Driver  string `json:"driver"`
	Subnets []struct {
		Subnet  string `json:"subnet"`
		Gateway string `json:"gateway"`
	} `json:"subnets"`
	DNSEnabled  bool `json:"dns_enabled"`
	Internal    bool `json:"internal"`
	IPv6Enabled bool `json:"ipv6_enabled"`
}

// Port is a port a container publishes on the host.
type Port struct {
	HostIP        string `json:"host_ip"`
	HostPort      int    `json:"host_port"`
	ContainerPort int    `json:"container_port"`
	Protocol      string `json:"protocol"`
	// Range is the number of ports from HostPort and ContainerPort on, 1
	// for one.
	Range int `json:"range"`
}

// String writes the port as the contract does, such as
// "0.0.0.0:8000->8080/tcp", or "0.0.0.0:8000-8009->8080-8089/tcp" for a
// range.
func (p Port) String() string {
	ip := cmp.Or(p.HostIP, "0.0.0.0")
	host, container := strconv.Itoa(p.HostPort), strconv.Itoa(p.ContainerPort)

	if p.Range > 1 {
		host += "-" + strconv.Itoa(p.HostPort+p.Range-1)
		container += "-" + strconv.Itoa(p.ContainerPort+p.Range-1)
	}

	return net.JoinHostPort(ip, host) + "->" + container + "/" + cmp.Or(p.Protocol, "tcp")
}

// Pod is a pod in "podman pod ps".
type Pod struct {
	ID   string `json:"Id"`
	Name string `json:"Name"`
	// Status is such as "Running", "Degraded" or "Exited".
	Status string `json:"Status"`
	// Created is a time such as "2026-11-17T10:00:00.123456789Z".
	Created  string            `json:"Created"`
	Labels   map[string]string `json:"Labels"`
	Networks []string          `json:"Networks"`
}

// Unit is the systemd unit Quadlet runs the pod with, or "".
func (p Pod) Unit() string {
	return p.Labels["PODMAN_SYSTEMD_UNIT"]
}

// Stat is what a running container uses, from "podman stats". The bytes
// read and written are totals since the container started.
type Stat struct {
	Name string `json:"Name"`
	// CPU is a percentage of one core.
	CPU float64 `json:"CPU"`
	// MemUsage and MemLimit are in bytes.
	MemUsage uint64 `json:"MemUsage"`
	MemLimit uint64 `json:"MemLimit"`
	// Network is by interface, and nil for a container without a network.
	Network     map[string]NetworkStat `json:"Network"`
	BlockInput  uint64                 `json:"BlockInput"`
	BlockOutput uint64                 `json:"BlockOutput"`
	PIDs        uint64                 `json:"PIDs"`
}

// NetworkStat is the bytes an interface received and sent.
type NetworkStat struct {
	RxBytes uint64 `json:"RxBytes"`
	TxBytes uint64 `json:"TxBytes"`
}

// Unit is the systemd unit Quadlet runs the container with, or "".
func (c Container) Unit() string {
	return c.Labels["PODMAN_SYSTEMD_UNIT"]
}

// Image is an image in "podman images --all".
type Image struct {
	ID string `json:"Id"`
	// Names are its references, such as "docker.io/library/valkey:9". A
	// dangling image has none.
	Names []string `json:"Names"`
	// Size is in bytes, or nil when Podman didn't say.
	Size *int64 `json:"Size"`
	// Created is in seconds since the epoch.
	Created int64 `json:"Created"`
	// ReadOnly is an image of an additional, read-only image store.
	ReadOnly bool `json:"ReadOnly"`
}

// Update is a container in "podman auto-update --dry-run". Raw keeps every
// key Podman printed, so lpod can store the entry as Podman wrote it.
type Update struct {
	ContainerID string
	// Updated is "pending" when the registry has a newer image.
	Updated string
	Raw     map[string]json.RawMessage
}

// Quadlet is an installed Quadlet in "podman quadlet list".
type Quadlet struct {
	// Name is the file name, such as "demo-app.container".
	Name string `json:"Name"`
	// UnitName is the service Quadlet generates, such as "demo-app.service".
	// ServiceName= sets it, so it comes from the file's author: pass it to
	// systemctl after "--".
	UnitName string `json:"UnitName"`
	Path     string `json:"Path"`
	Status   string `json:"Status"`
	// App is the application "podman quadlet install" installed it with,
	// or "" for a Quadlet installed on its own.
	App string `json:"App"`
}

// Ext is the type of the Quadlet, such as "container" or "volume".
func (q Quadlet) Ext() string {
	return strings.TrimPrefix(path.Ext(q.Name), ".")
}

// Base is the name without its extension, such as "demo-app".
func (q Quadlet) Base() string {
	return strings.TrimSuffix(q.Name, path.Ext(q.Name))
}

// Application is the application the Quadlet belongs to. A Quadlet
// installed on its own is an application of its own.
func (q Quadlet) Application() string {
	if q.App == "" {
		return q.Base()
	}

	return q.App
}

// RunsAService says whether the Quadlet's unit is a long-running service,
// which a .container, .pod or .kube is. The others run once and exit.
func (q Quadlet) RunsAService() bool {
	switch q.Ext() {
	case "container", "pod", "kube":
		return true
	}

	return false
}

// Info runs "podman info".
func (c Client) Info(ctx context.Context) (Info, error) {
	var info Info

	return info, c.json(ctx, &info, "info", "--format", "json")
}

// Containers runs "podman ps --all --pod": every container, running or
// not. Without --pod, Podman leaves PodName empty.
func (c Client) Containers(ctx context.Context) ([]Container, error) {
	var containers []Container

	return containers, c.json(ctx, &containers, "ps", "--all", "--pod", "--format", "json")
}

// Inspect runs "podman container inspect" for the containers ids. It runs
// nothing for none.
func (c Client) Inspect(ctx context.Context, ids []string) ([]Inspected, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	var inspected []Inspected

	return inspected, c.json(ctx, &inspected, append([]string{"container", "inspect", "--"}, ids...)...)
}

// Volumes runs "podman volume inspect --all".
func (c Client) Volumes(ctx context.Context) ([]Volume, error) {
	var volumes []Volume

	return volumes, c.json(ctx, &volumes, "volume", "inspect", "--all")
}

// Networks runs "podman network ls".
func (c Client) Networks(ctx context.Context) ([]Network, error) {
	var networks []Network

	return networks, c.json(ctx, &networks, "network", "ls", "--format", "json")
}

// Pods runs "podman pod ps".
func (c Client) Pods(ctx context.Context) ([]Pod, error) {
	var pods []Pod

	return pods, c.json(ctx, &pods, "pod", "ps", "--format", "json")
}

// Stats runs "podman stats" once, for the running containers. It's slow,
// since it reads each container's cgroup, so only call it where the CPU or
// memory is shown.
func (c Client) Stats(ctx context.Context) ([]Stat, error) {
	return c.stats(ctx, "stats", "--no-stream", "--format", "{{json .}}")
}

// StatsOf runs "podman stats" once, for the running container name only.
func (c Client) StatsOf(ctx context.Context, name string) (Stat, error) {
	stats, err := c.stats(ctx, "stats", "--no-stream", "--format", "{{json .}}", "--", name)
	if err != nil {
		return Stat{}, err
	}

	if len(stats) != 1 {
		return Stat{}, fmt.Errorf("podman stats printed %d containers for %s", len(stats), name)
	}

	return stats[0], nil
}

// Logs runs "podman logs" for the container name: its last lines, from
// stdout and stderr in the order it printed them, each after the time it
// printed it, such as "2026-11-18T11:06:40.123456789+01:00 Started".
func (c Client) Logs(ctx context.Context, name string, lines int) ([]byte, error) {
	run := c.Combined
	if run == nil {
		run = c.Run
	}

	return run(ctx, c.Binary, "logs", "--timestamps", "--tail", strconv.Itoa(lines), "--", name)
}

// stats runs "podman stats" with args, and reads what it prints.
func (c Client) stats(ctx context.Context, args ...string) ([]Stat, error) {
	out, err := c.Run(ctx, c.Binary, args...)
	if err != nil {
		return nil, err
	}

	// It prints a JSON object per line...
	var stats []Stat
	decoder := json.NewDecoder(bytes.NewReader(out))

	for decoder.More() {
		var stat Stat
		if err := decoder.Decode(&stat); err != nil {
			return nil, fmt.Errorf("can't read podman stats: %w", err)
		}

		stats = append(stats, stat)
	}

	return stats, nil
}

// ByUnit returns quadlets by the unit each one generates.
func ByUnit(quadlets []Quadlet) map[string]Quadlet {
	units := make(map[string]Quadlet, len(quadlets))
	for _, quadlet := range quadlets {
		units[quadlet.UnitName] = quadlet
	}

	return units
}

// Images runs "podman images --all", which includes the intermediate images
// of builds.
func (c Client) Images(ctx context.Context) ([]Image, error) {
	var images []Image

	return images, c.json(ctx, &images, "images", "--all", "--format", "json")
}

// AutoUpdateDryRun runs "podman auto-update --dry-run", which asks the
// registries whether the containers with an AutoUpdate= policy have a newer
// image, without pulling it. Podman prints nothing, or null, when no
// container has a policy.
func (c Client) AutoUpdateDryRun(ctx context.Context) ([]Update, error) {
	out, err := c.Run(ctx, c.Binary, "auto-update", "--dry-run", "--format", "json")
	if err != nil {
		return nil, err
	}

	var raw []map[string]json.RawMessage
	if text := strings.TrimSpace(string(out)); text != "" && text != "null" {
		if err := json.Unmarshal(out, &raw); err != nil {
			return nil, fmt.Errorf("can't read podman auto-update: %w", err)
		}
	}

	updates := make([]Update, 0, len(raw))

	for _, entry := range raw {
		update := Update{Raw: entry}
		_ = json.Unmarshal(entry["ContainerID"], &update.ContainerID)
		_ = json.Unmarshal(entry["Updated"], &update.Updated)
		updates = append(updates, update)
	}

	return updates, nil
}

// Secret is a secret in "podman secret inspect", without its value.
type Secret struct {
	ID   string `json:"ID"`
	Spec struct {
		Name   string `json:"Name"`
		Driver struct {
			Name string `json:"Name"`
		} `json:"Driver"`
	} `json:"Spec"`
	// UpdatedAt is a time such as "2026-11-17T10:00:00.123456789+01:00".
	UpdatedAt string `json:"UpdatedAt"`
}

// Secrets runs "podman secret ls" for the secrets' IDs, and then "podman
// secret inspect" for them, which has when each was last changed. Neither
// prints a secret's value. It runs no inspect when there are none.
func (c Client) Secrets(ctx context.Context) ([]Secret, error) {
	out, err := c.Run(ctx, c.Binary, "secret", "ls", "--quiet")
	if err != nil {
		return nil, err
	}

	ids := strings.Fields(string(out))
	if len(ids) == 0 {
		return nil, nil
	}

	var secrets []Secret

	return secrets, c.json(ctx, &secrets, append([]string{"secret", "inspect", "--"}, ids...)...)
}

// SecretExists says whether there's a secret named name. A podman that
// fails counts as no.
func (c Client) SecretExists(ctx context.Context, name string) bool {
	_, err := c.Run(ctx, c.Binary, "secret", "exists", "--", name)

	return err == nil
}

// Pull runs "podman pull" for ref, which has been checked (see
// images.ValidReference).
func (c Client) Pull(ctx context.Context, ref string) error {
	_, err := c.Run(ctx, c.Binary, "pull", "--quiet", "--", ref)

	return err
}

// RemoveImage runs "podman image rm" for the image id. Podman refuses an
// image a container uses.
func (c Client) RemoveImage(ctx context.Context, id string) error {
	_, err := c.Run(ctx, c.Binary, "image", "rm", "--", id)

	return err
}

// Prune runs "podman KIND prune --force", where kind is "image",
// "container", "volume" or "network", and returns what it removed: IDs, or
// the names of volumes and networks. Images are pruned with --all, so an
// image no container uses goes too, not only a dangling one.
func (c Client) Prune(ctx context.Context, kind string) ([]string, error) {
	args := []string{kind, "prune", "--force"}
	if kind == "image" {
		args = []string{"image", "prune", "--all", "--force"}
	}

	out, err := c.Run(ctx, c.Binary, args...)
	if err != nil {
		return nil, err
	}

	return strings.Fields(string(out)), nil
}

// Act runs "podman start", "stop" or "restart" for the container name,
// for a container Quadlet doesn't run.
func (c Client) Act(ctx context.Context, action, name string) error {
	_, err := c.Run(ctx, c.Binary, action, "--", name)

	return err
}

// Exec is a command to run in a container with "podman exec".
type Exec struct {
	Container string
	// Command is the command and its arguments.
	Command []string
	// User and Workdir are passed on when they're set.
	User    string
	Workdir string
	// Interactive passes stdin on to the command. Without it, the command
	// reads nothing.
	Interactive bool
}

// ExecError is the exit code podman exec gives its own errors before the
// exec session exists, such as a bad argument, rather than the command's.
const ExecError = 125

// ExecSessionError is the exit code, -1, that podman exec gives its errors
// once the exec session is set up but before the command starts, such as an
// unknown user. A command can exit with 255 too, so it's Podman's only when
// Podman's "Error: " line ends stderr (see IsExecError).
const ExecSessionError = 255

// IsExecError says whether podman exec's exit code and the stderr it ended
// with are Podman's own error, rather than the command's.
func IsExecError(code int, stderr string) bool {
	if code == ExecError {
		return true
	}

	lines := strings.Split(strings.TrimRight(stderr, "\n"), "\n")

	return code == ExecSessionError && strings.HasPrefix(lines[len(lines)-1], "Error: ")
}

// Exec runs e in its container, with stdin when e is interactive, and
// writes its output to stdout and stderr. It returns the exit code, which
// is ExecError for Podman's own errors.
func (c Client) Exec(ctx context.Context, e Exec, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	args := []string{"exec"}

	if e.Interactive {
		args = append(args, "--interactive")
	} else {
		stdin = nil
	}

	// A value is joined to its flag, so one that starts with "-" can't be
	// read as another flag...
	if e.User != "" {
		args = append(args, "--user="+e.User)
	}

	if e.Workdir != "" {
		args = append(args, "--workdir="+e.Workdir)
	}

	args = append(append(args, "--", e.Container), e.Command...)

	return c.Stream(ctx, stdin, stdout, stderr, c.Binary, args...)
}

// Remove runs "podman KIND rm" for name, where kind is "secret", "volume"
// or "network". Podman refuses a volume or network a container uses.
func (c Client) Remove(ctx context.Context, kind, name string) error {
	_, err := c.Run(ctx, c.Binary, kind, "rm", "--", name)

	return err
}

// CreateSecret runs "podman secret create" for name, with the driver,
// such as "file", and value as its stdin: the value never shows in the
// arguments, so not in the process list either. With replace, it replaces a
// secret of that name.
func (c Client) CreateSecret(ctx context.Context, name, driver string, replace bool, value io.Reader) error {
	args := []string{"secret", "create", "--driver=" + driver}
	if replace {
		args = append(args, "--replace")
	}

	args = append(args, "--", name, "-")

	var stderr bytes.Buffer

	code, err := c.Stream(ctx, value, io.Discard, &stderr, c.Binary, args...)
	if err != nil {
		return err
	}

	if code != 0 {
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")

		return fmt.Errorf("podman secret: %s", lines[len(lines)-1])
	}

	return nil
}

// Volume runs "podman volume inspect" for the volume name.
func (c Client) Volume(ctx context.Context, name string) (Volume, error) {
	var volumes []Volume
	if err := c.json(ctx, &volumes, "volume", "inspect", "--", name); err != nil {
		return Volume{}, err
	}

	if len(volumes) != 1 {
		return Volume{}, fmt.Errorf("podman volume inspect printed %d volumes for %s", len(volumes), name)
	}

	return volumes[0], nil
}

// RunningWith runs "podman ps" for the running containers that mount the
// volume name.
func (c Client) RunningWith(ctx context.Context, volume string) ([]Container, error) {
	var containers []Container

	return containers, c.json(ctx, &containers, "ps", "--filter", "volume="+volume, "--format", "json")
}

// ExportVolume runs "podman volume export" for the volume name, which
// writes its contents to stdout as a tar archive, and returns what Podman
// said on stderr when it fails.
func (c Client) ExportVolume(ctx context.Context, name string, stdout io.Writer) error {
	var stderr bytes.Buffer

	code, err := c.Stream(ctx, nil, stdout, &stderr, c.Binary, "volume", "export", "--", name)
	if err != nil && strings.Contains(err.Error(), "broken pipe") {
		return errors.New("the archive's reader stopped reading before its end")
	} else if err != nil {
		return err
	}

	if code != 0 {
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")

		return fmt.Errorf("podman volume export: %s", lines[len(lines)-1])
	}

	return nil
}

// Quadlets runs "podman quadlet list": the Quadlets installed for this user,
// or for the system as root. Each has the unit UnitName gives it, so every
// command acts on the unit Quadlet generates.
func (c Client) Quadlets(ctx context.Context) ([]Quadlet, error) {
	var quadlets []Quadlet

	if err := c.json(ctx, &quadlets, "quadlet", "list", "--format", "json"); err != nil {
		return nil, err
	}

	if c.UnitName != nil {
		for i := range quadlets {
			quadlets[i].UnitName = c.UnitName(quadlets[i])
		}
	}

	return quadlets, nil
}

// json runs podman with args and decodes its stdout into v. Podman prints
// "null" for an empty list, which leaves v as it is.
func (c Client) json(ctx context.Context, v any, args ...string) error {
	out, err := c.Run(ctx, c.Binary, args...)
	if err != nil {
		return err
	}

	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("can't read podman %s: %w", args[0], err)
	}

	return nil
}
