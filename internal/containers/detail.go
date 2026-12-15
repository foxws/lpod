package containers

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/cgroup"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/journal"
	"github.com/foxws/lpod/internal/names"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
)

// Sources are what "lpod container NAME inspect|logs|stats" read the host
// with.
type Sources struct {
	Podman  podman.Client
	Systemd systemd.Client
	Journal journal.Reader
	// Dirs are where Quadlet reads drop-ins from (see quadlet.SearchDirs).
	Dirs []string
	// Root is the file system the memory limit is read from (/proc and
	// /sys/fs/cgroup), or nil to read only what Podman says.
	Root fs.FS
}

// found is the container a command was asked about.
type found struct {
	podman.Container
	// Summary is the container as "lpod containers" lists it, without
	// its CPU and memory.
	Summary contract.Container
	// Quadlet is the Quadlet that runs it, when one does.
	Quadlet *podman.Quadlet
}

// find reads the containers and Quadlets, and finds name among the
// containers: by its name, or by its ID or the start of it, at least as
// much of it as Podman shows (12 characters). A pod's infra container
// isn't one. Only the container found reaches Podman afterwards, not name.
func find(ctx context.Context, client podman.Client, name string) (found, error) {
	if err := names.Valid(name); err != nil {
		return found{}, err
	}

	containers, err := client.Containers(ctx)
	if err != nil {
		return found{}, err
	}

	quadlets, err := client.Quadlets(ctx)
	if err != nil {
		return found{}, err
	}

	units := podman.ByUnit(quadlets)

	for _, container := range containers {
		if container.IsInfra || !named(container, name) {
			continue
		}

		result := found{Container: container, Summary: describe(container, units, nil)}

		if q, ok := units[container.Unit()]; ok && container.Unit() != "" {
			result.Quadlet = &q
		}

		return result, nil
	}

	return found{}, fmt.Errorf("No container named %s.", name) //nolint:staticcheck // printed as it is
}

// findByQuadlet reads the containers and Quadlets, and finds the container
// of the installed container Quadlet file, such as "hello-worker.container",
// by the unit Quadlet runs it with, so ContainerName= and ServiceName=
// count. It's an error when no container of the Quadlet is there, such as
// before its unit first started.
func findByQuadlet(ctx context.Context, client podman.Client, file string) (found, error) {
	if err := names.Valid(file); err != nil || !strings.HasSuffix(file, ".container") {
		return found{}, fmt.Errorf("Invalid Quadlet: %s. Name a container Quadlet, such as NAME.container.", file) //nolint:staticcheck // printed as it is
	}

	quadlets, err := client.Quadlets(ctx)
	if err != nil {
		return found{}, err
	}

	var installed []podman.Quadlet
	for _, quadlet := range quadlets {
		if quadlet.Name == file {
			installed = append(installed, quadlet)
		}
	}

	switch {
	case len(installed) == 0:
		return found{}, fmt.Errorf("No Quadlet named %s is installed.", file) //nolint:staticcheck // printed as it is
	case len(installed) > 1:
		return found{}, fmt.Errorf("%s is installed more than once, so name its container instead.", file) //nolint:staticcheck // printed as it is
	case installed[0].UnitName == "":
		return found{}, fmt.Errorf("Podman can't read %s, so it runs no container.", file) //nolint:staticcheck // printed as it is
	}

	containers, err := client.Containers(ctx)
	if err != nil {
		return found{}, err
	}

	units := podman.ByUnit(quadlets)

	for _, container := range containers {
		if container.IsInfra || container.Unit() != installed[0].UnitName {
			continue
		}

		return found{Container: container, Summary: describe(container, units, nil), Quadlet: &installed[0]}, nil
	}

	return found{}, fmt.Errorf("%s has no container, so start it first.", file) //nolint:staticcheck // printed as it is
}

// named says whether name is the container's name, or its ID or the start
// of it, at least 12 characters of it.
func named(container podman.Container, name string) bool {
	return slices.Contains(container.Names, name) || (len(name) >= 12 && strings.HasPrefix(container.ID, name))
}

