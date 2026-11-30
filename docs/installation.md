---
section: Getting Started
order: 1
---

# Installation

Run the installer:

```sh
curl -fsSL https://github.com/foxws/lpod/releases/latest/download/install.sh | bash
```

It installs `lpod` to `~/.local/bin` (`/usr/local/bin` as root). It also offers to enable linger, so your services start at boot without logging in.

The installer:
- **Checks the downloads.** Each one is verified against the release's `SHA256SUMS` before anything is replaced. A failed download or checksum, `SHA256SUMS` itself included, leaves your current install as it was.
- **Warns about common setup problems.** It warns when `podman quadlet` isn't available (Podman 6.0 or later is needed), and when your user has no `/etc/subuid` or `/etc/subgid` range for rootless Podman.
- **Never runs half a script.** Everything runs from the last line, so a download that's cut off doesn't run part of the installer.

lpod runs on Linux on amd64 (x86_64) and arm64 (aarch64). It's being ported from bash to Go, one command at a time ([#59](https://github.com/foxws/lpod/issues/59)), so a release installs two files next to each other:

- `lpod`, a static Go binary;
- `lpod.sh`, the bash script, which the binary hands every command it doesn't implement yet to.

Releases before v4.3.0 have no binary, so `lpod` is the bash script on its own. It doesn't need PHP or Composer, and the commands still in bash need [jq](https://jqlang.org).

| Variable | Default | Description |
| --- | --- | --- |
| `LPOD_VERSION` | `latest` | The release to install, e.g. `v4.3.0`, or a pre-release such as `v4.4.0-rc.1` |
| `LPOD_INSTALL_DIR` | `~/.local/bin`, or `/usr/local/bin` as root | Where to install `lpod` (and `lpod.sh`) |

## Upgrading

```sh
lpod self-update            # the latest release
lpod self-update v4.3.0     # or a specific one
lpod self-update v4.4.0-rc.1  # or a pre-release, to try what isn't released yet
```

`self-update` runs the installer again for the `lpod` you're running, so it upgrades in place. `lpod self-upgrade` and `lpod upgrade` do the same. It installs releases only, never a branch: CI builds binaries and checksums for tags. A pre-release is never the latest release, so `self-update` without a version stays on the last release. Each user has their own `lpod` in `~/.local/bin`, so run it as the user whose services it manages; Pods does that for you with **Update lpod** on a host's settings page. Running the `curl` command again does the same.

## Uninstalling

```sh
curl -fsSL https://github.com/foxws/lpod/releases/latest/download/install.sh | bash -s -- --uninstall
```

This removes `lpod` and `lpod.sh`, and what older releases left: the `lpod-setup` of releases before v4, and the `lpod-idle@*.timer` idle checks of releases before v3 (disabled first). Your services, secrets and volumes stay as they are. Remove those first with `lpod uninstall APPLICATION` if you want them gone too.

## Installing by hand

Download the binary for your machine (`lpod-linux-amd64` or `lpod-linux-arm64`) as `lpod`, and the bash script as `lpod.sh` next to it, and check both against the release's `SHA256SUMS`:

```sh
cd ~/.local/bin
curl -fsSL -O https://github.com/foxws/lpod/releases/latest/download/SHA256SUMS
curl -fsSL -O https://github.com/foxws/lpod/releases/latest/download/lpod-linux-amd64
curl -fsSL -O https://github.com/foxws/lpod/releases/latest/download/lpod
sha256sum --check --ignore-missing SHA256SUMS
mv lpod lpod.sh && mv lpod-linux-amd64 lpod && chmod +x lpod lpod.sh && rm SHA256SUMS
```

To pin a version, use `releases/download/v4.3.0/` instead of `releases/latest/download/`, or `LPOD_VERSION` with the installer.

## Installing from source

To try `main` before it's released, build the binary from a checkout (`CGO_ENABLED=0 go build -o ~/.local/bin/lpod ./cmd/lpod`) and point it at the script with `LPOD_SCRIPT="$PWD/bin/lpod"`, or copy `bin/lpod` next to it as `lpod.sh`. `lpod --version` then reports `dev`. Usually, a pre-release is simpler.

## Optional: shell alias

This alias finds `lpod` relative to your current directory, so the same alias works in every project:

```sh
# Bash/Zsh, in ~/.bashrc or ~/.zshrc
alias lpod='[ -f lpod ] && bash lpod || bash "$(git rev-parse --show-toplevel)/lpod"'
```
