#!/usr/bin/env bash

# Installs or upgrades lpod. Run it again, or "lpod
# self-update", to upgrade:
#
#   curl -fsSL https://github.com/foxws/lpod/releases/latest/download/install.sh | bash
#
# Uninstall with:
#
#   curl -fsSL https://github.com/foxws/lpod/releases/latest/download/install.sh | bash -s -- --uninstall
#
# LPOD_VERSION pins a release (e.g. v4.3.0), or a pre-release to try what
# isn't released yet (e.g. v4.5.0-rc.1), and LPOD_INSTALL_DIR changes where
# lpod goes (default ~/.local/bin, or /usr/local/bin as root).
#
# lpod runs on amd64 and arm64, and a release installs its Go binary as
# lpod. Older releases, which LPOD_VERSION can still pin, also have the bash
# script: v4.3.0 up to v4.4.0 install it next to the binary as lpod.sh,
# which the binary hands the commands it doesn't implement to, and a release
# before v4.3.0 has no binaries, so the bash script is lpod itself...
#
# Everything runs from "main" on the last line, so a download cut off
# halfway through "curl | bash" never runs a partial script...

set -euo pipefail

REPOSITORY="https://github.com/foxws/lpod"
VERSION="${LPOD_VERSION:-latest}"

if [ "$(id -u)" -eq 0 ]; then
    INSTALL_DIR="${LPOD_INSTALL_DIR:-/usr/local/bin}"
    SYSTEMCTL_CMD=(systemctl)
    SYSTEMD_UNIT_PATH="/etc/systemd/system"
else
    INSTALL_DIR="${LPOD_INSTALL_DIR:-$HOME/.local/bin}"
    SYSTEMCTL_CMD=(systemctl --user)
    SYSTEMD_UNIT_PATH="${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user"
fi

function info {
    echo "  $*"
}

function warn {
    echo "  ! $*" >&2
}

function fail {
    echo "  x $*" >&2

    exit 1
}

# Whether the installer can ask a question, even when piped into bash...
function has_tty {
    ( : < /dev/tty ) 2>/dev/null
}

function has_systemd_session {
    "${SYSTEMCTL_CMD[@]}" show-environment >/dev/null 2>&1
}

# The name of the release's binary for this machine, or nothing on an
# architecture lpod doesn't run on...
function binary_name {
    case "$(uname -m)" in
        x86_64|amd64) echo "lpod-linux-amd64" ;;
        aarch64|arm64) echo "lpod-linux-arm64" ;;
    esac
}

function download_url {
    local NAME="$1"

    if [ "$VERSION" == "latest" ]; then
        echo "${REPOSITORY}/releases/latest/download/${NAME}"
    else
        echo "${REPOSITORY}/releases/download/v${VERSION#v}/${NAME}"
    fi
}

# Downloads a release asset to the given path, returning non-zero when it
# doesn't exist...
function fetch {
    local NAME="$1"
    local TARGET="$2"

    if command -v curl >/dev/null 2>&1; then
        curl -fsSL --proto '=https' --proto-redir '=https' --retry 3 -o "$TARGET" "$(download_url "$NAME")"
    elif command -v wget >/dev/null 2>&1; then
        wget -q -O "$TARGET" "$(download_url "$NAME")"
    else
        fail "Neither curl nor wget is installed."
    fi
}

# Checks a download against the release's SHA256SUMS. A release is never
# installed unverified, so a missing or failed download of it stops here...
function verify {
    local NAME="$1"
    local FILE="$2"
    local SUMS="$3"
    local EXPECTED ACTUAL

    if [ ! -s "$SUMS" ]; then
        fail "Could not download SHA256SUMS of ${VERSION}, so ${NAME} can't be verified. Nothing was installed. Releases before v2.2.0 have none."
    fi

    EXPECTED="$(awk -v name="$NAME" '$2 == name || $2 == "*" name { print $1 }' "$SUMS")"
    ACTUAL="$(sha256sum "$FILE" | cut -d ' ' -f 1)"

    if [ -z "$EXPECTED" ] || [ "$EXPECTED" != "$ACTUAL" ]; then
        fail "The checksum of ${NAME} doesn't match the release's SHA256SUMS. Nothing was installed."
    fi
}

