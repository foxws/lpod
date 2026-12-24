#!/usr/bin/env bash
# Runs lpod's commands against stand-ins for podman, systemctl, journalctl,
# git and the others it runs (tests/stubs), which answer from the host in
# tests/host, and checks what lpod prints, that it keeps the keys of the
# contract's fixtures, and how often it asks the host. Needs bash and jq...

set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"

WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

# The lpod to test: LPOD_UNDER_TEST, a build of lpod, or else one built
# here from the checkout. The tests run lpod from another directory, so a
# relative path is made absolute...
if [ -z "${LPOD_UNDER_TEST:-}" ]; then
    mkdir -p "${WORK}/bin"

    if ! (cd "$ROOT" && CGO_ENABLED=0 go build -o "${WORK}/bin/lpod" ./cmd/lpod); then
        echo "Couldn't build lpod. Install Go, or set LPOD_UNDER_TEST to a build of lpod." >&2

        exit 1
    fi

    LPOD_UNDER_TEST="${WORK}/bin/lpod"
fi

LPOD="$(realpath -s "$LPOD_UNDER_TEST")"

export PATH="${ROOT}/tests/stubs:${PATH}"
export LPOD_PODMAN_BINARY="${ROOT}/tests/stubs/podman"
export LPOD_QUADLET_BINARY="${ROOT}/tests/stubs/quadlet"
export HOME="${WORK}/home"
export XDG_CACHE_HOME="${WORK}/cache"
export XDG_CONFIG_HOME="${WORK}/config"
export LPOD_TEST_HOST="${WORK}/host"
export LPOD_TEST_LOG="${WORK}/calls.log"
export LPOD_TEST_RELEASE="${WORK}/release"

OLD_VALKEY="a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"
OUTPUT=""
TEST=""
PASSED=0
FAILED=0

# Starts the test NAME on a fresh copy of the host...
function test_case {
    TEST="$1"
    rm -rf "$LPOD_TEST_HOST" "$XDG_CACHE_HOME" "$XDG_CONFIG_HOME"
    mkdir -p "$HOME" "${XDG_CONFIG_HOME}/systemd/user"
    cp -R "${ROOT}/tests/host" "$LPOD_TEST_HOST"
    cp "${LPOD_TEST_HOST}/systemd/"* "${XDG_CONFIG_HOME}/systemd/user/"
    : > "$LPOD_TEST_LOG"
}

function pass {
    PASSED=$((PASSED + 1))
}

function fail {
    FAILED=$((FAILED + 1))
    echo "FAIL ${TEST}: $1" >&2
}

# Runs lpod with ARGS from an empty directory and keeps what it prints in
# OUTPUT...
function lpod {
    local STATUS=0
    OUTPUT="$(cd "$HOME" && "$LPOD" "$@" 2> "${WORK}/stderr")" || STATUS=$?

    if [ "$STATUS" -ne 0 ]; then
        fail "lpod $* exited with ${STATUS}: $(cat "${WORK}/stderr")"

        return 1
    fi
}

# Runs lpod like lpod does, but keeps its exit code in STATUS instead of
# failing the test, for commands that fail on purpose...
function lpod_status {
    STATUS=0
    OUTPUT="$(cd "$HOME" && "$LPOD" "$@" 2> "${WORK}/stderr")" || STATUS=$?
}

# Checks that the last lpod_status exited with CODE...
function exited_with {
    if [ "$STATUS" -eq "$1" ]; then
        pass
    else
        fail "expected exit code ${1}, got ${STATUS}: $(cat "${WORK}/stderr")"
    fi
}

# Checks that the jq FILTER is true for OUTPUT...
function check {
    if jq -e "$1" <<< "$OUTPUT" > /dev/null 2>&1; then
        pass
    else
        fail "expected ${1}, got: $(jq -c . <<< "$OUTPUT" 2>/dev/null || echo "$OUTPUT")"
    fi
}

# Checks that the stubs got the CALL (a whole line of the log) COUNT times
# since the test started...
function calls {
    local COUNT
    COUNT="$(grep -cxF -- "$1" "$LPOD_TEST_LOG")"

    if [ "$COUNT" -eq "$2" ]; then
        pass
    else
        fail "expected ${2} of \"${1}\", got ${COUNT}"
    fi
}

# Checks that COUNT calls since the test started match the extended regular
# expression PATTERN, such as none that pass an option where a name goes...
function calls_like {
    local COUNT
    COUNT="$(grep -cE -- "$1" "$LPOD_TEST_LOG")"

    if [ "$COUNT" -eq "$2" ]; then
        pass
    else
        fail "expected ${2} calls like \"${1}\", got ${COUNT}: $(grep -E -- "$1" "$LPOD_TEST_LOG" | head -n 3)"
    fi
}

# Checks that the command after MESSAGE succeeds, and fails the test with
# MESSAGE when it doesn't...
function holds {
    local MESSAGE="$1"
    shift

    if "$@"; then
        pass
    else
        fail "$MESSAGE"
    fi
}

# Checks that the last lpod_status printed TEXT to stderr...
function said {
    if grep -qF -- "$1" "${WORK}/stderr"; then
        pass
    else
        fail "expected \"${1}\" on stderr, got: $(cat "${WORK}/stderr")"
    fi
}

# Installs the Quadlet NAME with CONTENT on the test host, as part of the
# application APP ("" for a lone Quadlet), and generating UNIT, which is
# NAME's own unit unless it's given...
function add_quadlet {
    local NAME="$1" APP="$2" CONTENT="$3" UNIT="${4:-${1%.*}.service}"

    printf '%s\n' "$CONTENT" > "${LPOD_TEST_HOST}/quadlets/${NAME}"
    jq --arg name "$NAME" --arg app "$APP" --arg unit "$UNIT" \
        '. + [{Name: $name, UnitName: $unit, Path: "@QUADLETS@/\($name)", Status: "inactive/dead", App: $app}]' \
        "${LPOD_TEST_HOST}/quadlet-list.json" > "${WORK}/quadlet-list.json"
    mv "${WORK}/quadlet-list.json" "${LPOD_TEST_HOST}/quadlet-list.json"
}

# Checks that OUTPUT is one line that starts with "<5>", as suspend's tick
# and wake print a decision for the journal, and takes the "<5>" off, so
# check can read the JSON after it...
function notice {
    if [ "$(wc -l <<< "$OUTPUT")" -eq 1 ] && [ "${OUTPUT#<5>\{}" != "$OUTPUT" ]; then
        pass
    else
        fail "expected one line that starts with <5>{, got: ${OUTPUT}"
    fi

    OUTPUT="${OUTPUT#<5>}"
}

# Checks that OUTPUT is empty, as suspend's tick and wake print nothing for
# a keep...
function prints_nothing {
    if [ -z "$OUTPUT" ]; then
        pass
    else
        fail "expected no output, got: ${OUTPUT}"
    fi
}

# Forgets the calls so far, to count those of the next command only...
function forget_calls {
    : > "$LPOD_TEST_LOG"
}

# Checks that the first item of the jq PATH in OUTPUT has every key of the
# same item in the contract's FIXTURE...
function keeps_contract {
    local FIXTURE="$1" PATH_FILTER="$2"

    if jq -e -n \
        --slurpfile output <(printf '%s' "$OUTPUT") \
        --slurpfile fixture "${ROOT}/tests/fixtures/contract-1/${FIXTURE}.json" \
        "(\$fixture[0] | ${PATH_FILTER} | keys) - (\$output[0] | ${PATH_FILTER} | keys) == []" > /dev/null; then
        pass
    else
        fail "lacks keys of ${FIXTURE}.json at ${PATH_FILTER}"
    fi
}

PODMAN_STATS="podman stats --no-stream --format {{json .}}"
PODMAN_PS="podman ps --all --pod --format json"
QUADLET_LIST="podman quadlet list --format json"

test_case "--version prints lpod's version"
for ARGS in --version -v version; do
    lpod "$ARGS" && holds "lpod ${ARGS} printed ${OUTPUT}" test "$OUTPUT" == "lpod dev"
done

test_case "version --json reads the versions of the host"
lpod version --json
check '.contract == 1 and .lpod == "dev" and .podman == "6.2.0" and .systemd == "258"'
check '.scope == "rootless" and .user != "" and .hostname != "" and .home == env.HOME'
check '.unprivileged_port_start | type == "number" or type == "null"'
keeps_contract version '.'
calls "podman version --format {{.Client.Version}}" 1
calls "systemctl --version" 1

test_case "host reads the host once"
mkdir -p "${LPOD_TEST_HOST}/storage"
lpod host --json
check '.contract == 1 and .cpu.cores > 0 and .memory.total > 0 and (.cpu.load | length) == 3'
check ".disk.path == \"${LPOD_TEST_HOST}/storage\" and .disk.total > 0 and .disk.used <= .disk.total"
check '.containers == {"running": 3, "total": 5}'
check '.system | .storage_driver == "overlay" and .network_backend == "netavark" and .kernel != null'
check ".system.quadlet_dir == \"${XDG_CONFIG_HOME}/containers/systemd\""

# SELinux's mode comes from the real /sys of the machine the tests run on, so
# only its values are checked, and the Go tests cover each...
check '.system.selinux | . == null or IN("enforcing", "permissive", "disabled")'
keeps_contract host '.'
calls_like "^podman info" 1
calls_like "^podman ps" 1
calls "$QUADLET_LIST" 1

if [ "$(id -u)" -ne 0 ]; then
    check '.system.linger == true'
    calls_like "^loginctl show-user" 1
fi

test_case "host prints a summary for people"
lpod host
for LINE in "^CPU: .*% of [0-9]* cores$" "^Containers: 3 of 5 running$" "^Auto-update: next run 2026-11-18T12:06:40+00:00$"; do
    holds "lpod host printed ${OUTPUT}" grep -q -- "$LINE" <<< "$OUTPUT"
done

test_case "auto-update --dry-run keeps the image each pending container runs"
lpod auto-update --dry-run --json && check '.ok'
OUTPUT="$(cat "${XDG_CACHE_HOME}/lpod/auto-update.json")"
check "first(.[] | select(.ContainerName == \"demo-valkey\")).ImageID == \"${OLD_VALKEY}\""
check 'first(.[] | select(.ContainerName == "gone")).ImageID == null'
check 'first(.[] | select(.ContainerName == "demo-app")).ImageID == null'

test_case "auto-update only does a dry run"
lpod_status auto-update --json
exited_with 1
said "Usage: lpod auto-update --dry-run --json"
calls_like "^podman auto-update" 0
lpod auto-update --dry-run --json
keeps_contract ok '.'

test_case "an application named like a listing still gets its commands"
add_quadlet images.container "" $'[Container]\nImage=docker.io/library/alpine:3'
lpod images status --json
check '.application.name == "images"'
calls_like "^podman images" 0

# Pods' own application is named "pods", which has timers...
add_quadlet pods.container pods $'[Container]\nImage=ghcr.io/foxws/pods:1'
lpod pods timers --json
check '.timers == []'
lpod_status pods timers run backup --json
exited_with 1
calls_like "^podman pod ps" 0

test_case "images shows an update until the image is pulled"
lpod auto-update --dry-run --json
lpod images --json
check 'first(.images[] | select(.repository == "docker.io/library/valkey")) | .update == "9" and .used_by == ["demo"] and .containers == 2'
check 'first(.images[] | select(.repository == "ghcr.io/example/demo")).update == null'
keeps_contract images '.images[0]'
lpod image pull docker.io/library/valkey:9 --json
lpod images --json
check '[.images[] | select(.update != null)] == []'
check "first(.images[] | select(.id == \"${OLD_VALKEY:0:12}\")).dangling"

test_case "images ignores the updates of an earlier lpod, which have no image ID"
mkdir -p "${XDG_CACHE_HOME}/lpod"
jq 'map(del(.ImageID))' "${LPOD_TEST_HOST}/auto-update.json" > "${XDG_CACHE_HOME}/lpod/auto-update.json"
lpod images --json
check '[.images[] | select(.update != null)] == []'

test_case "images reads the host once, without stats"
lpod images --json
calls_like "^podman images" 1
calls "$QUADLET_LIST" 1
calls "$PODMAN_PS" 1
calls "podman ps --all --quiet" 0
calls "$PODMAN_STATS" 0

test_case "volumes"
lpod volumes --json
check 'first(.volumes[] | select(.name == "demo-data")) | .quadlet == "demo-data.volume" and .applications == ["demo"] and .containers == ["demo-app"]'
check 'first(.volumes[] | select(.name == "f00dcafe")) | .type == "anonymous" and .applications == ["demo"]'
check 'first(.volumes[] | select(.name == "/srv/media")) | .type == "bind" and .applications == ["demo"]'
keeps_contract volumes '.volumes[0]'
calls "$QUADLET_LIST" 1
calls "$PODMAN_PS" 1
calls "$PODMAN_STATS" 0

test_case "volumes sizes measures the local volumes with du, in the user's namespace"
mkdir -p "${LPOD_TEST_HOST}/volumes/demo-data/_data" "${LPOD_TEST_HOST}/volumes/f00dcafe/_data"
head -c 1048576 /dev/urandom > "${LPOD_TEST_HOST}/volumes/demo-data/_data/blob"
jq --arg root "${LPOD_TEST_HOST}" 'map(.Mountpoint = $root + .Mountpoint) + [
    {Name: "media", Driver: "local", Mountpoint: ($root + "/volumes/media/_data"), Options: {type: "nfs", device: "nas:/media"}, Anonymous: false},
    {Name: "gone", Driver: "local", Mountpoint: ($root + "/volumes/gone/_data"), Options: {}, Anonymous: false}
]' "${LPOD_TEST_HOST}/volumes.json" > "${WORK}/volumes.json" && mv "${WORK}/volumes.json" "${LPOD_TEST_HOST}/volumes.json"
lpod volumes sizes --json
check '[.sizes[].name] == ["demo-data", "f00dcafe", "gone"]'
check '(.sizes[0].size >= 1048576) and (.sizes[1].size < .sizes[0].size) and .sizes[2].size == null'
keeps_contract volume-sizes '.sizes[0]'

if [ "$(id -u)" -ne 0 ]; then
    calls_like "^podman unshare du -s --block-size=1 -- " 1
fi

test_case "networks"
lpod networks --json
check 'first(.networks[] | select(.name == "demo")) | .quadlet == "demo.network" and .applications == ["demo"] and .containers == 2'
check 'first(.networks[] | select(.name == "podman")) | .default and .applications == ["glance"] and .containers == 2'
keeps_contract networks '.networks[0]'
calls "$QUADLET_LIST" 1
calls "$PODMAN_PS" 1
calls "$PODMAN_STATS" 0

# What lpod reads with Podman's parser, as Quadlet reads it...
test_case "Quadlets are read like Quadlet reads them, with their drop-ins"
printf '[Network]\nNetworkName = demo\n' > "${LPOD_TEST_HOST}/quadlets/demo.network"
mkdir -p "${LPOD_TEST_HOST}/quadlets/container.d"
printf '[Container]\nNetwork=podman\n' > "${LPOD_TEST_HOST}/quadlets/container.d/lpod-test.conf"
lpod networks --json
check 'first(.networks[] | select(.name == "demo")).quadlet == "demo.network"'
check 'first(.networks[] | select(.name == "podman")).applications == ["demo", "glance"]'

test_case "containers"
lpod containers --json
check 'first(.containers[] | select(.name == "demo-app")) | .application == "demo" and .cpu == 2.5 and .memory == 300000000 and .health == "healthy"'
check 'first(.containers[] | select(.name == "systemd-glance")) | .application == "glance" and .cpu == null and .exit_code == 1'
check 'first(.containers[] | select(.name == "scratch")) | .application == null and .unit == null'

# Podman reports the host's memory as the limit of a container without one,
# here more than any machine the tests run on has, so it's null...
check 'first(.containers[] | select(.name == "demo-app")).memory_limit == 1073741824'
check 'first(.containers[] | select(.name == "demo-valkey")).memory_limit == null'
check 'first(.containers[] | select(.name == "systemd-glance")).memory_limit == null'
keeps_contract containers '.containers[0]'
calls "$PODMAN_STATS" 1
calls "$QUADLET_LIST" 1
calls "$PODMAN_PS" 1

test_case "secrets lists them with the applications that use them, and the missing ones"
mkdir -p "${LPOD_TEST_HOST}/quadlets/demo-app.container.d"
printf '%s\n' '[Container]' 'Secret=demo-key,type=env,target=APP_KEY' 'Secret=demo-cert' > "${LPOD_TEST_HOST}/quadlets/demo-app.container.d/lpod-test.conf"
printf 'Secret=demo-cert,type=mount\n' >> "${LPOD_TEST_HOST}/quadlets/glance.container"
lpod secrets --json
check '.secrets == [
    {"name": "backup-s3-key", "driver": "pass", "updated_at": "2026-07-15T09:00:00+00:00", "used_by": []},
    {"name": "demo-key", "driver": "file", "updated_at": "2026-10-25T09:00:00+00:00", "used_by": ["demo"]}
]'
check '.missing == [{"name": "demo-cert", "used_by": ["demo", "glance"]}]'
keeps_contract secrets '.secrets[0]'
keeps_contract secrets '.missing[0]'
calls "podman secret ls --quiet" 1
calls_like "^podman secret inspect " 1
calls_like "^podman (ps|stats)" 0
calls_like "showsecret" 0

test_case "pods"
lpod pods --json
keeps_contract pods '.pods[0]'
calls "podman pod ps --format json" 1
calls "$PODMAN_PS" 1
calls "$QUADLET_LIST" 1
calls "$PODMAN_STATS" 0

