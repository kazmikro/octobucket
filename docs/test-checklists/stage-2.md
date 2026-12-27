# Stage 2 — manual checklist (Versioning & deleted objects)

Run after `make gate-2` is green (the gate includes Stages 0–1), in a live KDE Plasma
session against the local S3 stand (RustFS). Mark items `[x]`; the gate prints the unchecked ones.

## Automated cases covered by `make gate-2`

| #    | Case | Test |
|------|------|------|
| 2.1  | Enable / suspend versioning; Object Lock bucket refuses suspend with an explanation | `TestVersion_EnableAndSuspend` |
| 2.2  | Versions newest first, `isLatest`; neighbour keys excluded; folder view | `TestVersion_HistoryOrder`, `tst_versionmodels` |
| 2.3  | Delete → marker; hidden from listing, shown in Deleted | `TestVersion_DeleteMarkerAndRestore` |
| 2.4  | Restore → latest data version back (no new version) | `TestVersion_DeleteMarkerAndRestore`, `tst_qmlpages::deletedModeRestore` |
| 2.5  | Several markers on top are all removed (AWS and RustFS stack them; MinIO collapses — unit-tested) | `TestVersion_DeleteMarkerAndRestore`, `TestLeadingMarkersAndDeletedAggregation` |
| 2.6  | Delete → re-upload → delete: counts right, restore returns the newest upload | `TestVersion_DeleteReuploadCycle` |
| 2.7  | Batch restore of 50 keys with already-restored / marker-only keys | `TestVersion_BatchRestore` |
| 2.8  | Delete non-current / current / only version; deleting a marker = restore | `TestVersion_DeleteSpecificVersions` |
| 2.9  | Make current (copy, metadata kept; multipart copy for large versions) | `TestVersion_Promote`, `TestVersion_PromoteMultipart`, `TestVersion_PromoteKeepsAttributes` |
| 2.10 | Download a specific version, also of a deleted object | `TestVersion_DownloadSpecificVersion` |
| 2.11 | Suspended: `null` version overwritten, older versions kept | `TestVersion_SuspendedNullVersion` |
| 2.12 | 1500 versions of one key, 1200 deleted keys across pages | `TestVersion_Pagination`, `tst_versionmodels::deletedPagination` |
| 2.13 | Unversioned bucket: no deleted objects; version modes disabled | `TestVersion_UnversionedBucket`, `tst_qmlpages::versionModesNeedVersioning` |
| 2.14 | Locked version → `locked` with mode and date | `TestVersion_LockedVersion` |
| 2.15 | `readonly`: browse versions yes, restore / delete version → access denied | `TestVersion_ReadonlyCanBrowseNotRestore` |
| 2.16 | Typed confirmation: exact, case-sensitive; Enter confirms; reopening clears | `tst_qmlpages::dangerConfirmNeedsExactName` |
| 2.17 | Version / deleted models (paging, selection) | `tst_versionmodels` |

## Manual

- [ ] `seed-versioned`: the mode switch shows "Deleted · 1"; "All Versions" and "Deleted" are disabled for `seed-plain`.
- [ ] Design scenario: upload `config/app.yaml` twice into a versioned bucket, delete it, find it in "Deleted", look at the timeline, "Restore Object" → back in "Objects".
- [ ] "Restore Selected" with several checked rows; the result message counts restored / skipped.
- [ ] "Download Latest Versions…" saves the deleted objects' last versions into the chosen folder.
- [ ] Timeline: "Make Current" on an old version → it becomes current, history keeps all versions.
- [ ] "Delete Permanently…": button stays disabled until the exact key is typed; deleting a version of a `seed-locked` object shows the Object Lock message.
- [ ] Properties panel of an object in a versioned bucket lists the latest versions; "Version History" opens the All Versions mode with that key.
- [ ] Sidebar: "Enable Versioning" on a new bucket switches the icon and enables the modes; "Suspend Versioning…" explains the consequences.
- [ ] Russian UI: new texts are translated; Breeze Dark: badges and timeline readable.
