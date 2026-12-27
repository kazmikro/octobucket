#!/bin/bash
# Static checks of the macOS client: SwiftLint, `swift format lint` and
# Periphery (the tools are pinned in mise.toml; `mise install`). The exit code
# is that of SwiftLint's errors and of `swift format lint --strict` (the code
# must be formatted: `swift format format -i -r Sources Tests Package.swift`);
# Periphery's findings are a report. Works with the Command Line
# Tools alone: SwiftLint finds sourcekitd through DYLD_FRAMEWORK_PATH (it looks
# for it only in an Xcode toolchain), and the build takes the same flags as
# test.sh, because Swift Testing needs its framework path spelled out there.
#
#   macos/scripts/lint.sh
set -uo pipefail

cd "$(dirname "$0")/.."
status=0

flags=()
if [[ $(xcode-select -p) == */CommandLineTools ]]; then
  clt=/Library/Developer/CommandLineTools
  fw=$clt/Library/Developer/Frameworks
  lib=$clt/Library/Developer/usr/lib
  export DYLD_FRAMEWORK_PATH=$clt/usr/lib${DYLD_FRAMEWORK_PATH:+:$DYLD_FRAMEWORK_PATH}
  flags=(-Xswiftc -Xfrontend -Xswiftc -disable-cross-import-overlays -Xswiftc -F"$fw" -Xlinker -F"$fw" -Xlinker -rpath -Xlinker "$fw" -Xlinker -rpath -Xlinker "$lib")
fi

echo "== SwiftLint"
mise exec -- swiftlint lint --quiet || status=$?

echo "== swift format lint"
swift format lint --strict --recursive Sources Tests Package.swift || status=$?

echo "== Periphery"
if swift build --build-tests ${flags[@]+"${flags[@]}"} >/dev/null; then
  mise exec -- periphery scan --quiet
else
  echo "build failed, Periphery skipped"
  status=1
fi
exit $status