# Whether the release's SUMS lists NAME, so NAME is part of it...
function in_release {
    local NAME="$1"
    local SUMS="$2"

    [ -s "$SUMS" ] && awk -v name="$NAME" '$2 == name || $2 == "*" name { found = 1 } END { exit !found }' "$SUMS"
}

# Warns about what commonly keeps rootless Quadlet services from working...
function check_podman {
    if ! command -v podman >/dev/null 2>&1; then
        warn "Podman isn't installed yet. lpod needs Podman 6.0 or later."

        return 0
    fi

    if ! podman quadlet --help >/dev/null 2>&1; then
        warn "\"podman quadlet\" isn't available. lpod needs Podman 6.0 or later."
    fi

    if [ "$(id -u)" -ne 0 ]; then
        local USER_NAME
        USER_NAME="$(id -un)"

        if ! grep -q "^${USER_NAME}:" /etc/subuid 2>/dev/null || ! grep -q "^${USER_NAME}:" /etc/subgid 2>/dev/null; then
            warn "${USER_NAME} has no /etc/subuid or /etc/subgid range, which rootless Podman needs. Add one with: sudo usermod --add-subuids 100000-165535 --add-subgids 100000-165535 ${USER_NAME}"
        fi
    fi
}

function do_install {
    local STAGING PREVIOUS CURRENT NAME

    # Releases have binaries for amd64 and arm64 only...
    if [ -z "$(binary_name)" ]; then
        fail "lpod runs on amd64 (x86_64) and arm64 (aarch64), and this machine is $(uname -m). Nothing was installed."
    fi
    STAGING="$(mktemp -d)"

    # shellcheck disable=SC2064
    trap "rm -rf '${STAGING}'" EXIT

    PREVIOUS=""

    if [ -x "${INSTALL_DIR}/lpod" ]; then
        PREVIOUS="$("${INSTALL_DIR}/lpod" --version 2>/dev/null || true)"
    fi

    echo "Installing lpod (${VERSION}) to ${INSTALL_DIR}"

    check_podman

    # Download and verify everything before replacing anything, so a failed
    # download or checksum leaves a working install as it was...
    fetch SHA256SUMS "${STAGING}/SHA256SUMS" 2>/dev/null || rm -f "${STAGING}/SHA256SUMS"

    if [ ! -s "${STAGING}/SHA256SUMS" ]; then
        fail "Could not download SHA256SUMS of ${VERSION}, so lpod can't be verified. Nothing was installed. Releases before v2.2.0 have none."
    fi

    # The Go binary, and the bash script of an older release: what the
    # release's SHA256SUMS lists is part of it, and has to download...
    local BINARY SCRIPT=""
    BINARY="$(binary_name)"

    for NAME in "$BINARY" lpod; do
        if ! in_release "$NAME" "${STAGING}/SHA256SUMS"; then
            continue
        fi

        fetch "$NAME" "${STAGING}/${NAME}" || fail "Could not download ${NAME} (${VERSION})."
        verify "$NAME" "${STAGING}/${NAME}" "${STAGING}/SHA256SUMS"
        chmod +x "${STAGING}/${NAME}"
    done

    if [ -f "${STAGING}/lpod" ]; then
        SCRIPT="${STAGING}/lpod"
    fi

    if [ ! -f "${STAGING}/${BINARY}" ]; then
        if [ -z "$SCRIPT" ]; then
            fail "${VERSION} has neither ${BINARY} nor the bash script lpod. Nothing was installed."
        fi

        info "${VERSION} has no ${BINARY}, so lpod is the bash script."
        BINARY=""
    fi

    mkdir -p "$INSTALL_DIR"

    if [ -n "$BINARY" ] && [ -n "$SCRIPT" ]; then
        # The script goes first, so the new binary finds it as soon as it
        # replaces the old lpod...
        mv "$SCRIPT" "${INSTALL_DIR}/lpod.sh"
        mv "${STAGING}/${BINARY}" "${INSTALL_DIR}/lpod"
    elif [ -n "$BINARY" ]; then
        mv "${STAGING}/${BINARY}" "${INSTALL_DIR}/lpod"
        rm -f "${INSTALL_DIR}/lpod.sh"
    else
        mv "$SCRIPT" "${INSTALL_DIR}/lpod"
        rm -f "${INSTALL_DIR}/lpod.sh"
    fi

    # lpod-setup rendered laravel-podman presets, and was dropped in v4...
    rm -f "${INSTALL_DIR}/lpod-setup"

    CURRENT="$("${INSTALL_DIR}/lpod" --version)"

    if [ -n "$PREVIOUS" ] && [ "$PREVIOUS" != "$CURRENT" ]; then
        info "Upgraded ${PREVIOUS} to ${CURRENT}"
    else
        info "Installed ${CURRENT}"
    fi

    case ":${PATH}:" in
        *":${INSTALL_DIR}:"*) ;;
        *) warn "${INSTALL_DIR} isn't on your PATH. Add it to your shell profile to run lpod." ;;
    esac

    # The "lpod-idle@" timers of releases before v3 run "lpod idle", which
    # v4 no longer has...
    local UNIT

    for UNIT in "${SYSTEMD_UNIT_PATH}"/timers.target.wants/lpod-idle@*.timer; do
        [ -e "$UNIT" ] || [ -L "$UNIT" ] || continue

        UNIT="$(basename "$UNIT")"
        warn "${UNIT} runs the idle check of lpod before v3, which is gone. Turn it off: ${SYSTEMCTL_CMD[*]} disable --now ${UNIT}"
    done

    # Rootless services only start at boot, and keep running after logout, with linger...
    if [ "$(id -u)" -ne 0 ] && [ "$(loginctl show-user "$(id -un)" --property=Linger --value 2>/dev/null)" != "yes" ]; then
        if has_tty; then
            local ANSWER
            read -r -p "  Enable linger, so your services start at boot without logging in? [Y/n] " ANSWER < /dev/tty

            if [ -z "$ANSWER" ] || [[ "$ANSWER" =~ ^[Yy] ]]; then
                loginctl enable-linger "$(id -un)" && info "Enabled linger for $(id -un)"
            fi
        else
            warn "Linger is off. On a server, run once: loginctl enable-linger $(id -un)"
        fi
    fi
}