# Podman removes a Quadlet's container and pod when its unit stops, so media,
# which is stopped, only shows with --units, named in its drop-ins...
test_case "containers and pods --units add the Quadlets that have no container or pod"
add_quadlet media.pod media $'[Pod]\nNetwork=demo.network:ip=10.89.0.9' media-pod.service
add_quadlet media-app.container media $'[Container]\nImage=docker.io/jellyfin/jellyfin:10.11\nPod=media.pod'
add_quadlet media-cache.container media $'[Container]\nImage=docker.io/library/valkey:9\nPod=media.pod'
mkdir -p "${LPOD_TEST_HOST}/quadlets/media.pod.d" "${LPOD_TEST_HOST}/quadlets/media-app.container.d"
printf '[Pod]\nPodName=media\n' > "${LPOD_TEST_HOST}/quadlets/media.pod.d/name.conf"
printf '[Container]\nContainerName=media-app\n' > "${LPOD_TEST_HOST}/quadlets/media-app.container.d/name.conf"
printf 'Id=media-cache.service\nActiveState=failed\nSubState=failed\nResult=exit-code\n' > "${LPOD_TEST_HOST}/units/media-cache.service"

lpod containers --json
check '[.containers[] | select(.id == null)] == []'
calls_like "^systemctl " 0

: > "$LPOD_TEST_LOG"
lpod containers --json --units
check 'first(.containers[] | select(.name == "media-app")) == {"id": null, "name": "media-app", "image": "docker.io/jellyfin/jellyfin:10.11", "state": "inactive", "health": null, "exit_code": null, "application": "media", "quadlet": "media-app.container", "unit": "media-app.service", "pod": "media", "ports": [], "cpu": null, "memory": null, "memory_limit": null, "started_at": null}'
check 'first(.containers[] | select(.name == "systemd-media-cache")) | .state == "failed" and .pod == "media"'

# glance's container exited and is still there, so Podman's row is the only
# one...
check '[.containers[] | select(.quadlet == "glance.container")] | length == 1 and .[0].id != null'
check '[.containers[] | select(.id == null)] | length == 2'
keeps_contract containers-units 'first(.containers[] | select(.id == null))'
keeps_contract containers-units 'first(.containers[] | select(.id != null))'
calls "systemctl --user show --property=Id,ActiveState --timestamp=unix -- media-app.service media-cache.service" 1
calls_like "^systemctl " 1
calls "$PODMAN_PS" 1
calls "$QUADLET_LIST" 1

: > "$LPOD_TEST_LOG"
lpod pods --json --units
check '.pods == [
    {"id": null, "name": "media", "status": "inactive", "application": "media", "quadlet": "media.pod", "unit": "media-pod.service", "containers": 2, "running": 0, "ports": [], "networks": ["demo"], "created_at": null},
    {"id": "555555555555", "name": "scratch-pod", "status": "degraded", "application": null, "quadlet": null, "unit": null, "containers": 1, "running": 0, "ports": ["127.0.0.1:9000->80/tcp"], "networks": ["podman"], "created_at": "2026-11-17T10:00:00+00:00"}
]'
keeps_contract pods-units 'first(.pods[] | select(.id == null))'
keeps_contract pods-units 'first(.pods[] | select(.id != null))'
calls "systemctl --user show --property=Id,ActiveState --timestamp=unix -- media-pod.service" 1
calls "podman pod ps --format json" 1
calls "$QUADLET_LIST" 1

test_case "container NAME inspect shows stats, and its actions don't"
lpod container demo-app inspect --json
check '.container | .cpu == 2.5 and .quadlet == "demo-app.container" and .restarts == 0 and .auto_update == "registry"'
check '.container | .memory_limit == 1073741824 and .user == "1000:1000" and .health_check.command == "curl -f http://localhost:8080/up" and .health_check.interval == "30s"'
check '.container.mounts == [
    {"type": "volume", "source": "demo-data", "destination": "/data", "mode": "rw"},
    {"type": "bind", "source": "/srv/media", "destination": "/media", "mode": "ro,Z"}
]'
check '.container.networks == [{"name": "demo", "ip": "10.89.0.4"}]'
keeps_contract container-inspect '.container'
calls "$QUADLET_LIST" 1

# It samples only that container's CPU and memory...
calls "systemctl --user show --property=Id,NRestarts --timestamp=unix -- demo-app.service" 1
calls "podman stats --no-stream --format {{json .}} -- demo-app" 1
calls "$PODMAN_STATS" 0

forget_calls
lpod container demo-valkey restart --json
calls "$PODMAN_STATS" 0

test_case "container NAME inspect reads the Quadlet's environment, secrets and restart policy"
mkdir -p "${LPOD_TEST_HOST}/quadlets/demo-app.container.d"
printf '%s\n' '[Container]' 'Environment=TZ=Europe/Amsterdam' 'Secret=demo-key,type=env,target=APP_KEY' 'Secret=demo-cert' \
    '[Service]' 'Restart=on-failure' > "${LPOD_TEST_HOST}/quadlets/demo-app.container.d/lpod-test.conf"
lpod container demo-app inspect --json
check '.container.secrets == [{"name": "demo-key", "type": "env", "target": "APP_KEY"}, {"name": "demo-cert", "type": "mount", "target": "demo-cert"}]'
check '.container.environment | any(.[]; . == {"name": "TZ", "value": "Europe/Amsterdam"})'
check '.container.restart_policy == "on-failure"'

# A container outside Quadlet shows its own environment, without the usual
# variables...
lpod container scratch inspect --json
check '.container | .quadlet == null and .environment == [] and .cpu == null and .restart_policy == null'

# lpod reads drop-ins, and splits Environment= as Quadlet does. It doesn't sample a container that doesn't
# run...
printf '%s\n' '[Container]' 'Environment="GREETING=hello world" TZ=UTC' > "${LPOD_TEST_HOST}/quadlets/demo-app.container.d/lpod-test.conf"
lpod container demo-app inspect --json
check '.container | .environment == [{"name": "GREETING", "value": "hello world"}, {"name": "TZ", "value": "UTC"}] and .restart_policy == "no"'
check '.container.health_check.last_check == "2026-11-26T10:00:01+00:00"'
forget_calls
lpod container 444444444444 inspect --json
check '.container.name == "scratch"'
calls_like "^podman stats" 0
calls_like "^systemctl" 0

test_case "container NAME logs reads the unit's journal, or Podman's logs outside Quadlet"
lpod container systemd-glance logs --json
check '.entries[0] | .unit == "glance" and .priority == 3'
keeps_contract journal '.entries[0]'
calls_like "^journalctl --user --unit[ =]glance.service --lines=200 --output=json --no-pager$" 1
lpod container demo-app logs --lines 5 --json
calls_like "^journalctl --user --unit[ =]demo-app.service --lines=5 --output=json --no-pager$" 1
lpod container scratch logs --json
check '[.entries[0:2][].message] == ["Listening on :80", "warning: no config"]'
check '[.entries[].unit] | unique == ["scratch"]'
calls_like "^journalctl .*scratch" 0
lpod_status container demo-app logs --lines 0 --json
exited_with 1
said "--lines takes a number from 1 to 99999."
lpod_status container ghost logs --json
exited_with 1
said "No container named ghost."

# The times are in UTC, and a line without a time keeps its first word...
forget_calls
lpod container scratch logs --json
check '[.entries[].time] == ["2026-11-18T11:06:40+00:00", "2026-11-18T11:06:41+00:00", null]'
check '.entries[2].message == "a line without a time"'
calls "podman logs --timestamps --tail 200 -- 4444444444444444444444444444444444444444444444444444444444444444" 1
calls_like "^podman stats" 0

test_case "container NAME stats samples one running container"
lpod container demo-app stats --json
check '.stats | .cpu == 2.5 and .memory == 300000000 and .memory_limit == 1073741824 and (.sampled_at | test("^[0-9-]+T[0-9:]+\\+00:00$"))'
keeps_contract container-stats '.stats'
lpod_status container systemd-glance stats --json
exited_with 1
said "systemd-glance isn't running, so it has no stats."
lpod_status container ghost stats --json
exited_with 1
said "No container named ghost."

# It runs podman stats only for a running container, by its name, after
# --...
calls "podman stats --no-stream --format {{json .}} -- demo-app" 1
calls_like "^podman stats" 1

test_case "apps"
lpod apps --json
check 'first(.applications[] | select(.name == "demo")) | .status == "running" and .kind == "container" and .memory == 320000000 and .containers == 2 and .ports == ["0.0.0.0:8000->8080/tcp"]'
check 'first(.applications[] | select(.name == "glance")) | .status == "failed" and .error == "Error: config: glance.yml: no such file or directory"'
check 'first(.applications[] | select(.name == "demo")) | .cpu == 3 and .restarts == 0'
check 'first(.applications[] | select(.name == "glance")) | .cpu == null and .restarts == 3'
keeps_contract apps '.applications[0]'
calls "systemctl --user show --property=Id,ActiveState,SubState,Result,StateChangeTimestamp,NRestarts --timestamp=unix -- demo-app.service demo-valkey.service glance.service" 1
calls "$QUADLET_LIST" 1
calls "$PODMAN_PS" 1
calls "$PODMAN_STATS" 1

test_case "APP status"
lpod demo status --json
check '.application | .name == "demo" and (.items | length) == 2 and first(.items[] | select(.name == "demo-valkey")).cpu == 0.5 and .volumes == [{"name": "demo-data", "size": null}]'
keeps_contract app-status '.application'
calls "$QUADLET_LIST" 1
calls "$PODMAN_PS" 1
lpod glance status --json
check '.application | .status == "failed" and .error == "Error: config: glance.yml: no such file or directory"'

test_case "times and ports of the listings"
lpod images --json
check 'first(.images[] | select(.repository == "ghcr.io/example/demo")).created_at == "2026-11-18T11:06:40+00:00"'
lpod containers --json
check 'first(.containers[] | select(.name == "demo-app")).started_at == "2026-11-18T11:06:40+00:00"'
check 'first(.containers[] | select(.name == "systemd-glance")).started_at == null'
check 'first(.containers[] | select(.name == "scratch")) | .started_at == null and .pod == "scratch-pod"'
check '[.containers[].name] | index("5555-infra") == null'
lpod container demo-app inspect --json

# lpod writes every time in UTC, as the contract's other times...
check '.container.created_at == "2026-11-26T10:00:00+00:00"'

lpod container scratch inspect --json
check '.container.created_at == null'
lpod apps --json
check 'first(.applications[] | select(.name == "demo")).since == "2026-11-18T11:06:40+00:00"'
lpod pods --json
check '.pods == [{"id": "555555555555", "name": "scratch-pod", "status": "degraded", "application": null, "quadlet": null, "unit": null, "containers": 1, "running": 0, "ports": ["127.0.0.1:9000->80/tcp"], "networks": ["podman"], "created_at": "2026-11-17T10:00:00+00:00"}]'

test_case "journal and events"
lpod journal --json
check '.entries[0] == {"time": "2026-11-18T11:06:40+00:00", "unit": "glance", "priority": 3, "message": "Error: config: glance.yml: no such file or directory"}'
check '.entries[1] | .time == "2026-11-18T12:06:40+00:00" and .message == "Started"'
keeps_contract journal '.entries[0]'
lpod events --json
check '[.events[] | {time, action, application}] == [
    {"time": "2026-11-18T11:06:40+00:00", "action": "died", "application": "glance"},
    {"time": "2026-11-18T08:20:00+00:00", "action": "pull", "application": null}
]'
check '.events[0].exit_code == 1'
keeps_contract events '.events[0]'

test_case "journal and events take their flags, and refuse wrong ones"
lpod events --since 1h --limit 1 --json
check '[.events[].action] == ["died"]'
calls_like "^podman events --stream=false --since 1h " 1
lpod journal --lines 9 --since boot --priority 3 --json
calls_like "^journalctl .*--lines=9 --boot --priority.3 --output=json" 1

for ARGS in "events --since forever --json" "events --limit 0 --json" "journal --lines 0 --json" "journal --priority 9 --json"; do
    # shellcheck disable=SC2086 # the flags are split on purpose
    lpod_status $ARGS
    exited_with 1
done

calls_like "^(podman events|journalctl)" 2

test_case "systemd timers"
lpod settings --json
check '.settings.auto_update == {"enabled": true, "schedule": "*-*-* 03:00:00", "rollback": true, "next_run": "2026-11-18T12:06:40+00:00", "last_run": null}'
keeps_contract host-settings '.settings.auto_update'
lpod settings set --rollback off --json && check '.ok'
lpod settings --json
check '.settings.auto_update.rollback == false'
lpod settings set --rollback on --json && check '.ok'
lpod settings --json
check '.settings.auto_update.rollback'
lpod demo timers --json
check '.timers[0] | .name == "backup" and .enabled and .running and .next_run == "2026-11-18T12:06:40+00:00" and .last_run == "2026-11-18T08:20:00+00:00" and .last_result == null'
lpod host --json
check '.auto_update == {"enabled": true, "next_run": "2026-11-18T12:06:40+00:00"}'
check '.system.booted_at | test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\\+00:00$")'
check '.units == {"active": 2, "failed": 1}'

# The cgroup checks read the real /sys of the machine the tests run on, so
# only their presence is checked...
mkdir -p "${WORK}/runtime"
export XDG_RUNTIME_DIR="${WORK}/runtime"

test_case "doctor"
lpod_status doctor --json
exited_with 0
check '["podman", "cgroups", "storage", "git", "systemd", "failed-services"] - [.checks[].id] == []'
check 'first(.checks[] | select(.id == "podman")) == {"id": "podman", "status": "ok", "message": "Podman 6.2.0 with Quadlet", "fix": ""}'
check 'first(.checks[] | select(.id == "storage")) | .status == "ok" and .message == "Podman stores images with the overlay driver"'
check 'first(.checks[] | select(.id == "failed-services")) | .status == "ok" and .message == "No applications'"'"' services have failed (1 other unit(s) failed: app-nvidia\\x2dsettings\\x2dload@autostart.service)"'
check '[.checks[] | select(.id == "proxy-certificate")] == []'
keeps_contract doctor '.'
keeps_contract doctor '.checks[0]'

# lpod checks for curl or wget, which self-update needs, and leaves
# the proxy's certificate and APP_URL to Pods and the developer tools...
check 'first(.checks[] | select(.id == "download")).status == "ok"'
check '[.checks[] | select(.id == "app-url")] == []'

if [ "$(id -u)" -ne 0 ]; then
    check 'first(.checks[] | select(.id == "linger")).status == "ok"'
    check "first(.checks[] | select(.id == \"runtime-dir\")) | .status == \"ok\" and .message == \"XDG_RUNTIME_DIR is ${XDG_RUNTIME_DIR}\""
    check 'first(.checks[] | select(.id == "user-bus")) | .status == "warn" and (.fix | contains("dbus-user-session"))'
fi

lpod_status doctor
exited_with 0
if grep -q "✓ Podman 6.2.0 with Quadlet" <<< "$OUTPUT"; then pass; else fail "doctor's text output lacks the Podman check: ${OUTPUT}"; fi

test_case "doctor finds problems"
printf 'glance.service\ndemo-ondemand.socket\napp-nvidia\\x2dsettings\\x2dload@autostart.service\n' > "${LPOD_TEST_HOST}/failed-units"
echo vfs > "${LPOD_TEST_HOST}/storage-driver"
echo no > "${LPOD_TEST_HOST}/linger"
lpod_status doctor --json
check 'first(.checks[] | select(.id == "failed-services")) | .status == "warn" and .message == "These applications'"'"' services have failed: glance.service demo-ondemand.socket (1 other unit(s) failed: app-nvidia\\x2dsettings\\x2dload@autostart.service)"'
check 'first(.checks[] | select(.id == "storage")) | .status == "warn" and (.fix | contains("podman system reset"))'

# lpod warns about a failed podman auto-update, whose timer lpod sets up,
# apart from the other units...
printf 'podman-auto-update.service\napp-nvidia\x2dsettings\x2dload@autostart.service\n' > "${LPOD_TEST_HOST}/failed-units"
lpod_status doctor --json
check 'first(.checks[] | select(.id == "auto-update")) | .status == "warn" and (.fix | contains("podman-auto-update.service"))'
check 'first(.checks[] | select(.id == "failed-services")) | .status == "ok" and (.message | contains("podman-auto-update") | not)'

if [ "$(id -u)" -ne 0 ]; then
    check 'first(.checks[] | select(.id == "linger")) | .status == "warn" and (.fix | startswith("loginctl enable-linger"))'
    XDG_RUNTIME_DIR="" lpod_status doctor --json
    exited_with 1
    check 'first(.checks[] | select(.id == "runtime-dir")).status == "fail" and ([.checks[] | select(.id == "user-bus")] == []) and .failures >= 1'
fi

test_case "image pull pulls the reference, and a failed pull fails with podman's error"
lpod image pull docker.io/library/valkey:9 --json && check '.ok'

# lpod passes the reference after --...
calls "podman pull --quiet -- docker.io/library/valkey:9" 1

lpod_status image pull docker.io/library/missing:1 --json
exited_with 1
said "manifest unknown"
holds "a failed pull printed JSON" test -z "$OUTPUT"

test_case "image rm removes an image by its ID, and fails while a container uses it"
UNUSED="e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5e5"
jq --arg id "$UNUSED" '. + [{Id: $id, Names: ["docker.io/library/alpine:3"], Containers: 0, Size: 8000000}]' \
    "${LPOD_TEST_HOST}/images.json" > "${WORK}/images.json" && mv "${WORK}/images.json" "${LPOD_TEST_HOST}/images.json"
lpod image rm "${UNUSED:0:12}" --json && check '.ok'

calls "podman image rm -- ${UNUSED:0:12}" 1

lpod_status image rm "${OLD_VALKEY:0:12}" --json
exited_with 1
said "image used by container"

