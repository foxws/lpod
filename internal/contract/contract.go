// Package contract has the JSON payloads that lpod's --json commands print,
// which tools such as Pods parse. tests/fixtures/contract-1 has an example of
// each, and docs/commands.md describes them.
package contract

import (
	"encoding/json"
	"io"
	"time"
)

// Current is the version of the contract the payloads follow. Tools refuse a
// contract they don't know, so a breaking change to a payload bumps it.
const Current = 1

// Version is what "lpod version --json" prints (version.json).
type Version struct {
	Contract int    `json:"contract"`
	Lpod     string `json:"lpod"`
	Podman   string `json:"podman"`
	Systemd  string `json:"systemd"`
	Scope    string `json:"scope"`
	User     string `json:"user"`
	Hostname string `json:"hostname"`
	// Home is the user's home directory, where paths such as suspend's
	// visits file and the proxy's mounts are, or "" when it can't be read.
	Home string `json:"home"`
	// UnprivilegedPortStart is the lowest port rootless containers may
	// publish (net.ipv4.ip_unprivileged_port_start), or nil when rootful
	// or when it can't be read.
	UnprivilegedPortStart *int `json:"unprivileged_port_start"`
}

// Host is what "lpod host --json" prints (host.json): how busy the host is,
// and what runs on it.
type Host struct {
	Contract   int            `json:"contract"`
	CPU        HostCPU        `json:"cpu"`
	Memory     HostMemory     `json:"memory"`
	Disk       HostDisk       `json:"disk"`
	Containers HostContainers `json:"containers"`
	AutoUpdate HostAutoUpdate `json:"auto_update"`
	System     HostSystem     `json:"system"`
	Units      HostUnits      `json:"units"`
}

// HostCPU is the number of cores, the percentage of them in use, and the
// load averages over 1, 5 and 15 minutes.
type HostCPU struct {
	Cores int        `json:"cores"`
	Usage float64    `json:"usage"`
	Load  [3]float64 `json:"load"`
}

// HostMemory is the memory and swap in use, in bytes.
type HostMemory struct {
	Used      uint64 `json:"used"`
	Total     uint64 `json:"total"`
	SwapUsed  uint64 `json:"swap_used"`
	SwapTotal uint64 `json:"swap_total"`
}

// HostDisk is the space in use, in bytes, on the disk Podman stores images
// and containers on, at Path.
type HostDisk struct {
	Path  string `json:"path"`
	Used  uint64 `json:"used"`
	Total uint64 `json:"total"`
}

// HostContainers counts the containers, and the ones that run.
type HostContainers struct {
	Running int `json:"running"`
	Total   int `json:"total"`
}

// HostAutoUpdate says whether podman-auto-update.timer is on, and when it
// runs next.
type HostAutoUpdate struct {
	Enabled bool `json:"enabled"`
	NextRun Time `json:"next_run"`
}

// HostSystem describes the host. A value lpod couldn't read is null.
type HostSystem struct {
	OS             *string `json:"os"`
	Kernel         *string `json:"kernel"`
	BootedAt       Time    `json:"booted_at"`
	StorageDriver  *string `json:"storage_driver"`
	NetworkBackend *string `json:"network_backend"`
	// QuadletDir has the home directory written as "~".
	QuadletDir string `json:"quadlet_dir"`
	// Linger is null as root, where it doesn't apply.
	Linger *bool `json:"linger"`
	// SELinux is "enforcing", "permissive" or "disabled", or null when lpod
	// can't tell.
	SELinux *string `json:"selinux"`
}

// HostUnits counts the services of the Quadlets that are active, and that
// failed.
type HostUnits struct {
	Active int `json:"active"`
	Failed int `json:"failed"`
}

// Images is what "lpod images --json" prints (images.json).
type Images struct {
	Contract int     `json:"contract"`
	Images   []Image `json:"images"`
}

// Image is an image on the host, with what uses it.
type Image struct {
	// ID is the short ID, its first 12 characters.
	ID string `json:"id"`
	// Repository and Tag are null for a dangling image, which has no name.
	Repository *string `json:"repository"`
	Tag        *string `json:"tag"`
	Size       *int64  `json:"size"`
	CreatedAt  Time    `json:"created_at"`
	// UsedBy is the applications whose containers run it.
	UsedBy []string `json:"used_by"`
	// Containers counts every container that runs it.
	Containers int  `json:"containers"`
	Dangling   bool `json:"dangling"`
	// AutoUpdate is the AutoUpdate= policy of a container that runs it.
	AutoUpdate *string `json:"auto_update"`
	// Update is the tag the registry has a newer image for, from the last
	// "lpod auto-update --dry-run".
	Update *string `json:"update"`
}

// Containers is what "lpod containers --json" prints (containers.json).
type Containers struct {
	Contract   int         `json:"contract"`
	Containers []Container `json:"containers"`
}

