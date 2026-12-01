---
title: Introduction
metadata:
  role: Containers
  eyebrow: "Go · Podman Quadlet · systemd"
  desc: "A single static binary that installs, runs and reads Podman Quadlet applications on a host."
  runtime: "Podman (Quadlet)"
  licence: MIT
---

# Introduction

`lpod` is a single static binary that installs, runs and reads [Podman Quadlet](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html) applications on your machine. It wraps `podman quadlet`, `podman` and `systemctl` behind one command, and its `--json` commands print one JSON object each, for tools to read.

It works well with [Pods](https://github.com/foxws/pods), a web UI that manages a host through lpod's `--json` commands. But you don't need Pods to use `lpod` — it works with any Quadlet-managed service.

## Requirements

- Linux with systemd (macOS, Windows, and WSL are not supported)
- Podman with Quadlet support

Ready to get started? Continue to [Installation](./installation.md).
