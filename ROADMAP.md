# Octobucket roadmap

Octobucket is in development. What works today is v0.1; later versions list only what is missing.
The detailed plan, with the state of each item, is kept in Russian:
[docs/roadmap.ru.md](docs/roadmap.ru.md).

## v0.1 · now

- S3 (AWS, Hetzner, Cloudflare R2, Backblaze B2, MinIO, RustFS, any compatible endpoint), FTP/FTPS
  and SFTP
- Browser with versions, deleted objects and restore; server-side copy and move
- SSE-C key vault and an encryption status for every object
- Sync jobs through rclone with a dry run and protection against deletions
- Bucket administration: versioning, lifecycle rules, policies, Object Lock, unfinished uploads
- MCP server for LLM agents, with a person confirming what is dangerous

## v0.2 · next: simpler interface, reliable transfers

- Simpler sync screen and job settings
- Copy and move between connections in the browser
- Integrity check after a transfer, history of operations

## v0.3: advanced encryption

- Different SSE-C keys for the objects of one bucket, rules by prefix
- Protected export and import of keys

## v0.4: S3 administration

- Policy presets with a preview of the exact change
- Object tags, metadata, storage classes, presigned URLs

## v0.5: more storages

- WebDAV/Nextcloud, SMB, Google Drive, Dropbox, OneDrive, Azure Blob, Google Cloud Storage
- Migration wizard

## v0.6: backup and automation

- Scheduled jobs that run with the window closed
- Reports, notifications, encrypted backups (rclone crypt), restore wizard

## v1.0: stable Linux release

- Flathub, signed releases, security policy
- More languages, keyboard navigation and accessibility everywhere

## Later

- Native macOS client (in progress, [macos/](macos/README.md)), Windows, a command-line client

## Principles

1. Nothing destructive happens silently.
2. Encryption keys never reach a config file, a command line or a log.
3. Unknown is not "unencrypted".
4. S3-compatible does not mean "the same as AWS".
