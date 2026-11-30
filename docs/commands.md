---
section: Usage
order: 2
---

# Commands reference

This page lists every command `lpod` provides, grouped by what they do.

## Lifecycle

| Command             | Description                                       |
| -------------------- | -------------------------------------------------- |
| `lpod app up`      | Start the service                                 |
| `lpod app down`    | Stop the service                                  |
| `lpod app restart` | Restart the service                               |
| `lpod app status`  | Show the service's status                         |
| `lpod app secrets` | Prompt for and set the service's Quadlet secrets  |

## Artisan, PHP & Composer

| Command                     | Description                                 |
| ----------------------------- | --------------------------------------------- |
| `lpod app artisan ...`      | Run an Artisan command (`art`/`a`)          |
| `lpod app php ...`           | Run PHP                                      |
| `lpod app composer ...`      | Run Composer                                 |
| `lpod app debug ARTISAN...` | Run an Artisan command with Xdebug enabled  |
| `lpod app xdebug on [MODE]` | Turn Xdebug on for web requests and workers (default mode `debug`) |
| `lpod app xdebug off`        | Turn Xdebug off again                        |
| `lpod app xdebug status`     | Show whether Xdebug is on                    |
| `lpod app tinker`             | Start a Tinker session                       |

### Xdebug

`lpod app debug` runs one Artisan command with `XDEBUG_MODE=debug` (or your `XDEBUG_MODE`) and `XDEBUG_TRIGGER=1`.

For web requests, `lpod app xdebug on` writes a Quadlet drop-in, `~/.config/containers/systemd/app.container.d/lpod-xdebug.conf` (`/etc/containers/systemd/` as root), that sets `XDEBUG_MODE`. It then restarts the service if it's running. Pass a mode such as `debug,profile` to use another one. `lpod app xdebug off` removes the drop-in and restarts the service again.

With `xdebug.start_with_request=trigger`, a session only starts for requests that carry `XDEBUG_TRIGGER` or `XDEBUG_SESSION`, e.g. from a browser extension. The image needs the Xdebug extension; `lpod` warns when it's missing.

## Node, npm, pnpm, Yarn & Bun

| Command            | Description |
| -------------------- | ----------- |
| `lpod app node ...` | Run Node    |
| `lpod app npm ...`  | Run npm     |
| `lpod app npx ...`  | Run npx     |
| `lpod app pnpm ...` | Run pnpm    |
| `lpod app pnpx ...` | Run pnpx    |
| `lpod app yarn ...` | Run Yarn    |
| `lpod app bun ...`  | Run Bun     |
| `lpod app bunx ...` | Run bunx    |

## Testing

| Command                | Description                            |
| ------------------------ | ----------------------------------------- |
| `lpod app test`        | `php artisan test`                     |
| `lpod app phpunit ...` | Run PHPUnit                            |
| `lpod app pest ...`    | Run Pest                               |
| `lpod app pint ...`    | Run Pint                               |
| `lpod app dusk`        | Run Dusk tests (requires `laravel/dusk`) |
| `lpod app dusk:fails`  | Re-run previously failed Dusk tests    |

## Container CLI & binaries

| Command                | Description                                       |
| ------------------------- | ---------------------------------------------------- |
| `lpod app shell`      | Shell into the container (alias `bash`)             |
| `lpod app root-shell` | Root shell into the container (alias `root-bash`)   |
| `lpod app bin TOOL`   | Run `./vendor/bin/TOOL`                             |
| `lpod app run CMD`    | Run an arbitrary command in the container           |

## Other

| Command                            | Description                                                      |
| ------------------------------------- | -------------------------------------------------------------------- |
| `lpod app open`                    | Open the app URL in the browser                                  |
| `lpod app artisan podman:publish`  | Publish the Podman container runtime files                       |
| `lpod proxy export-cert [PATH]`    | Export the proxy's local CA certificate (default `~/proxy.crt`)  |

## Quadlet management

| Command                                | Description                                                  |
| ----------------------------------------- | ---------------------------------------------------------------- |
| `lpod install PATH`                    | Install Quadlet files (`podman quadlet install`)             |
| `lpod remove NAME`                     | Remove an installed Quadlet                                  |
| `lpod uninstall APPLICATION`           | Remove an application and all of its Quadlets                |
| `lpod list`                            | List installed Quadlets                                      |
| `lpod print NAME`                      | Print the generated systemd unit                              |
| `lpod reload`                          | Reload the systemd manager configuration (`daemon-reload`)    |