// Container is a container on the host, managed by Quadlet or not. A pod's
// infra container isn't one.
type Container struct {
	// ID is the short ID, its first 12 characters, or null for the unit of
	// a Quadlet that has no container ("lpod containers --units").
	ID    *string `json:"id"`
	Name  string  `json:"name"`
	Image string  `json:"image"`
	// State is such as "running", "exited" or "created", or for a unit
	// without a container its ActiveState, such as "inactive" or "failed".
	State string `json:"state"`
	// Health is "healthy", "unhealthy" or "starting", or null without a
	// health check.
	Health *string `json:"health"`
	// ExitCode is null unless the container exited.
	ExitCode *int `json:"exit_code"`
	// Application, Quadlet and Unit are null for a container Quadlet
	// doesn't run.
	Application *string `json:"application"`
	Quadlet     *string `json:"quadlet"`
	Unit        *string `json:"unit"`
	Pod         *string `json:"pod"`
	// Ports are the published ports, such as "0.0.0.0:8000->8080/tcp".
	Ports []string `json:"ports"`
	// CPU is a percentage of one core, and Memory is in bytes. Both are
	// null unless the container runs.
	CPU    *float64 `json:"cpu"`
	Memory *uint64  `json:"memory"`
	// MemoryLimit is the most memory it may use, in bytes: the lower of its
	// own limit (Memory=) and its service's (MemoryMax=), or null for none.
	// Like CPU, it's null unless the container runs.
	MemoryLimit *uint64 `json:"memory_limit"`
	StartedAt   Time    `json:"started_at"`
}

// ContainerInspect is what "lpod container NAME inspect --json" prints
// (container-inspect.json).
type ContainerInspect struct {
	Contract  int             `json:"contract"`
	Container ContainerDetail `json:"container"`
}

// ContainerDetail is a container as "lpod containers" lists it, and what
// "podman container inspect" and its Quadlet say about it. Go writes the
// embedded Container's keys as its own, as a merge would.
type ContainerDetail struct {
	Container
	CreatedAt Time `json:"created_at"`
	// RestartPolicy is the Quadlet's Restart=, "no" when it has none, or
	// Podman's own for a container Quadlet doesn't run.
	RestartPolicy *string `json:"restart_policy"`
	// Restarts counts systemd's restarts of the unit, or Podman's of a
	// container Quadlet doesn't run.
	Restarts   int     `json:"restarts"`
	User       *string `json:"user"`
	AutoUpdate *string `json:"auto_update"`
	Digest     *string `json:"digest"`
	// HealthCheck is null without a health check.
	HealthCheck *HealthCheck       `json:"health_check"`
	Mounts      []ContainerMount   `json:"mounts"`
	Networks    []ContainerNetwork `json:"networks"`
	Secrets     []ContainerSecret  `json:"secrets"`
	// Environment is the Quadlet's Environment=, or for a container
	// Quadlet doesn't run, its own, without the usual ones such as PATH.
	Environment []EnvironmentVariable `json:"environment"`
}

// HealthCheck is a container's health check.
type HealthCheck struct {
	Command string `json:"command"`
	// Interval is such as "30s", or null for Podman's default.
	Interval  *string `json:"interval"`
	LastCheck Time    `json:"last_check"`
}

// ContainerMount is a volume or a folder of the host mounted into a
// container.
type ContainerMount struct {
	// Type is "volume" or "bind".
	Type string `json:"type"`
	// Source is the volume's name, or the folder.
	Source      string `json:"source"`
	Destination string `json:"destination"`
	// Mode is "rw" or "ro", with ",Z" or ",z" when SELinux relabels it.
	Mode string `json:"mode"`
}

// ContainerNetwork is a network a container is attached to, with its
// address there.
type ContainerNetwork struct {
	Name string  `json:"name"`
	IP   *string `json:"ip"`
}

// ContainerSecret is a secret a container's Quadlet gives it.
type ContainerSecret struct {
	Name string `json:"name"`
	// Type is "mount" or "env".
	Type string `json:"type"`
	// Target is the file or the variable, which is the name by default.
	Target string `json:"target"`
}

// EnvironmentVariable is a variable of a container's environment.
type EnvironmentVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// ContainerExec is what "lpod container NAME exec --json -- COMMAND"
// prints (container-exec.json): the command's exit code, and the end of
// its output.
type ContainerExec struct {
	Contract int    `json:"contract"`
	ExitCode int    `json:"exit_code"`
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
}

// ContainerStats is what "lpod container NAME stats --json" prints
// (container-stats.json).
type ContainerStats struct {
	Contract int            `json:"contract"`
	Stats    ContainerUsage `json:"stats"`
}

