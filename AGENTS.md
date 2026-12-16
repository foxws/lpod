# lpod

lpod runs Podman Quadlet applications on a host. [Pods](https://github.com/foxws/pods) runs its `--json` commands over SSH, and people use the rest directly. It's a Go binary, rewritten from the ground up from a bash script as planned in [#59](https://github.com/foxws/lpod/issues/59). The bash script left in 4.5.0, and contract 2 follows in 5.0.0.

## Layout

- `cmd/lpod`: the commands (cobra), and `internal/`: what they do. `contract.Current` is the version of the JSON contract.
- `stubs/devcontainer`: the development container, with Go, golangci-lint, govulncheck, shellcheck, jq and gh, copied to `.devcontainer/` (ignored) to use it.
- `install.sh`: the installer, which `lpod self-update` also runs. It checks every download against the release's `SHA256SUMS`.
- `docs/commands.md`: the reference for every command and its JSON output.
- `tests/`:
  - `run.sh` is the test runner;
  - `stubs/` has stand-ins for `podman`, `systemctl`, `journalctl`, `git` and the other commands lpod runs;
  - `host/` is the host they answer from, and `ondemand/` the units lpod 4.3's `ondemand enable` wrote, for the commands that take a host off it;
  - `fixtures/contract-1/` holds the contract's sample payloads.
- `.github/workflows/`: `tests.yml` runs shellcheck and the tests, and `release.yml` runs on `v*` tags.

## The JSON contract

- Every `--json` command prints one JSON object with `contract`. A command that only changes something prints `{"contract": 1, "ok": true}` (`contract.Done`). Errors go to stderr with a non-zero exit code, and Pods shows that text.
- Pods parses these payloads, and its tests keep a copy of `tests/fixtures/contract-1` in `tests/Fixtures/lpod/contract-1`. Keep both copies the same, byte for byte.
- Pods formats its copies with `pnpm exec vp check --fix`. Write a new or changed fixture in that style, or copy it back from Pods' formatted copy.
- Adding a key doesn't change the contract. Renaming, removing or changing the type of one is a breaking change, which bumps `contract.Current`. Pods refuses a contract it doesn't know.
- Pods and lpod change together, and Pods is young, so breaking changes are fine when they make the contract better. Make them on purpose: bump `contract.Current`, add the new fixtures, and change Pods with them.
- A new command or key also updates its fixture, `docs/commands.md`, and `tests/run.sh`.
- Pods pins the lpod release it needs (`PODS_LPOD_VERSION`, and `LPOD_REF` in its `install.sh`), and treats a command an older lpod lacks as unsupported. So Pods only uses a new command after a release.

## Bash conventions

`install.sh`, `tests/run.sh` and the stand-ins are bash. Follow the code around your change:

- `function name {`, upper-case variable names, `local` inside functions, and a blank line before `return` or `exit` in a block.
- A comment above every function and every block that isn't obvious, written as a sentence that ends in `...`.
- shellcheck must pass. Disable a check (`# shellcheck disable=SC…`) only where the warning is wrong, on that line.

## Go

lpod in Go is a rewrite from the ground up, following the plan in [#59](https://github.com/foxws/lpod/issues/59): rootless first, straight to `main`.

- **Design** a command on its own merits, and fix what was wrong with the bash version (see "Found in phase 0" in #59) instead of carrying it over.
- **`tests/run.sh` is the reference:** it runs the binary, which it builds itself unless `LPOD_UNDER_TEST` names one. Where lpod deliberately behaves differently, change the case (and the fixture, for a contract change) in the same PR, and say so under "Behavior changes, for the release notes".
- **Reading the host:** a listing reads each source once, so `podman quadlet list` and `podman ps` run once (`calls` in `tests/run.sh` checks it). A command that changes the host reads it again afterwards, never acting on what it read before the change. `podman stats` is slow, so only read it where CPU or memory is shown.
- **Podman and systemd** run through `podman.Client` and `systemd.Client`, never `exec.Command` directly. That's how the user and system scopes, and the test stand-ins, work.
- **Dependencies:** prefer well-maintained modules over lpod's own logic, such as go-systemd and Podman's own packages. Build without cgo (`CGO_ENABLED=0`), so the binary stays static.
- **Code copied from another project,** such as lerd, keeps that project's license notice at the top of the file, and is listed in `THIRD_PARTY_LICENSES.md` with the project, commit and license. A module added to `go.mod` is listed there too.
- **Checks:** `gofmt`, `go vet`, golangci-lint (`.golangci.yml`), `govulncheck` and `go test -race ./...` all run in CI, next to shellcheck and `tests/run.sh`.
- **Version:** releases set it with `-ldflags "-X main.version=…"`.

## Security

Pods passes values from users, Git repositories and Quadlet files to lpod. Treat every argument, file name and Quadlet value as untrusted:

- Check names with `names.Valid` and the other checks before using them, and put `--` before arguments that could start with `-`.
- Never follow a symlink out of a fetched repository.
- Secret values and file contents come from stdin (`--stdin`), never from arguments, so they don't show up in the process list.
- Only install releases that match their `SHA256SUMS`.

## Areas that need care

- **What lpod 4.x wrote, which Pods 2.0 takes over:** routes and the proxy's settings (`# lpod-routes:` and `# lpod-proxy:` lines in `~/.config/pods-proxy/`), and on-demand (`APP-ondemand.socket` and its units, `# lpod-ondemand:`). lpod only reads them now, and removes them (`APP routes remove`, `APP ondemand disable`), until contract 2 drops those commands. Pods writes the proxy's config itself, through `APP mount` and `APP files`.
- **lpod's own drop-ins** are named `lpod-*.conf` (`lpod-timer.conf`, `lpod-secret-*.conf`, and `lpod-ondemand.conf` and `lpod-routes-*.conf` from lpod 4.x). Only lpod's commands change them, and `APP files write` refuses those names.
- **Suspend** writes units that run lpod itself, by the path it runs from (`os.Executable`). Test a change by reading the generated units, as well as the JSON.
- For what Podman and systemd actually do with Quadlets and drop-ins, use the `quadlet` skill.

## Testing

- `tests/run.sh` runs the `--json` commands against the stand-ins, which answer from a copy of `tests/host` and log every call. It checks:
  - the output, with jq filters (`check`);
  - that payloads keep every key of their fixture (`keeps_contract`);
  - how often lpod asks the host (`calls`).
- Add a case for every change in behaviour. A stand-in fails on a call it doesn't know ("unexpected call"), so extend it and `tests/host` when a command needs more.
- The stand-ins aren't Podman or systemd. When a change hasn't run on a real host, rootless and rootful, say so in the PR.
- Run `shellcheck install.sh tests/run.sh tests/stubs/*`, `go test ./...` and `tests/run.sh` before you push.

## Commits, pull requests and releases

- Branch names use lowercase letters and hyphens.
- Commits follow Conventional Commits (`fix:`, `feat:`, `perf:`, `refactor:`, `test:`, `docs:`, `chore:`), with a lowercase summary in the present tense and a body of short `-` bullets.
- A PR description says what changes. When there are behaviour changes, it lists them under "Behavior changes, for the release notes". It ends with "Checked": what ran, and what didn't. PRs are squash-merged.
- **Release:**
  - Tag `vX.Y.Z` on `main`. `release.yml` builds `lpod-linux-amd64` and `lpod-linux-arm64` with the version in them. It attaches those, `install.sh` and `SHA256SUMS`, with build provenance, and generates the notes.
  - A tag with a `-`, such as `v4.3.0-rc.1`, is a pre-release: it's never the latest release, so `lpod self-update` and the installer stay on the last release, and `lpod self-update v4.3.0-rc.1` installs it to try it. Pods accepts its version, and only offers it once `PODS_LPOD_VERSION` names it.
  - Above the generated notes, add a short header: who should update, and what changes for them ("Before you update").
  - Then bump `PODS_LPOD_VERSION` and `LPOD_REF` in Pods.