Every Quadlet management command except `reload` accepts the same extra flags as `podman quadlet` itself — things like `--replace`, `--application`, `--force`, or `--ignore`. The `secrets` command (see [Lifecycle](#lifecycle) above) also forwards extra flags, but to `podman secret create` instead.

`lpod app secrets` is built into `lpod` — you don't need a separate script. It reads the `Secret=` lines from an installed unit (`podman quadlet print SERVICE.container`) and asks you for each one:

| Secret type | What it asks for |
| --- | --- |
| `env` | A masked value, entered directly |
| `mount` (default) | A file path (defaults to `.env`); `lpod` stores that file's contents |

If the same secret name is used more than once, `lpod` only asks for it once.

For an `env` secret, leaving the value blank (just pressing Enter) skips it and keeps its current value untouched. This makes it easy to update a single secret with `lpod app secrets --replace` without having to re-enter every other one.

## Proxy

The Pods proxy is an application of its own, `pods-proxy`, installed with `lpod quadlet install pods-proxy --stdin --json` from Pods' `containers/proxy` and removed with `lpod pods-proxy remove --json`. `lpod proxy settings set` picks how it gets certificates, its ports and its image:

| `mode` | Global options | Routes are written as |
| --- | --- | --- |
| `letsencrypt` | `email`, when given | a site per hostname, with a certificate from Let's Encrypt |
| `local` | `local_certs` | a site per hostname, with a certificate from Caddy's local CA (see `proxy certificate`) |
| `wildcard` | `email`, `acme_dns PROVIDER {env.TOKEN}` | handlers inside one `*.DOMAIN` site, with one certificate through a DNS challenge, which `abort`s unknown names |
| `http` | `auto_https off` | a site per hostname over `http://`, for another proxy in front that handles HTTPS |

```bash
echo '{"mode": "wildcard", "email": "you@example.com", "domain": "home.example.com",
    "dns_provider": "cloudflare", "dns_token": "...", "resolvers": "1.1.1.1",
    "http_port": 80, "https_port": 443}' | lpod proxy settings set --stdin --json
```

- It writes `~/.config/pods-proxy/Caddyfile`, with the settings on its `# lpod-proxy:` line. Saving again replaces it, so add your own sites in `sites/*.Caddyfile`, which every mode imports. A Caddyfile lpod didn't write is kept next to it as `Caddyfile.TIMESTAMP.backup` first.
- Only the `http` mode trusts `X-Forwarded-*` headers, and only from private addresses, since another proxy is in front there. The others replace them with what Caddy sees, as a client could send anything. A Caddyfile from an older lpod changes when the settings are saved again.
- The Caddyfile's admin API listens on `unix//config/admin.sock` instead of port 2019, and lpod reloads Caddy through it.
- `pods-proxy.container.d/lpod-proxy.conf` publishes `http_port` (default 80) and `https_port` (default 443, also over UDP for HTTP/3; not in `http` mode), and sets the `image`. A drop-in that only publishes ports, such as `install.sh`'s `install.conf` or a `ports.conf`, is removed; one that also sets other things is refused, so ports aren't published twice. Rootless Podman can't publish ports below `net.ipv4.ip_unprivileged_port_start`, which `proxy settings` reports.
- The `wildcard` mode needs Caddy with the DNS provider's plugin, so its image is `ghcr.io/foxws/pods-proxy:main` unless `image` says otherwise; the other modes keep the Quadlet's `caddy:2`. `cloudflare` is the only `dns_provider` so far.
- `dns_token` is kept as the Podman secret `pods-proxy-dns-token` and passed as `CLOUDFLARE_API_TOKEN`. Leave it out to keep the stored one. A drop-in of your own that already passes `CLOUDFLARE_API_TOKEN` keeps doing so, and a new token is then refused.
- Every application's routes are written again for the new layout, then systemd is reloaded and the proxy restarted.

## Routes

The Pods proxy (`pods-proxy`, a Caddy Quadlet; see Pods' README) sends hostnames to the containers of the applications on the host. lpod keeps each application's routes and writes what the proxy needs. How it writes them depends on the proxy's Caddyfile (`~/.config/pods-proxy/Caddyfile`):

| Layout | When | Routes file |
| --- | --- | --- |
| `sites` | The default | `sites/APP.Caddyfile`: a site per route, `{$PROXY_SCHEME:https}://HOST`, each getting its own certificate |
| `handlers` | The Caddyfile has `import sites/*.caddy` inside a wildcard site (`*.home.example.com { … }`), with one certificate through a DNS challenge | `sites/APP.caddy`: a matcher and a `handle` per route, inside that site |

```caddy
# sites/hello.caddy in the handlers layout
@hello host hello.home.example.com hello-ws.home.example.com
handle @hello {
	reverse_proxy host.containers.internal:8000 {
		stream_close_delay 5m
	}
}
```

The routes file's `# lpod-routes:` line holds the routes as given. `pods-proxy.container.d/lpod-routes-APP.conf` has a `Network=` for each `.network` Quadlet of the application, so the proxy reaches its containers by name.

```bash
echo '{"routes": [
    {"role": "app", "host": "hello.home.arpa", "upstream": "systemd-hello:8000"},
    {"role": "ws", "host": "hello-ws.home.arpa", "upstream": "systemd-hello-reverb:6001", "via": "main"},
    {"role": "mail", "host": "hello-mail.home.arpa", "upstream": "systemd-hello-mailpit:8025"}
]}' | lpod hello routes set --stdin --json
```

- A `role` names the route (`app`, `ws`), a `host` is a hostname, and an `upstream` is a container and port. Hosts and roles are unique, and hosts are kept in lowercase. In the `handlers` layout, a host must be one label under the wildcard domain (`hello-ws.home.example.com`, not `ws.hello.home.example.com`), since that's all the certificate covers.
- The first route is the main one unless another says `"main": true`. While the application is on demand, its main route goes to its socket (`host.containers.internal:PORT`), so a request wakes it. `ondemand enable` and `disable` rewrite it. The socket must listen on an address the proxy container reaches: with `--listen` on a loopback address (`127.0.0.1`, `::1`), the main route goes to its container instead, so it works while the app is awake and gets a 502 while it sleeps.
- A route with `"via": "main"` goes where the main route goes, and shares its site or matcher, for applications that route their own hostnames (such as a Laravel application whose own Caddy forwards to Reverb). Such routes wake a sleeping application too. The others go to their containers, and get a 502 while the application sleeps.
- Every `reverse_proxy` keeps WebSocket connections open for 5 minutes after a reload (`stream_close_delay 5m`), since lpod reloads Caddy whenever routes change.
- When the networks the proxy joins change, lpod reloads systemd and restarts the proxy. Otherwise it reloads Caddy (`caddy reload` in `systemd-pods-proxy`, through the admin socket when the Caddyfile says `admin unix//…`), which keeps open connections up. A proxy that isn't running picks the routes up when it starts.
- `PROXY_SCHEME` is `https` unless the proxy's environment says otherwise, such as `http` behind another proxy that handles HTTPS. The `handlers` layout uses the wildcard site's scheme.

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
| `name` | | Names the timer: `APP-NAME.timer`. Lowercase letters, digits, `-` and `_`. `idle` is taken by [on-demand](#on-demand) |
| `container` | `Unit=` | A container Quadlet of the application, without `.container`. Each container has at most one timer |
| `on_calendar` | `OnCalendar=` | A calendar event (`hourly`, `*-*-* 02:00`, see systemd.time(7)), or a list of them |
| `persistent` | `Persistent=` | Run once at boot when the host was off at a due time |
| `randomized_delay_sec` | `RandomizedDelaySec=` | Wait up to this long after the due time, so hosts don't all start at once |
| `timeout_start_sec` | `TimeoutStartSec=` | How long the container may take, in a `lpod-timer.conf` drop-in for it, such as `10min`, or `infinity` for a oneshot job that can take hours |

The container should run once and exit: `Type=oneshot` in its `[Service]`, no `[Install]` section (so it doesn't also start at boot), and `HealthCmd=none`. It starts the services it `Requires=`, so a timer also wakes an application that's [on demand](#on-demand) and asleep, which sleeps again after its idle timeout.

Setting the timers replaces the ones the application had, and an empty list removes them. The settings are kept on each timer's `# lpod-timer:` line, so don't edit it by hand: run `set` again instead. `lpod APP timers run NAME` starts the container now, without waiting for it, and `lpod APP remove` removes the timers with the application.

## On-demand

`lpod APP ondemand enable` lets a systemd socket start an application on its first request, and lets the application and the services it needs sleep when nobody uses it. The application only names its units; lpod writes the rest:

| File | Role |
| --- | --- |
| `APP-ondemand.socket` | Listens on `--port` (on the `--listen` address only, when given), and starts the proxy on the first connection |
| `APP-ondemand.service` | `systemd-socket-proxyd`: starts the app and the `--worker` services (without waiting for them), forwards to `127.0.0.1` on `--port` + 10000, and exits after `--idle-timeout` without connections |
| `lpod-ondemand.conf` for the main unit | Publishes the app's `--app-port` only on `127.0.0.1` on `--port` + 10000, stops it from starting at boot, and lets it stop once the proxy is gone (`StopWhenUnneeded=yes`) |
| `APP-idle.service`, `APP-idle.timer` | With `--worker`: every minute, once the app is asleep, the scheduler isn't running and the `--idle-command` succeeds, stops the workers, so the services they need can sleep too |
| `SCHEDULE.timer`, `lpod-ondemand.conf` for the scheduler | With `--schedule`: turns the scheduler container into a oneshot that only runs at the `--schedule-at` minutes |

Starting the main unit on its own doesn't work once it has `StopWhenUnneeded=yes`: nothing needs it, so systemd stops it again. `lpod APP up` therefore starts `APP-ondemand.service` instead, the same way a request does, and the app sleeps again after `--idle-timeout` without connections. `restart` and `redeploy` do the same while the app sleeps, and restart it (and the proxy with it) while it's awake. `lpod APP down` stops it, and the next request wakes it.

```bash
lpod hello ondemand enable --json \
    --port 8000 --app-port 8000 \
    --worker hello-horizon \
    --idle-container hello-horizon --idle-user docker \
    --idle-command "php -d variables_order=EGPCS /app/artisan app:idle" \
    --schedule hello-schedule --schedule-at "*:00" --schedule-at 02:00 \
    --schedule-env "APP_COMMAND=php -d variables_order=EGPCS /app/artisan schedule:run"
```

| Option | Description |
| --- | --- |
| `--port PORT` | The port the socket listens on, on every address unless `--listen` says otherwise (up to 55535). A proxy sends the app's hostname here. The app gets this port + 10000 on `127.0.0.1`, where the proxy forwards to |
| `--app-port PORT` | The port the app listens on inside its container |
| `--listen ADDRESS` | The IP address the socket listens on, such as `127.0.0.1` to keep the app on this machine only, like `cockpit.socket` |
| `--idle-timeout SPAN` | How long the proxy waits without connections before the app stops (default `10min`) |
| `--worker NAME` | A container Quadlet of the app that keeps running after the app stops, such as a queue worker. Repeat it for more. The idle check stops them, and the next wake (a request or `lpod APP up`) starts them again |
| `--idle-container NAME`, `--idle-command CMD` | The command the idle check runs in that container with `podman exec`. It succeeds when there's no work left. The command is split on whitespace, without quotes |
| `--idle-user USER` | The user `podman exec` runs the idle command as |
| `--schedule NAME` | The scheduler's container Quadlet |
| `--schedule-at TIME` | A minute the scheduler runs in, as `*:MM` (every hour) or `HH:MM` (every day), in UTC. Repeat it for more. Each one also gets a wake-up 30 seconds before it, which starts the services the scheduler needs; the scheduler then waits for the due minute |
| `--schedule-env KEY=VALUE` | An `Environment=` line for the scheduler, such as the command that runs the due tasks once. Repeat it for more. Values can't contain `$` |

The app's container (or pod) is its main unit, as in the [JSON contract](#json-contract). The scheduler also gets the main unit's `Requires=`, with `After=`, since it now runs while the app sleeps. Enabling stops every unit of the application, so the app starts on the next request with the new port. Enabling again replaces what the last enable wrote. `lpod APP ondemand disable` removes it all and starts the app again, which then also starts at boot.

The idle check needs the app's Quadlets to be installed as an application (`podman quadlet install --application`), so its units are known by name. The settings are kept on the `# lpod-ondemand:` line of the socket, so don't edit it by hand: run `enable` again instead.

## Suspend

`lpod APP suspend enable` pauses an application's background containers, such as a queue worker, Horizon or Vite, when nobody has visited it for a while and there's no work left, and starts them again on the next visit. The application itself keeps running, so a visit never waits for it. It's only in lpod in Go, and replaces [on-demand](#on-demand): `enable` takes an application that's on demand off it first (its socket, idle check, scheduler timer and `lpod-ondemand.conf` drop-ins), restarts it with its own ports and starts the workers the idle check stopped, so it runs all the time, with its background containers pausing instead.

```bash
echo '{"containers": ["hello-horizon", "hello-vite"], "after": "15min",
       "idle_command": {"container": "hello-horizon", "command": "php artisan podman:idle"},
       "visits": "/home/blue/.local/state/pods/visits/hello.log"}' \
    | lpod hello suspend enable --stdin --json
```

| Key | Description |
| --- | --- |
| `containers` | The container Quadlets that pause, without `.container`: 1 to 20 of the application's own, never its main one, nor one that a unit of the application that keeps running needs (`Requires=`, `Requisite=`, `BindsTo=`, `PartOf=` or `StopPropagatedFrom=`, directly or through another of its containers), since systemd would stop that unit with it. Those are the main unit and every container not in `containers`: in a pod, whose service needs none of its containers, the server still needs its database. Before it pauses anything, suspend checks this again, and keeps them all running when one is needed now |
| `after` | How long it's quiet before they pause: a time span such as `15min` or `1h 30min`, from `1min` to `30d`. Quiet starts at the last visit, or when the main unit started, whichever is later |
| `idle_command` | Optional: a `command` that runs with `sh -c` in one of the application's running `container`s, and exits with 0 when there's no work left. Anything else keeps the containers running, and the first line it prints is the reason `status` gives. A container that doesn't run has no work |
| `visits` | The absolute path of a file the proxy writes a line to on each visit, such as an access log. Its modification time is the last visit |

lpod writes these units:

| File | Role |
| --- | --- |
| `APP-suspend.timer` | Every minute, starts `APP-suspend.service`. Its `# lpod-suspend:` line keeps the settings, so don't edit it by hand: run `enable` again instead |
| `APP-suspend.service` | Runs `lpod APP suspend tick --json`, which pauses the containers once it's quiet, by stopping their units |
| `APP-suspend.path`, `APP-suspend-wake.service` | Only while something is paused: a change to `visits` runs `lpod APP suspend wake --json`, which starts what was paused, and stops watching |

Suspend only starts what it paused itself: not a container the user stopped, nor anything while the main unit doesn't run. It forgets what it paused when the main unit restarts (its `InvocationID` changes), and starts those containers again. `lpod APP down` forgets it too, so a visit doesn't start what the user stopped. What it paused is kept in `~/.local/state/lpod/suspend/APP.json` (`/var/lib/lpod/suspend` as root), readable by the user only. When a pause stops the main unit or another container that ran before it anyway, through a dependency the check doesn't see, suspend starts the containers it paused and what stopped again right away, and doesn't pause with these settings again: its `last` decision says so, until `enable` runs again. `enable` again starts what was paused, then replaces the settings. `lpod APP suspend disable` starts what was paused and removes the units, and `lpod APP remove` removes them with the application.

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

Tools such as Pods manage a host by running these commands over SSH. With `--json`, each one prints a single JSON object with a `contract` key, the version of the shapes below. A tool refuses a contract it doesn't know, and a breaking change to any of them bumps it. They need [jq](https://jqlang.org).

| Command | Prints |
| --- | --- |
| `lpod version --json` | `contract`, `lpod`, `podman`, `systemd`, `scope` (`rootless` or `rootful`), `user`, `hostname`, `home` (the user's home directory, `""` when it can't be read) and `unprivileged_port_start` (the lowest port rootless containers may publish, `net.ipv4.ip_unprivileged_port_start`, or `null` when rootful or when it can't be read) |
| `lpod apps [--json]` | `applications`: each installed application with its main unit, `kind`, `status`, `result`, `since`, `image`, `ports`, `memory`, `auto_update`, its `io.foxws.pods.*` labels, and the last `error` of a failed one |
| `lpod host [--json]` | `cpu` (with the `load` averages), `memory` (with swap), `disk` (of Podman's graph root, or of the home directory when Podman doesn't say), `containers`, `auto_update` (the next `podman-auto-update.timer` run), `system` (`os`, `kernel`, `booted_at`, `storage_driver`, `network_backend`, `quadlet_dir` and `linger`, which is `null` as root) and the number of `active` and `failed` Quadlet `units` |
| `lpod secrets [--json]` | `secrets`, by name, with their `driver`, `updated_at` and the applications whose `.container` Quadlets use them in `Secret=` (`used_by`), and the `missing` ones that Quadlets use but don't exist. Never a secret's value |
| `lpod secret create NAME --stdin [--driver file\|pass\|shell] [--replace] [--json]` | `{"ok": true}`. The value comes from stdin only, never the command line |
| `lpod APP status --json` | `application`: what `apps` prints, plus its `path`, `volumes`, `secrets` and containers (`items`) with their CPU and memory use |
| `lpod APP files --json` | `files`: the application's Quadlets, each followed by its drop-ins from the directory next to it (`NAME.container.d/FILE.conf`), with their `name`, `path` and `content` |
| `lpod APP files remove NAME... --json` | `removed`: the names it removed. Each `NAME` is a file as `APP files` names it: a Quadlet, whose unit stops, or a drop-in next to one (`NAME.container.d/FILE.conf`). A Quadlet of an application installed with `podman quadlet install --application` stops and is removed on its own, as `podman quadlet rm` would refuse it, or remove the whole application; one installed on its own goes through `podman quadlet rm --force`. Every name must be a file of the application, or nothing is removed. lpod's own drop-ins (`lpod-*.conf`) are refused. systemd is reloaded once afterwards |
| `lpod APP files write NAME --stdin --json` | `file`: the drop-in it wrote, with its `name`, `path` and `content`. `NAME` is a drop-in as `APP files` names it (`NAME.container.d/FILE.conf`), next to one of the application's Quadlets, and the content (up to 256 KiB) comes from stdin. It replaces the file when it exists, and creates the drop-in directory when it doesn't. lpod's own drop-ins (`lpod-*.conf`) and symlinks are refused. systemd is reloaded afterwards; running units pick it up when they restart |
| `lpod APP mount read PATH [--container NAME] --json` | `file`: the file at `PATH` inside the container, with its `path`, where it is on the `host` and its `content`, or `null` when there's none. See [Mounts](#mounts). Only in lpod in Go |
| `lpod APP mount write PATH --stdin [--container NAME] --json` | `file`: the `path` and `host` of the file it wrote from stdin, up to 1 MiB |
| `lpod APP mount rename FROM TO [--container NAME] --json` | `{"ok": true}`. Moves a file within one mount, replacing what's at `TO` |
| `lpod APP mount remove PATH... [--container NAME] --json` | `removed`: the paths it removed, as they were given. One that's gone already is skipped |
| `lpod APP logs --json [--lines N] [--since TIME\|boot]` | `entries`: the journal of the application's containers, pods and kubes, as `time`, `unit`, `priority` and `message`. `--lines` is the last 100 by default, up to 99999, and `--since` takes what journalctl does, such as `2026-11-18` or `-1h` |
| `lpod APP up\|down\|restart --json [--no-block]` | `{"ok": true}`. `up` and `restart` act on the main unit, `down` stops every unit of the application. An on-demand application that sleeps is woken instead (see [On-demand](#on-demand)). With `--no-block`, it returns without waiting for systemd. An option the action doesn't take is refused |
| `lpod APP reload --json [--no-block]` | `{"ok": true}`. Reloads the application's main unit (`systemctl reload`), which runs what its Quadlet's `ReloadCmd=` or `ReloadSignal=` says, such as `caddy reload` for a proxy. A unit without one, or that isn't running, fails with systemd's message. With `--no-block`, it returns without waiting for systemd. Only in lpod in Go |
| `lpod APP down --force --json` | `{"ok": true}`. Stops every unit of the application right away: it queues the stop (so `Restart=` doesn't start them again), kills their processes with SIGKILL, waits up to 10 seconds for them to go down, then clears their failed state and start limit with `reset-failed`. For an application stuck starting, in a restart loop or slow to shut down |
| `lpod APP redeploy --json [--no-block]` | `{"ok": true}`. Pulls every image the application's containers use, except ones built on the host (`localhost/...`) and ones a container was created from by ID, then restarts its main unit, or wakes it when it's on demand and asleep. It stops at the first pull that fails, before restarting anything. With `--no-block`, a transient unit, `lpod-redeploy-APP` (with `APP` escaped as `systemd-escape` does), runs lpod itself to do the work, and logs to the journal |
| `lpod APP secret add NAME --type env\|mount --target TARGET --json` | `{"ok": true}`. Writes the drop-in `lpod-secret-NAME.conf` for the application's main container, next to its Quadlet |
| `lpod APP ondemand enable --json --port PORT --app-port PORT [...]` | `{"ok": true}`. Lets a socket start the application on its first request, and its units sleep when idle. See [On-demand](#on-demand) for the options |
| `lpod APP suspend enable --stdin --json` | `{"ok": true}`. Pauses the application's background containers while it's quiet, with `{"containers", "after", "idle_command", "visits"}` on stdin. See [Suspend](#suspend). Only in lpod in Go |
| `lpod APP suspend disable --json` | `{"ok": true}`. Starts what suspend paused, and removes its units and state |
| `lpod APP suspend status --json` | `suspend`: whether it's `enabled`, the settings it was enabled with (`containers`, `after`, `idle_command` with its `container` and `command` or `null`, and `visits`), the containers it `paused` and `paused_at`, and its `last` decision: the `action` (`keep`, `pause` or `wake`), the `containers` it paused or woke, the `reason` and `at` when. The settings are `null` (`containers` empty) when it's off |
| `lpod APP routes --json` | `routes`: the application's routes (see [Routes](#routes)), each with its `role`, `host`, `upstream`, whether it's the `main` one, and its `target`: the upstream, or the on-demand socket for the main route of an on-demand application |
| `lpod APP routes set --stdin --json` | `{"ok": true}`. Replaces the application's routes with `{"routes": [{"role", "host", "upstream", "main", "via"}]}` on stdin, and applies them. An empty list removes them |
| `lpod APP routes remove --json` | `{"ok": true}`. Removes the application's routes |
| `lpod APP timers --json` | `timers`: the application's timers (see [Timers](#timers)), each with its `name`, `unit` (`APP-NAME.timer`), `container`, `service`, the settings it was set with (`on_calendar` as a list, `persistent`, `randomized_delay_sec`, `timeout_start_sec`, `null` when not given), whether it's `enabled`, whether its container is `running`, its `next_run` and `last_run`, and the `last_result` of the container's service (`success`, `exit-code`, …, or `null` before the first run and while it runs) |
| `lpod APP timers set --stdin --json` | `{"ok": true}`. Replaces the application's timers with `{"timers": [{"name", "container", "on_calendar", "persistent", "randomized_delay_sec", "timeout_start_sec"}]}` on stdin, and enables them. An empty list removes them |
| `lpod APP timers remove --json` | `{"ok": true}`. Removes the application's timers |
| `lpod APP timers run NAME --json` | `{"ok": true}`. Starts the container of the timer `NAME` now, without waiting for it |
| `lpod proxy routes --json` | `proxy` (`installed`, `running`, the `layout` of its Caddyfile, `sites` or `handlers`, and the wildcard `domain` in the `handlers` layout) and `routes`: every application's routes, each with its `application` |
| `lpod proxy settings --json` | `proxy` (`installed`, `running`), `settings` (see [Proxy](#proxy)): whether lpod wrote the Caddyfile (`managed`; if not, the settings are read from it as far as they can be), `mode`, `email`, `domain`, `dns_provider`, `resolvers`, `image` (`null` for the mode's own), `http_port` and `https_port` (as published, or `null`), and whether a `dns_token` is there; `host` (`scope`, and `unprivileged_port_start` when rootless) |
| `lpod proxy settings set --stdin --json` | `{"ok": true, "backup": PATH}`, where `backup` is the hand-written Caddyfile it replaced, or `null`. Takes the settings on stdin |
| `lpod proxy certificate --json` | `certificate`: the PEM of the proxy's local CA root (or `null` until Caddy has made one, or while the proxy isn't running), with its SHA-256 `fingerprint` and when it `expires` (`null` without openssl on the host) |
| `lpod APP ondemand disable --json` | `{"ok": true}`. Removes what `enable` wrote, and starts the application again |
| `lpod APP ondemand status --json` | `ondemand`: whether it's `enabled`, whether the socket is `listening`, whether the app is `awake` (its main unit runs), and the settings it was enabled with: `port`, `local_port`, `app_port`, `listen` (`null` for every address), `idle_timeout`, `workers`, `idle_check` (`container`, `user` and `command`, or `null`) and `schedule` (`container`, `at` and `environment`, or `null`). They're `null` (`workers` empty) when it's off |
| `lpod secret rm NAME [--json]` | `{"ok": true}` |
| `lpod APP remove --json [--volumes] [--images] [--secrets]` | `{"ok": true}`. Stops the application and removes its Quadlets: an application installed with `quadlet install` as a whole, and a Quadlet installed on its own by its file name. With the flags, also the volumes (its `.volume` Quadlets' and the ones its containers mount by name, with `Volume=` or `Mount=type=volume`), images and secrets no other application uses. What another application uses is read with its drop-ins, and as loosely as systemd might from every line of its files, since missing one would lose its data. A volume a container still uses stays, and so does anything whose name isn't a plain Podman name |
| `lpod containers --json` | `containers`: every container, managed by Quadlet or not, with its `state`, `health`, `exit_code`, `application`, `quadlet`, `unit`, `pod`, `ports`, CPU and memory use and `started_at` |
| `lpod container NAME inspect --json` | `container`: what `containers` prints, plus `created_at`, `memory_limit`, `restart_policy` (the Quadlet's `Restart=`, `no` when it has none), `restarts` (systemd's restarts of the unit), `user`, `auto_update`, `digest`, `health_check`, `mounts`, `networks`, `secrets` (where each is exposed, never its value) and `environment` (the Quadlet's `Environment=` lines, with its drop-ins; for a container outside Quadlet or in a `.kube`, its own variables without the usual ones such as `PATH`). `NAME` is the container's name, or its ID or the first 12 or more characters of it. Its `cpu` and `memory` are only sampled when it runs |
| `lpod container NAME logs --json [--lines N]` | `entries`, like `APP logs`: the last 200 by default, up to 99999. A container Quadlet runs is read from its unit's journal, and one outside Quadlet from `podman logs`, with stdout and stderr in the order it printed them, and a null `time` for a line without one |
| `lpod container NAME stats --json` | `stats`: `cpu` (%), `memory` and `memory_limit`, `net_in`, `net_out` (null without a network), `block_in` and `block_out` (bytes since the container started), `pids` and `sampled_at`. A tool works out rates from two samples. A container that doesn't run is refused |
| `lpod container NAME exec [--stdin] [--user USER] [--workdir DIR] --json -- COMMAND [ARG...]` | `exit_code`, `stdout` and `stderr` (the last 64 KiB of each) of the command, run with `podman exec` in the running container. lpod succeeds when the command ran, whatever its exit code. With `--stdin`, the command reads lpod's input, so a tool can pass a password without it showing in the arguments; without it, the command reads nothing |
| `lpod containers prune --json` | `removed` (short container IDs) and `reclaimed` (`null`): removes every stopped container. Quadlet recreates its containers when their units start |
| `lpod pods --json` | `pods`: every pod with its `status` (`running`, `degraded`, `exited`, …), the `application`, `quadlet` and `unit` of its `.pod` or `.kube` Quadlet (or of its containers' Quadlets), its number of `containers` and how many are `running` (without the infra container), the `ports` its infra container publishes, its `networks` and `created_at` |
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
| `lpod quadlet check --stdin --json` | `valid`, `errors` and the `units` the files generate, from the Quadlet generator's `-dryrun`, next to the installed Quadlets. A unit is the files' when its `SourcePath=` is one of them, and an error when it names one of them in quotes, so an installed Quadlet with a similar name never counts |
| `lpod quadlet install APP --stdin --json [--replace] [--start]` | `{"ok": true}`. Installs the files as the application `APP` with `podman quadlet install --application`. `--start` starts its units without waiting |
| | Both read `{"files": [{"name", "content"}]}` from stdin, up to 4 MiB, and write the files byte for byte. A name is a plain file name with a Quadlet's extension, or `.env`, `.yaml` or `.yml`, and comes once |
| `lpod quadlet fetch URL --ref REF --json [--path DIR]` | `commit`, `manifest`, `manifest_path` and `files` (name and content) of a directory of a Git repository, without installing them. `manifest` is the text of the nearest `pods.yml` (up to 64 KiB, symlinks ignored): the one in `DIR`, or else in a directory above it up to the root, or `null`. `manifest_path` is the directory it was found in (`""` for the root, `null` without one), which its sources' paths are relative to. A `DIR` with a symlink anywhere in it is refused. Takes `https://`, `ssh://` and `git@` URLs |
| `lpod quadlet catalog URL --ref REF --json` | `commit` and `applications`: the `path` and `manifest` text of every directory at the root of a Git repository with a `pods.yml` (up to 200, 64 KiB each, symlinks ignored), so a tool such as Pods can offer each as an application |
| `lpod quadlet tags URL --json` | `tags`: the `name` and `commit` (short) of every tag of a Git repository, newest version first (up to 100), read with `git ls-remote` without cloning. An annotated tag gives the commit it points at. Tags `quadlet fetch --ref` would refuse are left out |
| `lpod quadlet head URL --ref BRANCH --json` | `branch` and its newest `commit` (in full), read with `git ls-remote` without cloning, or a `null` commit when the repository has no such branch, such as when `--ref` names a tag |
| `lpod settings --json` | `settings`: the `auto_update` timer (`enabled`, its `OnCalendar` `schedule`, whether a failed update rolls back, `next_run` and `last_run`), `linger` (`null` as root) and `quadlet_dir` |
| `lpod settings set --json [--auto-update on\|off] [--schedule ONCALENDAR] [--rollback on\|off] [--linger on\|off]` | `{"ok": true}`. Changes only the settings given, after checking them all: a wrong one changes nothing. The schedule and rollback are drop-ins (`lpod-schedule.conf`, `lpod-rollback.conf`) for `podman-auto-update.timer` and `.service`, and a new schedule restarts the timer when it runs. `--linger` runs `loginctl enable-linger` or `disable-linger`, and does nothing as root |

An application is what `podman quadlet install --application` (or `lpod install`) grouped the Quadlets under. `APP` is its name, or the name of one of its Quadlets without the extension. Its main unit is its pod, or else its kube, or else the container with the shortest name. A Quadlet installed without an application is an application of its own.

On failure, the commands print the reason on stderr and exit with an error. Volume sizes are `null` in `volumes`, because working them out takes too long for a page load; `volumes sizes` works them out on its own.

`quadlet check` and `quadlet install` read `{"files": [{"name": ..., "content": ...}]}` on stdin. File names are plain Quadlet file names, so nothing is written outside the Quadlet directory. The commands for containers, images, volumes, networks, the journal, events, pods, Quadlet files and settings only answer with `--json`, so the same words stay free as service names.

The `tests/fixtures/contract-1` folder holds an example payload for each command.

## Troubleshooting

| Command       | Description                                                          |
| -------------- | ---------------------------------------------------------------------- |
| `lpod doctor [--json]` | Check the host for what the services need, and how to fix what's missing |

`lpod doctor` checks:

- that Podman 6.0 or newer runs, with the `podman quadlet` command;
- that the host uses cgroup v2, which Quadlet needs;
- which storage driver Podman uses, with a warning for `vfs`, which copies every image layer;
- that jq is installed, while the bash script lpod hands some commands to is there (`lpod.sh`), which needs it;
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

The ids are `podman`, `jq`, `systemd`, `linger`, `subids`, `ports`, `proxy-certificate`, `app-url` and `failed-services`. Checks that don't apply, such as the rootless ones when running as root, are left out.

## Updating

| Command                      | Description                                                         |
| ----------------------------- | -------------------------------------------------------------------- |
| `lpod self-update [VERSION] [--json]`, also `self-upgrade` and `upgrade` | Upgrade `lpod` in place: to the latest release, or a given one (`v4.3.0`), such as a pre-release to try what isn't released yet (`v4.4.0-rc.1`). It fails when there's no such release, and refuses a branch. With `--json`, the installer's output goes to stderr and the new `lpod` prints its `version --json` |
| `lpod --version`             | Show the installed version                                          |

> **Warning:** `remove` and `uninstall` delete the Podman volumes owned by the services they remove. This cannot be undone.