// ContainerUsage is what a running container uses. The bytes are totals
// since it started, so a tool works out the rates from two samples and
// their SampledAt.
type ContainerUsage struct {
	// CPU is a percentage of one core.
	CPU float64 `json:"cpu"`
	// Memory and MemoryLimit are in bytes. Without a limit, MemoryLimit is
	// the host's memory, as Podman reports it.
	Memory      uint64 `json:"memory"`
	MemoryLimit uint64 `json:"memory_limit"`
	// NetIn and NetOut are null for a container without a network.
	NetIn     *uint64 `json:"net_in"`
	NetOut    *uint64 `json:"net_out"`
	BlockIn   uint64  `json:"block_in"`
	BlockOut  uint64  `json:"block_out"`
	PIDs      uint64  `json:"pids"`
	SampledAt Time    `json:"sampled_at"`
}

// Secrets is what "lpod secrets --json" prints (secrets.json).
type Secrets struct {
	Contract int      `json:"contract"`
	Secrets  []Secret `json:"secrets"`
	// Missing are the secrets Quadlets use that don't exist.
	Missing []MissingSecret `json:"missing"`
}

// Secret is a Podman secret, without its value, and the applications whose
// Quadlets use it.
type Secret struct {
	Name string `json:"name"`
	// Driver is such as "file", "pass" or "shell".
	Driver    string   `json:"driver"`
	UpdatedAt Time     `json:"updated_at"`
	UsedBy    []string `json:"used_by"`
}

// MissingSecret is a secret Quadlets use that doesn't exist, which keeps
// their containers from starting.
type MissingSecret struct {
	Name   string   `json:"name"`
	UsedBy []string `json:"used_by"`
}

// AppOnDemand is what "lpod APP ondemand status --json" prints
// (ondemand-status.json).
type AppOnDemand struct {
	Contract int            `json:"contract"`
	OnDemand OnDemandStatus `json:"ondemand"`
}

// OnDemandStatus says whether an application is on demand, whether its
// socket listens and the app is awake, and the settings "lpod APP ondemand
// enable" was given, which are null when it's off.
type OnDemandStatus struct {
	Enabled   bool `json:"enabled"`
	Listening bool `json:"listening"`
	Awake     bool `json:"awake"`
	OnDemandSettings
}

// OnDemandSettings are what "lpod APP ondemand enable" was given, as it
// stores them on the "# lpod-ondemand:" line of the socket.
type OnDemandSettings struct {
	// Port is the port the socket listens on, LocalPort the one the app
	// publishes on the host's loopback for the proxy, and AppPort the one
	// it listens on in its container.
	Port      *int `json:"port"`
	LocalPort *int `json:"local_port"`
	AppPort   *int `json:"app_port"`
	// Listen is the address the socket listens on, or null for every one.
	Listen *string `json:"listen"`
	// IdleTimeout is such as "10min".
	IdleTimeout *string `json:"idle_timeout"`
	// Workers are the containers that stop when the app is idle.
	Workers   []string           `json:"workers"`
	IdleCheck *OnDemandIdleCheck `json:"idle_check"`
	Schedule  *OnDemandSchedule  `json:"schedule"`
}

// OnDemandIdleCheck is the command that says whether the app is idle, and
// the container and user it runs as.
type OnDemandIdleCheck struct {
	Container string  `json:"container"`
	User      *string `json:"user"`
	Command   string  `json:"command"`
}

// OnDemandSchedule is the scheduler container, the times it runs at, such
// as "*:00", and its environment.
type OnDemandSchedule struct {
	Container   string            `json:"container"`
	At          []string          `json:"at"`
	Environment map[string]string `json:"environment"`
}

// AppSuspendContainers is what "lpod APP suspend containers --json" prints
// (suspend-containers.json): the containers suspend can pause, by name.
type AppSuspendContainers struct {
	Contract   int                `json:"contract"`
	Containers []SuspendContainer `json:"containers"`
}

// SuspendContainer is a container suspend can pause: its name without
// ".container", as "lpod APP suspend enable" takes it, its unit, and the
// units of its application that need it, such as with Requires= or
// BindsTo=. Pausing it stops those too, so suspend only pauses it along
// with them.
type SuspendContainer struct {
	Name     string   `json:"name"`
	Unit     string   `json:"unit"`
	NeededBy []string `json:"needed_by"`
}

// AppSuspend is what "lpod APP suspend status --json" prints
// (suspend-status.json).
type AppSuspend struct {
	Contract int           `json:"contract"`
	Suspend  SuspendStatus `json:"suspend"`
}

// SuspendStatus says whether suspend is on for an application, with the
// settings "lpod APP suspend enable" was given, which are null when it's
// off, what it paused and when, and the last decision it made.
type SuspendStatus struct {
	Enabled bool `json:"enabled"`
	// Containers are the containers it pauses when it's quiet, by their
	// Quadlets' names without ".container".
	Containers []string `json:"containers"`
	// After is how long it's quiet before they pause, such as "15min".
	After       *string             `json:"after"`
	IdleCommand *SuspendIdleCommand `json:"idle_command"`
	// Visits is the file the proxy writes a line to on each visit.
	Visits *string `json:"visits"`
	// Paused are the containers it paused, which a visit starts again, and
	// PausedAt when, or null.
	Paused   []string         `json:"paused"`
	PausedAt Time             `json:"paused_at"`
	Last     *SuspendDecision `json:"last"`
}