// Inspect describes the container name for "lpod container NAME inspect
// --json": what "lpod containers" lists, with its CPU and memory, and what
// "podman container inspect" and its Quadlet say. Only this container's
// stats are read, and only when it runs.
func Inspect(ctx context.Context, sources Sources, name string) (contract.ContainerInspect, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	container, err := find(ctx, sources.Podman, name)
	if err != nil {
		return contract.ContainerInspect{}, err
	}

	inspected, err := sources.Podman.Inspect(ctx, []string{container.ID})
	if err != nil {
		return contract.ContainerInspect{}, err
	}

	if len(inspected) != 1 {
		return contract.ContainerInspect{}, fmt.Errorf("podman container inspect printed %d containers for %s", len(inspected), name)
	}

	// Without the stats, as on a host whose cgroups don't allow them, the
	// rest is still worth showing...
	if container.State == "running" {
		if stat, err := sources.Podman.StatsOf(ctx, container.Summary.Name); err == nil {
			container.Summary.CPU, container.Summary.Memory = &stat.CPU, &stat.MemUsage

			if sources.Root != nil {
				container.Summary.MemoryLimit = cgroup.Limit(stat.MemLimit, cgroup.MemoryMax(sources.Root, container.Pid), cgroup.MemTotal(sources.Root))
			}
		}
	}

	var unit *quadlet.Unit
	restarts := -1

	if container.Quadlet != nil {
		loaded := quadlet.Load([]podman.Quadlet{*container.Quadlet}, sources.Dirs)[0]
		unit = &loaded

		shown, err := sources.Systemd.Show(ctx, []string{container.Quadlet.UnitName}, "NRestarts")
		if err == nil {
			if n, err := strconv.Atoi(systemd.ByID(shown, container.Quadlet.UnitName)["NRestarts"]); err == nil {
				restarts = n
			}
		}
	}

	return contract.ContainerInspect{Contract: contract.Current, Container: Detail(container.Summary, inspected[0], unit, restarts)}, nil
}

// usualVariables are the variables nearly every container has, which only
// clutter the environment of a container Quadlet doesn't run.
var usualVariables = []string{"PATH", "HOSTNAME", "HOME", "TERM", "container"}

// Detail is summary with what inspected and the container's Quadlet unit
// say about it. unit is nil for a container Quadlet doesn't run, and
// restarts is systemd's count for its unit, or -1 when systemd didn't say.
func Detail(summary contract.Container, inspected podman.Inspected, unit *quadlet.Unit, restarts int) contract.ContainerDetail {
	detail := contract.ContainerDetail{
		Container:   summary,
		CreatedAt:   contract.ParseTime(inspected.Created),
		Restarts:    inspected.RestartCount,
		User:        contract.String(inspected.Config.User),
		AutoUpdate:  contract.String(inspected.Config.Labels["io.containers.autoupdate"]),
		Digest:      contract.String(inspected.ImageDigest),
		HealthCheck: healthCheck(inspected),
		Mounts:      []contract.ContainerMount{},
		Networks:    []contract.ContainerNetwork{},
		Secrets:     []contract.ContainerSecret{},
		Environment: []contract.EnvironmentVariable{},
	}

	// A container that doesn't run, or whose stats lpod couldn't read, has
	// the limit Podman gave it (Memory=)...
	if detail.MemoryLimit == nil && inspected.HostConfig.Memory > 0 {
		limit := uint64(inspected.HostConfig.Memory)
		detail.MemoryLimit = &limit
	}

	if restarts >= 0 {
		detail.Restarts = restarts
	}

	for _, mount := range inspected.Mounts {
		source := mount.Source
		if mount.Type == "volume" {
			source = mount.Name
		}

		mode := []string{"ro"}
		if mount.RW {
			mode = []string{"rw"}
		}

		for _, option := range mount.Options {
			if option == "Z" || option == "z" {
				mode = append(mode, option)
			}
		}

		detail.Mounts = append(detail.Mounts, contract.ContainerMount{Type: mount.Type, Source: source, Destination: mount.Destination, Mode: strings.Join(mode, ",")})
	}

	for name, network := range inspected.NetworkSettings.Networks {
		detail.Networks = append(detail.Networks, contract.ContainerNetwork{Name: name, IP: contract.String(network.IPAddress)})
	}

	slices.SortFunc(detail.Networks, func(a, b contract.ContainerNetwork) int { return cmp.Compare(a.Name, b.Name) })

	if unit == nil {
		detail.RestartPolicy = contract.String(inspected.HostConfig.RestartPolicy.Name)
		detail.Environment = containerEnvironment(inspected.Config.Env)

		return detail
	}

	// systemd restarts the unit, by its Restart= in [Service], which is
	// "no" when it's not set...
	restart, ok := unit.File.Lookup("Service", "Restart")
	if !ok || restart == "" {
		restart = "no"
	}

	detail.RestartPolicy = &restart

	// A .kube's containers are described by its YAML, not the Quadlet...
	if unit.Ext() != "container" {
		detail.Environment = containerEnvironment(inspected.Config.Env)

		return detail
	}

	detail.Secrets = secrets(unit.All("Secret"))
	detail.Environment = quadletEnvironment(unit.File.LookupAllArgs("Container", "Environment"))

	return detail
}

