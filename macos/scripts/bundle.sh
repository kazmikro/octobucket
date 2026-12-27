#!/bin/bash
# Assembles Octobucket.app from the Swift package and the helpers of
# scripts/macos-helpers.sh (octod and rclone in Contents/Helpers), signed ad
# hoc. A release signs it again with the Developer ID and notarizes it.
#
#   macos/scripts/bundle.sh <out dir> <version> [debug|release]
set -euo pipefail

out=${1:?usage: bundle.sh <out dir> <version> [debug|release]}
version=${2:?usage: bundle.sh <out dir> <version> [debug|release]}
config=${3:-release}

root=$(cd "$(dirname "$0")/../.." && pwd)
mkdir -p "$out"
out=$(cd "$out" && pwd)
helpers=$root/build/macos/Helpers
GO=${GO:-go} "$root/scripts/macos-helpers.sh" "$helpers" "$version"

cd "$root/macos"
swift build -c "$config" --product Octobucket
bin=$(swift build -c "$config" --show-bin-path)

app=$out/Octobucket.app
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Helpers" "$app/Contents/Resources"
cp "$bin/Octobucket" "$app/Contents/MacOS/Octobucket"
cp "$helpers/octod" "$helpers/rclone" "$app/Contents/Helpers/"
cp -R "$helpers/licenses" "$app/Contents/Resources/licenses"
mkdir -p "$app/Contents/Resources/licenses/octobucket"
cp "$root/LICENSE" "$root/NOTICE" "$app/Contents/Resources/licenses/octobucket/"
# The translations go into the app's own Resources, not into a SwiftPM resource
# bundle: String(localized:) and Text look them up in Bundle.main.
for lproj in "$root"/macos/Resources/*.lproj; do
  cp -R "$lproj" "$app/Contents/Resources/"
done

# A short version for the Finder (CFBundleShortVersionString takes digits and
# dots only): the tag without its v, else 0.1.
short=$(sed -E 's/^v//; s/-.*//' <<<"$version")
[[ $short =~ ^[0-9]+(\.[0-9]+)*$ ]] || short=0.1
cat >"$app/Contents/Info.plist" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleDevelopmentRegion</key><string>en</string>
  <key>CFBundleExecutable</key><string>Octobucket</string>
  <key>CFBundleIconFile</key><string>AppIcon</string>
  <key>CFBundleLocalizations</key><array><string>en</string><string>ru</string></array>
  <key>CFBundleIdentifier</key><string>org.octobucket.Octobucket</string>
  <key>CFBundleInfoDictionaryVersion</key><string>6.0</string>
  <key>CFBundleName</key><string>Octobucket</string>
  <key>CFBundleDisplayName</key><string>Octobucket</string>
  <key>CFBundlePackageType</key><string>APPL</string>
  <key>CFBundleShortVersionString</key><string>$short</string>
  <key>CFBundleVersion</key><string>$version</string>
  <key>LSApplicationCategoryType</key><string>public.app-category.developer-tools</string>
  <key>LSMinimumSystemVersion</key><string>14.0</string>
  <key>NSHighResolutionCapable</key><true/>
  <key>NSHumanReadableCopyright</key><string>Octobucket contributors</string>
</dict>
</plist>
EOF

# The icon from the project's SVG (ImageMagick), when it is installed.
if command -v magick >/dev/null; then
  iconset=$(mktemp -d)/AppIcon.iconset
  mkdir -p "$iconset"
  for size in 16 32 128 256 512; do
    magick -background none -density 600 "$root/frontend/data/octobucket.svg" \
      -resize ${size}x${size} "$iconset/icon_${size}x${size}.png"
    magick -background none -density 600 "$root/frontend/data/octobucket.svg" \
      -resize $((size * 2))x$((size * 2)) "$iconset/icon_${size}x${size}@2x.png"
  done
  iconutil -c icns -o "$app/Contents/Resources/AppIcon.icns" "$iconset"
  rm -rf "$(dirname "$iconset")"
fi

# Inside out: the helpers first, then the app.
codesign --force --sign - "$app/Contents/Helpers/octod" "$app/Contents/Helpers/rclone"
codesign --force --sign - "$app"
echo "$app"
