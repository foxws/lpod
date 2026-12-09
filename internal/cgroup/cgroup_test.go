package cgroup

import (
	"testing"
	"testing/fstest"
)

const service = "sys/fs/cgroup/user.slice/user-1000.slice/user@1000.service/app.slice/web.service"

func file(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }

func TestMemTotal(t *testing.T) {
	root := fstest.MapFS{"proc/meminfo": file("MemTotal:       16777216 kB\nMemFree:  100 kB\n")}

	if got := MemTotal(root); got != 17179869184 {
		t.Errorf("MemTotal() = %d, want 17179869184", got)
	}

	if got := MemTotal(fstest.MapFS{}); got != 0 {
		t.Errorf("MemTotal() without /proc/meminfo = %d, want 0", got)
	}
}

func TestMemoryMaxTakesTheLowestUpToTheRoot(t *testing.T) {
	root := fstest.MapFS{
		"proc/42/cgroup": file("0::/user.slice/user-1000.slice/user@1000.service/app.slice/web.service/libpod-payload-abc\n"),
		service + "/libpod-payload-abc/memory.max": file("max\n"),
		service + "/memory.max":                    file("536870912\n"),
		"sys/fs/cgroup/user.slice/memory.max":      file("1073741824\n"),
		"sys/fs/cgroup/memory.max":                 file("1\n"),
	}

	// The root cgroup has no memory.max on a real host, so the walk stops
	// below it...
	if got := MemoryMax(root, 42); got != 536870912 {
		t.Errorf("MemoryMax() = %d, want the service's 536870912", got)
	}
}

func TestMemoryMaxOfTheContainersOwnLimit(t *testing.T) {
	root := fstest.MapFS{
		"proc/42/cgroup": file("0::/user.slice/user-1000.slice/user@1000.service/app.slice/web.service/libpod-payload-abc\n"),
		service + "/libpod-payload-abc/memory.max": file("268435456\n"),
		service + "/memory.max":                    file("536870912\n"),
	}

	if got := MemoryMax(root, 42); got != 268435456 {
		t.Errorf("MemoryMax() = %d, want the container's 268435456", got)
	}
}

func TestMemoryMaxWithoutALimit(t *testing.T) {
	for name, root := range map[string]fstest.MapFS{
		"all max":   {"proc/42/cgroup": file("0::/app.slice/web.service\n"), "sys/fs/cgroup/app.slice/web.service/memory.max": file("max\n")},
		"cgroup v1": {"proc/42/cgroup": file("4:memory:/app.slice/web.service\n")},
		"gone":      {},
		"climbs":    {"proc/42/cgroup": file("0::/../../etc\n"), "etc/memory.max": file("1\n")},
	} {
		if got := MemoryMax(root, 42); got != 0 {
			t.Errorf("%s: MemoryMax() = %d, want 0", name, got)
		}
	}

	if got := MemoryMax(fstest.MapFS{}, 0); got != 0 {
		t.Errorf("MemoryMax() without a PID = %d, want 0", got)
	}
}

func TestLimit(t *testing.T) {
	const total = 16 << 30

	for _, test := range []struct {
		name                string
		reported, cgroupMax uint64
		total               uint64
		want                uint64
	}{
		{"none, as Podman reports it", total, 0, total, 0},
		{"the container's own", 512 << 20, 0, total, 512 << 20},
		{"the service's, which podman stats doesn't see", total, 1 << 30, total, 1 << 30},
		{"the lower of both", 2 << 30, 1 << 30, total, 1 << 30},
		{"a limit above the host's memory", total, 32 << 30, total, 0},
		{"without the host's memory", 512 << 20, 0, 0, 512 << 20},
		{"nothing read", 0, 0, 0, 0},
	} {
		got := Limit(test.reported, test.cgroupMax, test.total)

		switch {
		case test.want == 0 && got != nil:
			t.Errorf("%s: Limit() = %d, want nil", test.name, *got)
		case test.want != 0 && (got == nil || *got != test.want):
			t.Errorf("%s: Limit() = %v, want %d", test.name, got, test.want)
		}
	}
}