// healthCheck is the container's health check, or nil when it has none or
// it's turned off.
func healthCheck(inspected podman.Inspected) *contract.HealthCheck {
	check := inspected.Config.Healthcheck
	if check == nil || len(check.Test) == 0 || check.Test[0] == "NONE" {
		return nil
	}

	described := &contract.HealthCheck{Command: strings.Join(check.Test[1:], " ")}

	if check.Interval > 0 {
		interval := strconv.FormatInt(int64(time.Duration(check.Interval)/time.Second), 10) + "s"
		described.Interval = &interval
	}

	if health := inspected.State.Health; health != nil && len(health.Log) > 0 {
		described.LastCheck = contract.ParseTime(health.Log[len(health.Log)-1].End)
	}

	return described
}

// secrets are a Quadlet's Secret= values, such as
// "db-password,type=env,target=DB_PASSWORD". A secret is mounted as a file
// by default, and its target is its name.
func secrets(values []string) []contract.ContainerSecret {
	listed := []contract.ContainerSecret{}

	for _, value := range values {
		parts := strings.Split(value, ",")
		if parts[0] == "" {
			continue
		}

		secret := contract.ContainerSecret{Name: parts[0], Type: "mount", Target: parts[0]}

		for _, option := range parts[1:] {
			if key, value, ok := strings.Cut(option, "="); ok && value != "" {
				switch key {
				case "type":
					secret.Type = value
				case "target":
					secret.Target = value
				}
			}
		}

		listed = append(listed, secret)
	}

	return listed
}

// quadletEnvironment is the variables of a Quadlet's Environment= lines,
// split into words as Quadlet splits them, in the order they're first set.
// A later value of a variable replaces an earlier one, and a name without
// a value, which passes on the host's, is left out.
func quadletEnvironment(words []string) []contract.EnvironmentVariable {
	variables := []contract.EnvironmentVariable{}
	index := map[string]int{}

	for _, word := range words {
		name, value, ok := strings.Cut(word, "=")
		if !ok || name == "" {
			continue
		}

		if i, seen := index[name]; seen {
			variables[i].Value = value

			continue
		}

		index[name] = len(variables)
		variables = append(variables, contract.EnvironmentVariable{Name: name, Value: value})
	}

	return variables
}

// containerEnvironment is the container's own variables, without the usual
// ones.
func containerEnvironment(env []string) []contract.EnvironmentVariable {
	variables := []contract.EnvironmentVariable{}

	for _, variable := range env {
		name, value, ok := strings.Cut(variable, "=")
		if ok && name != "" && !slices.Contains(usualVariables, name) {
			variables = append(variables, contract.EnvironmentVariable{Name: name, Value: value})
		}
	}

	return variables
}

