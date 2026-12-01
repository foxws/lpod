---
section: Usage
order: 1
---

# Usage

lpod's commands come in three shapes:

```sh
lpod COMMAND [options] [arguments]          # lpod apps, lpod install ./hello.container
lpod APP ACTION [options] --json            # lpod hello restart --json
lpod container NAME ACTION [options] --json # lpod container hello logs --json
```

`APP` is an application: what `podman quadlet install --application` (or `lpod install`) grouped the Quadlets under, or one of its Quadlets without the extension. A Quadlet installed on its own is an application of its own. An application can't be named like one of lpod's commands, such as `install` or `doctor`, except for the listings, such as `pods`: `lpod pods status --json` is the application's.

`lpod help` lists every command and every action, and `lpod COMMAND --help` shows a command's flags. An unknown command fails, and says so.

## Container naming

Quadlet names the container `systemd-NAME` (for example, `systemd-hello`) unless its Quadlet sets `ContainerName=`, so it doesn't clash with containers you're not managing through Quadlet. `lpod container NAME` takes the container's own name, or its ID.

## Checking the version

Run `lpod --version` (or `-v` / `version`) to print the installed version, and `lpod version --json` for Podman's and systemd's too.

Continue to [Commands reference](./commands.md) for the full list of commands.
