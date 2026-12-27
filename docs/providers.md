# Providers and kinds of storage

How Octobucket keeps what sets one storage service apart from the others, and
how to add a provider or a whole new kind of storage.

## The rule

- **Clients decide nothing.** The Qt UI (and any later client: macOS, CLI) asks
  the backend what is possible — `connection.profile` / `provider.profile` —
  and which input is valid — `provider.resolve`, `bucket.checkName`,
  `job.validate`, `bucket.checkLifecycleRule` — and only shows the answer. It
  translates the codes it gets; it never names a provider or repeats a rule.
- **Provider specifics live in the provider's package**
  (`backend/internal/provider/<id>`). The core — `app`, `conn`, `storage`,
  `jobs` (rclone), `transfer`, `objcopy`, `fsops`, `encryption`, `keys`,
  `catalog` — knows no provider and no kind by name.
- **Protocol specifics live in the kind** (`backend/internal/s3kind` and `s3x`
  for S3, `ftpkind` and `ftpx` for FTP, `sftpkind` and `sftpx` for SFTP, `provider/testdir` for the
  test kind). The core asks the kind through
  `source.Kind`, `source.Runtime` and the optional interfaces of `source`
  (`FilesRuntime`, `BucketsRuntime`, `BucketProber`, `MethodsRuntime`,
  `Forgetter`, …).
- **One composition root.** `provider/builtin` is the only place that names
  the kinds and providers and says how each runtime is built
  (`Registry.SetRuntimeFactory`); `app.New` starts the runtimes
  (`Registry.Start` with a `source.Env`: the registry,
  `source.Connections` and `source.SecretWriter`) once the saved connections
  are open.

Tests in `provider/builtin` guard this. `boundary_test.go` fails on a provider id
or a kind id as a string literal in the core Go code; `imports_test.go` fails
on an import the architecture forbids: a core package importing a kind package,
a `provider/...` package (but `cmd/octod`: `provider/builtin`), the library of a
kind (the AWS SDK, `jlaffaye/ftp`, `pkg/sftp`, `golang.org/x/crypto/ssh`); kinds
importing each other or each other's library; a provider
importing another provider. Debt the core still has would be listed in
`importAllowlist` (empty since S6) and `kindIDAllowed` for literals (only the
`"s3"` of the `jobs.json` migration in `jobs/legacy.go`): the lists may only
shrink, the tests fail on a new violation and on an entry that no longer
holds. A new kind is one line in `kindFamilies` in `imports_test.go`
(`TestKindFamiliesCoverRegisteredKinds` fails until it is there).
`texts_test.go` checks the QML side: every feature, status, reason, descriptor
text and error code has a case in `frontend/qml/BackendTexts.js`, and the QML
and JS files name no provider.

## Layout

```
source            kinds, providers, registry (runtime factories, Start, Forget),
                  features/statuses/reasons, Merge, Connections and Env,
                  Files (the data access of kinds with paths), Buckets, Objects
                  and Versions (buckets and keys), kind-owned methods
                  (MethodsRuntime) and the contracts (sourcetest)
fsops             walking, removing, copying trees on any Files; NewObjects, the
                  Objects of a kind with paths
storage           the Opener: the Buckets and Objects of a saved connection; the
                  neutral refusal featureUnsupported
s3kind, s3x       the S3 kind: settings, presets, form, quirks (+ plain-S3 defaults);
                  the runtime on the AWS SDK and the methods only S3 has
ftpkind, ftpx     the FTP kind: settings and form; Files, tests and rclone remotes
sftpkind, sftpx   the SFTP kind: settings, form, keys and host keys; Files on pkg/sftp,
                  tests and rclone remotes
provider/<id>     one S3 provider each: info, preset, capability matrix, quirks;
                  ftpserver and sftpserver: the one provider of their kind
provider/testdir  a non-S3 kind for tests (registered only with -debug-api): provider
                  testdir offers nothing, testpaths the path route of FTP, testtrust
                  trust on first use, testsignin a sign-in to a fake authorization server
provider/builtin  the composition root: the only list of kinds and providers and
                  the factories of their runtimes: Registry(), DebugRegistry()
oauth             sign-ins (OAuth 2.0 with PKCE) for kinds with a SignInRuntime
retry             tries a call of a storage again (Retry-After, back-off) and
                  reports the waits a storage asks for (source.ReportWait)
app, conn, jobs, transfer, objcopy, encryption, keys, catalog
                  the core: works through the registry and source.*
```

## Adding an S3 provider