test_case "images prune reports the short IDs it removed and the bytes of the unused images"
jq --arg id "$UNUSED" '. + [
    {Id: $id, Names: ["docker.io/library/alpine:3"], Containers: 0, Size: 8000000},
    {Id: ("f6" * 32), Names: ["docker.io/library/busybox:1"], Containers: 0, Size: 4000000},
    {Id: ("f7" * 32), Names: ["docker.io/library/debian:13"], Containers: 0, Size: 50000000, ReadOnly: true}
]' "${LPOD_TEST_HOST}/images.json" > "${WORK}/images.json" && mv "${WORK}/images.json" "${LPOD_TEST_HOST}/images.json"
printf '%s\n' "$UNUSED" "$(printf 'f6%.0s' {1..32})" > "${LPOD_TEST_HOST}/pruned-image"
lpod images prune --json
check '.removed == ["e5e5e5e5e5e5", "f6f6f6f6f6f6"] and .reclaimed == 12000000'
keeps_contract image-prune '.'
calls "podman image prune --all --force" 1

# lpod counts the images the prune removed...
printf '%s\n' "$(printf 'f6%.0s' {1..32})" > "${LPOD_TEST_HOST}/pruned-image"
lpod images prune --json
check '.removed == ["f6f6f6f6f6f6"] and .reclaimed == 4000000'

test_case "containers, volumes and networks prune report what they removed"
printf '%s\n' "$(printf 'ab%.0s' {1..32})" > "${LPOD_TEST_HOST}/pruned-container"
printf '%s\n' demo-cache "$(printf '9c%.0s' {1..32})" > "${LPOD_TEST_HOST}/pruned-volume"
printf 'iot\n' > "${LPOD_TEST_HOST}/pruned-network"
lpod containers prune --json
check '. == {"contract": 1, "removed": ["abababababab"], "reclaimed": null}'
keeps_contract container-prune '.'
lpod volumes prune --json

# An anonymous volume's name is 64 characters, which lpod keeps...
check '.removed == ["demo-cache", "'"$(printf '9c%.0s' {1..32})"'"] and .reclaimed == null'

keeps_contract volume-prune '.'
lpod networks prune --json
check '. == {"contract": 1, "removed": ["iot"], "reclaimed": null}'
keeps_contract network-prune '.'
calls_like "^podman (container|volume|network) prune --force$" 3

test_case "a prune with nothing to remove reports an empty list"
lpod images prune --json
check '.removed == [] and .reclaimed == 0'
lpod networks prune --json
check '.removed == []'

test_case "a prune fails when podman does"
touch "${LPOD_TEST_HOST}/prune-fails"

for KIND in images containers volumes networks; do
    lpod_status "$KIND" prune --json
    exited_with 1
    said "database is locked"
    holds "a failed ${KIND} prune printed JSON" test -z "$OUTPUT"
done

test_case "container NAME start|stop|restart goes through the container's unit, without waiting"

for ACTION in start stop restart; do
    forget_calls
    lpod container demo-app "$ACTION" --json && check '.ok'
    calls_like "^systemctl --user --no-block ${ACTION} (-- )?demo-app.service$" 1
    calls_like "^podman (start|stop|restart)" 0
done

test_case "container NAME start|stop|restart runs podman for a container without a unit, by name or ID"
lpod container scratch start --json && check '.ok'
calls_like "^podman start (-- )?scratch$" 1
lpod container 444444444444 stop --json && check '.ok'

# lpod acts on the container it found, by its name, after --...
calls "podman stop -- scratch" 1

calls_like "^systemctl .*(start|stop|restart)" 0

test_case "container NAME refuses an unknown container or action"
lpod_status container ghost start --json
exited_with 1
said "No container named ghost."
lpod_status container demo-app pause --json
exited_with 1
said "Usage: lpod container NAME"
calls_like "^(podman|systemctl .*) (start|stop|restart|pause)" 0

test_case "container NAME exec reports the command's exit code and output, and fails only on podman's own errors"
lpod container demo-app exec --json -- sh -c 'echo out; echo err >&2; exit 3'
check '. == {"contract": 1, "exit_code": 3, "stdout": "out\n", "stderr": "err\n"}'
keeps_contract container-exec '.'
lpod container demo-app exec --user www-data --workdir /app --json -- true && check '.exit_code == 0'

# lpod joins the values to their flags, and passes the container
# after --...
calls "podman exec --user=www-data --workdir=/app -- demo-app true" 1
lpod container demo-app exec --user -x --json -- true && check '.exit_code == 0'
calls "podman exec --user=-x -- demo-app true" 1

lpod container demo-app exec --json -- sh -c 'head -c 70000 /dev/zero | tr "\0" a'
check '(.stdout | length) == 65536'
lpod_status container demo-app exec --user ghost --json -- true
exited_with 1
said "unable to find user ghost"
holds "a failed exec printed JSON" test -z "$OUTPUT"

# A command that exits with 255 is the command's, unless Podman's "Error: "
# line ends its stderr...
lpod container demo-app exec --json -- sh -c 'echo "Error: not podman" >&2; echo done >&2; exit 255'
check '.exit_code == 255 and .stderr == "Error: not podman\ndone\n"'

test_case "container NAME exec only passes stdin on with --stdin"
lpod container demo-app exec --stdin --json -- cat < <(printf 'p4ss')
check '.stdout == "p4ss"'
calls_like "^podman exec --interactive (-- )?demo-app cat$" 1
calls_like "p4ss" 0
lpod container demo-app exec --json -- cat < <(printf 'p4ss')
check '.stdout == ""'
calls "podman exec: stdin is open" 0

test_case "container NAME exec refuses a stopped container, a missing command and unknown options"
lpod_status container scratch exec --json -- true
exited_with 1
said "scratch isn't running"
lpod_status container demo-app exec --json
exited_with 1
said "Usage: lpod container NAME exec"
lpod_status container demo-app exec --tty --json -- true
exited_with 1
said "Unknown option: --tty"
calls_like "^podman exec" 0

test_case "container NAME exec --quadlet runs in the container of a Quadlet, found by its unit"
lpod container demo-valkey.container exec --quadlet --json -- true && check '.exit_code == 0'
calls "podman exec -- demo-valkey true" 1
calls_like "^podman (ps|quadlet list)" 2
lpod_status container glance.container exec --quadlet --json -- true
exited_with 1
said "glance.container isn't running, so nothing can run in it."
lpod_status container ghost.container exec --quadlet --json -- true
exited_with 1
said "No Quadlet named ghost.container is installed."
lpod_status container demo-valkey exec --quadlet --json -- true
exited_with 1
said "Invalid Quadlet: demo-valkey. Name a container Quadlet, such as NAME.container."
calls_like "^podman exec" 1

test_case "APP up and restart act on the main unit, and down stops every service"
lpod demo up --json && check '.ok'
calls_like "^systemctl --user start (-- )?demo-app.service$" 1
lpod demo restart --no-block --json && check '.ok'
calls_like "^systemctl --user --no-block restart (-- )?demo-app.service$" 1
lpod demo down --json && check '.ok'
calls_like "^systemctl --user stop (-- )?demo-app.service demo-valkey.service$" 1
lpod demo down --no-block --json && check '.ok'
calls_like "^systemctl --user --no-block stop (-- )?demo-app.service demo-valkey.service$" 1

# lpod reads the application from its Quadlets alone, and refuses an option
# the action doesn't take...
calls_like "^podman (ps|stats)" 0
forget_calls
lpod_status demo up --no-blok --json
exited_with 1
said "Unknown option: --no-blok"
calls_like "^systemctl" 0

test_case "APP reload reloads the main unit, as its Quadlet says"
lpod demo reload --json && check '.ok'
keeps_contract ok '.'
calls "systemctl --user reload -- demo-app.service" 1
lpod demo reload --no-block --json && check '.ok'
calls "systemctl --user --no-block reload -- demo-app.service" 1
calls_like "^podman (ps|stats)" 0
lpod_status ghost reload --json
exited_with 1
said "No application or Quadlet named ghost is installed."

test_case "APP reload that failed says what the unit logged since, as systemd only points at the journal"
printf 'ReloadFails=exit-code\n' >> "${LPOD_TEST_HOST}/units/demo-app.service"
printf '%s\n' '{"__REALTIME_TIMESTAMP": "1795000000000000", "_SYSTEMD_USER_UNIT": "demo-app.service", "PRIORITY": "3", "MESSAGE": "Error: unrecognized directive: reverse_proxi"}' > "${LPOD_TEST_HOST}/journal.jsonl"
lpod_status demo reload --json
exited_with 1
said "Job for demo-app.service failed because the control process exited with error code."
said "demo-app.service logged:"
said "Error: unrecognized directive: reverse_proxi"
calls_like "^journalctl --user --unit=demo-app.service --since=@[0-9]+ --lines=10 --output=json --no-pager$" 1
forget_calls
lpod_status demo reload --no-block --json
calls_like "^journalctl" 0

test_case "APP down --force kills every service, and clears its failed state"
lpod demo down --force --json && check '.ok'
calls_like "^systemctl --user --no-block stop (-- )?demo-app.service demo-valkey.service$" 1
calls_like "^systemctl --user kill --signal=SIGKILL (-- )?demo-app.service demo-valkey.service$" 1
calls_like "^systemctl --user reset-failed (-- )?demo-app.service demo-valkey.service$" 1

# lpod looks at the units with systemctl show...
calls "systemctl --user show --property=Id,ActiveState --timestamp=unix -- demo-app.service demo-valkey.service" 1

lpod_status demo up --force --json
exited_with 1
said "--force only works with down."

test_case "APP up, down and redeploy refuse an application that isn't installed"

for ACTION in up down restart redeploy; do
    lpod_status ghost "$ACTION" --json
    exited_with 1
    said "No application or Quadlet named ghost is installed."
done

calls_like "^(systemctl .*(start|stop|restart)|podman pull)" 0

test_case "APP up and restart wake an on-demand application that sleeps"
printf '# lpod-ondemand: {"port": 8000}\n[Socket]\nListenStream=8000\n' > "${XDG_CONFIG_HOME}/systemd/user/demo-ondemand.socket"
lpod demo up --json && check '.ok'
calls_like "^systemctl --user start (-- )?demo-ondemand.service$" 1
lpod demo restart --json && check '.ok'
calls_like "^systemctl --user restart (-- )?demo-app.service$" 1
lpod demo down --json
forget_calls
lpod demo restart --json && check '.ok'
calls_like "^systemctl --user start (-- )?demo-ondemand.service$" 1
calls_like "^systemctl .*(start|restart) (-- )?demo-app.service" 0

test_case "APP redeploy pulls every image from a registry, then restarts the main unit"
lpod demo redeploy --json && check '.ok'
calls "podman pull --quiet -- ghcr.io/example/demo:4" 1
calls "podman pull --quiet -- docker.io/library/valkey:9" 1
holds "redeploy didn't restart the main unit last" grep -qE '^systemctl --user restart (-- )?demo-app.service$' <(tail -n 1 "$LPOD_TEST_LOG")

test_case "APP redeploy skips images built on the host, and stops at a failed pull"
jq 'map(if .Names[0] == "demo-valkey" then .Image = "localhost/valkey:dev" else . end)' "${LPOD_TEST_HOST}/ps.json" > "${WORK}/ps.json"
mv "${WORK}/ps.json" "${LPOD_TEST_HOST}/ps.json"
lpod demo redeploy --json && check '.ok'
calls_like "^podman pull" 1
calls_like "^podman pull .*localhost" 0
jq 'map(if .Names[0] == "demo-valkey" then .Image = "docker.io/library/missing:1" else . end)' "${LPOD_TEST_HOST}/ps.json" > "${WORK}/ps.json"
mv "${WORK}/ps.json" "${LPOD_TEST_HOST}/ps.json"
forget_calls
lpod_status demo redeploy --json
exited_with 1
said "manifest unknown"
calls_like "^systemctl .*restart" 0

test_case "APP redeploy --no-block hands the work to a transient unit"
lpod demo redeploy --no-block --json && check '.ok'
calls_like "^systemd-run --quiet --collect --no-block --user --unit lpod-redeploy-demo (-- )?/.+ demo redeploy --json$" 1

# lpod runs its own binary there, not the bash script it hands other
# commands to...
calls "systemd-run --quiet --collect --no-block --user --unit lpod-redeploy-demo -- ${LPOD} demo redeploy --json" 1
calls_like "^(podman pull|systemctl .*restart)" 0

HELLO='{"files": [
    {"name": "hello.container", "content": "[Container]\nImage=docker.io/library/hello-world\nVolume=hello-data.volume:/data\n"},
    {"name": "hello-data.volume", "content": "[Volume]\n"}
]}'
INSTALLED="${XDG_CONFIG_HOME}/containers/systemd"

test_case "quadlet check lists the units the files generate, next to the installed Quadlets"
mkdir -p "$INSTALLED"
printf '[Container]\nImagee=docker.io/library/broken\n' > "${INSTALLED}/broken.container"
printf '[Container]\nImage=docker.io/library/valkey:9\n' > "${INSTALLED}/demo-valkey.container"
lpod quadlet check --stdin --json <<< "$HELLO"
check '. == {"contract": 1, "valid": true, "errors": [], "units": ["hello.service", "hello-data-volume.service"], "host_access": []}'
keeps_contract quadlet-check '.'
calls "quadlet -dryrun -user" 1
holds "quadlet check left its files with the installed Quadlets" test ! -e "${INSTALLED}/hello.container"

test_case "quadlet check finds the installed Quadlets the files refer to"
mkdir -p "$INSTALLED"
printf '[Network]\n' > "${INSTALLED}/demo.network"
lpod quadlet check --stdin --json <<< '{"files": [{"name": "hello.container", "content": "[Container]\nImage=docker.io/library/hello-world\nNetwork=demo.network\n"}]}'
check '.valid and .units == ["hello.service"]'
lpod quadlet check --stdin --json <<< '{"files": [{"name": "hello.container", "content": "[Container]\nImage=docker.io/library/hello-world\nNetwork=gone.network\n"}]}'
check '.valid == false and .errors == ["converting \"hello.container\": requested Quadlet unit gone.network was not found"]'

test_case "quadlet check reports the generator's errors about the files, without the lines that load them"
lpod quadlet check --stdin --json <<< '{"files": [{"name": "hello.container", "content": "[Container]\nImagee=docker.io/library/hello-world\n"}]}'
check '. == {"contract": 1, "valid": false, "errors": ["converting \"hello.container\": unsupported key '"'"'Imagee'"'"' in group '"'"'Container'"'"'"], "units": [], "host_access": []}'
keeps_contract quadlet-check-invalid '.'

# lpod goes by an installed unit's SourcePath=, and by the file's name in
# quotes in an error, not by names that start with or contain a file's...
mkdir -p "$INSTALLED"
printf '[Container]\nImage=docker.io/library/hello-world\n' > "${INSTALLED}/hello-world.container"
printf '[Container]\nImagee=docker.io/library/broken\n' > "${INSTALLED}/xhello.container"
lpod quadlet check --stdin --json <<< '{"files": [{"name": "hello.container", "content": "[Container]\nImage=docker.io/library/hello-world\n"}]}'
check '. == {"contract": 1, "valid": true, "errors": [], "units": ["hello.service"], "host_access": []}'

test_case "quadlet check shows what the files reach on the host, and refuses none of it"
lpod quadlet check --stdin --json <<< '{"files": [
    {"name": "web.container", "content": "[Container]\nImage=docker.io/library/nginx\nVolume=web-cache:/cache\nVolume=%h/Code:/app:Z\nAddDevice=/dev/dri\nPodmanArgs=-v /:/host\n\n[Service]\nExecStartPre=/bin/true\n"},
    {"name": "web-data.volume", "content": "[Volume]\nType=none\nOptions=bind\nDevice=%h/data\n"}
]}'
check '.valid and .units == ["web.service", "web-data-volume.service"]'
check '[.host_access[] | [.file, .kind, .key, .value]] == [
    ["web.container", "bind", "Volume", "%h/Code:/app:Z"],
    ["web.container", "device", "AddDevice", "/dev/dri"],
    ["web.container", "podman_args", "PodmanArgs", "-v /:/host"],
    ["web.container", "command", "ExecStartPre", "/bin/true"],
    ["web-data.volume", "bind", "Device", "%h/data"]
]'
keeps_contract quadlet-check '.host_access[0]'

# lpod reads it from the files, so a file the generator refuses shows it
# too...
lpod quadlet check --stdin --json <<< '{"files": [{"name": "web.container", "content": "[Container]\nImagee=docker.io/library/nginx\nVolume=/srv:/srv\n"}]}'
check '.valid == false and .host_access == [{"file": "web.container", "kind": "bind", "key": "Volume", "value": "/srv:/srv"}]'

# A drop-in that comes with a Quadlet, as "quadlet fetch" names it, counts
# too. "quadlet install" takes none...
DROPIN='{"files": [
    {"name": "web.container", "content": "[Container]\nImage=docker.io/library/nginx\n"},
    {"name": "web.container.d/local.conf", "content": "[Service]\nExecStartPre=/bin/true\n"},
    {"name": "web.network", "content": "[Network]\n\n[Service]\nExecStartPre=/bin/false\n"}
]}'
lpod quadlet check --stdin --json <<< "$DROPIN"
check '.valid and [.host_access[] | [.file, .kind, .key, .value]] == [
    ["web.container.d/local.conf", "command", "ExecStartPre", "/bin/true"],
    ["web.network", "command", "ExecStartPre", "/bin/false"]
]'
lpod_status quadlet install web --stdin --json <<< "$DROPIN"
exited_with 1
said "Invalid Quadlet file name: web.container.d/local.conf."
lpod_status quadlet check --stdin --json <<< '{"files": [{"name": "web.container.d/local.conf", "content": "[Container]\n"}]}'
exited_with 1
said "web.container.d/local.conf is a drop-in of web.container, which isn't on stdin."

test_case "quadlet check and install refuse a file name that isn't a plain Quadlet's, before writing anything"

