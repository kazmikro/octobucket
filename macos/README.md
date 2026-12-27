# Octobucket for macOS

The native macOS client (SwiftUI, macOS 14+). Like the Qt client it holds no
logic of its own: it starts `octod`, asks it what is possible and shows the
answer (see `CLAUDE.md` and `docs/rpc.md`).

A Swift package; Xcode opens `Package.swift` as a project, and everything also
builds with the Command Line Tools alone:

```sh
make macos-test   # tests (Swift Testing), with octod built for them
make macos-app    # build/macos/Octobucket.app: the app, octod and rclone (Contents/Helpers)
make macos-run    # build and open it
make macos-dev    # the app against the local stands (make rustfs-up, make ftp-up)
```

`make macos-test` runs the RustFS tests too when the stand is up.

`make macos-lint` runs SwiftLint (`.swiftlint.yml`), `swift format lint`
(`.swift-format`, `--strict`) and Periphery (`.periphery.yml`, dead code; it
builds the package with its tests first). The exit code is non-zero on
SwiftLint's errors and on any `swift format lint` finding; SwiftLint's warnings
and Periphery's findings are reports. Format the code with
`swift format format -i -r Sources Tests Package.swift` (in `macos/`).
SwiftLint and Periphery are pinned in `mise.toml` (`mise install`). With the
Command Line Tools alone, `macos/scripts/lint.sh` points SwiftLint at the
tools' `sourcekitd` (`DYLD_FRAMEWORK_PATH`), which it looks for only in Xcode.
SwiftLint's analyzer rule `unused_import` is not used: with the Command Line
Tools it names imports the code needs.

## Layout

- `Sources/OctoRPC`: JSON-RPC over NDJSON (`RPCClient`) and the octod child
  process (`BackendProcess`: hello, restarts, shutdown). Knows no method but
  the lifecycle ones.
- `Sources/OctoKit`: the types of the methods, `Api.swift` (the only place that
  names methods; `backend/internal/app/methods_test.go` checks them against the
  backend) and the models of the screens (`Connections`, `ObjectBrowser`).
- `Sources/Octobucket`: the app (windows, views, `BackendTexts` for the codes).

## Development

`BackendProcess` finds octod in `$OCTOD_PATH`, then in the bundle's
`Contents/Helpers`. The environment reaches octod, so a debug backend with a
config directory of its own runs the app from the build folder:

```sh
OCTOD_PATH=$PWD/build/bin/octod OCTOD_DEBUG_API=1 OCTOD_CONFIG_DIR=/tmp/octo \
  OCTOD_KEYRING=memory macos/.build/debug/Octobucket
```

`OCTOBUCKET_SNAPSHOT=/tmp/shot.png` makes the app draw its window into that
file a few seconds after start and quit (with a `.txt` listing its tables and
rows, which the picture may miss); no screen recording permission needed.
The window draws itself, so the sidebar and the inspector (glass panes) come
out empty. Further variables (see `Snapshot.swift`):
`OCTOBUCKET_SNAPSHOT_OPEN=<connection name>/<bucket>/<prefix>`,
`_SELECT=<n | name|name>`, `_SHEET=<scene>` (a sheet or a window of its own;
`inspectorPane` and `sidebarPane` draw those panes alone, so they come out),
`_TAB=<n>` (bucket settings), `_CLICK=<button title>`, `_THEME=light|dark`,
`_SIZE=WxH`, `_DELAY=<seconds>`.

`macos/scripts/shots.sh <dir> [scene ...]` takes all scenes in both themes
(one process each) against the RustFS stand (`make rustfs-up`): it seeds buckets
`shot-plain`, `shot-versioned` (versions, a delete marker) and `shot-locked`
(Object Lock), lifecycle rules, keys and jobs with the stand's test account in
a config directory of its own (`build/macos/shots`, wiped on every run); the
scene `jobsEmpty` runs on an empty one.

## Application lock

The backend's lock checks the user through polkit, which macOS has not; the
macOS client locks itself (`OctoKit/AppLock.swift`, LocalAuthentication:
Touch ID or the login password) with the backend's settings and rules, and
covers every window (sheets, Jobs, Settings, popovers) while locked. The
backend stays unlocked and serves it. Settings › General.

## Release

```sh
DEVELOPER_ID="Developer ID Application: Name (TEAMID)" NOTARY_PROFILE=octobucket-notary \
  make macos-release   # build/macos/release: universal Octobucket.app and a dmg
```

Outside the App Store: Developer ID, hardened runtime, no App Sandbox (the app
runs octod and rclone as child processes on paths the user picks). Without
`DEVELOPER_ID` everything is signed ad hoc; without `NOTARY_PROFILE` (a profile
of `xcrun notarytool store-credentials`) the dmg is not notarized. CI builds a
notarized dmg for a `v*` tag where the secrets `MACOS_CERT_P12`,
`MACOS_CERT_PASSWORD`, `DEVELOPER_ID`, `NOTARY_APPLE_ID`, `NOTARY_TEAM_ID` and
`NOTARY_PASSWORD` are set.