# Removes lpod, the lpod-setup of releases before v4 and the idle templates
# of releases before v3, after disabling every app's old idle check. It leaves the apps' own units, secrets and volumes alone...
function do_uninstall {
    local UNIT NAME

    echo "Uninstalling lpod from ${INSTALL_DIR}"

    if has_systemd_session; then
        for UNIT in "${SYSTEMD_UNIT_PATH}"/timers.target.wants/lpod-idle@*.timer; do
            [ -e "$UNIT" ] || [ -L "$UNIT" ] || continue

            "${SYSTEMCTL_CMD[@]}" disable --now "$(basename "$UNIT")" && info "Disabled $(basename "$UNIT")"
        done
    fi

    rm -f "${SYSTEMD_UNIT_PATH}/lpod-idle@.timer" "${SYSTEMD_UNIT_PATH}/lpod-idle@.service"

    if has_systemd_session; then
        "${SYSTEMCTL_CMD[@]}" daemon-reload
    fi

    for NAME in lpod lpod.sh lpod-setup; do
        rm -f "${INSTALL_DIR:?}/${NAME}"
    done

    info "Removed lpod, lpod-setup and the lpod-idle@ templates. Your services, secrets and volumes are untouched."
}

function main {
    if [ "$(uname -s)" != "Linux" ]; then
        fail "Unsupported operating system [$(uname -s)]. lpod requires Linux with systemd; macOS and Windows, including WSL, are not supported."
    fi

    command -v systemctl >/dev/null 2>&1 || fail "systemd is required."

    # Branches aren't installed any more: CI builds binaries for releases
    # only, and a pre-release is how to try what isn't released yet...
    if [ -n "${LPOD_BRANCH:-}" ]; then
        fail "lpod installs releases only, not the branch ${LPOD_BRANCH}. Try what isn't released yet with a pre-release, LPOD_VERSION=vX.Y.Z-rc.N, from ${REPOSITORY}/releases"
    fi

    case "${1:-}" in
        --uninstall)
            do_uninstall
            ;;

        "")
            do_install
            ;;

        *)
            fail "Unknown option: $1. Use --uninstall, or no option to install."
            ;;
    esac
}

main "$@"