for NAME in ../hello.container hello.container.d/lpod-ondemand.conf hello.container.d/../x.conf ../hello.container.d/x.conf .hidden.container hello.conf hello; do
    for COMMAND in "check" "install hello"; do
        # shellcheck disable=SC2086
        lpod_status quadlet $COMMAND --stdin --json < <(jq -n --arg name "$NAME" '{files: [{name: $name, content: "[Container]\n"}]}')
        exited_with 1
        said "Invalid Quadlet file name: ${NAME}."
    done
done

lpod_status quadlet check --stdin --json <<< '{"files": []}'
exited_with 1
said 'Pass {"files": [{"name": ..., "content": ...}]} on stdin.'
calls_like "^(quadlet|podman quadlet install)" 0

test_case "quadlet install installs the files as an application, byte for byte"
lpod quadlet install hello --stdin --json < <(jq -n '{files: [
    {name: "hello.container", content: "[Container]\nImage=docker.io/library/hello-world\nExec=sh -c '"'"'echo \"$HOME\" $(id)'"'"'"},
    {name: "hello.env", content: "GREETING=hi\n"}
]}') && check '.ok'
calls_like "^podman quadlet install --application=hello --replace=false (-- )?/.+/hello$" 1
holds "hello.container changed on its way" cmp -s <(printf '%s' "[Container]
Image=docker.io/library/hello-world
Exec=sh -c 'echo \"\$HOME\" \$(id)'") "${LPOD_TEST_HOST}/quadlets/hello.container"
holds "hello.env wasn't installed" test -f "${LPOD_TEST_HOST}/quadlets/hello.env"
calls_like "^systemctl .*start" 0

test_case "quadlet install --start starts the application's units, without waiting"
lpod quadlet install hello --start --stdin --json < <(jq '.files += [
    {name: "hello.network", content: "[Network]\n"},
    {name: "hello.image", content: "[Image]\nImage=docker.io/library/hello-world\n"}
]' <<< "$HELLO") && check '.ok'
STARTED="$(sed -n 's/^systemctl --user --no-block start \(-- \)\{0,1\}//p' "$LPOD_TEST_LOG" | tr ' ' '\n' | LC_ALL=C sort | tr '\n' ' ')"
holds "started ${STARTED:-nothing}" test "$STARTED" == "hello-data-volume.service hello-network.service hello.service "

test_case "quadlet install only replaces an application's files with --replace"
lpod quadlet install hello --stdin --json <<< "$HELLO"
lpod_status quadlet install hello --stdin --json <<< "$HELLO"
exited_with 1
said "a Quadlet with name hello"
lpod quadlet install hello --replace --stdin --json <<< "$HELLO" && check '.ok'
calls_like "^podman quadlet install --application=hello --replace=true " 1

test_case "quadlet install refuses an application name that's an option, a path or a Quadlet's, and files not on stdin"

for APPLICATION in -rf ../hello hello/world hello.container ""; do
    lpod_status quadlet install "$APPLICATION" --stdin --json <<< "$HELLO"
    exited_with 1
    said "Invalid application name: ${APPLICATION}."
done

lpod_status quadlet install hello --json <<< "$HELLO"
exited_with 1
said "--stdin"
lpod_status quadlet install hello --stdin --force --json <<< "$HELLO"
exited_with 1
said "Unknown option: --force"
calls_like "^podman quadlet install" 0

test_case "quadlet fetch returns a directory's files and the nearest pods.yml"
REPOSITORY="${LPOD_TEST_HOST}/repositories/catalog"
mkdir -p "${REPOSITORY}/nextcloud/config" "${REPOSITORY}/testing/nextcloud/next" "${REPOSITORY}/many" "${REPOSITORY}/big"
printf 'name: catalog\n' > "${REPOSITORY}/pods.yml"
printf 'name: nextcloud\n' > "${REPOSITORY}/nextcloud/pods.yml"
printf '[Pod]\n' > "${REPOSITORY}/nextcloud/nextcloud.pod"
printf '[Container]\nPod=nextcloud.pod\n' > "${REPOSITORY}/nextcloud/nextcloud-db.container"
printf '[Container]\nPod=nextcloud.pod\n' > "${REPOSITORY}/nextcloud/nextcloud-app.container"
printf 'SECRET=x\n' > "${REPOSITORY}/nextcloud/.env"
printf 'not a file of this directory\n' > "${REPOSITORY}/nextcloud/config/app.yml"
# A Quadlet's drop-ins follow it, but not lpod's own or a file that isn't a
# drop-in...
mkdir -p "${REPOSITORY}/nextcloud/nextcloud-app.container.d" "${REPOSITORY}/nextcloud/gone.container.d"
printf '[Container]\nMemory=1G\n' > "${REPOSITORY}/nextcloud/nextcloud-app.container.d/memory.conf"
printf '[Unit]\n' > "${REPOSITORY}/nextcloud/nextcloud-app.container.d/lpod-timer.conf"
printf 'notes\n' > "${REPOSITORY}/nextcloud/nextcloud-app.container.d/notes.txt"
printf '[Container]\n' > "${REPOSITORY}/nextcloud/gone.container.d/memory.conf"
printf 'name: testing\n' > "${REPOSITORY}/testing/pods.yml"
printf '[Container]\n' > "${REPOSITORY}/testing/nextcloud/next/nextcloud.container"
head -c 70000 /dev/zero | tr '\0' '#' > "${REPOSITORY}/big/pods.yml"
head -c 300000 /dev/zero | tr '\0' '#' > "${REPOSITORY}/big/big.container"
printf '[Container]\n' > "${REPOSITORY}/big/small.container"

for I in $(seq -w 1 60); do
    printf '[Container]\n' > "${REPOSITORY}/many/app-${I}.container"
done

lpod quadlet fetch https://example.test/catalog.git --ref v2 --path nextcloud/ --json
check '.manifest == "name: nextcloud\n" and .manifest_path == "nextcloud"'
check '[.files[].name] == ["nextcloud-app.container", "nextcloud-app.container.d/memory.conf", "nextcloud-db.container", "nextcloud.pod", "pods.yml"]'
check '.files[1].content == "[Container]\nMemory=1G\n"'
check '.files[0].content == "[Container]\nPod=nextcloud.pod\n"'
check '.files[0] | keys == ["content", "effective", "name"]'

# A Quadlet has its directives with its drop-ins merged in, and any other
# file none...
check '.files[0].effective == {"Container": {"Pod": ["nextcloud.pod"], "Memory": ["1G"]}}'
check '.files[1].effective == null and .files[4].effective == null'
keeps_contract quadlet-fetch '.'
keeps_contract quadlet-fetch '.files[0]'
calls_like "^git .*clone --quiet --depth 1 --branch v2 -- https://example.test/catalog.git " 1
lpod quadlet fetch https://example.test/catalog.git --ref v2 --path testing/nextcloud/next --json
check '.manifest == "name: testing\n" and .manifest_path == "testing" and [.files[].name] == ["nextcloud.container"]'
lpod quadlet fetch https://example.test/catalog.git --ref v2 --path many --json
check '.manifest == "name: catalog\n" and .manifest_path == "" and (.files | length) == 50 and .files[-1].name == "app-50.container"'
keeps_contract quadlet-fetch-manifest '.'
lpod quadlet fetch https://example.test/catalog.git --ref v2 --path big --json
# A pods.yml over 64 KiB isn't the manifest, but it's still one of the files...
check '.manifest == "name: catalog\n" and [.files[].name] == ["pods.yml", "small.container"]'

test_case "quadlet fetch without a pods.yml, and of a repository, branch or directory that isn't there"
mkdir -p "${LPOD_TEST_HOST}/repositories/bare/hello"
printf '[Container]\n' > "${LPOD_TEST_HOST}/repositories/bare/hello/hello.container"
lpod quadlet fetch https://example.test/bare.git --ref main --path hello --json
check '.manifest == null and .manifest_path == null and [.files[].name] == ["hello.container"]'
lpod quadlet fetch https://example.test/bare.git --ref main --json
check '.manifest == null and .files == []'
lpod_status quadlet fetch https://example.test/missing.git --ref main --json
exited_with 1
said "not found"
lpod_status quadlet fetch https://example.test/bare.git --ref main --path goodbye --json
exited_with 1
said "goodbye is not a directory in the repository."
lpod_status quadlet fetch https://example.test/bare.git --ref main --depth 1 --json
exited_with 1
said "Unknown option: --depth"

test_case "quadlet catalog returns the pods.yml of each directory at the root"
REPOSITORY="${LPOD_TEST_HOST}/repositories/quadlets"
mkdir -p "${REPOSITORY}/jellyfin" "${REPOSITORY}/mariadb" "${REPOSITORY}/empty" "${REPOSITORY}/.github" "${REPOSITORY}/big" "${WORK}/outside-catalog"
printf 'name: root\n' > "${REPOSITORY}/pods.yml"
printf 'name: jellyfin\n' > "${REPOSITORY}/jellyfin/pods.yml"
printf 'name: mariadb\n' > "${REPOSITORY}/mariadb/pods.yml"
printf '[Container]\n' > "${REPOSITORY}/empty/empty.container"
printf 'name: hidden\n' > "${REPOSITORY}/.github/pods.yml"
head -c 70000 /dev/zero | tr '\0' '#' > "${REPOSITORY}/big/pods.yml"
printf 'name: host\n' > "${WORK}/outside-catalog/pods.yml"
ln -s "${WORK}/outside-catalog" "${REPOSITORY}/linked"
lpod quadlet catalog https://example.test/quadlets.git --ref v3 --json
check '.commit == "abc1234" and [.applications[].path] == ["jellyfin", "mariadb"] and .applications[0].manifest == "name: jellyfin\n"'
keeps_contract quadlet-catalog '.'
keeps_contract quadlet-catalog '.applications[0]'
calls_like "^git .*clone --quiet --depth 1 --branch v3 -- https://example.test/quadlets.git " 1
lpod_status quadlet catalog https://example.test/quadlets.git --ref --upload-pack=touch --json
exited_with 1
calls_like "^git .*upload-pack" 0

test_case "quadlet head and tags read the repository's refs without cloning"
mkdir -p "${LPOD_TEST_HOST}/repositories"
printf '%s\t%s\n' \
    c41e9a2d7f0b6e3a9c85d1f4b2e7a6c3d9f08e15 refs/heads/main \
    1111111aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa refs/tags/v3.0.0 \
    2222222bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb refs/tags/v3.2.0 \
    c41e9a2ccccccccccccccccccccccccccccccccc 'refs/tags/v3.2.0^{}' \
    8b03d17ddddddddddddddddddddddddddddddddd refs/tags/v3.2.0-rc.1 \
    a41f9c2eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee refs/tags/v3.10.0 \
    0000000fffffffffffffffffffffffffffffffff refs/tags/--upload-pack > "${LPOD_TEST_HOST}/repositories/quadlets.refs"
lpod quadlet head https://example.test/quadlets.git --ref main --json
check '. == {"contract": 1, "branch": "main", "commit": "c41e9a2d7f0b6e3a9c85d1f4b2e7a6c3d9f08e15"}'
keeps_contract quadlet-head '.'
calls_like "^git .*ls-remote --heads -- https://example.test/quadlets.git refs/heads/main$" 1
lpod quadlet head https://example.test/quadlets.git --ref v3.2.0 --json
check '.commit == null'
lpod_status quadlet head https://example.test/quadlets.git --json
exited_with 1
said "Pass the branch with --ref."
lpod quadlet tags https://example.test/quadlets.git --json
check '.tags == [
    {"name": "v3.10.0", "commit": "a41f9c2"},
    {"name": "v3.2.0", "commit": "c41e9a2"},
    {"name": "v3.2.0-rc.1", "commit": "8b03d17"},
    {"name": "v3.0.0", "commit": "1111111"}
]'
keeps_contract quadlet-tags '.'
keeps_contract quadlet-tags '.tags[0]'
calls_like "^git .*ls-remote --tags -- https://example.test/quadlets.git$" 1
calls_like "^git .*clone" 0
lpod_status quadlet tags file:///etc --json
exited_with 1
said "Use an https://, ssh:// or git@ repository URL."

test_case "quadlet changes says which directories of a branch changed since a commit, with one clone"
REPOSITORY="${LPOD_TEST_HOST}/repositories/catalog"
mkdir -p "${REPOSITORY}/adguardhome" "${REPOSITORY}/memos" "${REPOSITORY}/nested/apps/web"
printf '[Container]\n' > "${REPOSITORY}/adguardhome/adguardhome.container"
printf 'name: adguardhome\n' > "${REPOSITORY}/adguardhome/pods.yml"
printf '[Container]\n' > "${REPOSITORY}/memos/memos.container"
printf 'name: memos\n' > "${REPOSITORY}/memos/pods.yml"
printf 'name: nested\n' > "${REPOSITORY}/nested/pods.yml"
printf '[Container]\n' > "${REPOSITORY}/nested/apps/web/web.container"
printf '%s\t%s\n' \
    6d41e3e0c2b1a9f87d6e5c4b3a29180f7e6d5c4b 'adguardhome/adguardhome.container' \
    5c2a8e1b9d0f3a4c6e7b8d9f0a1b2c3d4e5f6a7b 'nested/pods.yml gone/gone.container' \
    abef84e36f0201bc55476ffe0e85b4c64d9294b3 'README.md' \
    1f0c9e2a7b3d4c5e6f708192a3b4c5d6e7f80912 'adguardhome/adguardhome.container adguardhome/pods.yml memos/memos.container memos/pods.yml nested/pods.yml nested/apps/web/web.container gone/gone.container' \
    > "${LPOD_TEST_HOST}/repositories/catalog.history"
lpod quadlet changes https://example.test/catalog.git --ref main --stdin --json <<< '{"paths": [
    {"path": "adguardhome", "since": "abef84e"},
    {"path": "memos", "since": "abef84e36f0201bc55476ffe0e85b4c64d9294b3"},
    {"path": "gone", "since": "abef84e"},
    {"path": "memos", "since": "fedcba9"},
    {"path": "nested/apps/web/", "since": "abef84e"},
    {"path": "nested/apps/web", "since": "5c2a8e1"}
]}'
check '.branch == "main" and .commit == "6d41e3e0c2b1a9f87d6e5c4b3a29180f7e6d5c4b"'
check '.paths[0] == {"path": "adguardhome", "since": "abef84e", "changed": true, "commit": "6d41e3e0c2b1a9f87d6e5c4b3a29180f7e6d5c4b"}'
check '.paths[1] == {"path": "memos", "since": "abef84e36f0201bc55476ffe0e85b4c64d9294b3", "changed": false, "commit": "1f0c9e2a7b3d4c5e6f708192a3b4c5d6e7f80912"}'
# A directory that's gone has changed, and has no newest commit...
check '.paths[2] == {"path": "gone", "since": "abef84e", "changed": true, "commit": null}'
# A commit the branch doesn't have, such as after a force-push...
check '.paths[3].changed == true and .paths[3].commit == "1f0c9e2a7b3d4c5e6f708192a3b4c5d6e7f80912"'
# Only the pods.yml above the directory changed, which is its nearest...
check '.paths[4] == {"path": "nested/apps/web/", "since": "abef84e", "changed": true, "commit": "5c2a8e1b9d0f3a4c6e7b8d9f0a1b2c3d4e5f6a7b"}'
check '.paths[5].changed == false'
keeps_contract quadlet-changes '.'
keeps_contract quadlet-changes '.paths[0]'
calls_like "^git .*clone .*--filter=blob:none" 1
calls_like "^git .*clone --quiet --filter=blob:none --no-checkout --single-branch --branch main -- https://example.test/catalog.git " 1
calls_like "^git .*clone" 1
calls_like "^git .*ls-tree" 1
# Each commit is resolved and checked once, whatever the number of paths...
calls_like "^git .*rev-parse --verify --quiet abef84e\^\{commit\}$" 1
calls_like "^git .*merge-base --is-ancestor" 3

test_case "quadlet changes refuses paths and commits before cloning"
TOO_MANY="{\"paths\": [$(for _ in $(seq 201); do printf '{"path": "memos", "since": "abef84e"},'; done | sed 's/,$//')]}"
for INPUT in \
    '{"paths": [{"path": "memos", "since": "abef84"}]}' \
    '{"paths": [{"path": "memos", "since": "--all"}]}' \
    '{"paths": [{"path": "memos/../..", "since": "abef84e"}]}' \
    '{"paths": []}'; do
    lpod_status quadlet changes https://example.test/catalog.git --ref main --stdin --json <<< "$INPUT"
    exited_with 1
done
lpod_status quadlet changes https://example.test/catalog.git --ref main --stdin --json <<< '{"paths": [{"path": "memos", "since": "HEAD~1"}]}'
exited_with 1
said "Invalid commit: HEAD~1."
lpod_status quadlet changes https://example.test/catalog.git --ref main --stdin --json <<< '{"paths": [{"path": "../etc", "since": "abef84e"}]}'
exited_with 1
said "Invalid directory: ../etc."
lpod_status quadlet changes https://example.test/catalog.git --ref main --stdin --json <<< "$TOO_MANY"
exited_with 1
said "with 1 to 200 paths"
lpod_status quadlet changes https://example.test/catalog.git --ref main --json <<< '{"paths": [{"path": "memos", "since": "abef84e"}]}'
exited_with 1
said "Pass the paths on stdin, with --stdin."
lpod_status quadlet changes https://example.test/catalog.git --stdin --json <<< '{"paths": [{"path": "memos", "since": "abef84e"}]}'
exited_with 1
said "Pass the branch with --ref."
lpod_status quadlet changes https://example.test/catalog.git --ref --upload-pack=touch --stdin --json <<< '{"paths": [{"path": "memos", "since": "abef84e"}]}'
exited_with 1
calls_like "^git" 0

DROPINS="${LPOD_TEST_HOST}/quadlets/demo-app.container.d"

