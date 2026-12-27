# Stage 4 — manual checklist (Advanced S3 management)

Run after `make gate-4` is green (includes Stages 0–3), in a live KDE Plasma session
against the local S3 stand (RustFS). Mark items `[x]`; the gate prints the unchecked ones.

## Automated cases covered by `make gate-4`

| #    | Case | Test |
|------|------|------|
| 4.1  | Lifecycle round trip of all rule fields; validation names the field; delete | `TestLifecycle_RoundTrip`, `TestLifecycle_RuleValidation`, `tst_qmlpages::bucketSettings` |
| 4.2  | Lifecycle actually expiring objects — **not automatable on the stand** (whole days); real providers, Stage 5 | — |
| 4.3  | GOVERNANCE: delete refused, bypass deletes; shortening needs bypass | `TestObjectLock_GovernanceBypass`, `tst_qmlpages::governanceBypassFromHistory` |
| 4.4  | COMPLIANCE: no delete/shorten even with bypass; extend OK; delete after expiry | `TestObjectLock_ComplianceRetention` |
| 4.5  | Legal hold blocks delete until released | `TestObjectLock_LegalHold` |
| 4.6  | Default retention applied to new objects; set/clear; lock-less bucket → conflict | `TestObjectLock_DefaultRetention` |
| 4.7  | Policy "public read on public/": anonymous GET 200 / 403, removed → 403 | `TestPolicy_PublicReadAndInvalidJSON` |
| 4.8  | Invalid policy JSON rejected locally (line number); server rejection readable | `TestPolicy_PublicReadAndInvalidJSON`, `tst_qmlpages::bucketSettings` |
| 4.9  | Unfinished uploads listed with parts/size; abort selected / older than N days | `TestBucket_IncompleteUploads` |
| 4.10 | Capabilities: probe on the stand; NotImplemented from a server hides the feature | `TestProfile_ProbeAndPresets`, `caps.TestProbeAgainstFakeServer` |
| 4.11 | R2 (account ID → endpoint) and B2 presets; R2 capabilities card | `TestProfile_ProbeAndPresets`, `s3kind.TestPresetEndpointFor`, `builtin.TestPresetsNormalize`, `tst_qmlpages::connectionFormR2` |
| 4.12 | `scoped` user: own bucket works, others denied per call, nothing else breaks | `TestBucket_ScopedUser` |
| 4.13 | Emptying by lifecycle: rules added next to user rules, renewed not duplicated, state/since, cancel keeps user rules, read-only denied | `TestLifecycle_ScheduleEmptying`, `TestLifecycle_CancelEmptyingWithoutUserRules`, `TestLifecycle_EmptyState`, `TestLifecycle_ScheduleEmptyingReadonlyDenied`, `tst_qmlpages::bucketDeleteDialog` |
| —    | MinIO silently drops "abort unfinished uploads" in lifecycle rules → refused before saving; RustFS keeps it | `s3x` `ruleAbortUnsupported` tests, `TestLifecycle_AbortIncompleteKept` |

## Manual

- [ ] "Delete Bucket…" on a non-empty bucket: choose "Let the provider empty it", type the name → "Emptying Scheduled" (on providers that drop it, with the note about unfinished uploads); the sidebar shows a red trash icon with the start date.
- [ ] Bucket Settings → Lifecycle shows the two `octobucket-empty-…` rules and the banner; "Stop Emptying" removes only them.
- [ ] "Delete Bucket…" again while emptying runs: info "being emptied since…", the lifecycle choice is disabled; "Delete everything now" still works.
- [ ] On a real provider (Hetzner/AWS): schedule emptying on a test bucket, check after 1–3 days that it is empty and "Delete Bucket…" deletes it directly.

- [ ] Bucket menu → "Bucket Settings…": four tabs on the stand (RustFS).
- [ ] Add a rule with the dialog (prefix, tags, several actions), Save; switch to "Edit as JSON", change a number, Save again.
- [ ] Object Lock tab on `seed-locked`: default GOVERNANCE 1 day is shown; switch to COMPLIANCE → warning appears (don't save on a bucket you care about).
- [ ] Object in `seed-locked`: properties show the lock; "Retention…" extends it; Legal hold switch on/off.
- [ ] History of a locked version: "Delete Permanently…" → GOVERNANCE message → "Delete with Governance Bypass…" asks for the key.
- [ ] Policy tab: template "Public read", Save; `curl http://127.0.0.1:19000/<bucket>/public/<file>` works; Remove Policy → 403.
- [ ] Unfinished Uploads: cancel a big upload in the browser — the aborted upload must NOT show up here (it is cleaned up); start one with `mc` and abort it from the tab.
- [ ] New connection: choose Cloudflare R2 → Account ID field, endpoint fills in; capabilities card shows Versioning "No". Choose Backblaze B2 → region list.
- [ ] Russian UI, Breeze Dark: tabs, rule cards, badges ("Частично" in orange) are readable.
