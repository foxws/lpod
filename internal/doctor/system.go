package doctor

import (
	"os"
	"os/exec"
	"syscall"

	"github.com/foxws/lpod/internal/podman"
	"github.com/foxws/lpod/internal/systemd"
)

// System is the Machine lpod runs on, as username.
func System(podmanClient podman.Client, systemdClient systemd.Client, username string) Machine {
	return Machine{
		Podman:   podmanClient,
		Systemd:  systemdClient,
		Rootful:  os.Geteuid() == 0,
		UID:      os.Getuid(),
		Username: username,
		Getenv:   os.Getenv,
		ReadFile: os.ReadFile,
		Stat:     os.Stat,
		FileSystem: func(path string) (int64, error) {
			var stat syscall.Statfs_t
			if err := syscall.Statfs(path, &stat); err != nil {
				return 0, err
			}

			return stat.Type, nil
		},
		LookPath: exec.LookPath,
		Owner: func(info os.FileInfo) (int, bool) {
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok {
				return 0, false
			}

			return int(stat.Uid), true
		},
	}
}