test_case "APP files write writes a drop-in next to the application's Quadlet, and reloads systemd"
lpod demo files write demo-app.container.d/memory.conf --stdin --json < <(printf '[Container]\nMemory=1g')
check ". == {\"contract\": 1, \"file\": {\"name\": \"demo-app.container.d/memory.conf\", \"path\": \"${DROPINS}/memory.conf\", \"content\": \"[Container]\\nMemory=1g\", \"unit\": null, \"effective\": null}}"
keeps_contract app-files-write '.file'
holds "the drop-in isn't readable by everyone" test "$(stat -c %a "${DROPINS}/memory.conf")" == 644
calls "systemctl --user daemon-reload" 1
lpod demo files write demo-app.container.d/memory.conf --stdin --json < <(printf '[Container]\nMemory=2g\n')
check '.file.content == "[Container]\nMemory=2g\n"'
holds "a temporary file was left behind" test -z "$(find "$DROPINS" -name '.lpod-write.*')"
lpod demo files --json
check 'any(.files[]; .name == "demo-app.container.d/memory.conf" and .content == "[Container]\nMemory=2g\n")'

test_case "APP files write takes up to 256 KiB, and leaves nothing behind when it's more"
lpod demo files write demo-app.container.d/big.conf --stdin --json < <(head -c 262144 /dev/zero | tr '\0' '#')
check '(.file.content | length) == 262144'
forget_calls
lpod_status demo files write demo-app.container.d/bigger.conf --stdin --json < <(head -c 262145 /dev/zero | tr '\0' '#')
exited_with 1
said "A drop-in can be 256 KiB at most."
holds "a drop-in over 256 KiB was left behind" test -z "$(find "$DROPINS" -name 'bigger.conf' -o -name '.lpod-write.*')"
calls "systemctl --user daemon-reload" 0

test_case "APP files write and remove refuse a name that isn't a drop-in of the application, or is lpod's own"
mkdir -p "${WORK}/elsewhere"
ln -sfn "${WORK}/elsewhere" "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d"

for NAME in demo-app.container.d/lpod-ondemand.conf demo-app.container.d/../../x.conf demo-app.container.d/sub/x.conf \
    demo-app.container.d/x.txt demo-app.container.d/.x.conf glance.container.d/x.conf demo-valkey.container.d/x.conf ../x.conf; do
    lpod_status demo files write "$NAME" --stdin --json < <(printf '[Container]\n')
    exited_with 1
    lpod_status demo files remove "$NAME" --json
    exited_with 1
done

said "isn't a file of demo."
lpod_status demo files write demo-app.container.d/lpod-timer.conf --stdin --json < <(printf '[Service]\n')
said "was written by lpod, so lpod's own command changes it."
lpod_status demo files write demo-valkey.container.d/x.conf --stdin --json < <(printf '[Service]\n')
said "is a symlink, which lpod leaves alone."
holds "a drop-in was written through a symlink" test -z "$(ls -A "${WORK}/elsewhere")"
calls "systemctl --user daemon-reload" 0

test_case "APP files write needs one name and stdin"
lpod_status demo files write demo-app.container.d/memory.conf --json < <(printf '[Container]\n')
exited_with 1
said "Usage: lpod APP files write NAME --stdin --json"
lpod_status demo files write demo-app.container.d/a.conf demo-app.container.d/b.conf --stdin --json < <(printf '[Container]\n')
exited_with 1
said "Write one drop-in at a time."
lpod_status demo files write demo-app.container.d/a.conf --stdin --force --json < <(printf '[Container]\n')
exited_with 1
said "Unknown option: --force"

# demo-app mounts a folder of the home directory at /etc/demo, through a
# drop-in, and a read-only one next to its Quadlet at /certs...
function mount_demo {
    mkdir -p "$DROPINS" "${HOME}/demo-config" "${LPOD_TEST_HOST}/quadlets/demo-certs"
    printf '[Container]\nVolume=%%h/demo-config:/etc/demo:rw,z\nVolume=./demo-certs:/certs:ro\n' > "${DROPINS}/mounts.conf"
}

test_case "APP mount write writes a file in a folder the main container bind-mounts, found through its Quadlet"
mount_demo
lpod demo mount write /etc/demo/sites/hello.conf --stdin --json < <(printf 'hello\n')
check ". == {\"contract\": 1, \"file\": {\"path\": \"/etc/demo/sites/hello.conf\", \"host\": \"${HOME}/demo-config/sites/hello.conf\"}}"
keeps_contract app-mount-write '.file'
holds "the file wasn't written on the host" test "$(cat "${HOME}/demo-config/sites/hello.conf")" == hello
holds "a temporary file was left behind" test -z "$(find "${HOME}/demo-config" -name '*.lpod-new')"
calls "systemctl --user daemon-reload" 0
calls_like "^podman (exec|start|run)" 0

test_case "APP mount read prints a file of a mount, or null without one"
mount_demo
printf 'old\n' > "${HOME}/demo-config/demo.conf"
printf 'cert\n' > "${LPOD_TEST_HOST}/quadlets/demo-certs/root.crt"
lpod demo mount read /etc/demo/demo.conf --json
check ". == {\"contract\": 1, \"file\": {\"path\": \"/etc/demo/demo.conf\", \"host\": \"${HOME}/demo-config/demo.conf\", \"content\": \"old\\n\"}}"
keeps_contract app-mount-read '.file'
lpod demo mount read /certs/root.crt --container demo-app --json
check '.file.content == "cert\n"'
lpod demo mount read /etc/demo/missing.conf --json
check '. == {"contract": 1, "file": null}'

test_case "APP mount rename moves a file within a mount, and remove removes files, skipping ones that are gone"
mount_demo
printf 'new\n' > "${HOME}/demo-config/.demo.conf.new"
printf 'old\n' > "${HOME}/demo-config/demo.conf"
lpod demo mount rename /etc/demo/.demo.conf.new /etc/demo/demo.conf --json
check '. == {"contract": 1, "ok": true}'
holds "the file wasn't replaced" test "$(cat "${HOME}/demo-config/demo.conf")" == new
lpod demo mount remove /etc/demo/demo.conf /etc/demo/gone.conf --json
check '. == {"contract": 1, "removed": ["/etc/demo/demo.conf"]}'
keeps_contract app-mount-remove '.'
holds "the file is still there" test ! -e "${HOME}/demo-config/demo.conf"

test_case "APP mount writes in a read-only mount, which is only read-only for the container"
mount_demo
lpod demo mount write /certs/root.crt --stdin --json < <(printf 'cert\n')
check ". == {\"contract\": 1, \"file\": {\"path\": \"/certs/root.crt\", \"host\": \"${LPOD_TEST_HOST}/quadlets/demo-certs/root.crt\"}}"
holds "the file wasn't written on the host" test "$(cat "${LPOD_TEST_HOST}/quadlets/demo-certs/root.crt")" == cert
lpod demo mount remove /certs/root.crt --json
check '. == {"contract": 1, "removed": ["/certs/root.crt"]}'

test_case "APP mount refuses paths outside the mounts or through a symlink, and changes nothing"
mount_demo
mkdir -p "${WORK}/elsewhere"
ln -sfn "${WORK}/elsewhere" "${HOME}/demo-config/linked"

for PATH_IN_CONTAINER in /etc/passwd /etc/demo /etc/demo/../passwd etc/demo/x /etc/demo/linked/x /data/x; do
    lpod_status demo mount write "$PATH_IN_CONTAINER" --stdin --json < <(printf 'x')
    exited_with 1
done

lpod_status demo mount write /etc/demo/linked/x --stdin --json < <(printf 'x')
said "goes through a symlink on the host, which lpod leaves alone."
lpod_status demo mount write /data/x --stdin --json < <(printf 'x')
said "isn't in a folder demo-app bind-mounts from the host."
holds "a file was written through a symlink" test -z "$(ls -A "${WORK}/elsewhere")"
lpod_status demo mount remove /etc/demo/x /etc/passwd --json
exited_with 1

test_case "APP mount takes another container of the application, and needs stdin to write"
mount_demo
lpod_status demo mount read /etc/demo/x --container demo-valkey --json
exited_with 1
said "isn't in a folder demo-valkey bind-mounts from the host."
lpod_status demo mount read /etc/demo/x --container glance --json
exited_with 1
said "glance isn't a container Quadlet of demo."
lpod_status demo mount write /etc/demo/x --json < <(printf 'x')
exited_with 1
said "Usage: lpod APP mount write PATH --stdin [--container NAME] --json"

test_case "APP files remove removes Quadlets and drop-ins, and reloads systemd once"
mkdir -p "$DROPINS"
printf '[Container]\n' > "${DROPINS}/old.conf"

# "podman quadlet rm" refuses a Quadlet of an application without
# --recursive, which would remove the whole application. lpod stops its
# unit and removes its file, as Podman removes each Quadlet of an
# application...
lpod demo files remove demo-valkey.container demo-app.container.d/old.conf --json
check '. == {"contract": 1, "removed": ["demo-valkey.container", "demo-app.container.d/old.conf"]}'
keeps_contract app-files-remove '.'
calls "systemctl --user stop -- demo-valkey.service" 1
calls_like "^podman quadlet rm" 0
calls "systemctl --user daemon-reload" 1
holds "old.conf is still there" test ! -e "${DROPINS}/old.conf"
holds "demo-valkey.container is still there" test ! -e "${LPOD_TEST_HOST}/quadlets/demo-valkey.container"
holds "demo-app.container went too" test -e "${LPOD_TEST_HOST}/quadlets/demo-app.container"

# A Quadlet installed on its own goes through podman quadlet rm...
lpod glance files remove glance.container --json
check '.removed == ["glance.container"]'
calls_like "^podman quadlet rm --force -- glance.container$" 1

test_case "APP secret add gives the main container a secret with a drop-in"
lpod demo secret add demo-key --type env --target APP_KEY --json && check '.ok'
holds "the secret's drop-in isn't as expected" test "$(cat "${DROPINS}/lpod-secret-demo-key.conf")" == $'[Container]\nSecret=demo-key,type=env,target=APP_KEY'
lpod demo secret add demo-cert --type mount --json && check '.ok'
holds "a mount secret's target isn't its name" grep -qx 'Secret=demo-cert,type=mount,target=demo-cert' "${DROPINS}/lpod-secret-demo-cert.conf"
calls "systemctl --user daemon-reload" 2
forget_calls

for ARGS in "--x --type env --target X" "demo-key --type env" "demo-key --type env --target 1X" "demo-key --type file" "demo-key --type mount --target a,b"; do
    # shellcheck disable=SC2086 # the flags are split on purpose
    lpod_status demo secret add $ARGS --json
    exited_with 1
done

lpod_status demo secret --json
exited_with 1
said "Usage: lpod APP secret add NAME"
calls_like "^systemctl --user daemon-reload" 0
holds "a refused secret add wrote a drop-in" test "$(find "$DROPINS" -name 'lpod-secret-*' | wc -l)" -eq 2

test_case "APP files remove removes nothing when one name isn't the application's"
mkdir -p "$DROPINS"
printf '[Container]\n' > "${DROPINS}/old.conf"

for NAMES in "demo-app.container.d/old.conf glance.container" "demo-valkey.container demo-app.container.d/gone.conf" "demo-valkey.container demo-app.container.d/lpod-timer.conf"; do
    # shellcheck disable=SC2086
    lpod_status demo files remove $NAMES --json
    exited_with 1
done

lpod_status demo files remove --json
exited_with 1
said "Usage: lpod APP files remove NAME... --json"
holds "old.conf was removed" test -f "${DROPINS}/old.conf"
calls_like "^(podman quadlet rm|systemctl --user daemon-reload)" 0

BACKUP_TIMER="${XDG_CONFIG_HOME}/systemd/user/demo-backup.timer"
TIMERS='{"timers": [
    {"name": "backup", "container": "demo-app", "on_calendar": ["daily", "Mon *-*-* 03:00"], "persistent": true, "randomized_delay_sec": "5min", "timeout_start_sec": "1h"},
    {"name": "warm", "container": "demo-valkey", "on_calendar": "*:0/15"}
]}'

test_case "APP timers set writes a timer for each container, and enables and starts them"
lpod demo timers set --stdin --json <<< "$TIMERS" && check '.ok'
holds "demo-backup.timer isn't as expected: $(cat "$BACKUP_TIMER")" cmp -s "$BACKUP_TIMER" <(cat <<'EOF'
# Written by "lpod demo timers set". See "Timers" in lpod's docs/commands.md.
# lpod-timer: {"app":"demo","name":"backup","container":"demo-app","service":"demo-app.service","on_calendar":["daily","Mon *-*-* 03:00"],"persistent":true,"randomized_delay_sec":"5min","timeout_start_sec":"1h"}
[Unit]
Description=demo backup timer

[Timer]
Unit=demo-app.service
OnCalendar=daily
OnCalendar=Mon *-*-* 03:00
Persistent=true
RandomizedDelaySec=5min

[Install]
WantedBy=timers.target
EOF
)
holds "demo-warm.timer has directives it wasn't given" test "$(grep -cE '^(Persistent|RandomizedDelaySec)=' "${XDG_CONFIG_HOME}/systemd/user/demo-warm.timer")" -eq 0
holds "the TimeoutStartSec drop-in isn't as expected" cmp -s "${DROPINS}/lpod-timer.conf" <(printf '# Written by "lpod demo timers set". See "Timers" in lpod'"'"'s docs/commands.md.\n[Service]\nTimeoutStartSec=1h\n')
holds "demo-valkey got a drop-in without a timeout" test ! -e "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d"
calls "systemctl --user daemon-reload" 1
calls_like "^systemctl --user enable (-- )?demo-backup.timer demo-warm.timer$" 1
calls_like "^systemctl --user restart (-- )?demo-backup.timer demo-warm.timer$" 1
lpod demo timers --json
check '[.timers[] | {name, container, service, on_calendar}] == [
    {"name": "backup", "container": "demo-app", "service": "demo-app.service", "on_calendar": ["daily", "Mon *-*-* 03:00"]},
    {"name": "warm", "container": "demo-valkey", "service": "demo-valkey.service", "on_calendar": ["*:0/15"]}
]'
keeps_contract app-timers '.timers[0]'

test_case "APP timers set replaces the timers, and remove removes them with their drop-ins"
lpod demo timers set --stdin --json <<< "$TIMERS"
forget_calls
lpod demo timers set --stdin --json <<< '{"timers": [{"name": "warm", "container": "demo-valkey", "on_calendar": "hourly"}]}' && check '.ok'
calls_like "^systemctl --user disable --now (-- )?demo-backup.timer$" 1
holds "demo-backup.timer is still there" test ! -e "$BACKUP_TIMER"
holds "the timer's drop-in directory is still there" test ! -e "$DROPINS"
holds "demo-warm.timer wasn't replaced" grep -qx 'OnCalendar=hourly' "${XDG_CONFIG_HOME}/systemd/user/demo-warm.timer"
lpod demo timers remove --json && check '.ok'
calls_like "^systemctl --user disable --now (-- )?demo-warm.timer$" 2
lpod demo timers --json
check '.timers == []'
lpod demo timers set --stdin --json <<< '{"timers": []}' && check '.ok'
calls_like "^systemctl --user enable" 1

test_case "APP timers run starts the timer's service without waiting"
lpod demo timers run backup --json && check '.ok'
calls_like "^systemctl --user --no-block start (-- )?demo-app.service$" 1
lpod_status demo timers run ghost --json
exited_with 1
said "demo has no timer named ghost."

test_case "APP timers set refuses timers it can't write, and changes nothing"
printf '[Timer]\nOnCalendar=daily\n' > "${XDG_CONFIG_HOME}/systemd/user/demo-nightly.timer"
cp "$BACKUP_TIMER" "${WORK}/backup.timer"

while IFS= read -r TIMER; do
    lpod_status demo timers set --stdin --json <<< "{\"timers\": [${TIMER}]}"
    exited_with 1
done <<'EOF'
{"name": "Backup", "container": "demo-app", "on_calendar": "daily"}
{"name": "../x", "container": "demo-app", "on_calendar": "daily"}
{"name": "backup", "container": "demo-app"}
{"name": "backup", "container": "demo-app", "on_calendar": []}
{"name": "backup", "container": "demo-app", "on_calendar": "daily\nExecStart=/bin/sh"}
{"name": "backup", "container": "glance", "on_calendar": "daily"}
{"name": "backup", "container": "demo-app", "on_calendar": "daily"}, {"name": "backup", "container": "demo-valkey", "on_calendar": "daily"}
{"name": "a", "container": "demo-app", "on_calendar": "daily"}, {"name": "b", "container": "demo-app", "on_calendar": "daily"}
{"name": "idle", "container": "demo-app", "on_calendar": "daily"}
{"name": "backup", "container": "demo-app", "on_calendar": "every tuesday"}
{"name": "backup", "container": "demo-app", "on_calendar": "-h"}
{"name": "backup", "container": "demo-app", "on_calendar": "daily", "persistent": "yes"}
{"name": "backup", "container": "demo-app", "on_calendar": "daily", "randomized_delay_sec": "5parsecs"}
{"name": "backup", "container": "demo-app", "on_calendar": "daily", "timeout_start_sec": "1h; rm -rf"}
{"name": "nightly", "container": "demo-app", "on_calendar": "daily"}
EOF

said "demo-nightly.timer is already there, and lpod timers didn't write it."
lpod_status demo timers set --stdin --json < <(jq -n '{timers: [range(21) | {name: "t\(.)", container: "demo-app", on_calendar: "daily"}]}')
exited_with 1
said "At most 20 timers."
lpod_status demo timers set --stdin --json <<< 'not json'
exited_with 1
lpod_status demo timers set --json <<< "$TIMERS"
exited_with 1
said "--stdin"
holds "a refused set changed demo-backup.timer" cmp -s "$BACKUP_TIMER" "${WORK}/backup.timer"
calls_like "^systemctl --user (daemon-reload|enable|restart|disable)" 0
calls_like "^systemd-analyze calendar -- -h" 0

