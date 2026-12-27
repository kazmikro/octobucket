#!/bin/bash
# Runs the tests of the macOS client: `swift test`, with octod built for the
# tests that start a real backend (OCTOD_PATH). Without Xcode, only the
# Command Line Tools, Swift Testing needs its framework path spelled out, and
# the cross-import overlay of Testing and Foundation, which they ship without
# its module, is turned off.
#
#   macos/scripts/test.sh [swift test arguments]
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
go=${GO:-go}
octod=$root/build/bin/octod
(cd "$root/backend" && $go build -trimpath -o "$octod" ./cmd/octod)

flags=()
if [[ $(xcode-select -p) == */CommandLineTools ]]; then
  fw=/Library/Developer/CommandLineTools/Library/Developer/Frameworks
  lib=/Library/Developer/CommandLineTools/Library/Developer/usr/lib
  flags=(-Xswiftc -Xfrontend -Xswiftc -disable-cross-import-overlays -Xswiftc -F"$fw" -Xlinker -F"$fw" -Xlinker -rpath -Xlinker "$fw" -Xlinker -rpath -Xlinker "$lib")
fi
# rclone for the job tests: the one on PATH, else the app's (make macos-helpers).
if ! command -v rclone >/dev/null && [[ -x $root/build/macos/Helpers/rclone ]]; then
  export OCTOD_RCLONE=$root/build/macos/Helpers/rclone
fi
cd "$root/macos"
OCTOD_PATH=$octod swift test ${flags[@]+"${flags[@]}"} "$@"
