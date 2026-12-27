#!/bin/bash
# Builds the helpers the macOS app bundles into Contents/Helpers: octod and the
# rclone the Flatpak bundles (flatpak/*.yml), each a universal binary (arm64 +
# x86_64), plus the rclone license. octod finds rclone next to itself.
#
#   scripts/macos-helpers.sh <out dir> <version>
#
# The binaries are signed ad hoc, enough to run locally; a release signs them
# again with the Developer ID (hardened runtime) before notarization.
set -euo pipefail

out=${1:?usage: macos-helpers.sh <out dir> <version>}
version=${2:?usage: macos-helpers.sh <out dir> <version>}
go=${GO:-go}

rclone_version=v1.73.5
rclone_arm64_sha256=b9e265eb7a098743d0726c05c73fe207d355950fb8481e0b226c0c00173da1e8
rclone_amd64_sha256=19c709563e455d8f8e343d5521e741afa7a77e37c6552ad8f7b03034f8bc214b
# The release zip has no license file.
rclone_license_sha256=8cd2e9e750b90a04b7d82dbbca3930c696ae0309d7c10464f90a44f45754cd04

root=$(cd "$(dirname "$0")/.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$out"

for arch in arm64 amd64; do
  (cd "$root/backend" && GOOS=darwin GOARCH=$arch CGO_ENABLED=0 \
    $go build -trimpath -ldflags "-X main.version=$version" -o "$tmp/octod-$arch" ./cmd/octod)
done
lipo -create -output "$out/octod" "$tmp/octod-arm64" "$tmp/octod-amd64"

fetch() { # url sha256 file
  curl -fsSL -o "$3" "$1"
  echo "$2  $3" | shasum -a 256 -c - >/dev/null
}
# rclone is downloaded again only when another version is there.
if ! "$out/rclone" version --config "" 2>/dev/null | grep -q "^rclone $rclone_version\$" ||
   [[ $(lipo -archs "$out/rclone") != "x86_64 arm64" ]]; then
  for arch in arm64 amd64; do
    sum_var=rclone_${arch}_sha256
    name=rclone-$rclone_version-osx-$arch
    fetch "https://downloads.rclone.org/$rclone_version/$name.zip" "${!sum_var}" "$tmp/$name.zip"
    unzip -q -d "$tmp" "$tmp/$name.zip"
  done
  lipo -create -output "$out/rclone" \
    "$tmp/rclone-$rclone_version-osx-arm64/rclone" "$tmp/rclone-$rclone_version-osx-amd64/rclone"
  mkdir -p "$out/licenses/rclone"
  fetch "https://raw.githubusercontent.com/rclone/rclone/$rclone_version/COPYING" \
    "$rclone_license_sha256" "$out/licenses/rclone/COPYING"
fi

for bin in octod rclone; do
  chmod 755 "$out/$bin"
  codesign --force --sign - "$out/$bin"
done
for bin in octod rclone; do echo "$bin: $(lipo -archs "$out/$bin")"; done
