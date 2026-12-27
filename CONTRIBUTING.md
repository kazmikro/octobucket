# Contributing

Bug reports and pull requests are welcome. For a larger change, open an issue first. Leave access
keys, endpoints and bucket names out of reports and logs you attach.

Contributions are licensed under the [Apache License 2.0](LICENSE).

## Build and run

Fedora packages: `extra-cmake-modules qt6-qtbase-devel qt6-qtdeclarative-devel kf6-kirigami-devel
kf6-ki18n-devel kf6-kcoreaddons-devel kf6-syntax-highlighting ninja-build rclone`. Go comes from
[mise](https://mise.jdx.dev) (`mise install` in the repository), the test servers need Docker.

```sh
make run          # build and start
./dev.sh fresh    # the same on an empty profile: your connections stay untouched
./dev.sh help     # everything else for daily use
```

### Flatpak

```sh
flatpak install --user flathub org.flatpak.Builder org.kde.Sdk//6.11 org.kde.Platform//6.11 \
    org.freedesktop.Sdk.Extension.golang//25.08
make flatpak         # build + install org.octobucket.Octobucket.Devel (temporary id)
make flatpak-run
make flatpak-smoke   # sandbox checks against the S3 test server
```

## Tests

```sh
make rustfs-up ftp-up sftp-up   # local test servers, see deploy/*/README.md
make test                       # unit, integration and GUI tests
make check-cross                # the backend builds for macOS and Windows
make gate-5                     # everything on fresh servers + Flatpak + manual checklist
```

`make test-real` runs a smoke suite against a real S3 service, with an env file
(`~/.config/octobucket-real.env`, see the Makefile). It works in a bucket
`octobucket-test-<random>` of its own and deletes it at the end.

## Architecture

```
frontend/ (Qt/QML, C++)  ⇄  JSON-RPC over stdin/stdout  ⇄  backend/ (Go, octod)
```

All logic is in the backend; clients only show its answers. Each kind of storage and each provider is
a package of its own that the core knows only by interfaces.

- [CLAUDE.md](CLAUDE.md): the rules of the code (Russian), for people and coding agents
- [docs/providers.md](docs/providers.md): providers and kinds of storage
- [docs/rpc.md](docs/rpc.md): the protocol
- [docs/mcp.md](docs/mcp.md): the MCP server
- [macos/README.md](macos/README.md): the macOS client
