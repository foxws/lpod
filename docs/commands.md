---
section: Usage
order: 2
---

# Commands reference

This page lists every command `lpod` provides, grouped by what they do. `lpod help` lists them too, and `lpod COMMAND --help` shows a command's flags.

## Quadlet management

| Command                                | Description                                                  |
| ----------------------------------------- | ---------------------------------------------------------------- |
| `lpod install PATH`                    | Install Quadlet files (`podman quadlet install`)             |
| `lpod remove NAME`                     | Remove an installed Quadlet                                  |
| `lpod uninstall APPLICATION`           | Remove an application and all of its Quadlets                |
| `lpod list`                            | List installed Quadlets                                      |
| `lpod print NAME`                      | Print the generated systemd unit                              |
| `lpod reload`                          | Reload the systemd manager configuration (`daemon-reload`)    |

Every Quadlet management command except `reload` accepts the same extra flags as `podman quadlet` itself — things like `--replace`, `--application`, `--force`, or `--ignore`.

## Proxy and routes from lpod 4.x

lpod 4.3 and earlier wrote the Pods proxy's Caddy config: its certificates and ports (`proxy settings set`), and each application's routes (`APP routes set`), on `# lpod-proxy:` and `# lpod-routes:` lines in `~/.config/pods-proxy/`. Pods 2.0 keeps those itself and delivers the proxy's config through generic commands such as `APP mount` and `APP files`, so lpod no longer writes them. What's left lets Pods 2.0 take over a host from Pods 1.x, until contract 2:

- `lpod proxy routes --json` and `lpod APP routes --json` read the routes lpod kept, and `lpod proxy settings --json` the proxy's settings: the ones lpod stored, or else what can be read from a Caddyfile lpod didn't write and from the proxy's Quadlet with its drop-ins. Pods imports them once.
- `lpod APP routes remove --json` removes the routes lpod kept for an application: `sites/APP.caddy` or `sites/APP.Caddyfile`, and the proxy's drop-in `pods-proxy.container.d/lpod-routes-APP.conf`, after which it reloads systemd. It doesn't restart or reload the proxy: Pods does that once it has delivered its own routes.

## Timers

`lpod APP timers set` starts containers of an application on a schedule, such as Nextcloud's background job every 5 minutes. The application names the container and the schedule; lpod writes a systemd timer for it, `APP-NAME.timer` (so `systemctl --user list-timers` shows where it came from), which starts the container's service.

```bash
echo '{"timers": [
    {"name": "cron", "container": "nextcloud-cron", "on_calendar": "*:0/5",
     "persistent": true, "randomized_delay_sec": "30s", "timeout_start_sec": "10min"}
]}' | lpod nextcloud timers set --stdin --json
```

