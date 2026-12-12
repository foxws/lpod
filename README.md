# lpod

A single static binary that installs, runs and reads [Podman Quadlet](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html) applications on a host. It wraps `podman quadlet`, `podman` and `systemctl`, and its `--json` commands print one JSON object each, for tools to read.

Pairs naturally with [Pods](https://github.com/foxws/pods), a web UI that manages a host through lpod's `--json` commands, but `lpod` doesn't require it — point it at any Quadlet-managed service.

## Requirements

- Linux with systemd (macOS, Windows, and WSL are not supported)
- Podman with Quadlet support
- `git`, for `quadlet fetch`, `catalog`, `tags`, `head` and `changes`

## Install

```sh
curl -fsSL https://github.com/foxws/lpod/releases/latest/download/install.sh | bash
```

Installs `lpod` to `~/.local/bin`, verified against the release's checksums, on amd64 or arm64. Upgrade with `lpod self-update`. See [Installation](docs/installation.md) for pinning a release and installing by hand.

## Usage

```sh
lpod install ./hello.container   # install Quadlet files, as podman quadlet install does
lpod apps                        # list the applications and their state
lpod hello restart --json        # restart an application
lpod container hello logs --json # what a container logged last
lpod doctor                      # check the host
lpod help                        # every command
```

See [Usage](docs/usage.md) for details.

## Docs

Full documentation: browse [`docs/`](docs)

- [Installation](docs/installation.md)
- [Usage](docs/usage.md)
- [Commands reference](docs/commands.md)
- [Configuration](docs/configuration.md)

## Testing

```bash
tests/run.sh
```

Builds lpod from the checkout, and runs its `--json` commands against stand-ins for `podman`, `systemctl`, `journalctl` and `loginctl` (`tests/stubs`), which answer from the host in `tests/host`. It checks the output, the keys of the contract's fixtures (`tests/fixtures`) and how often lpod asks the host. It needs Go, bash and jq. To test a build of your own, such as a release's, set `LPOD_UNDER_TEST` to it.

The Go code has its own tests too: `go test ./...`.

The [development container](stubs/devcontainer) has Go, golangci-lint, govulncheck, shellcheck, jq and gh. Copy it to `.devcontainer/`, which Git ignores, so you can uncomment the mounts you want without committing them, and open the repository in it:

```bash
cp -r stubs/devcontainer .devcontainer
```

## Links

- [foxws/pods](https://github.com/foxws/pods) — the web UI `lpod` pairs with
- [Podman Quadlet reference](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html)
