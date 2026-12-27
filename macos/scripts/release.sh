#!/bin/bash
# A release of the macOS app: Octobucket.app with a universal app binary
# (arm64 + x86_64; octod and rclone are universal already), signed, in a
# dmg, notarized and stapled. Distributed outside the App Store: Developer
# ID, hardened runtime, no App Sandbox.
#
#   DEVELOPER_ID="Developer ID Application: Name (TEAMID)" \
#   NOTARY_PROFILE=octobucket-notary \
#     macos/scripts/release.sh <out dir> <version>
#
# DEVELOPER_ID unset: signed ad hoc (runs on this Mac only, no notarization).
# NOTARY_PROFILE: a keychain profile of `xcrun notarytool store-credentials`;
# unset, the dmg is signed but not notarized.
set -euo pipefail

out=${1:?usage: release.sh <out dir> <version>}
version=${2:?usage: release.sh <out dir> <version>}
root=$(cd "$(dirname "$0")/../.." && pwd)
mkdir -p "$out"
out=$(cd "$out" && pwd)

"$root/macos/scripts/bundle.sh" "$out" "$version" release
app=$out/Octobucket.app

# The Command Line Tools build one architecture at a time; lipo joins them.
cd "$root/macos"
swift build -c release --product Octobucket --arch arm64
swift build -c release --product Octobucket --arch x86_64
lipo -create -output "$app/Contents/MacOS/Octobucket" \
  .build/arm64-apple-macosx/release/Octobucket .build/x86_64-apple-macosx/release/Octobucket

identity=${DEVELOPER_ID:--}
sign=(codesign --force --sign "$identity")
if [[ $identity != - ]]; then
  sign+=(--options runtime --timestamp)
fi
# Inside out: the helpers, then the app.
"${sign[@]}" "$app/Contents/Helpers/octod" "$app/Contents/Helpers/rclone"
"${sign[@]}" "$app"
codesign --verify --deep --strict --verbose=2 "$app"
for bin in MacOS/Octobucket Helpers/octod Helpers/rclone; do
  echo "$bin: $(lipo -archs "$app/Contents/$bin")"
done

dmg=$out/Octobucket-$version.dmg
stage=$(mktemp -d)
trap 'rm -rf "$stage"' EXIT
cp -R "$app" "$stage/"
ln -s /Applications "$stage/Applications"
rm -f "$dmg"
hdiutil create -volname Octobucket -srcfolder "$stage" -ov -format UDZO "$dmg" >/dev/null
if [[ $identity != - ]]; then
  codesign --force --sign "$identity" --timestamp "$dmg"
fi

if [[ -n ${NOTARY_PROFILE:-} ]]; then
  [[ $identity != - ]] || { echo "notarization needs DEVELOPER_ID" >&2; exit 1; }
  xcrun notarytool submit "$dmg" --keychain-profile "$NOTARY_PROFILE" --wait
  xcrun stapler staple "$dmg"
  spctl --assess --type open --context context:primary-signature --verbose=2 "$dmg"
fi
echo "$dmg"