// SuspendIdleCommand is the command that says whether there's work left,
// and the container it runs in: it exits with 0 when there's none.
type SuspendIdleCommand struct {
	Container string `json:"container"`
	Command   string `json:"command"`
}

// SuspendDecision is what suspend decided at a time: "keep", "pause" or
// "wake", the containers it paused or woke, and why.
type SuspendDecision struct {
	Action     string   `json:"action"`
	Containers []string `json:"containers"`
	Reason     string   `json:"reason"`
	At         Time     `json:"at"`
}

// Prune is what "lpod images|containers|volumes|networks prune --json"
// prints (image-prune.json and the others).
type Prune struct {
	Contract int `json:"contract"`
	// Removed are the short IDs of the images and containers it removed,
	// or the names of the volumes and networks.
	Removed []string `json:"removed"`
	// Reclaimed is the bytes the removed images took, which may share
	// layers, or null when lpod doesn't know, as for the others.
	Reclaimed *int64 `json:"reclaimed"`
}

// QuadletCheck is what "lpod quadlet check --stdin --json" prints
// (quadlet-check.json, quadlet-check-invalid.json).
type QuadletCheck struct {
	Contract int `json:"contract"`
	// Valid says the generator had nothing to say about the files.
	Valid bool `json:"valid"`
	// Errors are what the generator said about the files, without its
	// "quadlet-generator[PID]: " prefix.
	Errors []string `json:"errors"`
	// Units are the services the files generate, such as "hello.service".
	Units []string `json:"units"`
	// HostAccess is what the files reach on the host beyond their
	// containers, which lpod only shows.
	HostAccess []HostAccess `json:"host_access"`
}

