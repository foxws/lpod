---
section: Reference
order: 1
---

# Configuration

`lpod` reads its settings from environment variables, and what it refuses to remove from [a config file](#config-file).

| Variable | Default | Description |
| --- | --- | --- |
| `LPOD_PODMAN_BINARY` | `podman` | The Podman binary to use. Must be a single executable path. |
| `LPOD_QUADLET_BINARY` | Podman's Quadlet generator | The Quadlet generator `lpod quadlet check` runs with `-dryrun`, when it isn't in one of the places Podman installs it. |
| `LPOD_CONFIG` | See below | The config file to read instead of `lpod.conf`. |

## Config file

`lpod` reads `lpod.conf` from `$XDG_CONFIG_HOME/lpod/` (`~/.config/lpod/` when `XDG_CONFIG_HOME` isn't set), or from `/etc/lpod/` as root. Without one, nothing changes. It takes `KEY = VALUE` lines and `#` comments:

```ini
# Never remove volumes or applications from this host...
protect = volumes, apps
```

`protect` names what `lpod` refuses to remove. It stops before it asks Podman or systemd anything, and says why on stderr, which Pods shows. Each `protect` line adds to the ones before it.

| Category | Refuses |
| --- | --- |
| `apps` | `APP remove`, `remove` and `uninstall` |
| `volumes` | `volume rm`, `volumes prune` and `APP remove --volumes` |
| `images` | `image rm`, `images prune` and `APP remove --images` |
| `containers` | `containers prune` |
| `networks` | `network rm` and `networks prune` |
| `secrets` | `secret rm` and `APP remove --secrets` |
| `files` | `APP files remove` and `APP mount remove` |

An unknown key or category is an error that names its line, so a typo can't quietly protect nothing. `lpod settings --json` lists the categories under `protect`, so Pods can leave out what would be refused.

> [!WARNING]
> `protect` guards against mistakes, such as a misclick or a bug in a tool. It isn't a security boundary. Whoever can run `lpod` can run Podman as the same user, change `lpod.conf`, or install a Quadlet that mounts the home directory into a container. To keep a tool away from your files, give it its own account.

### Isolating lpod

To keep Pods, or anyone with its SSH key, away from your own files, run your applications as a user of their own:

```bash
sudo useradd --create-home pods
sudo loginctl enable-linger pods
```

Install `lpod` and rootless Podman for that user, and give Pods' SSH key to that account only. Its containers can then only reach what that user can, and your projects stay out of reach. A Quadlet can also run commands on the host through `[Service]` `Exec*=` lines, so isolation is the only safe way to install ones you haven't read. `lpod quadlet check` lists what files reach on the host (`host_access`) before you install them. Linger keeps its applications running when nobody is logged in.

## Links

- [foxws/pods](https://github.com/foxws/pods) — the web UI `lpod` pairs with
- [Podman Quadlet reference](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html)