test_case "APP timers lists only the application's own timers, in one call to systemctl"
printf '%s\n' '# lpod-timer: {"app": "demo-x", "name": "other", "container": "demo-x", "service": "demo-x.service", "on_calendar": ["daily"]}' \
    > "${XDG_CONFIG_HOME}/systemd/user/demo-x-other.timer"
printf '[Timer]\nOnCalendar=daily\n' > "${XDG_CONFIG_HOME}/systemd/user/demo-nightly.timer"
lpod demo timers --json
check '[.timers[].name] == ["backup"]'

# lpod asks systemctl once for all the timers, and splits an on_calendar
# written as one string...
check '.timers[0].on_calendar == ["daily"]'
calls_like "^systemctl" 1
calls_like "^podman (ps|stats)" 0

SUSPEND_UNITS="${XDG_CONFIG_HOME}/systemd/user"
SUSPEND_STATE="${HOME}/.local/state/lpod/suspend/demo.json"
export VISITS="${WORK}/visits/demo.log"
SUSPEND="{\"containers\": [\"demo-valkey\"], \"after\": \"15min\", \"visits\": \"${VISITS}\"}"

test_case "APP suspend status says it's off until enable writes its units and starts its timer"
rm -rf "${HOME}/.local/state/lpod"
lpod demo suspend status --json
check '.suspend == {"enabled": false, "containers": [], "after": null, "idle_command": null, "visits": null, "paused": [], "paused_at": null, "last": null}'
lpod demo suspend enable --stdin --json <<< "$SUSPEND" && check '.ok'
calls "systemctl --user daemon-reload" 1
calls_like "^systemctl --user enable --now (-- )?demo-suspend.timer$" 1

for UNIT in demo-suspend.timer demo-suspend.service demo-suspend-wake.service demo-suspend.path; do
    holds "${UNIT} wasn't written" test -f "${SUSPEND_UNITS}/${UNIT}"
done

holds "demo-suspend.service doesn't run tick" grep -qx "ExecStart=\"${LPOD}\" demo suspend tick --json" "${SUSPEND_UNITS}/demo-suspend.service"

for UNIT in demo-suspend.service demo-suspend-wake.service; do
    holds "${UNIT} logs below notice" grep -qx "LogLevelMax=notice" "${SUSPEND_UNITS}/${UNIT}"
    holds "${UNIT} doesn't log its errors as errors" grep -qx "SyslogLevel=err" "${SUSPEND_UNITS}/${UNIT}"
done

holds "demo-suspend.path doesn't watch the visits" grep -qx "PathModified=${VISITS}" "${SUSPEND_UNITS}/demo-suspend.path"
lpod demo suspend status --json
# shellcheck disable=SC2016 # $ENV is jq's...
check '.suspend | .enabled and .containers == ["demo-valkey"] and .after == "15min" and .visits == $ENV.VISITS and .paused == [] and .last == null'
keeps_contract suspend-status '.suspend'

test_case "APP suspend containers lists what can pause but the main container, with the units that need each"
lpod demo suspend containers --json
check '.containers == [{"name": "demo-valkey", "unit": "demo-valkey.service", "needed_by": []}]'
keeps_contract suspend-containers '.containers[0]'
calls_like "^systemctl --user show " 1
calls_like "^podman " 1
printf 'Requires=demo-valkey.service demo-network.service\nBindsTo=demo-valkey.service\n' >> "${LPOD_TEST_HOST}/units/demo-app.service"
lpod demo suspend containers --json
check '.containers == [{"name": "demo-valkey", "unit": "demo-valkey.service", "needed_by": ["demo-app.service"]}]'

test_case "APP suspend enable refuses settings it can't use, and while on-demand is on"
while IFS= read -r SETTINGS; do
    lpod_status demo suspend enable --stdin --json <<< "$SETTINGS"
    exited_with 1
done <<'CASES'
nonsense
{"containers": ["demo-app"], "after": "15min", "visits": "/tmp/demo.log"}
{"containers": ["glance"], "after": "15min", "visits": "/tmp/demo.log"}
{"containers": ["demo-valkey"], "after": "30s", "visits": "/tmp/demo.log"}
{"containers": ["demo-valkey"], "after": "15min", "visits": "demo.log"}
{"containers": ["demo-valkey"], "after": "15min", "visits": "/tmp/demo\nExecStart=/bin/sh"}
{"containers": ["demo-valkey"], "after": "15min", "idle_command": {"container": "glance", "command": "true"}, "visits": "/tmp/demo.log"}
CASES

lpod_status demo suspend enable --json <<< "$SUSPEND"
exited_with 1
said "with --stdin"
calls_like "^systemctl" 0

test_case "APP suspend enable takes the application off on-demand first, which suspend replaces"
printf '# lpod-ondemand: {"port": 8000, "workers": ["demo-valkey"], "schedule": {"container": "demo-valkey", "at": ["01:00"], "environment": {}}}\n[Socket]\nListenStream=8000\n' > "${SUSPEND_UNITS}/demo-ondemand.socket"
for UNIT in demo-ondemand.service demo-idle.timer demo-idle.service demo-valkey.timer; do
    printf '[Unit]\n' > "${SUSPEND_UNITS}/${UNIT}"
done
mkdir -p "${LPOD_TEST_HOST}/quadlets/demo-app.container.d"
printf '[Unit]\nStopWhenUnneeded=yes\n' > "${LPOD_TEST_HOST}/quadlets/demo-app.container.d/lpod-ondemand.conf"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
check '. == {"contract": 1, "ok": true}'
for UNIT in demo-ondemand.socket demo-ondemand.service demo-idle.timer demo-idle.service demo-valkey.timer; do
    holds "${UNIT} is still there" test ! -e "${SUSPEND_UNITS}/${UNIT}"
done
holds "on-demand's drop-in is still there" test ! -e "${LPOD_TEST_HOST}/quadlets/demo-app.container.d"
holds "suspend's timer wasn't written" test -e "${SUSPEND_UNITS}/demo-suspend.timer"
calls_like "^systemctl --user disable --now (-- )?demo-ondemand.socket$" 1
calls_like "^systemctl --user --no-block restart (-- )?demo-app.service$" 1
calls_like "^systemctl --user --no-block start (-- )?demo-valkey.service$" 1

test_case "APP suspend tick pauses the containers once it's quiet, and wake starts them again"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
forget_calls
lpod demo suspend tick --json && notice && check '.action == "pause" and .containers == ["demo-valkey"]'
calls_like "^systemctl --user stop (-- )?demo-valkey.service$" 1
calls_like "^systemctl --user --no-block start (-- )?demo-suspend.path$" 1
calls "systemctl --user daemon-reload" 0
holds "the state isn't only the owner's" test "$(stat -c %a "$SUSPEND_STATE")" == 600
lpod demo suspend status --json
check '.suspend | .paused == ["demo-valkey"] and .paused_at != null and .last.action == "pause"'
lpod demo suspend tick --json && prints_nothing
calls_like "^systemctl --user stop" 1
lpod demo suspend status --json
check '.suspend.last | .action == "keep" and .reason == "still quiet"'
forget_calls
lpod demo suspend wake --json && notice && check '.action == "wake" and .containers == ["demo-valkey"]'
calls_like "^systemctl --user --no-block stop (-- )?demo-suspend.path$" 1
calls_like "^systemctl --user start (-- )?demo-valkey.service$" 1
lpod demo suspend status --json
check '.suspend | .paused == [] and .paused_at == null and .last.action == "wake"'

test_case "APP suspend wake that fails is the last decision, and names the units it needs that failed"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
lpod demo suspend tick --json
printf 'StartFails=dependency\nRequires=demo-build.service\n' >> "${LPOD_TEST_HOST}/units/demo-valkey.service"
printf 'Id=demo-build.service\nActiveState=failed\nSubState=failed\nResult=exit-code\n' > "${LPOD_TEST_HOST}/units/demo-build.service"
forget_calls
lpod_status demo suspend wake --json
exited_with 1
said "A dependency job for demo-valkey.service failed"
said "The units it needs that failed: demo-build.service (exit-code)"
calls_like "^systemctl --user reset-failed" 0
lpod demo suspend status --json
check '.suspend | .paused == ["demo-valkey"] and .last.action == "wake" and .last.containers == ["demo-valkey"] and (.last.reason | startswith("couldn'"'"'t wake them: "))'
keeps_contract suspend-status '.suspend'

# Once a wake works, the wake unit's failed state goes...
sed -i '/^StartFails=/d' "${LPOD_TEST_HOST}/units/demo-valkey.service"
forget_calls
lpod demo suspend wake --json && notice && check '.action == "wake"'
calls_like "^systemctl --user reset-failed (-- )?demo-suspend-wake.service$" 1

test_case "APP suspend tick keeps what runs while there were visits"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
mkdir -p "${WORK}/visits" && : > "$VISITS"
forget_calls
lpod demo suspend tick --json && prints_nothing
calls_like "^systemctl --user (--no-block )?(stop|start)" 0
lpod demo suspend status --json
check '.suspend.last.action == "keep"'
rm -f "$VISITS"

test_case "APP suspend tick writes units an older lpod wrote again, and reloads systemd once"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
sed -i '/^LogLevelMax=/d; /^SyslogLevel=/d' "${SUSPEND_UNITS}/demo-suspend.service" "${SUSPEND_UNITS}/demo-suspend-wake.service"
sed -i 's|^ExecStart=.*$|ExecStart="/old/lpod" demo suspend wake --json|' "${SUSPEND_UNITS}/demo-suspend-wake.service"
mkdir -p "${WORK}/visits" && : > "$VISITS"
forget_calls
lpod demo suspend tick --json && prints_nothing
calls "systemctl --user daemon-reload" 1
holds "demo-suspend.service wasn't written again" grep -qx "LogLevelMax=notice" "${SUSPEND_UNITS}/demo-suspend.service"
holds "demo-suspend-wake.service doesn't run this lpod" grep -qx "ExecStart=\"${LPOD}\" demo suspend wake --json" "${SUSPEND_UNITS}/demo-suspend-wake.service"
forget_calls
lpod demo suspend tick --json && prints_nothing
calls "systemctl --user daemon-reload" 0
rm -f "$VISITS"

test_case "APP down forgets what suspend paused, so a visit doesn't start it"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
lpod demo suspend tick --json
forget_calls
lpod demo down --json && check '.ok'
calls_like "^systemctl --user stop (-- )?demo-app.service demo-valkey.service demo-suspend.path$" 1
holds "the state is still there" test ! -e "$SUSPEND_STATE"
lpod demo suspend wake --json && prints_nothing
calls_like "^systemctl --user start" 0

test_case "APP down --force kills a tick of suspend that's stuck, before it stops the application"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
forget_calls
lpod demo down --force --json && check '.ok'
calls_like "^systemctl --user kill --signal=SIGKILL (-- )?demo-suspend.service demo-suspend-wake.service$" 1

test_case "APP suspend disable and APP down wait for a tick that runs"

for COMMAND in "suspend disable" down; do
    lpod demo suspend enable --stdin --json <<< "$SUSPEND"
    exec {LOCK}> "${SUSPEND_STATE}.lock"
    flock "$LOCK"
    # shellcheck disable=SC2086
    (cd "$HOME" && exec {LOCK}>&- && "$LPOD" demo $COMMAND --json > /dev/null 2>&1; : > "${WORK}/done") &
    sleep 0.5
    holds "${COMMAND} didn't wait for the lock" test ! -e "${WORK}/done"
    exec {LOCK}>&-
    wait "$!"
    holds "${COMMAND} didn't go on once the lock was free" test -e "${WORK}/done"
    rm -f "${WORK}/done"
done

test_case "APP suspend disable starts what it paused, and removes its units and state"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
lpod demo suspend tick --json
forget_calls
lpod demo suspend disable --json && check '.ok'
calls_like "^systemctl --user start (-- )?demo-valkey.service$" 1
calls_like "^systemctl --user disable --now (-- )?demo-suspend.timer demo-suspend.path$" 1
calls_like "^systemctl --user reset-failed (-- )?demo-suspend.timer demo-suspend.service demo-suspend-wake.service demo-suspend.path$" 1
holds "the lock file is still there" test ! -e "${SUSPEND_STATE}.lock"

for UNIT in demo-suspend.timer demo-suspend.service demo-suspend-wake.service demo-suspend.path; do
    holds "${UNIT} is still there" test ! -e "${SUSPEND_UNITS}/${UNIT}"
done

holds "the state is still there" test ! -e "$SUSPEND_STATE"
lpod demo suspend status --json
check '.suspend.enabled == false'

test_case "APP remove removes suspend's units and state, without starting what it paused"
lpod demo suspend enable --stdin --json <<< "$SUSPEND"
lpod demo suspend tick --json
forget_calls
lpod demo remove --json && check '.ok'
calls_like "^systemctl --user disable --now (-- )?demo-suspend.timer demo-suspend.path$" 1
calls_like "^systemctl --user start" 0
calls_like "^systemctl --user reset-failed (-- )?demo-suspend.timer demo-suspend.service demo-suspend-wake.service demo-suspend.path$" 1
holds "demo-suspend.timer is still there" test ! -e "${SUSPEND_UNITS}/demo-suspend.timer"
holds "the state is still there" test ! -e "$SUSPEND_STATE"

test_case "APP logs reads the journal of the application's containers"
lpod demo logs --json
check '(.entries | length) == 2 and .entries[0].unit == "glance" and .entries[0].priority == 3'
keeps_contract app-logs '.entries[0]'
calls_like "^journalctl --user --unit[ =]demo-app.service --unit[ =]demo-valkey.service --lines=100 --output=json --no-pager$" 1
forget_calls
lpod demo-valkey logs --lines 5 --since -1h --json
calls_like "^journalctl --user --unit[ =]demo-app.service --unit[ =]demo-valkey.service --lines=5 --since[ =]-1h --output=json --no-pager$" 1

test_case "APP logs reads the unit a ServiceName= in a drop-in names, which podman quadlet list leaves out"
mkdir -p "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d"
printf '[Container]\nServiceName=valkey\n' > "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d/name.conf"
lpod demo logs --json
calls_like "^journalctl --user --unit[ =]demo-app.service --unit[ =]valkey.service --lines=100 --output=json --no-pager$" 1
rm -r "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d"
lpod_status demo logs --lines 0 --json
exited_with 1
said "--lines takes a number from 1 to 99999."
lpod_status ghost logs --json
exited_with 1
said "No application or Quadlet named ghost is installed."

# lpod checks --since before passing it on to journalctl, and takes
# --since boot...
forget_calls
lpod_status demo logs --since --help --json
exited_with 1
calls_like "^journalctl" 0
lpod demo logs --since boot --json
calls_like "^journalctl .*--lines=100 --boot " 1
calls_like "^podman (ps|stats)" 0

test_case "APP routes lists the stored routes, with where each one goes"
lpod demo routes --json
check '.routes == []'
SITES="${HOME}/.config/pods-proxy/sites"
mkdir -p "$SITES"
printf '%s\n' '# Written by "lpod demo routes set".' \
    '# lpod-routes: [{"role":"app","host":"demo.home.arpa","upstream":"systemd-demo-app:8000","main":true},{"role":"ws","host":"demo-ws.home.arpa","upstream":"systemd-demo-app:6001","main":false,"via":"main"},{"role":"cache","host":"demo-cache.home.arpa","upstream":"systemd-demo-valkey:6379","main":false}]' \
    > "${SITES}/demo.Caddyfile"
lpod demo routes --json
check '[.routes[] | {role, via, target}] == [
    {"role": "app", "via": null, "target": "systemd-demo-app:8000"},
    {"role": "ws", "via": "main", "target": "systemd-demo-app:8000"},
    {"role": "cache", "via": null, "target": "systemd-demo-valkey:6379"}
]'
keeps_contract app-routes '.routes[0]'

# An on-demand application's main route goes to its socket, unless that only
# listens on the host's loopback...
SOCKET="${XDG_CONFIG_HOME}/systemd/user/demo-ondemand.socket"
printf '# lpod-ondemand: {"port": 8080, "local_port": 18080, "app_port": 8000, "listen": null}\n[Socket]\n' > "$SOCKET"
lpod demo routes --json
check '[.routes[].target] == ["host.containers.internal:8080", "host.containers.internal:8080", "systemd-demo-valkey:6379"]'
printf '# lpod-ondemand: {"port": 8080, "local_port": 18080, "app_port": 8000, "listen": "127.0.0.1"}\n[Socket]\n' > "$SOCKET"
lpod demo routes --json
check '.routes[0].target == "systemd-demo-app:8000"'

# The handlers layout's file is read too...
mv "${SITES}/demo.Caddyfile" "${SITES}/demo.caddy"
lpod demo routes --json
check '(.routes | length) == 3'

calls_like "^(podman (ps|stats)|systemctl)" 0

test_case "APP routes remove removes the routes lpod kept, and reloads systemd only for the proxy's drop-in"
SITES="${HOME}/.config/pods-proxy/sites"
PROXY_DROPINS="${XDG_CONFIG_HOME}/containers/systemd/pods-proxy.container.d"
mkdir -p "$SITES" "$PROXY_DROPINS"
printf '# lpod-routes: []\n' > "${SITES}/demo.caddy"
printf '# lpod-routes: []\n' > "${SITES}/demo.Caddyfile"
printf '# lpod-routes: []\n' > "${SITES}/glance.Caddyfile"
printf '[Container]\nNetwork=demo.network\n' > "${PROXY_DROPINS}/lpod-routes-demo.conf"
lpod demo routes remove --json && check '.ok'
holds "a site of demo is still there" test ! -e "${SITES}/demo.caddy" -a ! -e "${SITES}/demo.Caddyfile"
holds "the drop-in is still there" test ! -e "${PROXY_DROPINS}/lpod-routes-demo.conf"
holds "glance's site was removed" test -f "${SITES}/glance.Caddyfile"
calls "systemctl --user daemon-reload" 1
calls_like "^podman exec|restart" 0
forget_calls
lpod demo routes remove --json && check '.ok'
calls_like "^systemctl" 0
lpod_status ghost routes remove --json
exited_with 1
rm -rf "${HOME}/.config/pods-proxy"

