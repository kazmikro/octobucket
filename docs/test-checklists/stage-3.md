# Stage 3 — manual checklist (Sync via rclone)

Run after `make gate-3` is green (includes Stages 0–2), in a live KDE Plasma session
against the local S3 stand (RustFS). Mark items `[x]`; the gate prints the unchecked ones.

## Automated cases covered by `make gate-3`

| #    | Case | Test |
|------|------|------|
| 3.1  | Dry run lists exactly the expected +/~/− (with sizes) | `TestSync_DryRunMatchesRealSync` |
| 3.2  | After a sync the dry run is empty (dry run = real result) | `TestSync_DryRunMatchesRealSync` |
| 3.3  | Sync deletes in a versioned bucket become restorable delete markers | `TestSync_DeletesAreRestorable` |
| 3.4  | Copy never deletes; Move empties the source; S3 → local keeps the structure | `TestJob_CopyMoveDownload` |
| 3.5  | Bucket → bucket across two connections | `TestJob_BucketToBucketAcrossConnections` |
| 3.6  | Cancel mid-transfer → canceled, rclone gone, rerun completes | `TestRclone_CancelAndRerun` |
| 3.7  | Progress events while running, monotonic bytes | `TestRclone_Progress` |
| 3.8  | Access denied → failed with per-file errors, no hang | `TestJob_AccessDeniedFailsWithFileErrors` |
| 3.9  | 3 running + 1 queued; running job cannot be re-run or deleted | `TestRclone_ConcurrencyLimit` |
| 3.10 | transfers / bwlimit / retries / checksum reach rclone; checksum catches same size+mtime | `TestRclone_FlagsAndSecrets`, `TestSync_ChecksumDetectsSameSizeSameMtime` |
| 3.11 | No secret on rclone's command line; no rclone config written in HOME | `TestRclone_FlagsAndSecrets`, `rclone` unit tests |
| 3.12 | Backend killed mid-run → rclone stops, job "interrupted", rerun works | `TestRclone_CrashMarksInterrupted` |
| 3.13 | rclone missing / too old → clear "notImplemented" error | `TestRclone_MissingOrOld` |
| 3.14 | Spaces, Cyrillic, symlinks (skipped), empty folder; input validation | `TestJob_LocalPaths`, `TestJob_Validation` |
| 3.15 | Jobs model follows notifications; sync needs a fresh dry run | `tst_jobmodel`, `tst_qmlpages::syncPageFlow` |
| —    | Browser "Synchronize…" prefills the new job | `tst_qmlpages::browserSynchronizePrefills` |
| —    | Empty state → "Create Job": folder size, versioning info, auto name, delete warning per mode, swap, first dry run starts by itself | `tst_qmlpages::syncEmptyStateAndCreateJob` |
| —    | `local.stat` counts files/bytes, stops at limits, does not follow symlinks | `localfs` unit tests |

## Manual

- [ ] Without jobs the Sync page shows the empty state (illustration, "Create Job", three mode cards); without connections the button is disabled and says "Add a connection first."
- [ ] Drag a folder from Dolphin onto the empty Sync page: the job dialog opens with that folder as "From".
- [ ] Job dialog: "From"/"To" cards switch between Folder and Bucket; the folder picker shows name, path and "N files · size"; the bucket list is grouped by connection; ⇄ swaps both sides.
- [ ] The warning under "What to do" changes with the mode and says whether deleted files can be restored; the name follows "folder → bucket" until you edit it.
- [ ] "Create Job" for a Sync job immediately shows the dry run of the new job.

- [ ] Design scenario "Site → static-site": browser → bucket folder → "Synchronize…" → choose a local folder → Save → Dry Run shows +/~/− chips and the list → Start Sync.
- [ ] Delete a local file, Dry Run again: the delete warning says whether it can be restored (versioned vs. plain bucket).
- [ ] A large folder with a speed limit (2 MB/s): progress bar, speed and "s left" update; footer shows "Sync: 1 running"; Cancel stops it.
- [ ] A desktop notification appears when a job finishes or fails (not when canceled).
- [ ] Copy from a bucket folder into a local folder (download a whole folder).
- [ ] Edit a job (switch to Copy, change options): the old dry run disappears; "Start" is enabled for Copy without a dry run.
- [ ] `ps -ef | grep rclone` during a run shows no secret; `ls ~/.config/rclone` does not exist (unless you use rclone yourself).
- [ ] Quit the app while a job runs: rclone stops; reopening shows the job as canceled.
- [ ] Russian UI and Breeze Dark look right on the Sync page and the job dialog.
