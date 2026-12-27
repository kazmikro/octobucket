#!/bin/sh
# Installs the rclone the Flatpak bundles (flatpak/*.yml) to /usr/local/bin,
# for CI runners whose distribution ships an older one.
set -eu
version=v1.73.5
sha256=932cf4b7484de74d82b4875488e0009469fd21f9904673385184520fe11a1bf0
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/rclone.zip" \
  "https://downloads.rclone.org/$version/rclone-$version-linux-amd64.zip"
echo "$sha256  $tmp/rclone.zip" | sha256sum -c -
unzip -q -d "$tmp" "$tmp/rclone.zip"
sudo install -m755 "$tmp/rclone-$version-linux-amd64/rclone" /usr/local/bin/rclone
rclone version
