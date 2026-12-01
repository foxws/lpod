---
section: Reference
order: 1
---

# Configuration

`lpod` reads its settings from environment variables.

| Variable | Default | Description |
| --- | --- | --- |
| `LPOD_PODMAN_BINARY` | `podman` | The Podman binary to use. Must be a single executable path. |
| `LPOD_QUADLET_BINARY` | Podman's Quadlet generator | The Quadlet generator `lpod quadlet check` runs with `-dryrun`, when it isn't in one of the places Podman installs it. |

## Links

- [foxws/pods](https://github.com/foxws/pods) — the web UI `lpod` pairs with
- [Podman Quadlet reference](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html)