// HostAccess is one line of a Quadlet that reaches the host: a folder it
// bind-mounts ("bind"), a host device a container gets with AddDevice=
// ("device"), a command systemd runs on the host ("command"),
// arguments Quadlet passes to Podman unchecked ("podman_args"), or a kube's
// YAML ("kube") or a build's Containerfile or context ("build"), whose paths lpod doesn't
// read. Value is as the file writes it.
type HostAccess struct {
	File  string `json:"file"`
	Kind  string `json:"kind"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// QuadletFetch is what "lpod quadlet fetch URL --ref REF [--path DIR]
// --json" prints (quadlet-fetch.json, quadlet-fetch-manifest.json).
type QuadletFetch struct {
	Contract int    `json:"contract"`
	Commit   string `json:"commit"`
	// Manifest is the nearest pods.yml, and ManifestPath the directory it's
	// in ("" for the repository's root), or both are null without one.
	Manifest     *string          `json:"manifest"`
	ManifestPath *string          `json:"manifest_path"`
	Files        []RepositoryFile `json:"files"`
}

// RepositoryFile is a file of a directory in a repository, with its
// contents.
type RepositoryFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
	// Effective is a Quadlet's directives by section and key, with the
	// drop-ins among the files merged in (see quadlet.Effective). It's
	// null for any other file, and for a Quadlet that can't be parsed.
	Effective map[string]map[string][]string `json:"effective"`
}

// QuadletCatalog is what "lpod quadlet catalog URL --ref REF --json"
// prints (quadlet-catalog.json).
type QuadletCatalog struct {
	Contract     int                  `json:"contract"`
	Commit       string               `json:"commit"`
	Applications []CatalogApplication `json:"applications"`
}

// CatalogApplication is a directory at the root of a repository, with its
// pods.yml.
type CatalogApplication struct {
	Path     string `json:"path"`
	Manifest string `json:"manifest"`
}

// QuadletHead is what "lpod quadlet head URL --ref BRANCH --json" prints
// (quadlet-head.json).
type QuadletHead struct {
	Contract int    `json:"contract"`
	Branch   string `json:"branch"`
	// Commit is the branch's newest commit, in full, or null when the
	// repository has no such branch.
	Commit *string `json:"commit"`
}

// QuadletChanges is what "lpod quadlet changes URL --ref BRANCH --stdin
// --json" prints (quadlet-changes.json).
type QuadletChanges struct {
	Contract int    `json:"contract"`
	Branch   string `json:"branch"`
	// Commit is the branch's newest commit, in full.
	Commit string              `json:"commit"`
	Paths  []QuadletPathChange `json:"paths"`
}

// QuadletPathChange says whether a directory of a branch changed since a
// commit, in the order they were asked for.
type QuadletPathChange struct {
	// Path is the directory, "" for the repository's root.
	Path string `json:"path"`
	// Since is the commit it was asked about, as it was given.
	Since string `json:"since"`
	// Changed is true when the directory or its nearest pods.yml differs
	// between Since and the branch, when Since isn't in the branch's
	// history, or when the directory is gone.
	Changed bool `json:"changed"`
	// Commit is the newest commit that changed the directory or its
	// nearest pods.yml, in full, or null when the directory is gone.
	Commit *string `json:"commit"`
}

// QuadletTags is what "lpod quadlet tags URL --json" prints
// (quadlet-tags.json).
type QuadletTags struct {
	Contract int          `json:"contract"`
	Tags     []QuadletTag `json:"tags"`
}

// QuadletTag is a tag of a repository, and the short ID of the commit it
// points at.
type QuadletTag struct {
	Name   string `json:"name"`
	Commit string `json:"commit"`
}

// AppFileWrite is what "lpod APP files write NAME --stdin --json" prints
// (app-files-write.json): the drop-in it wrote.
type AppFileWrite struct {
	Contract int     `json:"contract"`
	File     AppFile `json:"file"`
}

// AppMountRead is what "lpod APP mount read PATH --json" prints
// (app-mount-read.json): the file at PATH in one of the container's bind
// mounts, or null when there's none.
type AppMountRead struct {
	Contract int        `json:"contract"`
	File     *MountFile `json:"file"`
}

// AppMountWrite is what "lpod APP mount write PATH --stdin --json" prints
// (app-mount-write.json): the file it wrote.
type AppMountWrite struct {
	Contract int         `json:"contract"`
	File     MountedFile `json:"file"`
}

// AppMountRemove is what "lpod APP mount remove PATH... --json" prints
// (app-mount-remove.json): the paths it removed, as they were given, and
// not the ones that were gone already.
type AppMountRemove struct {
	Contract int      `json:"contract"`
	Removed  []string `json:"removed"`
}

// AppFilesRemove is what "lpod APP files remove NAME... --json" prints
// (app-files-remove.json): the names it removed, as they were given.
type AppFilesRemove struct {
	Contract int      `json:"contract"`
	Removed  []string `json:"removed"`
}

// Doctor is what "lpod doctor --json" prints (doctor.json): the outcome
// of each check of the host, and how many failed or warned.
type Doctor struct {
	Contract int    `json:"contract"`
	Lpod     string `json:"lpod"`
	// Failures stop services from running, and warnings don't.
	Failures int           `json:"failures"`
	Warnings int           `json:"warnings"`
	Checks   []DoctorCheck `json:"checks"`
}

// DoctorCheck is the outcome of one check.
type DoctorCheck struct {
	// ID names the check, such as "podman" or "linger".
	ID string `json:"id"`
	// Status is "ok", "warn" or "fail".
	Status  string `json:"status"`
	Message string `json:"message"`
	// Fix says how to fix it, on one or more lines, and is "" when the
	// check is ok.
	Fix string `json:"fix"`
}

// Pods is what "lpod pods --json" prints (pods.json).
type Pods struct {
	Contract int   `json:"contract"`
	Pods     []Pod `json:"pods"`
}

// Pod is a pod on the host.
type Pod struct {
	// ID is null for the unit of a .pod Quadlet that has no pod ("lpod pods
	// --units"), and so is CreatedAt.
	ID   *string `json:"id"`
	Name string  `json:"name"`
	// Status is such as "running", "degraded" or "exited", or for a unit
	// without a pod its ActiveState, such as "inactive" or "failed".
	Status string `json:"status"`
	// Application, Quadlet and Unit are null for a pod Quadlet doesn't
	// run. A .kube Quadlet's pods are its own.
	Application *string `json:"application"`
	Quadlet     *string `json:"quadlet"`
	Unit        *string `json:"unit"`
	// Containers counts its containers, without the infra container, and
	// Running the ones that run.
	Containers int `json:"containers"`
	Running    int `json:"running"`
	// Ports are what its infra container publishes.
	Ports     []string `json:"ports"`
	Networks  []string `json:"networks"`
	CreatedAt Time     `json:"created_at"`
}

// Volumes is what "lpod volumes --json" prints (volumes.json).
type Volumes struct {
	Contract int      `json:"contract"`
	Volumes  []Volume `json:"volumes"`
}

// Volume is a volume, or a folder of the host that containers mount.
type Volume struct {
	// Name is the volume's, or the folder's path for a bind mount.
	Name string `json:"name"`
	// Quadlet is the .volume that creates it, or the .container that
	// names it in Volume=, or null.
	Quadlet *string `json:"quadlet"`
	Driver  string  `json:"driver"`
	// Mountpoint is where it is on the host, or the device or NFS share
	// that backs it.
	Mountpoint string `json:"mountpoint"`
	// Size is always null here: "lpod volumes sizes --json" works it out.
	Size *int64 `json:"size"`
	// Type is "named", "anonymous", "device", "nfs" or "bind".
	Type string `json:"type"`
	// Containers are the names of the containers that mount it, and
	// Applications their applications.
	Containers   []string `json:"containers"`
	Applications []string `json:"applications"`
}

// VolumeSizes is what "lpod volumes sizes --json" prints (volume-sizes.json).
type VolumeSizes struct {
	Contract int          `json:"contract"`
	Sizes    []VolumeSize `json:"sizes"`
}

// VolumeSize is the disk space a volume uses, in bytes, or null when du
// couldn't measure it.
type VolumeSize struct {
	Name string `json:"name"`
	Size *int64 `json:"size"`
}

// Networks is what "lpod networks --json" prints (networks.json).
type Networks struct {
	Contract int       `json:"contract"`
	Networks []Network `json:"networks"`
}

// Network is a Podman network.
type Network struct {
	Name string `json:"name"`
	// Quadlet is the .network that creates it, or null.
	Quadlet *string `json:"quadlet"`
	Driver  string  `json:"driver"`
	// Subnet and Gateway are its first subnet's, or null.
	Subnet   *string `json:"subnet"`
	Gateway  *string `json:"gateway"`
	DNS      bool    `json:"dns"`
	Internal bool    `json:"internal"`
	IPv6     bool    `json:"ipv6"`
	// Containers counts the containers attached to it.
	Containers int `json:"containers"`
	// Applications are the applications whose containers are attached to
	// it, or whose Quadlets name it in Network=.
	Applications []string `json:"applications"`
	// Default is Podman's own network, "podman".
	Default bool `json:"default"`
}

// Journal is what "lpod journal --json" prints (journal.json).
type Journal struct {
	Contract int            `json:"contract"`
	Entries  []JournalEntry `json:"entries"`
}

// JournalEntry is a line of the journal, oldest first.
type JournalEntry struct {
	Time Time `json:"time"`
	// Unit is the unit that logged it, without ".service".
	Unit string `json:"unit"`
	// Priority is syslog's, from 0 (emergency) to 7 (debug).
	Priority int    `json:"priority"`
	Message  string `json:"message"`
}

// Events is what "lpod events --json" prints (events.json).
type Events struct {
	Contract int     `json:"contract"`
	Events   []Event `json:"events"`
}

// Event is something that happened to a container or an image, newest
// first.
type Event struct {
	Time Time `json:"time"`
	// Type is "container" or "image", and Action such as "start", "died"
	// or "pull".
	Type   string `json:"type"`
	Action string `json:"action"`
	// Name is the container's, or the image's reference or ID.
	Name string `json:"name"`
	// Image is the container's image, and null for an image.
	Image       *string `json:"image"`
	Application *string `json:"application"`
	// ExitCode is null unless a container died.
	ExitCode *int `json:"exit_code"`
}

// HostSettings is what "lpod settings --json" prints (host-settings.json).
type HostSettings struct {
	Contract int      `json:"contract"`
	Settings Settings `json:"settings"`
}

// Settings are the host's settings "lpod settings set" changes.
type Settings struct {
	AutoUpdate AutoUpdateSettings `json:"auto_update"`
	// Linger is null as root, where it doesn't apply.
	Linger *bool `json:"linger"`
	// QuadletDir has the home directory written as "~".
	QuadletDir string `json:"quadlet_dir"`
	// Protect are the categories of commands lpod.conf turns off, such as
	// "volumes", in a fixed order. It's empty without lpod.conf.
	Protect []string `json:"protect"`
}

// AutoUpdateSettings are podman-auto-update.timer's.
type AutoUpdateSettings struct {
	Enabled bool `json:"enabled"`
	// Schedule is the timer's OnCalendar=, such as "daily".
	Schedule string `json:"schedule"`
	// Rollback says whether a failed update goes back to the image before.
	Rollback bool `json:"rollback"`
	NextRun  Time `json:"next_run"`
	LastRun  Time `json:"last_run"`
}

// Apps is what "lpod apps --json" prints (apps.json).
type Apps struct {
	Contract     int           `json:"contract"`
	Applications []Application `json:"applications"`
}

// Application is an installed application: the Quadlets installed together,
// or one installed on its own.
type Application struct {
	Name string `json:"name"`
	// Unit is the main unit's: the .pod's, else the .kube's, else the
	// .container's, and Kind its type.
	Unit string `json:"unit"`
	Kind string `json:"kind"`
	// Status is the main unit's: "running" for active, such as "failed"
	// or "inactive" otherwise, or "unknown".
	Status string  `json:"status"`
	Result *string `json:"result"`
	Since  Time    `json:"since"`
	// Image is what the main container runs, or its Image=.
	Image *string `json:"image"`
	// Pods counts the .pod and .kube Quadlets, and Containers the
	// containers.
	Pods       int      `json:"pods"`
	Containers int      `json:"containers"`
	Ports      []string `json:"ports"`
	// Memory is the bytes its running containers use, or null.
	Memory *uint64 `json:"memory"`
	// CPU is the sum of its running containers' CPU, each a percentage of
	// one core, so it goes over 100 with more than one busy container. Null
	// like Memory.
	CPU *float64 `json:"cpu"`
	// Restarts sums systemd's NRestarts of its container, pod and kube
	// services: the restarts systemd made on its own (Restart=) since the
	// service was last started or restarted by hand, or "systemctl
	// reset-failed". Null when systemd didn't say.
	Restarts   *int    `json:"restarts"`
	AutoUpdate *string `json:"auto_update"`
	// Labels are the io.foxws.pods.* labels of its Quadlets.
	Labels map[string]string `json:"labels"`
	// Error is only there for a failed application: the last error its
	// main unit logged, or null.
	Error Message `json:"error,omitzero"`
}

// AppStatus is what "lpod APP status --json" prints (app-status.json).
type AppStatus struct {
	Contract    int               `json:"contract"`
	Application ApplicationDetail `json:"application"`
}

// AppFiles is what "lpod APP files --json" prints (app-files.json).
type AppFiles struct {
	Contract int       `json:"contract"`
	Files    []AppFile `json:"files"`
}

// AppFile is a Quadlet of an application, or one of its drop-ins, named
// as "QUADLET.d/NAME.conf".
type AppFile struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Content string `json:"content"`
	// Unit is the service a Quadlet generates, such as "demo-pod.service",
	// with ServiceName= from its drop-ins. It's null for a drop-in, and for
	// a Quadlet Podman can't read.
	Unit *string `json:"unit"`
	// Effective is a Quadlet's directives by section and key, with its
	// drop-ins merged in (see quadlet.Effective). It's null for a drop-in,
	// and for a Quadlet lpod can't read.
	Effective map[string]map[string][]string `json:"effective"`
}

// MountedFile is a file in a container's bind mount: its path inside the
// container, and where it is on the host.
type MountedFile struct {
	Path string `json:"path"`
	Host string `json:"host"`
}

// MountFile is a MountedFile with its content.
type MountFile struct {
	Path    string `json:"path"`
	Host    string `json:"host"`
	Content string `json:"content"`
}

// AppTimers is what "lpod APP timers --json" prints (app-timers.json).
type AppTimers struct {
	Contract int        `json:"contract"`
	Timers   []AppTimer `json:"timers"`
}

// AppTimer is a timer "lpod APP timers set" wrote, which starts the
// service of one of the application's containers, with its state.
type AppTimer struct {
	Name string `json:"name"`
	// Unit is the timer, "APP-NAME.timer".
	Unit      string `json:"unit"`
	Container string `json:"container"`
	Service   string `json:"service"`
	// OnCalendar, Persistent, RandomizedDelaySec and TimeoutStartSec are
	// the [Timer] and [Service] directives of the same name it was set
	// with. The last three are null when they weren't.
	OnCalendar         []string `json:"on_calendar"`
	Persistent         *bool    `json:"persistent"`
	RandomizedDelaySec *string  `json:"randomized_delay_sec"`
	TimeoutStartSec    *string  `json:"timeout_start_sec"`
	// Enabled says whether the timer is active, and Running whether its
	// service is.
	Enabled bool `json:"enabled"`
	Running bool `json:"running"`
	NextRun Time `json:"next_run"`
	LastRun Time `json:"last_run"`
	// LastResult is the service's Result after its last run, such as
	// "success", and null while it runs or before it ran.
	LastResult *string `json:"last_result"`
}

// AppRoutes is what "lpod APP routes --json" prints (app-routes.json).
type AppRoutes struct {
	Contract int        `json:"contract"`
	Routes   []AppRoute `json:"routes"`
}

// AppRoute is a hostname the Pods proxy sends to a container of the
// application, as "lpod APP routes set" stored it.
type AppRoute struct {
	Role string `json:"role"`
	Host string `json:"host"`
	// Upstream is the container and port, such as "systemd-hello:8000".
	Upstream string `json:"upstream"`
	Main     bool   `json:"main"`
	// Via is "main" for a route that goes where the main route goes, or
	// null.
	Via *string `json:"via"`
	// Target is where the proxy really sends it: the socket on the host of
	// an on-demand application for its main route, so a request wakes it,
	// or else Upstream. It's null for a route via a main route that isn't
	// there.
	Target *string `json:"target"`
}

// ProxyRoutes is what "lpod proxy routes --json" prints
// (proxy-routes.json): the Pods proxy, and every application's routes.
type ProxyRoutes struct {
	Contract int          `json:"contract"`
	Proxy    ProxyLayout  `json:"proxy"`
	Routes   []ProxyRoute `json:"routes"`
}

// ProxyState is whether the Pods proxy is installed and running.
type ProxyState struct {
	Installed bool `json:"installed"`
	Running   bool `json:"running"`
}

// ProxyLayout is ProxyState with how its Caddyfile takes routes.
type ProxyLayout struct {
	ProxyState
	// Layout is "handlers" when the Caddyfile imports sites/*.caddy inside a
	// wildcard site, or else "sites".
	Layout string `json:"layout"`
	// Domain is the wildcard site's domain in the handlers layout, such as
	// "home.example.com", or null.
	Domain *string `json:"domain"`
}

// ProxyRoute is an AppRoute with the application it's of.
type ProxyRoute struct {
	Application string `json:"application"`
	AppRoute
}

// ProxySettings is what "lpod proxy settings --json" prints
// (proxy-settings.json).
type ProxySettings struct {
	Contract int               `json:"contract"`
	Proxy    ProxyState        `json:"proxy"`
	Settings ProxyCertificates `json:"settings"`
	Host     ProxyHost         `json:"host"`
}

// ProxyCertificates is how the Pods proxy gets its certificates, its ports
// and its image: what "proxy settings set" stored, or else what can be read
// from a Caddyfile lpod didn't write.
type ProxyCertificates struct {
	// Managed says whether lpod wrote the Caddyfile, with the settings.
	Managed bool `json:"managed"`
	// Mode is "letsencrypt", "local", "wildcard" or "http", or null
	// without a Caddyfile.
	Mode        *string `json:"mode"`
	Email       *string `json:"email"`
	Domain      *string `json:"domain"`
	DNSProvider *string `json:"dns_provider"`
	Resolvers   *string `json:"resolvers"`
	// Image is the proxy's image when a drop-in sets another one than its
	// Quadlet, or null.
	Image     *string `json:"image"`
	HTTPPort  *int    `json:"http_port"`
	HTTPSPort *int    `json:"https_port"`
	// DNSToken says whether the proxy has a token for its DNS provider.
	DNSToken bool `json:"dns_token"`
}

// ProxyHost is what the host allows the proxy, in "proxy settings".
type ProxyHost struct {
	Scope string `json:"scope"`
	// UnprivilegedPortStart is the lowest port rootless containers may
	// publish, or null when rootful.
	UnprivilegedPortStart *int `json:"unprivileged_port_start"`
}

// ApplicationDetail is an Application with what "APP status" adds. Go
// writes the fields of the embedded Application as its own.
type ApplicationDetail struct {
	Application

	// Path is the directory of its main Quadlet.
	Path    string              `json:"path"`
	Volumes []ApplicationVolume `json:"volumes"`
	// Secrets are the Podman secrets its containers use.
	Secrets []string          `json:"secrets"`
	Items   []ApplicationItem `json:"items"`
}

// ApplicationVolume is a volume an application's .volume creates. Size is
// always null here.
type ApplicationVolume struct {
	Name string `json:"name"`
	Size *int64 `json:"size"`
}

// ApplicationItem is a container of an application's .container Quadlets.
type ApplicationItem struct {
	Name   string   `json:"name"`
	Image  *string  `json:"image"`
	State  string   `json:"state"`
	CPU    *float64 `json:"cpu"`
	Memory *uint64  `json:"memory"`
}

// Message is a text that can be null, and left out: the zero Message isn't
// written with "omitzero", and Null is written as null.
type Message struct {
	set  bool
	text *string
}

// Null is a Message that's written as null.
var Null = Message{set: true}

// Text is a Message with text, or Null when it's empty.
func Text(text string) Message {
	if text == "" {
		return Null
	}

	return Message{set: true, text: &text}
}

// IsZero says whether the Message is left out.
func (m Message) IsZero() bool {
	return !m.set
}

// MarshalJSON writes the text, or null.
func (m Message) MarshalJSON() ([]byte, error) {
	return json.Marshal(m.text)
}

// OK is what a --json command that only changes something prints.
type OK struct {
	Contract int  `json:"contract"`
	OK       bool `json:"ok"`
}

// Done is the OK payload of the current contract.
func Done() OK {
	return OK{Contract: Current, OK: true}
}

// Time is a time in the contract, such as "2026-11-15T15:00:00+00:00",
// always in UTC and without a fraction of a second. The zero Time is null.
type Time struct {
	time.Time
}

// TimeLayout is how a Time is written.
const TimeLayout = "2006-01-02T15:04:05+00:00"

// MarshalJSON writes t, or null for the zero Time. Go calls it for every
// Time in a payload, as a cast does in Laravel.
func (t Time) MarshalJSON() ([]byte, error) {
	if t.IsZero() {
		return []byte("null"), nil
	}

	return json.Marshal(t.UTC().Format(TimeLayout))
}

// ParseTime reads a time Podman prints, such as
// "2026-11-17T10:00:00.123456789Z". Podman's zero time ("0001-01-01…") and
// one it can't read are the zero Time, which is null.
func ParseTime(s string) Time {
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return Time{}
	}

	return Time{Time: parsed}
}

// Unix is seconds since the epoch as a Time, or null for 0.
func Unix(seconds int64) Time {
	if seconds <= 0 {
		return Time{}
	}

	return Time{Time: time.Unix(seconds, 0)}
}

// String returns s as a JSON string, or null when it's empty.
func String(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}

// Write prints payload as one JSON object, indented as jq prints it.
func Write(w io.Writer, payload any) error {
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)

	return encoder.Encode(payload)
}