// errNotRunning is the message for the stats of a container that doesn't
// run.
func errNotRunning(name string) error {
	return fmt.Errorf("%s isn't running, so it has no stats.", name) //nolint:staticcheck // printed as it is
}

// Stats samples what the container name uses, once, for "lpod container
// NAME stats --json". now is the time of the sample. The memory limit is
// the lower of Podman's and its cgroups' in root, when root isn't nil.
func Stats(ctx context.Context, client podman.Client, root fs.FS, name string, now func() time.Time) (contract.ContainerStats, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	container, err := find(ctx, client, name)
	if err != nil {
		return contract.ContainerStats{}, err
	}

	if container.State != "running" {
		return contract.ContainerStats{}, errNotRunning(name)
	}

	stat, err := client.StatsOf(ctx, container.Summary.Name)
	if err != nil {
		return contract.ContainerStats{}, err
	}

	usage := Usage(stat, now())

	// memory_limit is a number in the contract, so without a limit it
	// stays the host's memory, as Podman reports it...
	if root != nil {
		if limit := cgroup.MemoryMax(root, container.Pid); limit > 0 && limit < usage.MemoryLimit {
			usage.MemoryLimit = limit
		}
	}

	return contract.ContainerStats{Contract: contract.Current, Stats: usage}, nil
}

// Usage is stat as the contract has it, sampled at sampledAt.
func Usage(stat podman.Stat, sampledAt time.Time) contract.ContainerUsage {
	usage := contract.ContainerUsage{
		CPU:         stat.CPU,
		Memory:      stat.MemUsage,
		MemoryLimit: stat.MemLimit,
		BlockIn:     stat.BlockInput,
		BlockOut:    stat.BlockOutput,
		PIDs:        stat.PIDs,
		SampledAt:   contract.Time{Time: sampledAt.Truncate(time.Second)},
	}

	if stat.Network != nil {
		var in, out uint64

		for _, network := range stat.Network {
			in += network.RxBytes
			out += network.TxBytes
		}

		usage.NetIn, usage.NetOut = &in, &out
	}

	return usage
}

// Logs reads the last lines the container name logged, for "lpod container
// NAME logs --json": from its unit's journal when Quadlet runs it, and else
// from Podman.
func Logs(ctx context.Context, sources Sources, name string, lines int) (contract.Journal, error) {
	if err := journal.ValidLines(lines); err != nil {
		return contract.Journal{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	container, err := find(ctx, sources.Podman, name)
	if err != nil {
		return contract.Journal{}, err
	}

	var entries []contract.JournalEntry

	if container.Quadlet != nil {
		entries, err = sources.Journal.Read(ctx, "--unit="+container.Quadlet.UnitName, "--lines="+strconv.Itoa(lines))
	} else {
		var out []byte
		if out, err = sources.Podman.Logs(ctx, container.ID, lines); err == nil {
			entries = PodmanLogs(out, container.Summary.Name)
		}
	}

	if err != nil {
		return contract.Journal{}, err
	}

	return contract.Journal{Contract: contract.Current, Entries: entries}, nil
}

// PodmanLogs reads what "podman logs --timestamps" printed as the entries
// of the container name. A line without a time Podman wrote, such as one
// it cut, has a null time.
func PodmanLogs(out []byte, name string) []contract.JournalEntry {
	entries := []contract.JournalEntry{}
	lines := bufio.NewScanner(bytes.NewReader(out))
	lines.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for lines.Scan() {
		line := strings.TrimSuffix(lines.Text(), "\r")
		if line == "" {
			continue
		}

		entry := contract.JournalEntry{Unit: name, Priority: 6, Message: line}

		if stamp, message, ok := strings.Cut(line, " "); ok {
			if parsed := contract.ParseTime(stamp); !parsed.IsZero() {
				entry.Time, entry.Message = parsed, message
			}
		}

		entries = append(entries, entry)
	}

	return entries
}
