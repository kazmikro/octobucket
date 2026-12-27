<h1 align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/octobucket-logo-dark.svg">
    <img src="docs/assets/octobucket-logo.svg" alt="Octobucket" width="260">
  </picture>
</h1>

<p align="center">
  A friendly desktop manager for S3, FTP and SFTP storage.<br>
  Browse, sync, recover and encrypt, on Linux.
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-Apache%202.0-9140b0" alt="License: Apache 2.0"></a>
  <img src="https://img.shields.io/badge/status-early%20version-ffa70d" alt="Status: early version">
  <img src="https://img.shields.io/badge/platform-Linux-3a0d43" alt="Platform: Linux">
</p>

> [!WARNING]
> **Octobucket is an early version and not fully debugged. Use it with care.**
> It can overwrite and delete data. Try every function on **test connections and test buckets** first,
> before you use it in production, and keep a separate backup of anything you cannot lose.
> The software comes without any warranty.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/browser-dark.png">
    <img src="docs/assets/screenshots/browser-light.png" alt="A bucket in Octobucket: objects with their encryption status and the properties of the selected one">
  </picture>
</p>

## Features

- **Many storages, one window**: AWS S3, Hetzner Object Storage, Cloudflare R2, Backblaze B2, MinIO,
  RustFS, any S3-compatible endpoint, FTP/FTPS and SFTP
- **File browser**: upload, download, copy, move, drag and drop, search by prefix
- **Versions and recovery**: history of an object, a view of deleted objects, restore in one click
- **Encryption**: a vault of named SSE-C keys, and the encryption status of every object
- **Sync jobs**: local, S3, FTP and SFTP in any direction, powered by rclone. A sync needs a fresh dry
  run and deletes no more than it showed
- **Bucket administration**: versioning, lifecycle rules, policies, Object Lock, unfinished uploads
- **Secrets in the system keyring** (KWallet, GNOME Keyring), never in config files or logs;
  an application lock
- **For AI agents**: an [MCP server](docs/mcp.md) for Claude Code and others. Whatever deletes,
  replaces or changes access asks you first

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/screenshots/sync-dark.png">
    <img src="docs/assets/screenshots/sync-light.png" alt="A sync job with its dry run: what will be added, updated and deleted">
  </picture>
</p>

Not every provider can do everything: Octobucket shows what yours supports, see
[providers](docs/providers.md).

## Install

As a Flatpak, for x86_64 and aarch64; `flatpak update` brings new versions:

```sh
flatpak install --user https://kazmikro.github.io/octobucket/octobucket.flatpakref
```

The [releases](https://github.com/kazmikro/octobucket/releases) also have it as a file. The application
lock is not available in the Flatpak.

Or build it from source (on Fedora; needs [mise](https://mise.jdx.dev) and
the [packages listed here](CONTRIBUTING.md#build-and-run)):

```sh
git clone https://github.com/kazmikro/octobucket.git
cd octobucket
mise install
make run
```

`make flatpak` builds [the Flatpak](CONTRIBUTING.md#flatpak) locally. A native macOS client is
[in progress](macos/README.md).

### Connect an AI agent

```sh
# Flatpak
claude mcp add --scope user octobucket -- \
    flatpak run --command=/app/libexec/octobucket/octod io.github.kazmikro.octobucket mcp
# built from source
claude mcp add --scope user octobucket -- "$PWD/build/bin/octod" mcp
```

`--scope user` adds it for all your projects. The list of tools and how confirmation works:
[docs/mcp.md](docs/mcp.md).

## Learn more

[Website](https://kazmikro.github.io/octobucket) ·
[Roadmap](ROADMAP.md) ·
[Contributing](CONTRIBUTING.md) ·
[Issues](https://github.com/kazmikro/octobucket/issues)

## License

[Apache License 2.0](LICENSE). Octobucket runs [rclone](https://rclone.org) (MIT) for sync jobs.
