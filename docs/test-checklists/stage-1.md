# Stage 1 — manual checklist (S3 Browser)

Run after `make gate-1` is green, in a live KDE Plasma (Wayland) session, against the
local S3 stand, RustFS (`http://127.0.0.1:19000`, `octoroot` / `octoroot-secret-0001`).
Mark items `[x]`; the gate prints the unchecked ones.

## Automated cases covered by `make gate-1`

| #    | Case | Test |
|------|------|------|
| 1.1  | Secret only in keyring, not in `connections.json`; `connection.get` never returns it | `TestConnection_SecretOnlyInKeyring`, `conn` unit tests |
| 1.2  | Test: OK + bucket count; wrong secret → auth; bad endpoint → network; `noaccess` → accessDenied | `TestConnection_TestErrors` |
| 1.3  | TLS: no CA → tls; custom CA → OK; insecure → OK + warning; https on http port → tls | `TestConnection_TLS` |
| 1.4  | STS session token works; tampered/missing token → auth (expiry: real providers, Stage 5) | `TestConnection_SessionToken` |
| 1.5  | Update keeps/rotates secret; delete removes keyring entries | `TestConnection_UpdateAndDeleteManageKeyring` |
| 1.6  | Create/delete bucket, Object Lock flag, duplicate → conflict, invalid names → validation | `TestBucket_CreateDelete`, `TestBucket_NameValidation` |
| 1.7  | Non-empty delete → conflict; force empties all versions (+ progress) | `TestBucket_DeleteNonEmpty` |
| 1.8  | 2500 keys in 3 pages, no gaps/duplicates | `TestObject_Pagination`, `tst_objectmodel::pagination2500` |
| 1.9  | Folders vs objects, folder marker hidden, recursive search, create folder | `TestObject_Delimiter`, `tst_objectmodel` |
| 1.10 | Unicode/special keys: upload, list, head, download, delete | `TestObject_UnicodeRoundTrip` |
| 1.11 | 0 B / 1 KB / 64 MB round trip by SHA-256, multipart ETag `-4`, folder upload | `TestTransfer_UploadDownloadIntegrity`, `TestTransfer_DirectoryUpload` |
| 1.12 | Cancel upload mid-way → canceled, no orphaned multipart; cancel download → no partial file | `TestTransfer_CancelUpload`, `TestTransfer_CancelDownloadRemovesPartial` |
| 1.13 | `readonly` upload → accessDenied | `TestObject_ReadonlyUploadDenied` |
| 1.14 | Recursive delete of 2500 keys with progress notifications | `TestObject_RecursiveDelete` |
| 1.15 | No known secret in backend logs (checked after every backend test) | `itest.StartBackend` cleanup |
| 1.16 | Object model: paging, folders first, navigation, breadcrumbs, sort, selection, search, stale responses | `tst_objectmodel` |
| 1.17 | Connection form: endpoint from region, Save enabled only when valid, Test, Save | `tst_qmlpages::connectionForm` |
| —    | Upload over existing keys: ask leaves them untouched and lists the conflicts, skip, replace | `TestTransfer_UploadConflicts` |
| —    | Main window smoke, Russian translation | `tst_qmlpages::browserSmoke`, `russianTranslation` |

## Manual

Connections & keyring
- [ ] Add a RustFS connection to the local stand via the form; "Test Connection" shows a green "Connection works · N buckets · response in X ms" and the capability chips switch to "checked against the server" (tooltip).
- [ ] KWalletManager shows the secret under "octobucket"; `grep -r octoroot-secret ~/.config/octobucket` finds nothing.
- [ ] Restart the app: the connection is still there and works (secret read back from KWallet).
- [ ] Edit the connection, leave the secret empty, save: it still works. Remove the connection: the KWallet entry is gone.
- [ ] Hetzner preset: switching region changes the read-only endpoint; after the ✎ button the endpoint is editable and the region no longer overwrites it.
- [ ] "Where to get access keys ↗" opens the provider's documentation in the browser (Hetzner, AWS, R2, B2, MinIO, RustFS; hidden for "Other").
- [ ] Changing a key, the endpoint or the region after a test clears the result (the test is stale); "Test Again" checks again.
- [ ] Window ~800 px wide: the provider list moves above the form, the form fields go to one column.

Browser
- [ ] Sidebar: buckets show versioning / lock icons (`seed-versioned`, `seed-locked`).
- [ ] `seed-plain` → `many/`: scrolling loads all 2500 keys; footer shows counts and "more on scroll" until done.
- [ ] Breadcrumbs, Up button, Backspace, Enter, double-click navigate folders.
- [ ] Click / Ctrl+click / Shift+click / Ctrl+A select; properties panel shows ETag, class, content type.
- [ ] Column headers sort (folders stay first); search field finds `nested/a/b/c/d/deep.txt` by "a/b".
- [ ] New bucket (with and without Object Lock), new folder, delete bucket with typed confirmation; non-empty bucket offers "Empty and Delete".

Transfers
- [ ] Upload via the file dialog (portal) and by dragging files and a folder from Dolphin.
- [ ] Download several objects to a folder; footer shows progress and speed; "All Transfers" lists them.
- [ ] Cancel a large upload from the Transfers page; the object does not appear.
- [ ] Delete a folder: the dialog counts objects first, shows progress, then the listing refreshes.

Look & feel
- [ ] UI is in Russian with a Russian system locale (`LANGUAGE=en ./build/bin/octobucket` → English).
- [ ] Breeze Dark: all panes follow the colour scheme.
- [ ] Window ~800 px wide: properties panel hides, nothing overlaps.
- [ ] Keyboard only: Tab reaches sidebar, table, toolbar; arrows move the selection.
