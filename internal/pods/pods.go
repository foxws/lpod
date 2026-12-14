// Package pods implements "lpod pods --json": every pod on the host, with
// the application it belongs to, its containers and the ports it publishes.
package pods

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/foxws/lpod/internal/containers"
	"github.com/foxws/lpod/internal/contract"
	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/quadlet"
	"github.com/foxws/lpod/internal/systemd"
)

// timeout is how long List waits for Podman, so a hanging Podman doesn't
// hang the command Pods runs over SSH.
const timeout = 30 * time.Second

// Host is what Build reads.
type Host struct {
	Pods       []podman.Pod
	Containers []podman.Container
	Quadlets   []podman.Quadlet
	// Units are every installed Quadlet, read with their drop-ins, to add
	// a row for each .pod whose unit has no pod, or nil to list only the
	// pods ("--units"). States are the ActiveState of those units.
	Units  []quadlet.Unit
	States []systemd.Unit
}

// List reads the pods, the containers and the Quadlets with a podman
// command each, and lists the pods. With units, it adds the .pod Quadlets
// that have no pod, with the state of their units from one systemctl call.
func List(ctx context.Context, client podman.Client, units *containers.Units) (contract.Pods, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var host Host
	var err error

	if host.Pods, err = client.Pods(ctx); err != nil {
		return contract.Pods{}, err
	}

	if host.Containers, err = client.Containers(ctx); err != nil {
		return contract.Pods{}, err
	}

	// A Podman without "podman quadlet" still lists its pods, without
	// their applications...
	host.Quadlets, _ = client.Quadlets(ctx)

	// Without the states, the units still show, as "unknown"...
	if units != nil {
		host.Units = quadlet.Load(host.Quadlets, units.Dirs)
		host.States, _ = units.Systemd.Show(ctx, containers.UnitNames(Unstarted(host)), "ActiveState")
	}

	return contract.Pods{Contract: contract.Current, Pods: Build(host)}, nil
}

// Build lists the pods of host by application and then name, with those
// Quadlet doesn't run last.
func Build(host Host) []contract.Pod {
	units := podman.ByUnit(host.Quadlets)
	listed := []contract.Pod{}

	for _, pod := range host.Pods {
		listed = append(listed, describe(pod, host.Containers, units))
	}

	for _, unit := range Unstarted(host) {
		listed = append(listed, unstarted(unit, host.Units, host.States))
	}

	slices.SortStableFunc(listed, func(a, b contract.Pod) int {
		return cmp.Or(
			compareNull(a.Application, b.Application),
			cmp.Compare(value(a.Application), value(b.Application)),
			cmp.Compare(a.Name, b.Name),
		)
	})

	return listed
}

// describe is pod as the contract lists it, with its members among
// containers.
func describe(pod podman.Pod, all []podman.Container, units map[string]podman.Quadlet) contract.Pod {
	described := contract.Pod{
		ID:        contract.String(containers.ShortID(pod.ID)),
		Name:      pod.Name,
		Status:    strings.ToLower(cmp.Or(pod.Status, "unknown")),
		Ports:     []string{},
		Networks:  pod.Networks,
		CreatedAt: contract.ParseTime(pod.Created),
	}

	if described.Networks == nil {
		described.Networks = []string{}
	}

	// The pod's own Quadlet is a .pod, whose unit labels the pod or its
	// infra container...
	own, owned := units[pod.Unit()]
	// ...and the Quadlet of one of its containers says the application,
	// such as the .kube that created them all, or the .container of a .pod
	// that has none...
	var member podman.Quadlet
	var hasMember bool

	for _, container := range all {
		if container.Pod != pod.ID {
			continue
		}

		if container.IsInfra {
			described.Ports = containers.Ports(container.Ports)

			if !owned {
				own, owned = units[container.Unit()]
			}

			continue
		}

		described.Containers++

		if container.State == "running" {
			described.Running++
		}

		if quadlet, ok := units[container.Unit()]; ok && !hasMember {
			member, hasMember = quadlet, true
		}
	}

	// A .kube's pods are its own, as their containers run in its unit...
	if !owned && hasMember && member.Ext() == "kube" {
		own, owned = member, true
	}

	switch {
	case owned:
		described.Application = contract.String(own.Application())
		described.Quadlet = contract.String(own.Name)
		described.Unit = contract.String(own.UnitName)
	case hasMember:
		described.Application = contract.String(member.Application())
	}

	return described
}

// Unstarted are the .pod Quadlets of host's units that have no pod, by the
// unit Quadlet labels it or its infra container with, or by the name it
// would have, as when Podman removed it when its unit stopped.
func Unstarted(host Host) []quadlet.Unit {
	taken := map[string]bool{}

	for _, pod := range host.Pods {
		taken["unit:"+pod.Unit()] = true
		taken["name:"+pod.Name] = true
	}

	for _, container := range host.Containers {
		if container.IsInfra {
			taken["unit:"+container.Unit()] = true
		}
	}

	var found []quadlet.Unit

	for _, unit := range host.Units {
		if unit.Ext() == "pod" && !taken["unit:"+unit.UnitName] && !taken["name:"+unit.ResourceName()] {
			found = append(found, unit)
		}
	}

	return found
}

// unstarted is the .pod Quadlet unit, which has no pod, as the contract
// lists it: the containers whose Quadlets in all join it, the networks it
// would join, and the state of its unit.
func unstarted(unit quadlet.Unit, all []quadlet.Unit, states []systemd.Unit) contract.Pod {
	described := contract.Pod{
		Name:        unit.ResourceName(),
		Status:      containers.State(states, unit.UnitName),
		Application: contract.String(unit.Application()),
		Quadlet:     contract.String(unit.Name),
		Unit:        contract.String(unit.UnitName),
		Ports:       []string{},
		Networks:    []string{},
	}

	for _, other := range all {
		if other.Ext() == "container" && other.Last("Pod") == unit.Name {
			described.Containers++
		}
	}

	// A Network= that's a .network Quadlet, with its options after ":",
	// is the network it creates, and the others, such as "host", are as
	// they're written...
	for _, network := range unit.All("Network") {
		if name, _, _ := strings.Cut(network, ":"); strings.HasSuffix(name, ".network") {
			network = quadlet.Named(name, all)
		}

		if network != "" && !slices.Contains(described.Networks, network) {
			described.Networks = append(described.Networks, network)
		}
	}

	return described
}

// compareNull orders a value before null.
func compareNull(a, b *string) int {
	switch {
	case (a == nil) == (b == nil):
		return 0
	case a == nil:
		return 1
	}

	return -1
}

// value is the string s points to, or "".
func value(s *string) string {
	if s == nil {
		return ""
	}

	return *s
}
