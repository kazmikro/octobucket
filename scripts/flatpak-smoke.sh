#!/usr/bin/env bash
# Wrapper for `make flatpak-smoke`.
set -euo pipefail
flatpak info --user "${1:?app id}" >/dev/null
exec python3 "$(dirname "$0")/flatpak-smoke.py" "$1"
