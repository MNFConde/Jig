#!/usr/bin/env bash
# On Linux keep even the keyring daemon's data out of the user's login session.
set -euo pipefail
if [[ "$(uname -s)" == Linux && "${1:-}" != --private-bus ]]; then
    scratch=$(mktemp -d)
    trap 'rm -rf -- "$scratch"' EXIT
    mkdir -m 700 "$scratch"/{data,config,runtime}
    XDG_DATA_HOME="$scratch/data" XDG_CONFIG_HOME="$scratch/config" XDG_RUNTIME_DIR="$scratch/runtime" \
        dbus-run-session -- bash "$0" --private-bus
    exit
fi
if [[ "${1:-}" == --private-bus ]]; then
    printf '%s' "$(openssl rand -hex 24)" | gnome-keyring-daemon --unlock --components=secrets >/dev/null
fi
# macOS and Windows use the disposable hosted runner's account.
JIG_TEST_NATIVE_CREDENTIALS=1 go test -count=1 -timeout 90s -v ./modeladapter -run '^TestNativeCredentialStoreOptIn$' |
    awk '/^--- PASS: TestNativeCredentialStoreOptIn / {passed=1} {print} END {exit !passed}'