| Key | Directive | Description |
| --- | --- | --- |
| `name` | | Names the timer: `APP-NAME.timer`. Lowercase letters, digits, `-` and `_`. `idle` is taken by the idle check of [on-demand](#on-demand-from-lpod-4x) |
| `container` | `Unit=` | A container Quadlet of the application, without `.container`. Each container has at most one timer |
| `on_calendar` | `OnCalendar=` | A calendar event (`hourly`, `*-*-* 02:00`, see systemd.time(7)), or a list of them |
| `persistent` | `Persistent=` | Run once at boot when the host was off at a due time |
| `randomized_delay_sec` | `RandomizedDelaySec=` | Wait up to this long after the due time, so hosts don't all start at once |
| `timeout_start_sec` | `TimeoutStartSec=` | How long the container may take, in a `lpod-timer.conf` drop-in for it, such as `10min`, or `infinity` for a oneshot job that can take hours |

The container should run once and exit: `Type=oneshot` in its `[Service]`, no `[Install]` section (so it doesn't also start at boot), and `HealthCmd=none`. It starts the services it `Requires=`.

Setting the timers replaces the ones the application had, and an empty list removes them. The settings are kept on each timer's `# lpod-timer:` line, so don't edit it by hand: run `set` again instead. `lpod APP timers run NAME` starts the container now, without waiting for it, and `lpod APP remove` removes the timers with the application.

## On-demand from lpod 4.x

lpod 4.3 and earlier could start an application on its first request through a systemd socket, and let it sleep when idle (`APP ondemand enable`). [Suspend](#suspend) replaces it, so lpod no longer turns it on. For an application that's still on demand:

- `lpod APP ondemand status --json` shows the settings it was enabled with, from the `# lpod-ondemand:` line of its socket, so Pods can turn suspend on with matching ones.
- `lpod APP ondemand disable --json` takes it off on-demand: it stops and removes `APP-ondemand.socket`, `APP-ondemand.service`, the idle check (`APP-idle.timer`, `APP-idle.service`), the scheduler's timer and the `lpod-ondemand.conf` drop-ins, reloads systemd, restarts the main unit with its own ports and starts the workers the idle check stopped. `APP suspend enable` does the same first.
- `lpod APP up`, `restart` and `redeploy` still wake an application that's on demand and asleep, by starting `APP-ondemand.service`.

## Suspend

`lpod APP suspend enable` pauses an application's background containers, such as a queue worker, Horizon or Vite, when nobody has visited it for a while and there's no work left, and starts them again on the next visit. The application itself keeps running, so a visit never waits for it. It's only in lpod in Go, and replaces [on-demand](#on-demand-from-lpod-4x): `enable` takes an application that's on demand off it first (its socket, idle check, scheduler timer and `lpod-ondemand.conf` drop-ins), restarts it with its own ports and starts the workers the idle check stopped, so it runs all the time, with its background containers pausing instead.

```bash
echo '{"containers": ["hello-horizon", "hello-vite"], "after": "15min",
       "idle_command": {"container": "hello-horizon", "command": "php artisan podman:idle"},
       "visits": "/home/blue/.local/state/pods/visits/hello.log"}' \
    | lpod hello suspend enable --stdin --json
```

| Key | Description |
| --- | --- |
| `containers` | The container Quadlets that pause, without `.container`: 1 to 20 of the application's own, never its main one, nor one that a unit of the application that keeps running needs (`Requires=`, `Requisite=`, `BindsTo=`, `PartOf=` or `StopPropagatedFrom=`, directly or through another of its containers), since systemd would stop that unit with it. Those are the main unit and every container not in `containers`: in a pod, whose service needs none of its containers, the server still needs its database. Before it pauses anything, suspend checks this again, and keeps them all running when one is needed now. `lpod APP suspend containers --json` lists the containers to choose from, with what needs each |
| `after` | How long it's quiet before they pause: a time span such as `15min` or `1h 30min`, from `1min` to `30d`. Quiet starts at the last visit, or when the main unit started, whichever is later |
| `idle_command` | Optional: a `command` that runs with `sh -c` in one of the application's running `container`s, and exits with 0 when there's no work left. Anything else keeps the containers running, and the first line it prints is the reason `status` gives. When it fails without printing anything, the reason is its exit code and the first line of its stderr. A container that doesn't run has no work |
| `visits` | The absolute path of a file the proxy writes a line to on each visit, such as an access log. Its modification time is the last visit |

lpod writes these units:

| File | Role |
| --- | --- |
| `APP-suspend.timer` | Every minute, starts `APP-suspend.service`. Its `# lpod-suspend:` line keeps the settings, so don't edit it by hand: run `enable` again instead |
| `APP-suspend.service` | Runs `lpod APP suspend tick --json`, which pauses the containers once it's quiet, by stopping their units. Logs only at notice and above (`LogLevelMax=notice`), so a quiet minute leaves nothing in the journal |
| `APP-suspend.path`, `APP-suspend-wake.service` | Only while something is paused: a change to `visits` runs `lpod APP suspend wake --json`, which starts what was paused, and stops watching. The wake service logs like `APP-suspend.service` |

`tick` and `wake` print only a decision they act on, a pause or a wake, as one line of JSON that starts with `<5>`, so the journal logs it as a notice: `<5>{"contract":1,"action":"pause","containers":["hello-worker"],"reason":"…","at":"…"}`. A `keep` prints nothing, and `suspend status` shows it as the `last` decision. Their errors go to stderr, which the services log as errors (`SyslogLevel=err`), and systemd's own "Failed with result" line stays. `tick` writes the units again when they aren't what this lpod writes, such as ones an older lpod wrote or that run lpod from a path it moved from, and reloads systemd.

Suspend only starts what it paused itself: not a container the user stopped, nor anything while the main unit doesn't run. It forgets what it paused when the main unit restarts (its `InvocationID` changes), and starts those containers again. `lpod APP down` forgets it too, so a visit doesn't start what the user stopped. `enable`, `disable`, `APP down` and `APP remove` wait for a `tick` or `wake` that's pausing or starting containers, but not for the idle command: once that's done, the `tick` reads the application again before it decides. `APP down --force` kills it instead. What it paused is kept in `~/.local/state/lpod/suspend/APP.json` (`/var/lib/lpod/suspend` as root), readable by the user only. When a pause stops the main unit or another container that ran before it anyway, through a dependency the check doesn't see, suspend starts the containers it paused and what stopped again right away, and doesn't pause with these settings again: its `last` decision says so, until `enable` runs again. When a wake or a pause fails, such as when a unit a container `Requires=` failed, that's the `last` decision, with the error as its `reason` ("couldn't wake them: …"), and what was paused stays paused, so the next visit tries again. A wake that works clears the failed state of `APP-suspend-wake.service`. When a start fails because a unit it needs failed, the error names those units, with their `Result`. `enable` again starts what was paused, then replaces the settings. `lpod APP suspend disable` starts what was paused and removes the units, and `lpod APP remove` removes them with the application.

## Mounts

`lpod APP mount` reads and writes files in the folders one of an application's containers bind-mounts from the host, by their paths inside the container. A tool such as Pods uses it to give a proxy its config, without a shell in the container, and whether the container runs or not. lpod finds the folder through the container's Quadlet, with its drop-ins, and knows nothing about what the files are. It's only in lpod in Go.

```bash
lpod pods-proxy mount write /etc/caddy/sites/hello.Caddyfile --stdin --json < hello.Caddyfile
lpod pods-proxy mount read /etc/caddy/Caddyfile --json
lpod pods-proxy mount rename /etc/caddy/.Caddyfile.new /etc/caddy/Caddyfile --json
lpod pods-proxy mount remove /etc/caddy/sites/hello.caddy --json
```

- **The container** is the application's main one, or the container Quadlet `--container NAME` names, without `.container`.
- **Bind mounts** are its `Volume=SOURCE:DESTINATION[:OPTIONS]` lines whose `SOURCE` is a path, absolute or relative to the Quadlet's folder (`./config`), and its `Mount=type=bind` lines. A source may use `%h`, `%t`, `%u`, `%U` and `%%`, which lpod resolves as systemd does, and leaves out a mount whose specifier it can't tell. Named and anonymous volumes aren't folders lpod can find, so paths in them are refused.
- **A path** is absolute and clean, inside the container. It's in the most specific mount that holds it, and is never the mount itself. A path that goes through a symlink on the host, below the mount's folder, is refused, and lpod never reads or changes anything outside that folder, even when the container swaps a folder in it for a symlink meanwhile. The mount's folder must be on the host.
- **A read-only mount** (`ro`) is only read-only for the container: lpod reads and changes files in it as in any other. It's the safer way to give a container its config, since the container can't change it, or plant anything in it.
- **`write`** reads up to 1 MiB from stdin, makes the folders the file needs, and writes it through a file next to it that replaces it, so the container never reads half of one. A file that's there keeps its mode, without write for group and others, and a new one is readable by everyone.
- **`rename`** stays within one mount and replaces what's at `TO`. **`remove`** checks every path first, so a wrong one removes nothing, and skips the ones that are gone.

## JSON contract

Tools such as Pods manage a host by running these commands over SSH. With `--json`, each one prints a single JSON object with a `contract` key, the version of the shapes below. A tool refuses a contract it doesn't know, and a breaking change to any of them bumps it.

| Command | Prints |
| --- | --- |
| `lpod version --json` | `contract`, `lpod`, `podman`, `systemd`, `scope` (`rootless` or `rootful`), `user`, `hostname`, `home` (the user's home directory, `""` when it can't be read) and `unprivileged_port_start` (the lowest port rootless containers may publish, `net.ipv4.ip_unprivileged_port_start`, or `null` when rootful or when it can't be read) |
| `lpod apps [--json]` | `applications`: each installed application with its main unit, `kind`, `status`, `result`, `since`, `image`, `ports`, `memory` and `cpu` (the sums over its running containers, `null` when none runs or their stats can't be read; `cpu` adds up each container's percentage of one core, so it goes over 100 with more than one busy container), `restarts` (the sum of systemd's `NRestarts` over its container, pod and kube services: the automatic restarts that `Restart=` made since the service was last started or restarted by hand or `systemctl reset-failed`, `null` when systemd doesn't say), `auto_update`, its `io.foxws.pods.*` labels, and the last `error` of a failed one |
| `lpod host [--json]` | `cpu` (with the `load` averages), `memory` (with swap), `disk` (of Podman's graph root, or of the home directory when Podman doesn't say), `containers`, `auto_update` (the next `podman-auto-update.timer` run), `system` (`os`, `kernel`, `booted_at`, `storage_driver`, `network_backend`, `quadlet_dir`, `linger`, which is `null` as root, and `selinux`: `enforcing`, `permissive` or `disabled` from `/sys/fs/selinux/enforce`, or `null` when lpod can't tell) and the number of `active` and `failed` Quadlet `units` |
| `lpod secrets [--json]` | `secrets`, by name, with their `driver`, `updated_at` and the applications whose `.container` Quadlets use them in `Secret=` (`used_by`), and the `missing` ones that Quadlets use but don't exist. Never a secret's value |
| `lpod secret create NAME --stdin [--driver file\|pass\|shell] [--replace] [--json]` | `{"ok": true}`. The value comes from stdin only, never the command line |
| `lpod APP status --json` | `application`: what `apps` prints, plus its `path`, `volumes`, `secrets` and containers (`items`) with their CPU and memory use |
| `lpod APP files --json` | `files`: the application's Quadlets, each followed by its drop-ins from the directory next to it (`NAME.container.d/FILE.conf`), with their `name`, `path` and `content`. A Quadlet's `unit` is the service Quadlet generates from it, such as `NAME.service` or `NAME-pod.service`, with `ServiceName=` from its drop-ins too, which `podman quadlet list` leaves out. It's `null` for a drop-in, and for a Quadlet Podman can't read. A Quadlet's `effective` holds its directives as Quadlet and systemd read them, by section and key, each with a list of values: with every drop-in Quadlet reads merged in (the shared ones, such as `container.d`, too), continued lines joined, and an empty value resetting the ones before it, so a key that takes one value takes the last, such as `effective.Container.Image[-1]`. Comments are left out. It's `null` for a drop-in, and for a Quadlet lpod can't read |
| `lpod APP files remove NAME... --json` | `removed`: the names it removed. Each `NAME` is a file as `APP files` names it: a Quadlet, whose unit stops, or a drop-in next to one (`NAME.container.d/FILE.conf`). A Quadlet of an application installed with `podman quadlet install --application` stops and is removed on its own, as `podman quadlet rm` would refuse it, or remove the whole application; one installed on its own goes through `podman quadlet rm --force`. Every name must be a file of the application, or nothing is removed. lpod's own drop-ins (`lpod-*.conf`) are refused. systemd is reloaded once afterwards |
| `lpod APP files write NAME --stdin --json` | `file`: the drop-in it wrote, with its `name`, `path`, `content`, and `unit` and `effective` (`null`, as for any drop-in). `NAME` is a drop-in as `APP files` names it (`NAME.container.d/FILE.conf`), next to one of the application's Quadlets, and the content (up to 256 KiB) comes from stdin. It replaces the file when it exists, and creates the drop-in directory when it doesn't. lpod's own drop-ins (`lpod-*.conf`) and symlinks are refused. systemd is reloaded afterwards; running units pick it up when they restart |
| `lpod APP mount read PATH [--container NAME] --json` | `file`: the file at `PATH` inside the container, with its `path`, where it is on the `host` and its `content`, or `null` when there's none. See [Mounts](#mounts). Only in lpod in Go |
| `lpod APP mount write PATH --stdin [--container NAME] --json` | `file`: the `path` and `host` of the file it wrote from stdin, up to 1 MiB |
| `lpod APP mount rename FROM TO [--container NAME] --json` | `{"ok": true}`. Moves a file within one mount, replacing what's at `TO` |
| `lpod APP mount remove PATH... [--container NAME] --json` | `removed`: the paths it removed, as they were given. One that's gone already is skipped |
| `lpod APP logs --json [--lines N] [--since TIME\|boot]` | `entries`: the journal of the application's containers, pods and kubes, as `time`, `unit`, `priority` and `message`. `--lines` is the last 100 by default, up to 99999, and `--since` takes what journalctl does, such as `2026-11-18` or `-1h` |
| `lpod APP up\|down\|restart --json [--no-block]` | `{"ok": true}`. `up` and `restart` act on the main unit, `down` stops every unit of the application. An on-demand application that sleeps is woken instead (see [On-demand](#on-demand-from-lpod-4x)). With `--no-block`, it returns without waiting for systemd. An option the action doesn't take is refused |
| `lpod APP reload --json [--no-block]` | `{"ok": true}`. Reloads the application's main unit (`systemctl reload`), which runs what its Quadlet's `ReloadCmd=` or `ReloadSignal=` says, such as `caddy reload` for a proxy. A unit without one, or that isn't running, fails with systemd's message. A reload that fails also gives the last 10 lines the unit logged since it started, such as Caddy's own error, as systemd's message only points at the journal. With `--no-block`, it returns without waiting for systemd, so it can't say how the reload went. Only in lpod in Go |
| `lpod APP down --force --json` | `{"ok": true}`. Stops every unit of the application right away: it queues the stop (so `Restart=` doesn't start them again), kills their processes with SIGKILL, waits up to 10 seconds for them to go down, then clears their failed state and start limit with `reset-failed`. For an application stuck starting, in a restart loop or slow to shut down |
| `lpod APP redeploy --json [--no-block]` | `{"ok": true}`. Pulls every image the application's containers use, except ones built on the host (`localhost/...`) and ones a container was created from by ID, then restarts its main unit, or wakes it when it's on demand and asleep. It stops at the first pull that fails, before restarting anything. With `--no-block`, a transient unit, `lpod-redeploy-APP` (with `APP` escaped as `systemd-escape` does), runs lpod itself to do the work, and logs to the journal |
| `lpod APP secret add NAME --type env\|mount --target TARGET --json` | `{"ok": true}`. Writes the drop-in `lpod-secret-NAME.conf` for the application's main container, next to its Quadlet |
| `lpod APP suspend enable --stdin --json` | `{"ok": true}`. Pauses the application's background containers while it's quiet, with `{"containers", "after", "idle_command", "visits"}` on stdin. See [Suspend](#suspend). Only in lpod in Go |
| `lpod APP suspend disable --json` | `{"ok": true}`. Starts what suspend paused, and removes its units and state |
| `lpod APP suspend containers --json` | `containers`: the application's container Quadlets that suspend can pause, without its main one, by `name` (without `.container`, as `enable` takes them), with their `unit` and `needed_by`: the units of the application that need it directly (`Requires=`, `Requisite=`, `BindsTo=`, `PartOf=` or `StopPropagatedFrom=`), as systemd shows them, with the drop-ins and what Quadlet adds itself. `enable` refuses a container whose `needed_by` keeps running, so one with an empty `needed_by` can always pause, and any other only along with everything in its `needed_by`, which in turn must be able to pause. Asks systemd once |
| `lpod APP suspend status --json` | `suspend`: whether it's `enabled`, the settings it was enabled with (`containers`, `after`, `idle_command` with its `container` and `command` or `null`, and `visits`), the containers it `paused` and `paused_at`, and its `last` decision: the `action` (`keep`, `pause` or `wake`), the `containers` it paused or woke, the `reason`, which says why it failed when it did, and `at` when. The settings are `null` (`containers` empty) when it's off |
| `lpod APP routes --json` | `routes`: the routes lpod 4.x kept for the application (see [Proxy and routes](#proxy-and-routes-from-lpod-4x)), each with its `role`, `host`, `upstream`, whether it's the `main` one, and its `target`: the upstream, or the on-demand socket for the main route of an on-demand application |
| `lpod APP routes remove --json` | `{"ok": true}`. Removes the routes lpod 4.x kept for the application, and the proxy's drop-in for them |
| `lpod APP timers --json` | `timers`: the application's timers (see [Timers](#timers)), each with its `name`, `unit` (`APP-NAME.timer`), `container`, `service`, the settings it was set with (`on_calendar` as a list, `persistent`, `randomized_delay_sec`, `timeout_start_sec`, `null` when not given), whether it's `enabled`, whether its container is `running`, its `next_run` and `last_run`, and the `last_result` of the container's service (`success`, `exit-code`, …, or `null` before the first run and while it runs) |
| `lpod APP timers set --stdin --json` | `{"ok": true}`. Replaces the application's timers with `{"timers": [{"name", "container", "on_calendar", "persistent", "randomized_delay_sec", "timeout_start_sec"}]}` on stdin, and enables them. An empty list removes them |
| `lpod APP timers remove --json` | `{"ok": true}`. Removes the application's timers |
| `lpod APP timers run NAME --json` | `{"ok": true}`. Starts the container of the timer `NAME` now, without waiting for it |
| `lpod proxy routes --json` | `proxy` (`installed`, `running`, the `layout` of its Caddyfile, `sites` or `handlers`, and the wildcard `domain` in the `handlers` layout) and `routes`: every application's routes, each with its `application` |
| `lpod proxy settings --json` | `proxy` (`installed`, `running`), `settings` (see [Proxy and routes](#proxy-and-routes-from-lpod-4x)): whether lpod wrote the Caddyfile (`managed`; if not, the settings are read from it as far as they can be), `mode`, `email`, `domain`, `dns_provider`, `resolvers`, `image` (`null` for the mode's own), `http_port` and `https_port` (as published, or `null`), and whether a `dns_token` is there; `host` (`scope`, and `unprivileged_port_start` when rootless) |
| `lpod APP ondemand disable --json` | `{"ok": true}`. Takes the application off on-demand: removes what `enable` wrote, restarts it, and starts its workers. Fails when it isn't on demand |
| `lpod APP ondemand status --json` | `ondemand`: whether it's `enabled`, whether the socket is `listening`, whether the app is `awake` (its main unit runs), and the settings it was enabled with: `port`, `local_port`, `app_port`, `listen` (`null` for every address), `idle_timeout`, `workers`, `idle_check` (`container`, `user` and `command`, or `null`) and `schedule` (`container`, `at` and `environment`, or `null`). They're `null` (`workers` empty) when it's off |
| `lpod secret rm NAME [--json]` | `{"ok": true}` |
| `lpod APP remove --json [--volumes] [--images] [--secrets]` | `{"ok": true}`. Stops the application and removes its Quadlets: an application installed with `quadlet install` as a whole, and a Quadlet installed on its own by its file name. With the flags, also the volumes (its `.volume` Quadlets' and the ones its containers mount by name, with `Volume=` or `Mount=type=volume`), images and secrets no other application uses. What another application uses is read with its drop-ins, and as loosely as systemd might from every line of its files, since missing one would lose its data. A volume a container still uses stays, and so does anything whose name isn't a plain Podman name |
| `lpod containers --json` | `containers`: every container, managed by Quadlet or not, with its `state`, `health`, `exit_code`, `application`, `quadlet`, `unit`, `pod`, `ports`, CPU and memory use, `memory_limit` and `started_at`. `memory_limit` is the most memory a running container may use, in bytes: the lower of its own limit (`Memory=`) and its service's (`MemoryMax=` in `[Service]`, which `podman stats` doesn't see), read from its cgroups in `/sys/fs/cgroup`. It's `null` without a limit, and for a container that doesn't run. Podman reports the host's memory as the limit of a container without one, so a limit that isn't below the host's memory counts as none |
| `lpod containers --json --units` | `containers`, as without `--units`, plus a row for each `.container` Quadlet whose unit has no container, which is how Podman leaves a Quadlet's container once its unit stops: when it sleeps, is suspended, or its application is stopped. Such a row has `id: null`, the `name` the container would get (`ContainerName=`, with its drop-ins, or else `systemd-` and the Quadlet's name), its `image` (`Image=`, or the image of the `.build` or `.image` it names), the unit's `ActiveState` as its `state` (`inactive`, `failed`, `activating`, …, or `unknown` when systemd doesn't say), its `application`, `quadlet` and `unit`, and its `pod` when it has `Pod=` (that `.pod`'s `PodName=`, or else `systemd-` and its name). `ports` is empty, and `health`, `exit_code`, CPU and memory use, `memory_limit` and `started_at` are `null`. A unit whose container is still there, such as while it stops, has only Podman's row. One `systemctl show` reads every unit |
| `lpod container NAME inspect --json` | `container`: what `containers` prints, plus `created_at`, `memory_limit` (as in `containers`, or for a container that doesn't run, the `Memory=` Podman gave it), `restart_policy` (the Quadlet's `Restart=`, `no` when it has none), `restarts` (systemd's restarts of the unit), `user`, `auto_update`, `digest`, `health_check`, `mounts`, `networks`, `secrets` (where each is exposed, never its value) and `environment` (the Quadlet's `Environment=` lines, with its drop-ins; for a container outside Quadlet or in a `.kube`, its own variables without the usual ones such as `PATH`). `NAME` is the container's name, or its ID or the first 12 or more characters of it. Its `cpu` and `memory` are only sampled when it runs |
| `lpod container NAME logs --json [--lines N]` | `entries`, like `APP logs`: the last 200 by default, up to 99999. A container Quadlet runs is read from its unit's journal, and one outside Quadlet from `podman logs`, with stdout and stderr in the order it printed them, and a null `time` for a line without one |
| `lpod container NAME stats --json` | `stats`: `cpu` (%), `memory` and `memory_limit` (the lower of Podman's and its service's `MemoryMax=`, or without a limit the host's memory, as Podman reports it), `net_in`, `net_out` (null without a network), `block_in` and `block_out` (bytes since the container started), `pids` and `sampled_at`. A tool works out rates from two samples. A container that doesn't run is refused |
| `lpod container NAME exec [--quadlet] [--stdin] [--user USER] [--workdir DIR] --json -- COMMAND [ARG...]` | `exit_code`, `stdout` and `stderr` (the last 64 KiB of each) of the command, run with `podman exec` in the running container. With `--quadlet`, `NAME` is an installed container Quadlet, as `APP files` names it (`NAME.container`), and the command runs in its container, found by the unit Quadlet runs it with, so `ContainerName=` and `ServiceName=` count. It fails when the Quadlet's container isn't there or doesn't run. lpod succeeds when the command ran, whatever its exit code. With `--stdin`, the command reads lpod's input, so a tool can pass a password without it showing in the arguments; without it, the command reads nothing |
| `lpod containers prune --json` | `removed` (short container IDs) and `reclaimed` (`null`): removes every stopped container. Quadlet recreates its containers when their units start |
| `lpod pods --json` | `pods`: every pod with its `status` (`running`, `degraded`, `exited`, …), the `application`, `quadlet` and `unit` of its `.pod` or `.kube` Quadlet (or of its containers' Quadlets), its number of `containers` and how many are `running` (without the infra container), the `ports` its infra container publishes, its `networks` and `created_at` |
| `lpod pods --json --units` | `pods`, as without `--units`, plus a row for each `.pod` Quadlet whose unit has no pod, as Podman leaves it once its unit stops. Such a row has `id: null` and `created_at: null`, the `name` the pod would get (`PodName=`, with its drop-ins, or else `systemd-` and the Quadlet's name), the unit's `ActiveState` as its `status` (`inactive`, `failed`, …, or `unknown`), its `application`, `quadlet` and `unit`, the number of `.container` Quadlets with `Pod=` set to it as `containers`, `running: 0`, no `ports`, and as `networks` its `Network=` values, with a `.network` Quadlet as the network it creates. A unit whose pod is still there has only Podman's row. One `systemctl show` reads every unit |
| `lpod container NAME start\|stop\|restart --json` | `{"ok": true}`. Goes through the container's systemd unit when it has one, without waiting for it |
| `lpod images --json` | `images`: one per image, with `repository`, `tag`, `size`, `created_at`, the applications that use it (`used_by`), its number of `containers`, `dangling`, `auto_update`, and `update` when the last `auto-update --dry-run` found one for this image. It clears once a pull, an update or a restart moves the name or its containers to another image |
| `lpod image pull REF --json`, `lpod image rm ID --json` | `{"ok": true}`. `REF` is an image reference, such as `docker.io/library/valkey:9`. `rm` only takes an image ID (12 to 64 hex characters), and Podman refuses an image a container uses |
| `lpod images prune --json` | `removed` (short image IDs) and `reclaimed`: removes every image no container uses. `reclaimed` is the bytes of the images it removed, which can be more than the disk space freed, since images share layers |
| `lpod auto-update --dry-run --json` | `{"ok": true}`. Asks the registries which images have an update, for `images`, and keeps the ID of the image each container with an update runs |
| `lpod volumes --json` | `volumes`: named, NFS and anonymous volumes and bind mounts, with their `quadlet`, `driver`, `mountpoint`, `type`, `containers` and `applications`. A volume backed by a folder or device on the host (a `device` option without `type=nfs`, such as `Type=none`, `Options=bind` and `Device=` in a `.volume`) has the type `device`, and its `mountpoint` is that folder or device, as an NFS volume's is its share. `size` is always `null`: see `volumes sizes` |
| `lpod volumes sizes --json` | `sizes`: the disk space each named and anonymous volume uses, as `name` and `size` in bytes (`du`, through `podman unshare` for a rootless user, so files owned by its subordinate IDs count). It walks every file, so it can take a while on big volumes. Volumes backed by a folder, a device or an NFS share are left out. A volume `du` couldn't measure has `size: null` |
| `lpod volume rm NAME --json`, `lpod volumes prune --json` | `{"ok": true}`, or `removed` (the volumes' names, which for an anonymous volume is 64 characters) and `reclaimed` (`null`) for `prune` |
| `lpod volume export NAME --json [--stop]` | The volume's contents as a tar archive (`podman volume export`) on stdout, instead of JSON, so a tool can stream it into a file. Refuses `device` and NFS volumes, whose archive would be the whole folder or share. With `--stop`, the applications whose running containers use the volume stop first, for a consistent copy, and start again afterwards, also when the export fails or the reader goes away; a failed start fails the export |
| `lpod networks --json` | `networks` with their `quadlet`, `driver`, `subnet`, `gateway`, `dns`, `internal`, `ipv6`, number of `containers`, `applications` and whether they're the `default` |
| `lpod network rm NAME --json`, `lpod networks prune --json` | `{"ok": true}`, or `removed` and `reclaimed` (`null`) for `prune` |
| `lpod journal --json [--lines N] [--since TIME\|boot] [--priority N]` | `entries`, like `APP logs`, for every unit the installed Quadlets generate and `podman-auto-update.service` |
| `lpod events --json [--since DURATION] [--limit N]` | `events`, newest first: containers that started, stopped, died (with `exit_code`), restarted or were removed, and images that were pulled or removed, with the `application` of each container. `--since` takes `30m`, `24h` and the like (default `24h`), `--limit` up to 999 (default 50) |
| `lpod quadlet check --stdin --json` | `valid`, `errors` and the `units` the files generate, from the Quadlet generator's `-dryrun`, next to the installed Quadlets. A unit is the files' when its `SourcePath=` is one of them, and an error when it names one of them in quotes, so an installed Quadlet with a similar name never counts. `host_access` lists what the files reach on the host beyond their containers, as the files write it, so a tool such as Pods can show it before installing: each with its `file`, `key`, `value` and `kind`. The kinds are `bind` (a host folder or device that `Volume=`, `Mount=` with `type=bind` or `type=glob`, `Rootfs=` or a `.volume`'s `Device=` mounts), `device` (a container's `AddDevice=`, such as `/dev/dri` or a CDI device like `nvidia.com/gpu=all`, which gives it a GPU or other hardware of the host), `command` (a `[Service]` `Exec*=` line, which systemd runs on the host as the user), `podman_args` (`PodmanArgs=`, `GlobalArgs=` and `ContainersConfModule=`, which Quadlet passes on unchecked), and `kube` and `build` (a kube's `Yaml=` and a build's `File=` and `SetWorkingDirectory=`, whose paths lpod doesn't read). Every type of Quadlet is read, and so are the drop-ins among the files, each on its own under its own name, so a line another file resets still shows. lpod refuses none of them |
| `lpod quadlet install APP --stdin --json [--replace] [--start]` | `{"ok": true}`. Installs the files as the application `APP` with `podman quadlet install --application`. `--start` starts its units without waiting |
| | Both read `{"files": [{"name", "content"}]}` from stdin, up to 4 MiB, and write the files byte for byte. A name is a plain file name with a Quadlet's extension, or `.env`, `.yaml` or `.yml`, and comes once. `check` also takes the drop-ins of the Quadlets on stdin, as `quadlet fetch` names them (`NAME.TYPE.d/FILE.conf`, not `lpod-*.conf`), so pass it everything `fetch` returned. `install` refuses them: write those with `APP files write` |
| `lpod quadlet fetch URL --ref REF --json [--path DIR]` | `commit`, `manifest`, `manifest_path` and `files` (name and content) of a directory of a Git repository, without installing them. `files` holds the directory's regular files, and right after each Quadlet its drop-ins (`NAME.TYPE.d/FILE.conf`, the name `APP files` uses: `.conf` files directly in the `.d` folder, not `lpod-*.conf`), up to 50 files in all, drop-ins included. `manifest` is the text of the nearest `pods.yml` (up to 64 KiB, symlinks ignored): the one in `DIR`, or else in a directory above it up to the root, or `null`. `manifest_path` is the directory it was found in (`""` for the root, `null` without one), which its sources' paths are relative to. Each Quadlet has `effective`, its directives with the drop-ins among `files` merged in, as `APP files` has them, or `null` when it can't be parsed. Any other file, and a drop-in, has `null`. A `DIR` with a symlink anywhere in it is refused. Takes `https://`, `ssh://` and `git@` URLs |
| `lpod quadlet catalog URL --ref REF --json` | `commit` and `applications`: the `path` and `manifest` text of every directory at the root of a Git repository with a `pods.yml` (up to 200, 64 KiB each, symlinks ignored), so a tool such as Pods can offer each as an application |
| `lpod quadlet tags URL --json` | `tags`: the `name` and `commit` (short) of every tag of a Git repository, newest version first (up to 100), read with `git ls-remote` without cloning. An annotated tag gives the commit it points at. Tags `quadlet fetch --ref` would refuse are left out |
| `lpod quadlet head URL --ref BRANCH --json` | `branch` and its newest `commit` (in full), read with `git ls-remote` without cloning, or a `null` commit when the repository has no such branch, such as when `--ref` names a tag |
| `lpod quadlet changes URL --ref BRANCH --stdin --json` | `branch`, its newest `commit` (in full), and `paths`: for each directory read from stdin, `{"paths": [{"path", "since"}]}` (1 to 200, `path` like `fetch`'s `--path`, `""` for the root, and `since` a commit ID of 7 to 40 lowercase hex digits), its `path` and `since` as given, whether it `changed` since that commit, and its newest `commit` (in full). A change to the nearest `pods.yml` above the directory, the one `fetch` picks, counts too. A directory that's gone from the branch has `changed: true` and a `null` commit. A `since` that isn't in the branch's history, such as after a force-push, gives `changed: true`. Makes one clone of the branch, with its history but without its files' contents (a server that can't leave them out sends them), whatever the number of paths. A branch that isn't there is an error, unlike `head` |
| `lpod settings --json` | `settings`: the `auto_update` timer (`enabled`, its `OnCalendar` `schedule`, whether a failed update rolls back, `next_run` and `last_run`), `linger` (`null` as root), `quadlet_dir` and `protect`: the categories [`lpod.conf`](configuration.md#config-file) turns off, `[]` without it |
| `lpod settings set --json [--auto-update on\|off] [--schedule ONCALENDAR] [--rollback on\|off] [--linger on\|off]` | `{"ok": true}`. Changes only the settings given, after checking them all: a wrong one changes nothing. The schedule and rollback are drop-ins (`lpod-schedule.conf`, `lpod-rollback.conf`) for `podman-auto-update.timer` and `.service`, and a new schedule restarts the timer when it runs. `--linger` runs `loginctl enable-linger` or `disable-linger`, and does nothing as root |

An application is what `podman quadlet install --application` (or `lpod install`) grouped the Quadlets under. `APP` is its name, or the name of one of its Quadlets without the extension. Its main unit is its pod, or else its kube, or else the container with the shortest name. A Quadlet installed without an application is an application of its own.

On failure, the commands print the reason on stderr and exit with an error. Volume sizes are `null` in `volumes`, because working them out takes too long for a page load; `volumes sizes` works them out on its own.

`quadlet check` and `quadlet install` read `{"files": [{"name": ..., "content": ...}]}` on stdin. File names are plain Quadlet file names, so nothing is written outside the Quadlet directory. An application can be named like a listing, such as Pods' own `pods`: `lpod pods status --json` is the application's. The actions of an application or a container only run with `--json`.

The `tests/fixtures/contract-1` folder holds an example payload for each command.

## Troubleshooting

| Command       | Description                                                          |
| -------------- | ---------------------------------------------------------------------- |
| `lpod doctor [--json]` | Check the host for what the services need, and how to fix what's missing |

`lpod doctor` checks:

- that Podman 6.0 or newer runs, with the `podman quadlet` command;
- that the host uses cgroup v2, which Quadlet needs;
- which storage driver Podman uses, with a warning for `vfs`, which copies every image layer;
- that git is installed, for installing and updating from Git repositories;
- that curl or wget is installed, for `lpod self-update`;
- that the systemd manager is reachable;
- for rootless services:
  - linger;
  - that `XDG_RUNTIME_DIR` is a directory you own, and that the user's D-Bus runs there;
  - that the `memory` and `pids` cgroup controllers are delegated to your user, for limits and their stats;
  - your entries in `/etc/subuid` and `/etc/subgid`;
  - whether containers may publish ports 80 and 443 for the proxy (`net.ipv4.ip_unprivileged_port_start`);
- that podman auto-update didn't fail on its last run, since lpod sets up its timer (`settings set`);
- that no application's services have failed: the services of its Quadlets, and the on-demand and suspend units lpod writes for it. Other failed units, such as a desktop's, are listed without counting as a warning.

It changes nothing. It prints how to fix each problem, and the commands that need root are for you to run. It exits with an error when it finds something that stops the services from running, and succeeds on warnings.

`lpod doctor --json` prints the same checks as JSON, for installers and other tools to read. Each check has a stable `id`, a `status` (`ok`, `warn` or `fail`), a `message` and a `fix`, which is empty for passing checks. The exit code is the same:

```json
{
  "contract": 1,
  "lpod": "4.0.0",
  "failures": 0,
  "warnings": 1,
  "checks": [
    { "id": "podman", "status": "ok", "message": "Podman 6.1.3 with Quadlet", "fix": "" },
    { "id": "linger", "status": "warn", "message": "Linger is off, so services stop when you log out and don't start at boot", "fix": "loginctl enable-linger me" }
  ]
}
```

The ids are `podman`, `cgroups`, `storage`, `git`, `download`, `systemd`, `linger`, `runtime-dir`, `user-bus`, `cgroup-delegation`, `subids`, `ports`, `auto-update` and `failed-services`. Checks that don't apply, such as the rootless ones when running as root, are left out.

## Updating

| Command                      | Description                                                         |
| ----------------------------- | -------------------------------------------------------------------- |
| `lpod self-update [VERSION] [--json]`, also `self-upgrade` and `upgrade` | Upgrade `lpod` in place: to the latest release, or a given one (`v4.3.0`), such as a pre-release to try what isn't released yet (`v4.4.0-rc.1`). It fails when there's no such release, and refuses a branch. With `--json`, the installer's output goes to stderr and the new `lpod` prints its `version --json` |
| `lpod --version`             | Show the installed version                                          |

> **Warning:** `remove` and `uninstall` delete the Podman volumes owned by the services they remove. This cannot be undone.
