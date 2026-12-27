# Stage 0 — manual checklist

Run after `make gate-0` is green, in a live KDE Plasma (Wayland) session.
Mark items `[x]`; the gate prints the unchecked ones.

## Automated cases covered by `make gate-0`

| #   | Case                                                        | Test |
|-----|-------------------------------------------------------------|------|
| 0.1 | Malformed JSON / unknown method / extra fields / oversized line → proper error, server alive | `backend/internal/rpc` `TestMalformedInputKeepsServerAlive`, `TestOversizedLineRejected` |
| 0.2 | 100 concurrent requests, ids matched                        | `TestConcurrentRequests` |
| 0.3 | `$/cancelRequest` cancels a long request → `canceled`       | `TestCancelRequest` |
| 0.4 | stdin EOF → exit code 0                                     | `cmd/octod` `TestExitOnStdinEOF` |
| 0.5 | S3 stand seeded: buckets, users, 2500 keys, versions, lock, TLS | `internal/itest` `TestEnv_*` |
| 0.6 | GUI starts backend, `hello` handshake                       | `tst_backendprocess::startAndHandshake`, `tst_applifecycle` |
| 0.7 | `kill -9 octod` → crash detected, auto-restart              | `tst_backendprocess::crashAndAutoRestart`, `crashLoopGivesUp` |
| 0.8 | App quit / killed → no backend process left                 | `tst_backendprocess::stopLeavesNoProcess`, `tst_applifecycle` |

## Manual

- [ ] `make run`: window opens, footer shows "Backend dev · pid N" with a green dot.
- [ ] Hamburger menu → "About Octobucket" shows application, backend and protocol versions.
- [ ] `pkill -9 octod` while the app is open: a warning banner appears, then disappears; the footer shows a new pid.
- [ ] Run `pkill -9 octod` four times quickly: the error banner with a "Restart" button appears; "Restart" recovers.
- [ ] Close the window: `pgrep octod` prints nothing.
- [ ] Ctrl+Q quits; `pgrep octod` prints nothing.
- [ ] Switch Plasma to Breeze Dark: the window follows the system colours.
- [ ] RustFS console http://127.0.0.1:19001 (octoroot / octoroot-secret-0001) shows the seed buckets.
