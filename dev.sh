#!/usr/bin/env bash
# Shortcuts for building, running and testing Octobucket.
# The real work is in the Makefile; this is the short form for daily use.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$(readlink -f "${BASH_SOURCE[0]}")")" && pwd)"
cd "$SCRIPT_DIR"

BIN=build/bin
SHOTS="${OCTO_SCREENSHOT_DIR:-/tmp/octobucket-shots}"
SCRATCH="${OCTO_SCRATCH_DIR:-/tmp/octobucket-scratch}"

# Go comes from mise unless the shell already has it.
go_cmd() {
  if command -v go >/dev/null 2>&1; then go "$@"; else mise exec -- go "$@"; fi
}

case "${1:-help}" in
  # --- Build and run ---
  run)       make --no-print-directory build && exec "$BIN/octobucket" "${@:2}" ;;
  start)     exec "$BIN/octobucket" "${@:2}" ;;
  build)     make --no-print-directory build ;;
  back)      make --no-print-directory backend ;;
  front)     make --no-print-directory frontend ;;
  clean)     make --no-print-directory clean ;;

  # Rebuild and run with debug logs of the backend on the terminal.
  debug)     make --no-print-directory build && OCTOD_LOG_LEVEL=debug exec "$BIN/octobucket" "${@:2}" ;;

  # Rebuild and run on an empty profile: your saved connections are not
  # touched. Secrets still go to the system keyring.
  fresh)
    make --no-print-directory build
    rm -rf "$SCRATCH" && mkdir -p "$SCRATCH"
    echo "profile: $SCRATCH"
    OCTOD_CONFIG_DIR="$SCRATCH" exec "$BIN/octobucket" "${@:2}"
    ;;

  # --- Local S3 (RustFS in Docker) ---
  up)        make --no-print-directory rustfs-up ;;
  down)      make --no-print-directory rustfs-down ;;
  reset)     make --no-print-directory rustfs-reset ;;
  logs)      make --no-print-directory rustfs-logs ;;
  ps)        docker ps --filter name=octobucket-test --format 'table {{.Names}}\t{{.Status}}\t{{.Ports}}' ;;

  # What to type into "Add Connection" for the local RustFS.
  s3)
    echo "Provider:    RustFS"
    echo "HTTP:        http://127.0.0.1:19000    (no SSE-C: Octobucket sends customer keys over HTTPS only)"
    echo "HTTPS:       https://127.0.0.1:19443   (CA certificate: deploy/rustfs/certs/public.crt)"
    echo "Access key:  octoroot"
    echo "Secret key:  octoroot-secret-0001"
    ;;

  # A random 256-bit SSE-C key to import (base64).
  key)       openssl rand -base64 32 ;;

  # --- Tests ---
  test)      make --no-print-directory test ;;
  unit)      (cd backend && go_cmd vet ./... && go_cmd test -race -count=1 ./...) ;;
  int)       make --no-print-directory test-int ;;
  gui)       make --no-print-directory backend frontend && ctest --test-dir build --output-on-failure ;;

  # One Go test by name:  ./dev.sh go TestVault            (integration tests included)
  go)
    [ $# -ge 2 ] || { echo "Usage: ./dev.sh go <TestName regexp> [package]"; exit 2; }
    (cd backend && go_cmd test -tags integration -count=1 -v -run "$2" "${3:-./...}")
    ;;

  # One GUI test by name, with screenshots:  ./dev.sh shot encryptionColumn
  shot)
    [ $# -ge 2 ] || { echo "Usage: ./dev.sh shot <test function> [suite, default tst_qmlpages]"; exit 2; }
    make --no-print-directory backend frontend
    mkdir -p "$SHOTS"
    OCTO_SCREENSHOT_DIR="$SHOTS" QT_QPA_PLATFORM=offscreen "$BIN/${3:-tst_qmlpages}" "$2"
    echo "screenshots: $SHOTS"
    ;;

  # Like shot, but in a nested KWin with a real Breeze theme:
  #   ./dev.sh kshot encryptionColumn dark
  # dbus-run-session is required: on the desktop's session bus the nested KWin
  # registers its shortcuts in the desktop's kglobalaccel and switches them off
  # on exit (Alt+Tab, layout switching, desktop switching stop working).
  kshot)
    [ $# -ge 2 ] || { echo "Usage: ./dev.sh kshot <test function> [dark|light, default dark] [suite]"; exit 2; }
    case "${3:-dark}" in
      dark)  scheme=BreezeDark;  icons=breeze-dark ;;
      light) scheme=BreezeLight; icons=breeze ;;
      *)     echo "Theme must be dark or light"; exit 2 ;;
    esac
    make --no-print-directory backend frontend
    root="$(mktemp -d /tmp/octobucket-kshot.XXXXXX)"
    trap 'rm -rf "$root"' EXIT
    mkdir -p "$root/config" "$root/home/.qttest/config" "$SHOTS"
    { cat "/usr/share/color-schemes/$scheme.colors"; printf '\n[General]\nColorScheme=%s\n\n[Icons]\nTheme=%s\n' "$scheme" "$icons"; } > "$root/config/kdeglobals"
    cp "$root/config/kdeglobals" "$root/home/.qttest/config/kdeglobals"
    socket="octo-kshot-$$"
    # Services the private bus activates (xdg-desktop-portal-kde, ksecretd)
    # outlive it and keep stdout open; timeout puts them all in its process
    # group, so the group is killed afterwards.
    env -u DISPLAY -u WAYLAND_DISPLAY XDG_CONFIG_HOME="$root/config" timeout 120 \
      dbus-run-session -- kwin_wayland --virtual --no-lockscreen --socket="$socket" \
        --width 1200 --height 1000 --exit-with-session \
        "env HOME=$root/home WAYLAND_DISPLAY=$socket QT_QPA_PLATFORM=wayland OCTO_SCREENSHOT_DIR=$SHOTS $SCRIPT_DIR/$BIN/${4:-tst_qmlpages} $2" &
    group=$!
    status=0
    wait "$group" || status=$?
    pkill -KILL -g "$group" || true
    echo "screenshots: $SHOTS"
    exit "$status"
    ;;

  # --- Other ---
  tr)        make --no-print-directory translations ;;
  fmt)       (cd backend && go_cmd fmt ./...) ;;
  flatpak)   make --no-print-directory flatpak && make --no-print-directory flatpak-run ;;

  help|*)
    echo "Usage: ./dev.sh <command>"
    echo ""
    echo "Build and run:"
    echo "  run         Rebuild what changed and start the app"
    echo "  start       Start the last build without rebuilding"
    echo "  debug       Like run, with backend debug logs on the terminal"
    echo "  fresh       Like run, on an empty profile ($SCRATCH)"
    echo "  build       Build backend and frontend into $BIN"
    echo "  back        Build the backend only (octod)"
    echo "  front       Build the frontend only"
    echo "  clean       Remove the build directory"
    echo ""
    echo "Local S3 (RustFS):"
    echo "  up          Start the test servers and seed them"
    echo "  down        Stop them"
    echo "  reset       Wipe and seed again"
    echo "  logs        Tail the RustFS log"
    echo "  ps          Show the test containers"
    echo "  s3          Print the connection settings of the local RustFS"
    echo "  key         Print a random SSE-C key to import"
    echo ""
    echo "Tests:"
    echo "  test        Everything (unit, integration, GUI)"
    echo "  unit        Go vet and unit tests with the race detector"
    echo "  int         Go integration tests against the stands"
    echo "  gui         Frontend tests (ctest)"
    echo "  go <name> [pkg]      One Go test by name"
    echo "  shot <name> [suite]  One GUI test with screenshots in $SHOTS"
    echo "  kshot <name> [dark|light] [suite]  The same in a nested KWin with a Breeze theme"
    echo ""
    echo "Other:"
    echo "  tr          Refresh translation templates"
    echo "  fmt         gofmt the backend"
    echo "  flatpak     Build, install and run the Flatpak"
    ;;
esac
