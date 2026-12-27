# Stage 5 — checklist (Flatpak, CI, real providers)

`make gate-5` runs every earlier gate, builds/installs the Flatpak and runs the
sandbox smoke checks against the S3 stand. Mark manual items `[x]`.

## Automated

| #   | Case | How |
|-----|------|-----|
| 5.1 | Flatpak builds and installs; bundled backend + rclone (`/app/bin/rclone`); S3 from the sandbox; sync job writes into the home folder; GUI starts without QML warnings | `make flatpak`, `make flatpak-smoke` |
| 5.3 | Secret Service from the sandbox: stored, read back after a backend restart, removed with the connection | `make flatpak-smoke` (creates and removes one test entry in your keyring) |
| 5.6 | All gates 0–4 locally; CI workflows for backend, frontend and Flatpak bundle | `make gate-5`; `.github/workflows/*` (not run yet — no remote) |
| 5.7 | Real-provider suite: connection test / wrong secret, 0 B–20 MiB integrity incl. multipart, 1050-key pagination, `//` keys (AWS), delete marker + restore, sync dry run = result, lifecycle warnings | `make test-real` (verified against the S3 stand; Hetzner/AWS need your keys) |
| —   | Regression found by the real-provider suite: force delete of a versioned bucket with > 1000 versions left versions behind | `TestBucket_ForceDeleteManyVersions` |

## Manual

Flatpak
- [ ] `make flatpak-run`: window opens, Russian UI, icon in the task bar; KDE menu shows "Octobucket" (Internet / File transfer).
- [ ] Add a connection inside the Flatpak: KWallet asks (or not) as usual; after restarting the app the connection works.
- [ ] Upload via the file dialog: the KDE portal dialog opens; files outside `$HOME` (e.g. `/tmp`, a USB stick) can be chosen.
- [ ] Download a version and run a sync job into `~/Downloads/…`.
- [ ] A desktop notification appears when a sync finishes.

GNOME (5.5) — VM or a separate session
- [ ] `flatpak install` the bundle (`flatpak build-bundle` or CI artifact) and start it without any KDE packages on the host.
- [ ] GNOME Keyring stores the secret; GTK file chooser portal opens.

Real providers (5.7) — your test accounts, isolated buckets only
- [ ] Hetzner: put credentials into `~/.config/octobucket-real.env` (see Makefile), `make test-real` → all subtests PASS, bucket `octobucket-test-*` gone afterwards.
- [ ] AWS: same, `OCTO_REAL_PROVIDER=aws` (the `//` key subtest runs only here).
- [ ] Compare the capability log line of each provider with the `Matrix` of its package in `backend/internal/provider/`; correct the matrix where it differs.
- [ ] 4.2: create a lifecycle rule "expire after 1 day" on a test prefix and check the next day that the object is gone.
- [ ] 1.4: a session token that expires (≥ 15 min) is reported as an authentication error.

Before publishing (not part of this gate)
- [ ] Final name and app id.
- [x] Homepage and developer in the metainfo; license (Apache-2.0).
- [ ] Vendor Go modules for an offline (Flathub) build.

Application lock (polkit, KDE) — automated part: `go test ./internal/applock/... ./internal/app/`, `tst_qmlpages appLock`
- [ ] Install the policy: `sudo install -m644 frontend/data/org.octobucket.Octobucket.unlock.policy /usr/share/polkit-1/actions/` (or `cmake --install`); Settings → Application Lock is no longer greyed out.
- [ ] Turn the lock on: the KDE polkit dialog asks for your own password; Cancel leaves it off with "You were not authenticated…".
- [ ] Ctrl+L (menu → Lock): only the lock screen is visible; Unlock… → the dialog; a wrong password / Cancel keeps it locked; the right one shows the browser again with its connections.
- [ ] Meta+L (screen lock) → after unlocking the screen, Octobucket is locked too.
- [ ] Idle 1 minute, no input in Octobucket → locked; minimize with "When the window is minimized" on → locked.
- [ ] With a fingerprint set up for polkit in PAM: the dialog offers the finger.
- [ ] Restart the app with the lock on: it starts locked.
- [ ] A sync job runs on while locked; its notification says only "Synchronization finished / Unlock Octobucket to see the details."
- [ ] Remove the policy file while locked: Unlock… explains it and "Turn the Lock Off" opens the app with the lock off.
- [ ] Flatpak: Settings shows the lock as unavailable (polkit cannot be reached).