test_case "APP files lists the Quadlets with their own .conf drop-ins"
DROPINS="${LPOD_TEST_HOST}/quadlets/demo-app.container.d"
mkdir -p "$DROPINS" "${LPOD_TEST_HOST}/quadlets/container.d"
printf '[Container]\nMemory=1g\n' > "${DROPINS}/memory.conf"
printf 'not a drop-in\n' > "${DROPINS}/notes.txt"
printf '[Container]\nPull=newer\n' > "${LPOD_TEST_HOST}/quadlets/container.d/pull.conf"
lpod demo files --json
check '[.files[].name] == ["demo-app.container", "demo-app.container.d/memory.conf", "demo-valkey.container", "demo-data.volume", "demo.network"]'
check '.files[1] | .path == "'"${DROPINS}/memory.conf"'" and .content == "[Container]\nMemory=1g\n"'
keeps_contract app-files '.files[0]'

# Each Quadlet has the unit it generates, and a drop-in none. Quadlet reads
# ServiceName= from the drop-ins too, which podman quadlet list doesn't...
check '.files[0].effective.Container | .Image == ["ghcr.io/example/demo:4"] and .Pull == ["newer"]'
check '.files[1].effective == null'
check '[.files[] | [.name, .unit]] == [["demo-app.container", "demo-app.service"], ["demo-app.container.d/memory.conf", null], ["demo-valkey.container", "demo-valkey.service"], ["demo-data.volume", "demo-data-volume.service"], ["demo.network", "demo-network.service"]]'
mkdir -p "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d"
printf '[Container]\nServiceName=valkey\n' > "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d/name.conf"
lpod demo files --json
check '.files[] | select(.name == "demo-valkey.container") | .unit == "valkey.service"'
check '.files[] | select(.name == "demo-valkey.container") | .effective.Container | .ServiceName == ["valkey"] and .ContainerName == ["demo-valkey"]'
rm -r "${LPOD_TEST_HOST}/quadlets/demo-valkey.container.d"

calls_like "^(podman (ps|stats)|systemctl)" 0

test_case "APP remove removes the application's Quadlets after its timers, and nothing else unless asked"
lpod demo remove --json && check '.ok'
calls "podman quadlet rm --force --recursive -- demo" 1
calls_like "^podman (volume|image|secret) rm" 0
holds "the timers weren't removed before the Quadlets" test "$(grep -nE 'disable --now (-- )?demo-backup.timer' "$LPOD_TEST_LOG" | cut -d: -f1)" -lt "$(grep -n 'quadlet rm' "$LPOD_TEST_LOG" | cut -d: -f1)"
holds "demo-backup.timer is still there" test ! -e "$BACKUP_TIMER"

test_case "APP remove removes a lone Quadlet by its file name"
lpod glance remove --json && check '.ok'
calls "podman quadlet rm --force -- glance.container" 1
lpod_status ghost remove --json
exited_with 1
said "No application or Quadlet named ghost is installed."
lpod_status demo remove --everything --json
exited_with 1
said "Unknown option: --everything"

test_case "APP remove --volumes --images keeps what another application uses, however it's written"
lpod demo remove --volumes --images --json && check '.ok'
calls "podman volume rm -- demo-data" 1
calls "podman image rm -- ghcr.io/example/demo:4" 1
calls "podman image rm -- docker.io/library/valkey:9" 1
printf '%s\n' '[Container]' 'Image = "docker.io/library/valkey:9"' 'Mount=type=volume,source=demo-data.volume,target=/data' >> "${LPOD_TEST_HOST}/quadlets/glance.container"
forget_calls
lpod demo remove --volumes --images --json && check '.ok'
calls_like "^podman (volume|image) rm" 1
calls "podman image rm -- ghcr.io/example/demo:4" 1

# lpod also keeps a volume another application mounts with Mount=
# type=volume, and removes one of its own mounted that way...
printf '%s\n' '[Container]' 'Mount=type=volume,source=demo-logs,target=/logs' >> "${LPOD_TEST_HOST}/quadlets/demo-app.container"
forget_calls
lpod demo remove --volumes --json && check '.ok'
calls "podman volume rm -- demo-logs" 1
calls_like "^podman volume rm" 1

# Installs "shop" for the on-demand tests: its main container, the database
# it needs, a worker (as the container shop-worker) and a scheduler...
function add_shop {
    add_quadlet shop.container shop $'[Unit]\nRequires=shop-db.service\n\n[Container]\nImage=ghcr.io/example/shop:1\nPublishPort=8080:8000'
    add_quadlet shop-db.container shop $'[Container]\nImage=docker.io/library/postgres:17'
    add_quadlet shop-queue.container shop $'[Container]\nImage=ghcr.io/example/shop:1\nContainerName=shop-worker'
    add_quadlet shop-cron.container shop $'[Container]\nImage=ghcr.io/example/shop:1'
}

UNIT_DIR="${XDG_CONFIG_HOME}/systemd/user"

# Puts shop on demand as lpod 4.3's "ondemand enable" did, from the units it
# wrote (tests/ondemand), with its socket listening...
function add_shop_ondemand {
    local FILE

    add_shop

    for FILE in shop-ondemand.socket shop-ondemand.service shop-idle.service shop-idle.timer shop-cron.timer; do
        sed "s|@STUBS@|${ROOT}/tests/stubs|g" "${ROOT}/tests/ondemand/${FILE}" > "${UNIT_DIR}/${FILE}"
    done

    for FILE in shop.container.d shop-cron.container.d; do
        mkdir -p "${LPOD_TEST_HOST}/quadlets/${FILE}"
        sed "s|@STUBS@|${ROOT}/tests/stubs|g" "${ROOT}/tests/ondemand/${FILE}/lpod-ondemand.conf" > "${LPOD_TEST_HOST}/quadlets/${FILE}/lpod-ondemand.conf"
    done

    "${ROOT}/tests/stubs/systemctl" --user start shop-ondemand.socket
}

test_case "APP ondemand status shows the settings it was enabled with, and whether the socket listens and the app is awake"
add_shop
lpod shop ondemand status --json
check '.ondemand | .enabled == false and .listening == false and .workers == [] and .schedule == null'
add_shop_ondemand
lpod shop ondemand status --json
check '.ondemand | .enabled and .listening and (.awake | not) and .port == 8080 and .local_port == 18080 and .app_port == 8000 and .listen == "127.0.0.1" and .idle_timeout == "15min"'
# shellcheck disable=SC2016
check '.ondemand | .workers == ["shop-queue"] and .idle_check == {"container": "shop-queue", "user": "www-data", "command": "php artisan app:idle --max=50% $HOME \"quoted\" back\\slash"}'
check '.ondemand.schedule == {"container": "shop-cron", "at": ["*:00", "00:00"], "environment": {"APP_COMMAND": "php artisan schedule:run --pct=50%", "NOTE": "say \"hi\" \\o/"}}'
keeps_contract ondemand-status '.ondemand'
"${ROOT}/tests/stubs/systemctl" --user stop shop-ondemand.socket
lpod shop ondemand status --json
check '.ondemand | .enabled and (.listening | not)'
# The proxy's Requires= starts the app, which the stand-in doesn't follow...
"${ROOT}/tests/stubs/systemctl" --user start shop.service
lpod shop ondemand status --json
check '.ondemand.awake'

# lpod reads the application without podman stats, and asks systemctl once
# for all the units...
forget_calls
lpod shop ondemand status --json
calls "systemctl --user show --property=Id,ActiveState --timestamp=unix -- shop.service shop-ondemand.socket" 1
calls_like "^systemctl" 1
calls_like "^podman (ps|stats)" 0

test_case "APP ondemand disable removes what enable wrote, and restarts the app and its workers"
add_shop_ondemand
forget_calls
lpod shop ondemand disable --json && check '.ok'

for FILE in shop-ondemand.socket shop-ondemand.service shop-idle.service shop-idle.timer shop-cron.timer; do
    holds "${FILE} is still there" test ! -e "${UNIT_DIR}/${FILE}"
done

holds "a drop-in directory is still there" test ! -e "${LPOD_TEST_HOST}/quadlets/shop.container.d" -a ! -e "${LPOD_TEST_HOST}/quadlets/shop-cron.container.d"
holds "the app wasn't reloaded, reset, restarted and its worker started in that order" test "$(grep -E '^systemctl --user (daemon-reload|reset-failed|--no-block (start|restart))' "$LPOD_TEST_LOG")" == "systemctl --user daemon-reload
systemctl --user reset-failed -- shop.service
systemctl --user --no-block restart -- shop.service
systemctl --user --no-block start -- shop-queue.service"
lpod_status shop ondemand disable --json
exited_with 1
said "shop isn't on-demand."

test_case "APP ondemand disable leaves drop-ins it didn't write"
add_shop_ondemand
printf '[Container]\nMemory=1g\n' > "${LPOD_TEST_HOST}/quadlets/shop.container.d/memory.conf"
lpod shop ondemand disable --json
holds "memory.conf was removed" test -f "${LPOD_TEST_HOST}/quadlets/shop.container.d/memory.conf"
holds "lpod-ondemand.conf is still there" test ! -e "${LPOD_TEST_HOST}/quadlets/shop.container.d/lpod-ondemand.conf"

test_case "names that could be options or paths are refused before podman runs"

for ARGS in "container -rf restart" "container ../demo-app inspect" "volume rm --all" "volume rm ../demo-data" \
    "volume export --all" "network rm -f" "secret rm --all" "secret create ../db --stdin" \
    "image pull --all-tags" "image pull ../x" "image rm --force" "image rm demo"; do
    forget_calls
    # shellcheck disable=SC2086
    lpod_status $ARGS --json < /dev/null
    exited_with 1
    calls_like "" 0
done

test_case "a secret's value only comes from stdin"
lpod_status secret create db-password --json
exited_with 1
said "--stdin"
calls_like "^podman secret" 0
lpod secret create db-password --stdin --json < <(printf 's3cret') && check '.ok'
calls_like "^podman secret create --driver[ =]file (-- )?db-password -$" 1
calls_like "s3cret" 0
holds "podman didn't get the secret's value on stdin" grep -qxF s3cret "${LPOD_TEST_HOST}/secret-value"
lpod secret create db-password --driver pass --replace --stdin --json < <(printf 'n3w') && check '.ok'
calls_like "^podman secret create --driver[ =]pass --replace (-- )?db-password -$" 1
holds "podman didn't get the new value on stdin" grep -qxF n3w "${LPOD_TEST_HOST}/secret-value"
lpod_status secret create db-password --driver vault --stdin --json < /dev/null
exited_with 1
said "Unknown driver: vault. Use file, pass or shell."
lpod secret rm db-password --json && check '.ok'
calls_like "^podman secret rm (-- )?db-password$" 1

test_case "list, print and reload pass the rest of the line on, with the exit code"
lpod list
holds "lpod list didn't print Podman's table: ${OUTPUT}" grep -q '^demo-app.container' <<< "$OUTPUT"
calls "podman quadlet list" 1
lpod print demo-app.container
holds "lpod print didn't print the Quadlet: ${OUTPUT}" grep -qx 'Image=ghcr.io/example/demo:4' <<< "$OUTPUT"
lpod_status print ghost.container
exited_with 125
said "no such quadlet ghost.container"
lpod reload
calls "systemctl --user daemon-reload" 1

test_case "secrets and secret print a table and a line without --json"

# The table doesn't need column, from util-linux...
lpod secrets
holds "lpod secrets didn't print the table: ${OUTPUT}" grep -qE '^SECRET +DRIVER +USED BY' <<< "$OUTPUT"
holds "lpod secrets didn't list backup-s3-key's driver" grep -qE '^backup-s3-key +pass' <<< "$OUTPUT"

lpod secret create db-password --stdin < <(printf 's3cret')
holds "secret create said: ${OUTPUT}" test "$OUTPUT" == "Secret db-password created."
lpod secret rm db-password
holds "secret rm said: ${OUTPUT}" test "$OUTPUT" == "Secret db-password removed."

test_case "volume export streams the volume's archive, and nothing else"
lpod volume export demo-data --json
holds "the archive isn't what podman wrote: ${OUTPUT}" test "$OUTPUT" == "tar of demo-data"
calls_like "^podman volume export (-- )?demo-data$" 1
calls_like "^systemctl" 0
lpod_status volume export ghost --json
exited_with 1
said "No volume named ghost."
jq 'map(if .Name == "f00dcafe" then .Options = {"device": "/srv/media", "o": "bind"} else . end)' "${LPOD_TEST_HOST}/volumes.json" > "${WORK}/volumes.json"
mv "${WORK}/volumes.json" "${LPOD_TEST_HOST}/volumes.json"
lpod_status volume export f00dcafe --json
exited_with 1
said "f00dcafe is backed by /srv/media, outside Podman's storage"
calls_like "^podman volume export" 1

test_case "volume export --stop stops the applications that use it, and starts them again, also when it fails"
lpod volume export demo-data --stop --json
holds "the archive isn't what podman wrote: ${OUTPUT}" test "$OUTPUT" == "tar of demo-data"
ORDER="$(grep -E '^systemctl --user stop |^podman volume export |^systemctl --user (--no-block )?start ' "$LPOD_TEST_LOG" \
    | sed -E 's/^systemctl --user stop .*/stop/; s/^podman volume export .*/export/; s/^systemctl --user (--no-block )?start .*/start/' | paste -sd ' ')"
holds "demo wasn't stopped, exported and started again, in that order: ${ORDER}" test "$ORDER" == "stop export start"
calls_like "^systemctl --user stop (-- )?demo-app.service demo-valkey.service$" 1

# lpod waits for the applications to start again, so a start that fails is
# known...
calls "systemctl --user start -- demo-app.service" 1

touch "${LPOD_TEST_HOST}/export-fails"
forget_calls
lpod_status volume export demo-data --stop --json
exited_with 1
said "Couldn't export demo-data"
calls_like "^systemctl --user (--no-block )?start (-- )?demo-app.service$" 1

test_case "self-update, self-upgrade and upgrade refuse a version or option before downloading anything"

for COMMAND in self-update self-upgrade upgrade; do
    for TARGET in main ../etc a..b "with space"; do
        lpod_status "$COMMAND" "$TARGET" --json
        exited_with 1
        said "${TARGET} isn't a release, such as v4.3.0 or a pre-release such as v4.4.0-rc.1. lpod installs releases only."
    done

    lpod_status "$COMMAND" --force --json
    exited_with 1
    said "Unknown option: --force"
done

# The release binary install.sh picks on this machine...
case "$(uname -m)" in
    aarch64|arm64) RELEASE_BINARY="lpod-linux-arm64" ;;
    *) RELEASE_BINARY="lpod-linux-amd64" ;;
esac

INSTALL_DIR="${WORK}/install"
LATEST="https://github.com/foxws/lpod/releases/latest/download"

# Starts a release with a binary that prints VERSION, and the lpod
# install.sh finds installed already, which prints v1.0.0. SHA256SUMS is
# left to the test...
function new_release {
    local VERSION="$1"

    rm -rf "$LPOD_TEST_RELEASE" "$INSTALL_DIR"
    mkdir -p "$LPOD_TEST_RELEASE" "$INSTALL_DIR"
    printf '#!/bin/sh\necho "lpod %s"\n' "$VERSION" > "${LPOD_TEST_RELEASE}/${RELEASE_BINARY}"
    printf '#!/bin/sh\necho "lpod v1.0.0"\n' > "${INSTALL_DIR}/lpod"
    chmod +x "${LPOD_TEST_RELEASE}/${RELEASE_BINARY}" "${INSTALL_DIR}/lpod"
}

# Writes the release's SHA256SUMS for its files NAMES, as "sha256sum" does
# with FLAGS...
function release_sums {
    local FLAGS="$1"
    shift

    # shellcheck disable=SC2086 # FLAGS is empty or one flag
    (cd "$LPOD_TEST_RELEASE" && sha256sum $FLAGS -- "$@") > "${WORK}/SHA256SUMS"
    mv "${WORK}/SHA256SUMS" "${LPOD_TEST_RELEASE}/SHA256SUMS"
}

# Runs install.sh into INSTALL_DIR, as lpod_status runs lpod...
function installer {
    STATUS=0
    OUTPUT="$(cd "$HOME" && LPOD_INSTALL_DIR="$INSTALL_DIR" bash "${ROOT}/install.sh" 2> "${WORK}/stderr")" || STATUS=$?
}

# Checks that install.sh left the lpod that was installed before...
function kept_installed {
    holds "install.sh replaced the installed lpod: $(cat "${WORK}/stderr")" test "$("${INSTALL_DIR}/lpod" --version)" == "lpod v1.0.0"
    holds "install.sh installed lpod.sh" test ! -e "${INSTALL_DIR}/lpod.sh"
}

test_case "install.sh installs a release whose files match its SHA256SUMS"
new_release v9.9.9
release_sums "" "$RELEASE_BINARY"
installer
exited_with 0
holds "install.sh didn't install the release's binary" cmp -s "${LPOD_TEST_RELEASE}/${RELEASE_BINARY}" "${INSTALL_DIR}/lpod"
holds "install.sh didn't say what it upgraded: ${OUTPUT}" grep -qF "Upgraded lpod v1.0.0 to lpod v9.9.9" <<< "$OUTPUT"
calls "curl ${LATEST}/SHA256SUMS" 1
calls "curl ${LATEST}/${RELEASE_BINARY}" 1

# A pinned release downloads from its tag, and SHA256SUMS can list a file
# as "sha256sum --binary" does, with a "*" before its name...
new_release v9.9.8
release_sums --binary "$RELEASE_BINARY"
LPOD_VERSION=v9.9.8 installer
exited_with 0
holds "install.sh didn't install the pinned release: ${OUTPUT}" grep -qF "Upgraded lpod v1.0.0 to lpod v9.9.8" <<< "$OUTPUT"
calls "curl https://github.com/foxws/lpod/releases/download/v9.9.8/${RELEASE_BINARY}" 1

