// Package cgroup reads what limits a container's memory from the host's
// files: /proc/meminfo, a process's /proc/PID/cgroup, and the memory.max of
// its cgroups in /sys/fs/cgroup. They're files every user can read, so it
// works rootless, and asks neither Podman nor systemd.
package cgroup

import (
	"bufio"
	"bytes"
	"io/fs"
	"path"
	"strconv"
	"strings"
)

// MemTotal is the host's memory in bytes, from /proc/meminfo, or 0 when
// lpod can't read it. It's what "podman stats" reports as the limit of a
// container without one, since Podman caps the limit at the host's memory.
func MemTotal(root fs.FS) uint64 {
	content, err := fs.ReadFile(root, "proc/meminfo")
	if err != nil {
		return 0
	}

	scanner := bufio.NewScanner(bytes.NewReader(content))
	for scanner.Scan() {
		if rest, ok := strings.CutPrefix(scanner.Text(), "MemTotal:"); ok {
			kib, err := strconv.ParseUint(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "kB")), 10, 64)
			if err != nil {
				return 0
			}

			return kib * 1024
		}
	}

	return 0
}

// MemoryMax is the lowest memory.max of the cgroup the process pid runs in
// and of the cgroups above it, or 0 when none has one. A Quadlet container
// runs in a cgroup under its service's (--cgroups=split), so this is the
// lower of its own limit (Memory=) and its service's (MemoryMax= in
// [Service]), which "podman stats" doesn't see. Only cgroup v2 has a
// memory.max: on v1, or for a process that's gone, it's 0.
func MemoryMax(root fs.FS, pid int) uint64 {
	if pid <= 0 {
		return 0
	}

	dir, ok := cgroupOf(root, pid)
	if !ok {
		return 0
	}

	var lowest uint64

	for ; dir != "/"; dir = path.Dir(dir) {
		if limit := memoryMax(root, dir); limit > 0 && (lowest == 0 || limit < lowest) {
			lowest = limit
		}
	}

	return lowest
}

// cgroupOf is the cgroup v2 path of the process pid, such as
// "/user.slice/.../app.slice/web.service/libpod-payload-ID", from the
// "0::PATH" line of /proc/PID/cgroup.
func cgroupOf(root fs.FS, pid int) (string, bool) {
	content, err := fs.ReadFile(root, "proc/"+strconv.Itoa(pid)+"/cgroup")
	if err != nil {
		return "", false
	}

	for line := range strings.SplitSeq(string(content), "\n") {
		if dir, ok := strings.CutPrefix(line, "0::"); ok && strings.HasPrefix(dir, "/") {
			// The path comes from the kernel, but is cleaned anyway, so
			// it can't climb out of /sys/fs/cgroup...
			return path.Clean(dir), true
		}
	}

	return "", false
}

// memoryMax is the memory.max of the cgroup dir in bytes, or 0 for "max",
// none, or one lpod can't read.
func memoryMax(root fs.FS, dir string) uint64 {
	content, err := fs.ReadFile(root, "sys/fs/cgroup"+dir+"/memory.max")
	if err != nil {
		return 0
	}

	limit, err := strconv.ParseUint(strings.TrimSpace(string(content)), 10, 64)
	if err != nil {
		return 0
	}

	return limit
}

// Limit is the memory limit of a container in bytes, or nil when it has
// none: the lower of reported, what "podman stats" says (MemLimit), and
// cgroupMax (MemoryMax). A limit that isn't below total, the host's memory,
// limits nothing, and that's what Podman reports without one. With total
// 0, as when /proc/meminfo can't be read, reported is taken as it is.
func Limit(reported, cgroupMax, total uint64) *uint64 {
	var lowest uint64

	for _, limit := range []uint64{reported, cgroupMax} {
		if limit > 0 && (total == 0 || limit < total) && (lowest == 0 || limit < lowest) {
			lowest = limit
		}
	}

	if lowest == 0 {
		return nil
	}

	return &lowest
}