1. Create `backend/internal/provider/<id>/<id>.go` with a type implementing
   `s3kind.Provider`:
   - `ID()`, `Kind()` (`s3kind.KindID`), `Info()` — name, hint (translation keys
     with English text), badge, keys URL;
   - `Preset()` — regions, default region, endpoint template, path style, and
     the provider's own params of the endpoint template (`Params`: an id that
     stands as `{id}` in the template, a label, required or not, choices with
     the value each puts into the template). R2's account ID and jurisdiction
     are such params; a new one needs no change in `s3kind` or the client;
     its label gets a text in `BackendTexts.js`. `DerivedHint` says where a
     derived endpoint comes from when it is not the region alone. Every value
     that goes into the host of the endpoint must match a pattern declared
     with it: a text param its `Pattern` (R2's account ID: 32 lower-case hex
     digits, problem `accountIdInvalid` from `Problem`), the region
     `RegionPattern`; without one, `s3kind.LabelPattern` (lower-case letters,
     digits, inner hyphens, at most 63 characters — problems `hostLabelInvalid`,
     `regionInvalid`). The region is checked where it goes into a host: an
     empty endpoint of a template or of the SDK (AWS). A param with choices
     takes only its choices. As a second line, `EndpointFor` matches the
     result against the template itself (its text as it is, each placeholder
     a host label part or one of the param's choice values) and derives
     nothing otherwise (`endpointNotDerived`). Templated values today: B2 and
     Hetzner `region`; R2 `accountId` and `jurisdiction` (its region is
     checked too); AWS `region` through the SDK. The S3 kind
     makes the connection form of it (`s3kind/form.go`), the same schema every
     kind sends (`provider/builtin/testdata/descriptors` pins each provider's);
   - `Matrix()` — the `source.FeatureID`s with their status, a reason code where
     they are not plainly supported, and params where a client needs details
     (a feature left out is `unsupported` / `notApplicable`);
   - `Quirks()` — embed `s3kind.Default` in an unexported type and override only
     what differs (error classification, delete chunk size, bucket name rules,
     policy behaviour, read-back delays, retries in fresh buckets, …).
2. Add it to `provider/builtin/builtin.go` (the order is the order in the UI):
   first only to `s3DebugList` (offered with `-debug-api`), and to `s3List`
   once it is checked against the real service (`make test-real`).
3. Add the texts of new reason codes and descriptor keys to
   `frontend/qml/BackendTexts.js` and translate them (`make translations`).
4. Write the quirks' tests in the provider's package. Behaviour seen on the
   real service belongs in a comment on the quirk (what, where, when).
5. Check with `make test-real` (see the Makefile; `OCTO_REAL_BUCKET` runs the
   tests in an existing bucket).

A new difference between providers is a new hook in `s3kind.Quirks` with the
plain-S3 behaviour in `s3kind.Default` — never a check of the provider id.

`KeyPrincipals()` is how the provider's bucket policies name one of its access
keys: the fields a client asks for (`keyGrants` params), the principal they
make and its parsing back (`bucket.keyGrants`, `bucket.addKeyGrant`). Plain S3
has none (`nil`: a policy names IAM users and roles, not keys), and the matrix
entry is then `s3kind.KeyGrantsFeature` (unsupported, `keyGrantsNotByKey`).
Hetzner names a key of a project `arn:aws:iam:::user/p<project id>:<access
key>` (checked on fsn1 2026-11-26 with a key of another project: read, read and
write with multipart uploads, revoking; the bucket's own project keeps its
access, the granted key cannot change the policy).

`FreshBucket()` is the window after a bucket's creation in which the provider
may answer "not found" for a bucket that exists (Hetzner: 10 minutes; plain S3:
none). Within it a HEAD of an object answering 404 is asked again, and a
`bucket.delete` that meets "no such bucket" is not reported as done: the bucket
counts as gone only outside the window (and, where there is a window, only when
its age is known from `bucket.list` / `bucket.create`), when a HEAD of the
bucket answers 404 too and a fresh bucket listing does not show it (a listing
the credentials may not make is skipped). Otherwise the delete fails with
`bucketGoneUnconfirmed`: the bucket and its data may still be there.

Anything that restricts what a client may send is such a hook, never a hand-written
`Params` entry of the matrix: the backend enforces it, and `s3kind.WithParams` derives the
profile param from the same hook. The matrix keeps only the status, the reason and params
that merely describe (`classes`). The limit hooks are `LockLimits` (modes, retention),
`LifecycleLimits` (days, newer versions, `TagFilters`, `Noncurrent`, `AbortIncomplete`) and
`VersioningLimits` (`CanSuspend`); a provider overrides the fields that differ from plain S3
(MinIO: no `AbortIncomplete`, B2: no `CanSuspend`, R2: no tags, no noncurrent actions).

RustFS, as seen on 1.0.7 (the S3 stand, `deploy/rustfs`): conditional writes and deletes
like AWS (so it has `move`), delete markers stack, lifecycle rules keep every action, a
policy can require SSE-C keys; only `STANDARD` and `REDUCED_REDUNDANCY` storage classes. A
tampered session token is refused as `InvalidRequest` "invalid token…" (`ClassifyError`).
Keys with `//` or a `.` element cannot be written (`InvalidArgument`), as on MinIO.

B2, as seen on eu-central-003: the S3 API takes application keys only; the master key's ID is
refused with `InvalidAccessKeyId` "Malformed Access Key Id", which `ClassifyError` turns into
`keyNotForS3`. Versioning is always on (suspending it is 501). Bucket names have 6 to 63
characters and must not start with `b2-`. A busy server answers 503 ServiceUnavailable and
asks to try again, in bursts that refused every request for seconds up to minutes; the SDK's
default gives up after 3 attempts milliseconds apart and, once its shared retry quota is used
up, after the first. So the B2 client tries 10 times, waiting 1 s doubled per attempt up to
30 s (about two minutes in all), without a retry quota. Conditional PUT, CompleteMultipartUpload and DeleteObject are refused with 501, so no
`ConditionalWrites` and no `ConditionalDelete`; the source `If-Match` of CopyObject and
UploadPartCopy is enforced (`ConditionalPartCopy`). Lifecycle rules exist in the S3 API, but
only a narrow subset (prefix filters; an `Expiration` needs a twin `ExpiredObjectDeleteMarker`
rule with the same prefix, read back as `<id>_marker`; no tags, sizes, dates, newer versions,
transitions or disabled rules), so `lifecycle` stays `unsupported`, `lifecycleOutsideS3Api`:
rules are set in B2's web UI. Policies are refused (`AccessDenied` "not entitled"); the only
storage class is `STANDARD`. Object Lock (GOVERNANCE, legal hold, bypass, default retention)
works on buckets created with it; it cannot be enabled later. A daily cap of the account (download
bandwidth, Class B or Class C transactions; a free account has them) refuses requests with
`AccessDenied` "... cap exceeded. See the Caps & Alerts page ...", which `ClassifyError` turns
into `capExceeded`; a HEAD is refused with a 403 without a body, which looks like any denied
permission.

A write with a customer key (SSE-C) is confirmed after the storage accepted it: a HEAD with the
key of the version the write answered, else of the current object, must show that version, else
an ETag that `IsWrittenETag` takes for the write's, and echo the key's MD5. That proves the object
there is the one written (not a concurrent overwrite) and that it is stored with the requested
key; it does not read the content back. The ETags are compared by the backend, not by the server
with `If-Match`: MinIO answers a HEAD of an SSE-C object whose key ends in `/` with the 96 hex
digits of the sealed ETag, of which the write, GET and listings show the last 32 (its
`IsWrittenETag` takes that form; `Default` takes equal ETags only). A failed confirmation is
`protocol` with detail `writeUnconfirmed`: the object may exist, nothing is retried or removed.
Where `AddressesWrittenVersions` is false (R2: writes answer a version ID, but a HEAD with any
`versionId` is 501 NotImplemented), the HEAD asks for the current object and the ETag decides.
Where `StoresEmptyWithoutCustomerKey` is true (R2: a zero-byte PutObject with a key is answered
without the key MD5 and stored plain; `Default`: false, as seen on AWS, Hetzner and MinIO), a
keyed write of 0 bytes (the size the backend wrote, or the pinned size of a copied source) whose
keyed HEAD is refused with 400 is confirmed by a HEAD without a key instead: it must show the
written object (`IsWrittenETag`, the version where addressed), no SSE-C and `Content-Length: 0`.
The write then succeeds with `Written.WithoutKey` / `Copied.WithoutKey`, and the core records
the object as plain (`notDetected`) without a remembered key. A keyed write with content is
never accepted this way. The profile tells the user once: R2's `sseC` is `supported` with the
note `sseCEmptyPlain`.
`TestRealConditionalWrites` and `TestRealKeyedETags` (`make test-real`) check the conditions
`ConditionalWrites` claims and the ETags `IsWrittenETag` relies on against the real service.

A status that follows from a hook is taken from it the same way: every S3 matrix lists
`s3kind.MoveFeature(quirks)` as its `move` entry, `supported` only with `ConditionalDelete`
(`provider/builtin` tests that each matrix agrees with its quirks); a bucket's profile
(`s3x.Runtime.ProbeBucket`) narrows it to `unsupported`, `moveVersionedBucket` where the bucket
has or had versioning (`CheckMoveSource` refuses every move there), or `unknown` when the
versioning cannot be read. A kind method marked `ChangesProfile` (S3: `bucket.setVersioning`)
makes the core forget the bucket's cached profile. `s3kind.SyncKeysFeature()`
is the `syncKeys` entry, `unsupported` while the S3 runtime refuses keys in jobs
(`s3x.Runtime.CheckRemoteKey`, tested together). There a job side without a key over objects
that need one is refused with `jobCustomerKeyObjects` (not with a request to choose a key), which
names the way out: the browser's encryption check of the folder, another folder, or the file browser.

Limits of operations a profile announces, so that a client does not offer what the backend
refuses (`docs/rpc.md`, Profiles):

| feature | AWS | MinIO | RustFS | Hetzner | R2 | B2 | custom | FTP | SFTP |
|---|---|---|---|---|---|---|---|---|---|
| `move` | supported | unsupported, `moveNeedsConditionalDelete` | supported | unsupported, `moveNeedsConditionalDelete` | unsupported, `moveNeedsConditionalDelete` | unsupported, `moveNeedsConditionalDelete` | unsupported, `moveNeedsConditionalDelete` | partial, `moveNoReplace` | partial, `moveNoReplace` |
| `replaceFiles` | supported | supported | supported | supported | supported | supported | supported | unsupported, `replaceRefused` | supported |
| `deleteFolders` | supported | supported | supported | supported | supported | supported | supported | supported | partial, `emptyFoldersOnly` |
| `syncKeys` | unsupported, `keysForwardedOnRedirect` | unsupported, `keysForwardedOnRedirect` | unsupported, `keysForwardedOnRedirect` | unsupported, `keysForwardedOnRedirect` | unsupported, `keysForwardedOnRedirect` | unsupported, `keysForwardedOnRedirect` | unsupported, `keysForwardedOnRedirect` | not applicable | not applicable |

## Adding a kind of storage (SFTP, Dropbox, …)

1. A package with a `source.Kind`: settings (JSON), secret names, a form schema
   (`Describe`), normalization with coded field problems, a summary, and for
   job checks: `StorageKey` (which storage the connection reaches; equal keys
   are one storage whatever the connection's root or user), `StorageRoot` (where the
   connection starts in it, `"a/b"`, `""` for the top; jobs compare root +
   prefix on element boundaries, so every spelling of a folder has one
   `StorageRoot`, the folder `Files` and `Remote` start in: a kind with a
   folder on a server in its settings keeps it as `source.CleanRoot` makes
   it, which refuses `..` with `rootParentFolder`, its runtime refuses saved
   settings that still have one, and its tests run `sourcetest.RunRoots`; a
   kind whose connections can start in the
   folder the server logs their user into is also a `source.LoginRootKind`:
   `LoginRoot` names that folder (`"~user"`, `""` for a root of their own),
   sides with equal names are compared when the job is saved, others only
   before a dry run or run, by the root its `RootResolver` runtime learns
   from the server) and `NormalizePrefix` (the prefix of a job
   side as `Remote` addresses it: paths are cleaned with `source.CleanPath`,
   S3 keys stay byte for byte; `source.ErrPathOutside` /
   `source.ErrPrefixUnsupported` for what cannot be used; the prefix is an
   address already, of a listing or a saved job, and keeps naming the same
   place. A kind where a person types a prefix otherwise is also a
   `source.TypedPrefixKind`: `TypedPrefix` reads the text first, a path with
   `source.TypedPath`, where `\` separates folders. The name of a new folder
   is judged as typed text too: a name refused or changed is
   `folderNameUnsupported`). A kind that reaches a server by host and port
   checks them with `source.NormalizeHost` and `source.CheckPort`: their
   problem codes (`hostRequired`, `hostInvalid`, `portInvalid`) are shared by
   every such kind. When the shape of its settings changes, the
   kind is also a `source.SettingsUpgrader`: `conn` upgrades saved
   connections with it when they load and saves the file again (S3:
   `s3kind/legacy.go`). A kind whose providers add params to the
   features of their matrix (limits, ARNs) is also a `source.ParamsKind`
   (`WithParams`; S3 fills them in from `s3kind.Quirks`). A kind whose valid
   settings can expose credentials or data (S3: a plain-http endpoint, an
   unverified certificate) is a `source.WarningsKind`: `Warnings` gives codes
   with the field and whether saving needs the user's acknowledgement
   (`Draft.Acknowledged`, enforced by `conn` on create and update;
   `WarningCodes` lists them for the texts test). `Normalize` sees
   only placeholders for secrets in `provider.resolve`: a kind that checks
   the values of secrets (a key that must parse) is also a
   `source.SecretsChecker`, whose `CheckSecrets` the core calls on test,
   create and update with the values the draft sends. A multi-line secret is
   a `pem` field with `Secret`; with `FromFile` the user may pick a file
   instead (`Draft.Files`): `conn` reads it (a regular file of at most 64 KiB)
   before the kind sees the draft, so the kind gets its content as a sent
   secret and the keyring stores the content, not the path.
   A kind whose servers prove who they are by a key of their own (SFTP) and
   one whose connections sign in to their service (Dropbox) add what
   [A kind with a host key](#a-kind-with-a-host-key) and
   [A kind with a sign-in](#a-kind-with-a-sign-in) list.
   `CheckSecrets` sees only the secrets a draft sends, not the stored ones: a
   check of a pair where one part may be stored (SFTP: a key and its
   passphrase, when only one of them is sent) belongs in `Test` and in every
   method that logs in, with the same codes on the same fields.
2. A `source.Runtime`: `Test` (check the connection) and `Remote` (the rclone
   remote for sync jobs; rclone already supports most protocols). Everything
   about TLS verification goes into the remote's own config (a backend option,
   or a global rclone option set for that remote only as `OVERRIDE.<NAME>`):
   the global flags of a run apply to both sides of a job. An option whose
   value is a file (a key, known hosts) is a `Remote.Files` entry
   (`RemoteFile{Option, Content, Secret}`), not a path the kind writes
   itself: the core writes it for the run into a folder of its own in the
   temporary folder (0700, files 0600; on Windows the per-user `%TEMP%` keeps
   others out), sets `RCLONE_CONFIG_<SIDE>_<OPTION>` to its path, scrubs a
   secret content from what rclone reports and removes the folder when rclone
   has exited, however the run ended. A remote must not run commands on a
   server that only offers file access (SFTP: `shell_type none`, else rclone
   looks for a shell and checksum commands on every run). `CACerts` stay what they are: one
   `--ca-cert` for the run, after the system's certificates. The runtime of a
   `LoginRootKind` is also a `source.RootResolver`: `ResolveRoot` is the root
   of a connection as the server resolves it (FTP: `PWD`, SFTP: `realpath .`
   after login), absolute in the storage of its `StorageKey`; its errors are
   those of logging in, and they refuse the dry run or run. For the
   browser, the runtime is also a `source.FilesRuntime`: `Files` opens a
   `source.Files` (list, stat, mkdir, remove, rename, read from an offset,
   write; `ServerCopier` and `TimeSetter` where the protocol has them) on the
   protocol's own Go library, mapping its errors to `source.ErrNotFound`,
   `ErrExists`, `ErrNotEmpty`, `ErrPermission`. `Write` never changes the
   file it replaces before the replacement is ready. Providers preserve access
   permissions or refuse the replacement. FTP refuses a known existing file.
   SFTP stages replacements privately and verifies permissions before sending
   contents. Use `ExclusiveWriter` and `ExclusiveRenamer` only for operations
   that can guarantee the target is absent at publication. `FolderRemover`
   lets a provider enforce its own recursion limits. SFTP accepts removal of
   empty directories and refuses recursive deletion of populated directories;
   such a kind is also a `FolderDeleteChecker` (`object.count` tells the
   refusal before the delete) and says `deleteFolders` `partial` in its matrix.
   Recursive work never goes through a symbolic link to a folder: `List`
   shows a link as a file (as `lstat` does), and a kind whose listing may
   show a link as the folder it points to is a `DescentLister`, which `fsops`
   (walks, recursive listings and counts, `ListTree`, removing trees) lists
   with instead: it refuses a folder reached through a link with
   `source.ErrLinkedFolder` (`conflict`, detail `folderLinked`). The delete of
   a folder walks its tree first (the count of the confirmation is that
   walk) and deletes nothing of a tree that fails with it. `Remove` deletes a
   link, never what it points to. `sourcetest.WithSymlink` runs the contract
   of links where the kind's tests can make one. testdir and SFTP check the
   path (`lstat` of every folder, SFTP from the resolved root).
   FTP has no way to tell a link from a folder that works on every server.
   A server may list a link as a link (MLSD `type=OS.unix=slink` or
   `symlink`, LIST `l...`: ProFTPD, vsftpd) or as the folder it points to
   (ProFTPD with `ShowSymlinks off`, the `19023` port of the FTP stand); MLST
   and `CWD` follow links on all of them. ftpx checks, before it lists a
   folder for recursive work: MLST must show a folder without a `size`
   (ProFTPD gives a link shown as a folder the size of the link, a folder
   none), and `PWD` in it, as the server resolves the working directory
   (vsftpd, ProFTPD with links shown), must be the path from the `PWD` of the
   root. A folder entry with a size is listed as a file. `Remove` of what
   MLST or `CWD` take for a folder falls back to `DELE` when `RMD` refuses,
   which removes a link and refuses a folder (ProFTPD, vsftpd). Not
   guaranteed: a server that lists links as folders, gives them no size and
   keeps the path given to `CWD` in `PWD` cannot be told from a folder, and a
   link swapped in by someone else between the check and the deletion is
   followed. The root of an FTP connection is a path prefix, not a boundary:
   `Stat`, `Open`, `Write`, `Rename` and `Remove` of a path whose folders
   include a link reach where the server lets the link lead (a chroot is the
   server's to set); the app only reaches such a path where the user browses
   into a link listed as a folder. Sync jobs on FTP are rclone's FTP backend
   and follow links listed as folders.
   A storage with a rate limit
   is retried by the kind itself, not by the core: its client marks the
   answers worth another try (`retry.Later` with the `Retry-After` of a 429
   or 503, read by `retry.After`; `retry.Again` for a back-off of its own)
   and runs its requests through `retry.Do`, which waits (exponential
   back-off with jitter, bounded by a `Policy`) and reports a wait the
   storage asked for with `source.ReportWait`: transfers and copies show it
   as `waitingUntil`. Its parallelism per connection is its own (a semaphore,
   as the pool of FTP sessions). Run `sourcetest.RunFiles`
   against it: the contract the core relies on. `fsops` builds walking,
   removing and copying trees on top, and `fsops.NewObjects` makes it the
   `source.Objects` the core works with (paths as keys, folders as prefixes,
   a listing in one page sorted as keys are, path rules instead of key limits, with `Mover`,
   `ObjectCopier` and `Exister`); `object.*`, `transfer.*`, `copy.*` answer
   for the connection through it. A kind with paths implements nothing of
   `Objects` itself. A kind with buckets and keys
   (Azure Blob, GCS) is instead a `source.BucketsRuntime`: `Buckets` lists,
   checks the names of, creates and deletes the buckets of a connection and
   opens their `source.Objects` (pages of keys with a token, prefixes and
   keys each in ascending byte order across the pages, folders as
   prefixes, head, create folder, delete, upload from an `io.ReaderAt`
   counting what it sends through a `source.Meter`, download into an
   `io.WriterAt`; keys are literal strings, a failed upload leaves nothing
   behind), with the optional `KeyValidator`, `DeleteGuard`, `Exister`,
   `RecoverableDeletes` and `BucketCopier` where the storage has them
   (`KeyValidator` and `DeleteGuard` on the `Buckets` too where the rules are
   those of every bucket: copies apply them without opening a bucket). An
   `Objects` that can refuse every write into its bucket for a while is a
   `source.WriteGuard`: the core asks `CheckWrites` once per operation,
   before it writes anything (an upload request or batch, `copy.start` for
   its destination bucket, `object.createFolder`, `object.restore`,
   `object.promoteVersion`, and `job.validate` / `create` / `update` /
   `dryRun` / `run` for a bucket destination); a refusal is a
   `*source.WritesRefusedError` around an rpc error with a code of the
   kind's `Problems`, any other error means it could not tell and the
   operation is refused too, except where a job is only checked or saved.
   S3 refuses writes into a bucket its emptying rules empty
   (`bucketEmptying`, see `docs/rpc.md`), and asks only where the provider's profile can empty
   a bucket by rules (`lifecycle` not unsupported, `emptyByRules` not false). Kinds with paths have no
   `WriteGuard` (the `fsops` adapter does not pass one through). An
   `Objects` that keeps earlier versions of what is overwritten or deleted
   is also a `source.Versions` (list versions, list deleted keys, restore,
   delete a version, promote a version): the `object.listVersions`,
   `listDeleted`, `restore`, `deleteVersion` and `promoteVersion` methods
   work on it (through `Opener.Versions`), with the customer keys and the
   catalog of the core around them, and refuse a bucket without it. Run
   `sourcetest.RunObjects` against its `Objects`. A runtime of a kind with
   buckets is a `source.BucketProber`: `ProbeBucket` checks the features of a bucket
   against the server for `connection.profile` with a bucket (cached by the
   core); without it such a profile is refused. Administration only one
   kind has (S3: lifecycle and scheduled emptying, policies, Object Lock,
   multipart uploads, `bucket.info`, `bucket.setVersioning`) is RPC methods
   of the kind's own: its runtime is a `source.MethodsRuntime`, whose
   `Methods` are the names, handlers and an optional `Validate` of the
   params, and whose `Refuse` is the error for a connection of another kind.
   The core registers them after its own methods (a name taken already
   stops the start) and calls a handler only for a connection of the kind:
   it checks the params with `Validate` first, then refuses a connection of
   another kind with `Refuse`; params without a `connectionId` go to the
   handler. The client hides them by the profile. A method marked
   `BlocksWrites` (S3: `bucket.scheduleEmpty`) makes the bucket of its
   params refuse writes; the core refuses it (`bucketWritesActive`) while
   the application itself writes into that bucket. A method marked
   `Deletes` (S3: `bucket.abortUploads`, `object.deleteVersionBypass`) counts
   as a deletion in `app.activity` while its call lasts, so quitting asks
   before cutting it short.
3. Providers of that kind with a matrix: a feature the matrix leaves out is
   `unsupported` with reason `notApplicable` (the S3 features need not be
   listed); one the kind will have later is listed `unsupported` with
   `notInThisVersion`. An unknown feature id is a startup error. `buckets`
   unsupported and `browse` supported (with a `FilesRuntime`) make the profile's
   `addressing` `paths` (`source.AddressingOf`), which routes the browser to
   `Files` and tells clients to open the connection itself.

   How the core picks the data access of a connection: `storage.Opener`
   reads the addressing of its provider (`source.AddressingOf`: `buckets`
   needs the feature in the matrix and a `BucketsRuntime`, `paths` needs
   `browse` and a `FilesRuntime`) and opens accordingly, never by the kind's
   id. `Opener.Buckets` serves the `bucket.*` methods; `Opener.Objects` gives
   the `object.*` methods the `Objects` of a bucket, or for `paths` the
   connection's `Files` through `fsops`, opened once per request (one read of
   the keyring) and closed by the handler. A connection with neither is
   refused there with the neutral `notImplemented` / `featureUnsupported`
   (`params.feature`: `buckets`, or `versioning` for `Opener.Versions`), a
   bucket for one with paths with `invalidParams`. `Opener.PerCall` serves the
   transfers and copies, which run several at a time and for minutes: it
   binds the provider, settings and credentials when preparing a transfer.
   Path operations reopen the selected target on each call. Bucket runtimes
   implement `TargetBucketsRuntime` for operations bound to that target.
   A changed connection can invalidate a queued operation. The transfer engine works on `source.Objects` only (`Head`, `List`,
   `Upload`, `Download`, `Exister` and `KeyValidator` where present) and maps
   no errors of a kind: `Upload` and `Download` return rpc errors (or the
   canceled context). Copies copy between buckets through the
   `BucketCopier` of the `Buckets`, else within one `Objects` through its
   `ObjectCopier`; a connection without buckets moves through the `Mover` of
   its `Objects`. A copy into another connection needs nothing of a kind but
   `source.Objects`: the core (`relay`) downloads each object into a temporary
   file and uploads it; a move then removes the source through
   `CopiedSourceRemover` (every kind with paths has it through `fsops`; the
   contract `sourcetest.RunObjects` checks it).
   For S3, provider quirks declare the supported destination write conditions,
   source part-copy conditions and conditional delete (`ConditionalWrites`: an
   empty object is copied by a conditional PutObject where CopyObject has no
   condition). Explicit replacement
   remains a separate user choice on endpoints without conditional publication.
4. Register the kind, its providers and a runtime factory
   (`func(source.Env) (source.Runtime, error)`) in `provider/builtin`: first in
   `DebugRegistry` only (the kind in its list of kinds, the providers in a list
   of their own, the factory), offered with `-debug-api` while the kind is
   built and tested; then in `Registry` as well (the kind, the factory, the
   providers in `otherList`, whose order is the one of the UI): that last step
   is the only one a user sees. Add the kind's packages and its protocol
   libraries to `kindFamilies` in `imports_test.go`: from then on the core
   cannot import those libraries. The factory
   only builds: it keeps `Env.Conns` (`Saved` without secrets, `Target` with
   them, read from the keyring) for its calls. A runtime that keeps something
   per connection (clients, pools) is a `source.Forgetter`: the registry tells
   it when a connection changes or is deleted. One that holds resources
   implements `io.Closer` (the registry closes it at exit). A runtime that
   renews secrets itself (an access token it refreshes) writes them with
   `Env.Secrets` (`source.SecretWriter.ReplaceSecrets`): compare and swap
   under the lock of the connection, which `connection.update` and `delete`
   take too, so a renewal never brings back what the user replaced or
   deleted; `source.ErrSecretsChanged` means the stored values are not the
   ones it read (read the `Target` again and take them). It calls no
   `Forget`: the runtime updates what it keeps itself, and keeps it by
   connection id, not by the value of a secret (a pool keyed by a hash of
   the token would be rebuilt on every renewal). A secret that is a JSON
   object is removed from logs in parts as well (every string in it). The tests that
   pin the lists of providers follow the registration: `TestRegistryOrder`
   (the providers users are offered), `TestDebugRegistry` (how many with
   `-debug-api`), `TestUntestedOnlyInDebug` (while the provider is debug
   only) in `builtin_test.go`, the provider ids `provider.list` answers in
   `itest/profile_test.go`, and the descriptor golden of each new provider
   (`go test ./internal/provider/builtin -run Golden -update`, then review
   `testdata/descriptors/<id>.json`; the goldens of the other providers do
   not change). New reason and
   error codes, descriptor keys and form texts get a case in
   `frontend/qml/BackendTexts.js` (`texts_test.go`) and a translation. The
   kind, a provider or the runtime lists the error codes it sends with a
   `Problems() []string` method (`source.ProblemsOwner`); the registry
   collects them (`Registry.Problems`): `texts_test.go` checks them, so it
   needs no line for a new kind, and a job run that fails in the background
   keeps such a code as its `run.detail` (an untrusted server, a problem of
   the settings), which a code nobody lists never is. A code means one
   thing in every kind (one switch translates them, `texts_test.go` fails on
   a code listed twice): a problem several kinds have is a shared code of
   `source` (the server's host and port, the root folder, the pin), not one
   each kind lists again. Translations: `make translations` refreshes
   `frontend/po/octobucket.pot` and merges it into `po/<lang>/*.po`; the new
   messages of a language are then translated by hand, and
   `msgfmt --check` and `msgcmp po/<lang>/octobucket.po po/octobucket.pot`
   must pass.
5. A test environment the integration tests reach, independent of the other
   stands: `deploy/<kind>` (a compose file, a README, and what it generates
   for itself — certificates for TLS as `deploy/ftp`, keys as `deploy/sftp` —
   made by a Makefile target into a folder `.gitignore` lists), the Makefile
   targets `<kind>-up`, `-down`, `-reset`, `-logs` and `test-int-<kind>`
   (`OCTO_TEST_STANDS=<kind>`) with their line in the help at the top of the
   Makefile and the reset of the stand in the gates, a step that starts it
   in CI (`.github/workflows/ci.yml`, and its logs on failure), a constant of
   the stand in `itest/stand` and a loader of the environment in `itest`
   (`Load<Kind>Env` with `stand.Require`: skip when it is down, fail with
   `CI` set). Tests: the runtime's own integration test (`<kind>x`, tag
   `integration`) runs `sourcetest.RunFiles` with `WithSameRoot`,
   `WithDenied` and `WithLock` and `sourcetest.RunObjects` on
   `fsops.NewObjects`, and checks
   its rclone remote with rclone itself; `itest/<kind>_*_test.go` runs the
   path scenarios of `itest/paths_test.go` on a `pathSide` of the kind and
   what only the kind has over RPC; `itest/kinds_test.go` checks the
   refusals of a connection of the kind (`expectPathRefusals` for a kind
   with paths); a test in `frontend/tests/tst_qmlpages.cpp` creates a
   connection through the form of the schema and browses it, skipped when
   the stand is down (a path of the stand it reads is a compile definition
   in `frontend/tests/CMakeLists.txt`).

### A kind with a host key

Trust on first use of the key the server proves itself with (`sftpkind`,
`sftpx`; the fake: `testtrust` in `provider/testdir`):

- a field of type `pin` in the form, a `source.Pin` in the settings
  (`hostKey`), with `Clear` labelling "forget": the key is not secret;
- `Normalize` recomputes `Fingerprint` from `Value` and never keeps one a
  client sent; a value it cannot read is `source.ProblemPinInvalid` on the
  field;
- the kind's own protocol client checks what the server presents with
  `source.CheckPin` before it sends anything, in `Test`, `Files` and
  `Remote` alike: no pin is `untrusted` / `identityUnknown` with the
  `params.pin` to trust, another key `identityChanged` with both
  fingerprints;
- once pinned, the client offers only the algorithms of the pinned key's
  type (`sftpkind.HostKeyAlgorithms`), and a server without a key of that
  type is `identityChanged` too (SFTP reads its key with a handshake that
  stops at the host key, before any login); before a pin it offers the
  order of the usual client of the protocol (`ssh`: Ed25519 first);
- the rclone remote pins the key as well: `KNOWN_HOSTS_FILE` through
  `Remote.Files` and `HOST_KEY_ALGORITHMS` in `Config` (SFTP also
  `SHELL_TYPE none`);
- a private key is a `pem` secret with `FromFile` and `Clear`, its
  passphrase a secret of its own (`passphrase`); `CheckSecrets` parses a key
  sent with the passphrase sent, a pair with one part stored is checked by
  `Test` and every method that logs in, with the same codes on the same
  fields; rclone gets the key as a `RemoteFile` with `Secret` (`KEY_FILE`),
  not as an option in the environment.

### A kind with a sign-in

OAuth 2.0 with PKCE (Dropbox; the fake: `testsignin` and its authorization
server in `provider/testdir`, no real kind yet):

- the runtime is a `source.SignInRuntime`: `SignIn` gives the authorization
  and token URL (https; the core refuses others but for 127.0.0.1), the
  client id (a constant of the provider package), scopes, extra params of
  the authorization request (Dropbox: `token_access_type=offline`), the
  modes (`browser`, `code`) and the registered loopback ports if the service
  wants them; `SignedIn` asks the service who signed in and returns a
  `source.Grant`: the token as `oauth.TokenSecret`, the settings with the
  account (the value of the sign-in field, and an account id) and the
  account as users see it;
- the token is one secret (`token`), JSON in rclone's shape
  (`{access_token, token_type, refresh_token, expiry}`): one keyring write
  replaces it whole, and the remote hands it to rclone as it is;
- the form has a field of type `signIn` (`Action` labels the button) whose
  id is the setting with the account; `Normalize` reports
  `source.ProblemSignInRequired` on it when a new connection has no token;
  `StorageKey` comes from the account id (`signin.wait` compares it to say
  `accountChanged`);
- the factory builds `oauth.NewTokens(env.Conns, env.Secrets)`; the kind's
  client takes every access token from `Tokens.Fresh` (refreshed before it
  expires, one refresh per connection at a time, stored with
  compare-and-swap) and calls it again with `force` after a 401; a refresh
  token the service refuses (`invalid_grant`) comes back as `signInExpired`
  by itself;
- what the runtime keeps per connection (clients, sessions) is keyed by
  the connection id (`source.Forgetter`), never by the value of the token:
  a refresh would rebuild it;
- `Remote` takes the token from `Fresh` too and lists the JSON, the access
  and the refresh token in `Remote.Secrets`, so they are scrubbed from what
  rclone reports; a service that rotates refresh tokens needs rclone's
  updated token written back, which is not built yet;
- rate limits through `internal/retry` (`retry.After` of a 429 or 503,
  `retry.Do`), so transfers show `waitingUntil`.

How a kind is verified: unit tests in its packages; `sourcetest.RunFiles` on
its `Files` (the shared contract: besides reading, writing, names, errors and
renames it creates the same folder from two `Files` at once, keeps a file
that a canceled or broken write over it does not finish, rejects writes
into a read-only folder with `ErrPermission`, also over a file of that
folder, which it must not write in place, and so on; the kind passes
`WithSameRoot`, `WithDenied` and `WithLock` for what only it can set up, a
check without its option is shown as skipped); for a kind with buckets
`sourcetest.RunObjects` on its `Objects` (pagination, folders and their
markers, literal keys, not found, deleting prefixes, intact uploads and
downloads, a canceled upload leaving nothing behind and keeping the object it
was to replace; S3 passes
`WithLeftovers` for its unfinished multipart uploads), `s3x` runs it against
the S3 stand (RustFS); for a kind with paths `sourcetest.RunObjects` on
`fsops.NewObjects` over its `Files` too, with `WithSinglePage` and
`WithPathKeys` (`provider/testdir` without a server, `ftpx` and `sftpx`
against their stands); `itest/<kind>_*_test.go` against the stand.
`make test-int` runs every integration-tagged test of every package with
all stands up. `make test-int-s3`, `make test-int-ftp` and
`make test-int-sftp` run the tests that need only that stand
(`OCTO_TEST_STANDS`); tests that need two stands (FTP or SFTP <-> S3 sync)
run in `make test-int` only. A test whose stand is not
reachable skips; with the `CI` variable set (GitHub Actions does) it fails.
What every kind with paths does through the backend (browse, transfers and
a canceled one, copies and moves, jobs with a local folder, between two
connections and with S3, job checks) are the path scenarios of
`itest/paths_test.go`: functions of the connections they work on. A kind
with paths runs them against its stand (`itest/ftp_*_test.go`,
`itest/sftp_*_test.go`);
`itest/testpaths_test.go` runs them on `testpaths` without a stand.

The UI needs no change for the kind itself: it builds the connection form from
the schema, hides what the profile marks unsupported and does not offer the
connection where a feature is missing. The FTP kind is the full example:
`ftpkind` (settings, form, checks), `ftpx` (runtime and `Files` on
`jlaffaye/ftp`, rclone `ftp` remotes), `provider/ftpserver`, `deploy/ftp` and
`itest/ftp_*_test.go`. The SFTP kind is the one with trust on first use, keys
and secrets from files: `sftpkind` (settings, form, keys, pins), `sftpx`
(runtime, a pool of SSH sessions and `Files` on `pkg/sftp`, rclone `sftp`
remotes with known hosts and the key as files of the run),
`provider/sftpserver`, `deploy/sftp` and `itest/sftp_*_test.go`; it was
added with no change of the core, the other kinds or the UI beyond the
registration, texts, docs and its stand. `provider/testdir` is a minimal one
(its `Files` runs the contract without a server).