test_case "install.sh installs nothing that doesn't match its release's SHA256SUMS"

# A binary that changed after SHA256SUMS was written...
new_release v9.9.9
release_sums "" "$RELEASE_BINARY"
printf '# changed\n' >> "${LPOD_TEST_RELEASE}/${RELEASE_BINARY}"
installer
exited_with 1
said "The checksum of ${RELEASE_BINARY} doesn't match the release's SHA256SUMS. Nothing was installed."
kept_installed

# A release without SHA256SUMS: nothing else is downloaded...
new_release v9.9.9
forget_calls
installer
exited_with 1
said "Could not download SHA256SUMS of latest, so lpod can't be verified. Nothing was installed."
calls_like "^curl .*/${RELEASE_BINARY}$" 0
kept_installed

# A binary SHA256SUMS lists, which doesn't download...
new_release v9.9.9
release_sums "" "$RELEASE_BINARY"
rm "${LPOD_TEST_RELEASE}/${RELEASE_BINARY}"
installer
exited_with 1
said "Could not download ${RELEASE_BINARY} (latest)."
kept_installed

# A SHA256SUMS that lists neither the binary nor the bash script, so what
# downloads can't be checked: install.sh doesn't download it...
new_release v9.9.9
printf '%s  %s\n' "$(printf '0%.0s' {1..64})" "lpod-linux-riscv64" > "${LPOD_TEST_RELEASE}/SHA256SUMS"
forget_calls
installer
exited_with 1
said "latest has neither ${RELEASE_BINARY} nor the bash script lpod. Nothing was installed."
calls_like "^curl .*/${RELEASE_BINARY}$" 0
kept_installed

# An older release's bash script that doesn't match, next to a binary that
# does: neither is installed...
new_release v4.4.0
printf '#!/usr/bin/env bash\necho "lpod v4.4.0"\n' > "${LPOD_TEST_RELEASE}/lpod"
release_sums "" "$RELEASE_BINARY" lpod
printf '# changed\n' >> "${LPOD_TEST_RELEASE}/lpod"
installer
exited_with 1
said "The checksum of lpod doesn't match the release's SHA256SUMS. Nothing was installed."
kept_installed

test_case "volume rm and network rm remove one by its name"
lpod volume rm demo-data --json && check '.ok'
calls_like "^podman volume rm (-- )?demo-data$" 1
lpod network rm iot --json && check '.ok'
calls_like "^podman network rm (-- )?iot$" 1

test_case "lpod.conf's protect refuses what it names, before lpod asks the host, and settings shows it"
lpod settings --json
check '.settings.protect == []'
keeps_contract host-settings '.settings'
mkdir -p "${XDG_CONFIG_HOME}/lpod"
printf '%s\n' '# keep the data' 'protect = volumes, apps' > "${XDG_CONFIG_HOME}/lpod/lpod.conf"

# Each of these removes volumes or applications...
for ARGS in "volume rm demo-data --json" "volumes prune --json" "demo remove --json" "uninstall demo" "remove demo-app.container"; do
    forget_calls
    # shellcheck disable=SC2086 # the arguments are split on purpose
    lpod_status $ARGS
    exited_with 1
    said "is turned off: protect has"
    said "${XDG_CONFIG_HOME}/lpod/lpod.conf"
    calls_like "^(podman|systemctl)" 0
done

# What protect doesn't name still runs...
lpod network rm iot --json && check '.ok'
calls_like "^podman network rm (-- )?iot$" 1
lpod settings --json
check '.settings.protect == ["apps", "volumes"]'

# A flag of APP remove is refused on its own...
printf '%s\n' 'protect = secrets' > "${XDG_CONFIG_HOME}/lpod/lpod.conf"
forget_calls
lpod_status demo remove --secrets --json
exited_with 1
said "Removing secrets is turned off"
calls_like "^(podman|systemctl)" 0

# A line lpod doesn't understand fails the commands that read the file,
# and only those...
printf '%s\n' 'protect = everything' > "${XDG_CONFIG_HOME}/lpod/lpod.conf"
lpod_status volume rm demo-data --json
exited_with 1
said 'line 1: protect takes'
lpod_status settings --json
exited_with 1
said 'not "everything"'
lpod volumes --json && check '.volumes | length > 0'

test_case "settings set writes the schedule, turns the timer on and off, and changes lingering"
SCHEDULE_DROPIN="${XDG_CONFIG_HOME}/systemd/user/podman-auto-update.timer.d/lpod-schedule.conf"
lpod settings set --schedule "Mon..Fri 04:00" --auto-update on --json && check '.ok'
holds "the schedule's drop-in isn't what it should be" test "$(cat "$SCHEDULE_DROPIN")" == $'[Timer]\nOnCalendar=\nOnCalendar=Mon..Fri 04:00'
calls "systemctl --user daemon-reload" 1
calls_like "^systemctl --user enable --now (-- )?podman-auto-update.timer$" 1
lpod settings set --auto-update off --json && check '.ok'
calls_like "^systemctl --user disable --now (-- )?podman-auto-update.timer$" 1
lpod settings set --linger on --json && check '.ok'
calls_like "^loginctl enable-linger (-- )?$(id -un)$" 1
lpod settings set --linger off --json && check '.ok'
calls_like "^loginctl disable-linger (-- )?$(id -un)$" 1

# A wrong value changes nothing, even with a right one next to it...
forget_calls
rm -f "$SCHEDULE_DROPIN"

for ARGS in "--rollback yes" "--schedule every-tuesday --auto-update on" "--auto-update on --schedule -1"; do
    # shellcheck disable=SC2086 # the flags are split on purpose
    lpod_status settings set $ARGS --json
    exited_with 1
done

holds "a refused settings set wrote the schedule" test ! -e "$SCHEDULE_DROPIN"
calls_like "^(systemctl|loginctl)" 0

# A new schedule on its own restarts a running timer, so it doesn't wait for
# the next restart...
lpod settings set --schedule daily --json && check '.ok'
calls "systemctl --user try-restart -- podman-auto-update.timer" 1
lpod settings set --schedule daily --auto-update off --json && check '.ok'
calls_like "try-restart" 1

test_case "a ServiceName= that starts with - never reaches systemctl as an option"
add_quadlet evil.container "" $'[Container]\nImage=docker.io/library/alpine:3\nServiceName=--host=evil' "--host=evil.service"
lpod apps --json

# lpod names the unit Quadlet generates, leading dashes and all, and passes
# it after "--"...
check 'first(.applications[] | select(.name == "evil")).unit == "--host=evil.service"'

lpod evil restart --json && check '.ok'

calls "systemctl --user restart -- --host=evil.service" 1

holds "--host=evil.service reached a command before --" test "$(sed 's/ -- .*//' "$LPOD_TEST_LOG" | grep -c -- '--host')" -eq 0

# journalctl takes the unit as --unit=NAME, which can't be read as an
# option...
lpod evil logs --json
calls "journalctl --user --unit=--host=evil.service --lines=100 --output=json --no-pager" 1

test_case "a container's unit label that starts with - never reaches a command as an option"

# A drop-in names the unit, and a running container has it as its
# PODMAN_SYSTEMD_UNIT label, so the container commands find the Quadlet by
# that label...
add_quadlet evil.container "" $'[Container]\nImage=docker.io/library/alpine:3'
mkdir -p "${LPOD_TEST_HOST}/quadlets/evil.container.d"
printf '%s\n' '[Container]' 'ServiceName=--host=evil' > "${LPOD_TEST_HOST}/quadlets/evil.container.d/name.conf"

for SOURCE in ps inspect; do
    jq '. + [first(.[] | select((.Names[0] // .Name) == "demo-app"))
        | .Id = "9999999999999999999999999999999999999999999999999999999999999999"
        | if has("Names") then .Names = ["evil"] | .Labels = {PODMAN_SYSTEMD_UNIT: "--host=evil.service"} | .Networks = []
          else .Name = "evil" | .Config.Labels = {PODMAN_SYSTEMD_UNIT: "--host=evil.service"} end]' \
        "${LPOD_TEST_HOST}/${SOURCE}.json" > "${WORK}/${SOURCE}.json"
    mv "${WORK}/${SOURCE}.json" "${LPOD_TEST_HOST}/${SOURCE}.json"
done

lpod containers --json
check 'first(.containers[] | select(.name == "evil")) | .quadlet == "evil.container" and .unit == "--host=evil.service"'

forget_calls
lpod container evil inspect --json
check '.container.quadlet == "evil.container"'
calls "systemctl --user show --property=Id,NRestarts --timestamp=unix -- --host=evil.service" 1

lpod container evil logs --json
calls "journalctl --user --unit=--host=evil.service --lines=200 --output=json --no-pager" 1

lpod container evil restart --json && check '.ok'
calls "systemctl --user --no-block restart -- --host=evil.service" 1
calls_like "^podman restart" 0

# No argument before "--" is the unit's name, which journalctl's
# --unit=NAME isn't...
holds "--host=evil.service reached a command before --" test "$(sed 's/ -- .*//' "$LPOD_TEST_LOG" | grep -c -- ' --host')" -eq 0

test_case "APP remove passes names after --, and only removes the plain ones no one else uses"
add_quadlet evil-app.container evil "$(printf '%s\n' '[Container]' \
    'Image=--all' 'Image=docker.io/library/valkey:9' 'Image=docker.io/library/alpine:3' \
    'Volume=-rf:/srv' 'Volume=evil-data:/data' 'Volume=demo-data.volume:/shared' \
    'Secret=--all,type=env' 'Secret=evil-key,type=env')"
lpod evil remove --volumes --images --secrets --json && check '.ok'
calls "podman quadlet rm --force --recursive -- evil" 1
calls "podman volume rm -- evil-data" 1
calls "podman image rm -- docker.io/library/alpine:3" 1
calls "podman secret rm -- evil-key" 1
calls_like "^podman (volume|image|secret) rm" 3
calls_like "^podman (volume|image|secret) rm -- -" 0

test_case "quadlet fetch refuses a URL, branch or directory that git would read as something else, before cloning"

for ARGS in "file:///etc --ref main" "/etc --ref main" "ext::sh --ref main" "--upload-pack=touch --ref main" \
    "https://example.test/apps.git --ref --upload-pack=touch" "https://example.test/apps.git --ref main..x" \
    "https://example.test/apps.git --ref main --path ../etc" "https://example.test/apps.git --ref main --path demo/../.." \
    "https://example.test/apps.git --ref main --path /etc"; do
    forget_calls
    # shellcheck disable=SC2086
    lpod_status quadlet fetch $ARGS --json
    exited_with 1
    calls_like "^git" 0
done

test_case "quadlet fetch never reads a file outside the repository, through a symlink or a name with a newline"
OUTSIDE="${WORK}/outside"
REPOSITORY="${LPOD_TEST_HOST}/repositories/apps"
rm -rf "$OUTSIDE"
mkdir -p "${OUTSIDE}/apps" "${REPOSITORY}/demo" "${REPOSITORY}/nested"
echo "the host's own file" > "${OUTSIDE}/secret"
echo "the host's own file" > "${OUTSIDE}/apps/secret.container"
printf 'name: root\n' > "${REPOSITORY}/pods.yml"
printf '[Container]\nImage=ghcr.io/example/demo:4\n' > "${REPOSITORY}/demo/demo.container"
echo hidden > "${REPOSITORY}/demo/.env"
# Read a line at a time, this name would also be name.container in the
# working directory, the home directory over SSH...
echo newline > "${REPOSITORY}/demo/"$'evil\nname.container'
echo "the host's own file" > "${HOME}/name.container"
ln -s "${OUTSIDE}/secret" "${REPOSITORY}/demo/pods.yml"
ln -s "${OUTSIDE}/secret" "${REPOSITORY}/demo/linked.container"
ln -s "$OUTSIDE" "${REPOSITORY}/linked"
ln -s ../demo "${REPOSITORY}/nested/demo"
# Nor through a drop-in directory or a drop-in that's a symlink...
echo "the host's own file" > "${OUTSIDE}/secret.conf"
mkdir -p "${REPOSITORY}/demo/demo.container.d"
ln -s "${OUTSIDE}/secret.conf" "${REPOSITORY}/demo/demo.container.d/linked.conf"
ln -s "$OUTSIDE" "${REPOSITORY}/demo/linked.container.d"

lpod quadlet fetch https://example.test/apps.git --ref main --path demo --json
check '.commit == "abc1234" and ([.files[].name] == ["demo.container"])'
check '.manifest == "name: root\n" and .manifest_path == ""'
calls_like "^git .*clone --quiet --depth 1 --branch main -- https://example.test/apps.git " 1

for DIRECTORY in linked linked/apps nested/demo; do
    lpod_status quadlet fetch https://example.test/apps.git --ref main --path "$DIRECTORY" --json
    exited_with 1
    said "${DIRECTORY} is not a directory in the repository."
done

test_case "proxy routes lists every application's routes, with the proxy's layout"
PROXY_DIR="${HOME}/.config/pods-proxy"
rm -rf "$PROXY_DIR"
lpod proxy routes --json
check '. == {"contract": 1, "proxy": {"installed": false, "running": false, "layout": "sites", "domain": null}, "routes": []}'
mkdir -p "${PROXY_DIR}/sites"
printf '%s\n' '# lpod-routes: [{"role":"app","host":"demo.home.arpa","upstream":"systemd-demo-app:8000","main":true},{"role":"ws","host":"demo-ws.home.arpa","upstream":"systemd-demo-app:6001","main":false,"via":"main"}]' > "${PROXY_DIR}/sites/demo.caddy"
printf '%s\n' '# lpod-routes: [{"role":"app","host":"glance.home.arpa","upstream":"systemd-glance:8080","main":true}]' > "${PROXY_DIR}/sites/glance.Caddyfile"
# A site of the user's own, and one without routes, add none...
printf 'extra.home.arpa {\n\trespond "hi"\n}\n' > "${PROXY_DIR}/sites/extra.Caddyfile"
printf 'not a site\n' > "${PROXY_DIR}/sites/notes.txt"
printf '{\n\tadmin unix//config/admin.sock\n}\n\n*.Home.Example.com {\n\timport sites/*.caddy\n}\n' > "${PROXY_DIR}/Caddyfile"
add_quadlet pods-proxy.container pods-proxy $'[Container]\nImage=docker.io/library/caddy:2'
printf 'Id=pods-proxy.service\nActiveState=active\nSubState=running\n' > "${LPOD_TEST_HOST}/units/pods-proxy.service"
forget_calls
lpod proxy routes --json
check '.proxy == {"installed": true, "running": true, "layout": "handlers", "domain": "home.example.com"}'
check '[.routes[] | {application, role, target}] == [
    {"application": "demo", "role": "app", "target": "systemd-demo-app:8000"},
    {"application": "demo", "role": "ws", "target": "systemd-demo-app:8000"},
    {"application": "glance", "role": "app", "target": "systemd-glance:8080"}
]'
keeps_contract proxy-routes '.'
keeps_contract proxy-routes '.proxy'
keeps_contract proxy-routes '.routes[0]'
calls "$QUADLET_LIST" 1
calls_like "^systemctl" 1
rm -rf "$PROXY_DIR"

test_case "proxy settings shows what lpod stored, or reads a Caddyfile lpod didn't write"
PROXY_DIR="${HOME}/.config/pods-proxy"
rm -rf "$PROXY_DIR"
lpod proxy settings --json
check '.proxy == {"installed": false, "running": false} and .settings.managed == false and .settings.mode == null'
check '.settings.http_port == null and .settings.dns_token == false and .host.scope == "rootless"'
keeps_contract proxy-settings '.'
keeps_contract proxy-settings '.settings'
keeps_contract proxy-settings '.host'
mkdir -p "$PROXY_DIR" "${LPOD_TEST_HOST}/quadlets/pods-proxy.container.d"
add_quadlet pods-proxy.container pods-proxy $'[Container]\nImage=docker.io/library/caddy:2\nPublishPort=8080:80'
printf '[Container]\nPublishPort=[::]:8443:443\nPublishPort=8443:443/udp\nImage=ghcr.io/example/caddy:2\nSecret=cf,type=env,target=CLOUDFLARE_API_TOKEN\n' > "${LPOD_TEST_HOST}/quadlets/pods-proxy.container.d/ports.conf"
printf '{\n\temail you@example.test\n\tlocal_certs\n}\n\nimport sites/*.Caddyfile\n' > "${PROXY_DIR}/Caddyfile"
forget_calls
lpod proxy settings --json
check '.proxy.installed and (.settings | .managed == false and .mode == "local" and .email == "you@example.test" and .image == "ghcr.io/example/caddy:2")'
check '.settings | .http_port == 8080 and .https_port == 8443 and .dns_token == true'
calls "$QUADLET_LIST" 1
calls "podman secret exists -- pods-proxy-dns-token" 1
# A Caddyfile lpod wrote has the settings it stored...
printf '%s\n' '# lpod-proxy: {"mode":"wildcard","email":null,"domain":"home.example.com","dns_provider":"cloudflare","resolvers":"1.1.1.1","http_port":80,"https_port":443,"image":null}' '{' '}' > "${PROXY_DIR}/Caddyfile"
lpod proxy settings --json
check '.settings | .managed and .mode == "wildcard" and .domain == "home.example.com" and .resolvers == "1.1.1.1" and .image == null and .email == null'
printf 'not JSON\n' | sed 's/^/# lpod-proxy: /' > "${PROXY_DIR}/Caddyfile"
lpod_status proxy settings --json
exited_with 1
said "lpod can't read the proxy's settings in its Caddyfile"
rm -rf "$PROXY_DIR"

echo "${PASSED} passed, ${FAILED} failed"

[ "$FAILED" -eq 0 ]
