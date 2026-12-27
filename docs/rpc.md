# Octobucket backend protocol (octod ⇄ GUI)

Protocol version: **1** (`rpc.ProtocolVersion` in Go, `BackendProcess::ProtocolVersion` in C++,
`BackendProcess.protocolVersion` in Swift, macOS).

### When the version changes

Both sides must speak the same number: `hello` is refused, and the client refuses a backend that
answers another one, so a pair that does not fit stops at the start with a clear message instead of
failing on a method later. There is no range and no negotiation.

Raise the version (in Go, in C++, in Swift and here, together) for every change after a release that an
older client or backend would not survive: removing or renaming a method, a parameter, a result
field or an error `kind` / `detail` code, making an optional parameter required, or changing what a
field means. Adding a method, an optional parameter, a result field or a code does not need it.
A test (`TestProtocolVersionsAgree`) checks that the four numbers are equal, and
`TestRegisteredMethodsSnapshot` reminds you of this rule when the method list changes.

Version 1 is the version of the first release. The contract changed freely before it (for example
`transfer.upload` takes `prefix` instead of `key`, `transfer.download` takes `folder` instead of
`localPath` / `overwrite`); no client with the old forms was ever released, so these changes did not
raise the version. History of the versions after a release goes here:

| version | released with | incompatible changes |
|---------|---------------|----------------------|
| 1       | first release | –                    |

## Transport

- The GUI starts `octod` as a child process and talks **JSON-RPC 2.0** over its stdin/stdout.
- Framing: **one JSON object per line** (NDJSON), UTF-8, `\n` terminated (`\r\n` accepted).
- Inbound lines over 8 MiB are rejected with a parse error (`id: null`); the server keeps running.
- **stdout is protocol-only.** `octod` logs structured JSON to **stderr**; the GUI forwards it to the
  `octobucket.backend` logging category. Secrets must never appear in logs or command lines.
- Batch requests (JSON arrays) are not supported (`-32600`).
- Request ids must be numbers or strings; ids must be unique among in-flight requests.

## Lifecycle

1. GUI starts `octod -log-level info` (on Linux with `PR_SET_PDEATHSIG=SIGTERM`; macOS has no
   such signal, there a GUI that dies ends `octod` by the stdin EOF of step 4, and `octod`
   ignores the broken pipe of its stdout/stderr so that it still cleans up).
2. GUI sends `hello`; until it succeeds the backend is "starting" (timeout 5 s → killed, restarted).
3. Normal operation. Requests run concurrently in the backend.
4. Shutdown: GUI sends `shutdown`, closes stdin, waits 3 s, then SIGTERM, then SIGKILL.
   `octod` also exits on its own on **stdin EOF** and on SIGINT/SIGTERM (exit code 0).
   Before exiting it cancels transfers, jobs, encryption checks and browser copies at once
   and waits for their cleanup (aborting multipart uploads, removing temporary `.octopart` /
   `.octotmp` files: up to 30 s each, run concurrently). No rclone outlives `octod`, even one
   killed hard: Linux stops it with a parent-death signal, Windows with a job object, macOS with
   a guard (`octod` started as `-rclone-guard` and `-rclone-watch`: a watcher that stops rclone
   when a pipe only `octod` holds closes). Quitting from the window first asks
   `app.activity`; with something active the GUI asks the user, and when the user quits
   anyway it sends `shutdown` and waits up to 45 s for the backend to exit (showing that it
   is stopping) before SIGTERM, then SIGKILL 1 s later. A SIGTERM/SIGINT to the GUI (session
   logout) quits without asking, with the 3 s wait.
5. Unexpected exit → pending requests fail with kind `backendCrashed`; the GUI restarts the
   backend up to 3 times (back-off 0.5 s × n), then shows a "failed" state with a manual restart.

### One backend per config directory

The state files of the config directory (`$OCTOD_CONFIG_DIR`, else `octobucket` in the user
config dir: `connections.json`, `keys.json`, `jobs.json`, `catalog.db`) are read once at start and
then rewritten whole, so two backends on one directory would erase each other's changes and could
run the same job twice. Before it opens any of them, `octod` takes an exclusive, non-blocking OS
lock on `octod.lock` in that directory (`flock` on Linux and macOS, `LockFileEx` on Windows; on
other systems it does not start) and holds it while it runs. The OS drops the lock when the process
ends, however it ends: a crash leaves no stale lock, and the file itself is never removed. The lock
is per directory: backends with different `OCTOD_CONFIG_DIR` (tests) run side by side.

When another process holds the lock, `octod` serves nothing and touches no state file. It writes
one notification to stdout and exits with code **3**:

```json
{"jsonrpc":"2.0","method":"startupFailed","params":{"code":"alreadyRunning","message":"…"}}
```

`code` is the reason: `alreadyRunning` (another application) or `agentBusy` (the backend of an agent,
which has work under way; see [below](#agent-socket)). The GUI translates it in
`BackendTexts.startupFailure`, `message` is for logs. The GUI acts on the notification, not on the
exit code: it arrives while the GUI waits for `hello`, the backend becomes "failed" with
`Backend.startupFailure` = the code, it is not restarted, and the window shows only the text of the
code with a Quit button.

### Agent socket

Started with `-agent-socket` (the Qt GUI does so), `octod` also serves local agents, `octod mcp`
(see [mcp.md](mcp.md)), on the unix socket `agent.sock` in the config directory, mode 0600. Each
connection speaks this protocol with ids and cancellations of its own, over the same handlers and
behind the same application lock, with these differences:

- only the methods the MCP tools use exist (`mcp.Allows`); any other one is `methodNotFound`:
  nothing that takes or returns secrets, unlocks or stops the application;
- it gets no server notifications: those, of an agent's transfers, copies and jobs too, go to the
  client on stdin/stdout, which also learns of the buckets an agent created or deleted
  (`buckets.changed`).

Closing the connection cancels its requests under way, not the transfers, copies and jobs it
started. A socket that cannot be opened (e.g. a config directory whose path is too long for one) is
logged and nothing else. The macOS client does not pass the flag: its lock is its own (see
[Application lock](#application-lock)), and the socket would go around it.

With no application open, `octod mcp` starts a backend of its own, `octod -for-agents`, which serves
the same socket. An application's `octod` that finds the directory held asks the holder over the
socket to make way (`app.makeWay`, answered while locked too). An agents' backend with no request and
no operation under way ends at once and the application's takes the directory; a busy one stays, and
the application gets `startupFailed` with `agentBusy`. The backend of another application never makes
way.

## Cancellation

The client sends the notification

```json
{"jsonrpc":"2.0","method":"$/cancelRequest","params":{"id":42}}
```

The request's context is cancelled; the request is still answered, with error code `-32800`, kind `canceled`.
Unknown or finished ids are ignored.

## Errors

```json
{"jsonrpc":"2.0","id":7,"error":{"code":-32000,"message":"Access Denied","data":{"kind":"accessDenied"}}}
```

| code   | meaning                          |
|--------|----------------------------------|
| -32700 | parse error (invalid JSON, line too long) |
| -32600 | invalid request                  |
| -32601 | method not found                 |
| -32602 | invalid params (unknown fields are rejected) |
| -32603 | internal error (incl. handler panic) |
| -32800 | request canceled                 |
| -32000 | application error, see `data.kind` |

`data.detail` narrows the kind down. Where it is a code meant for users (the table at the end of
[Profiles](#profiles)), a validation error also names the input it is about in `data.field`, and
`data.params` carries the values the text of the code shows (e.g. `{min, max}` of a number: a
client puts them into its text instead of knowing them).

`data.partial` is what a call had already done when an error stopped it or it was canceled, in the
shape of its reply (`object.delete`: `{deleted, failed, errors, errorsTruncated?}`); absent when it
had done nothing or the method does not report it. A client shows it with the error: what was
done stays done.

`data.kind` values the UI reacts to: `parse`, `invalidRequest`, `methodNotFound`, `invalidParams`,
`internal`, `canceled`, `protocol`, `auth`, `accessDenied`, `notFound`, `notImplemented`, `locked`,
`network`, `tls`, `conflict`, `validation`, `keyRequired` (the object is encrypted with a customer
key, SSE-C, and the request had none), `keyMismatch` (the customer key is not the object's),
`untrusted` (the server presented an identity the connection does not trust, see below),
`appLocked` (the application is locked, see [Application lock](#application-lock)).
Client-side only: `backendUnavailable`, `backendCrashed`.

`untrusted` (trust on first use: the host key of an SFTP server, later a certificate) comes from `connection.test`
and from every method that reaches the server (the browser, transfers, copies, `job.dryRun`):
nothing is sent to a server, not even a password, before its identity is the pinned one.
`data.field` is the `pin` field of the form that holds the trusted identity, `data.detail` one of:

- `identityUnknown`: the connection has no pin. `params.pin` = `{value, fingerprint}` is what the
  server presented. A client may show the text of the code with `params.pin.fingerprint` and ask
  the user; once trusted, it puts `params.pin` as it is into the field named by `data.field`
  (`settings[field]`) and tests again. It needs to know nothing else of it.
- `identityChanged`: the server presented another identity than the pinned one: a hard refusal,
  `params` = `{pinned, presented}` (the two fingerprints), nothing to trust. Replacing a pin takes
  two deliberate steps: forget it (save the connection without the field), then test and trust.

```jsonc
{"code": -32000, "message": "…", "data": {"kind": "untrusted", "detail": "identityUnknown",
  "field": "hostKey", "params": {"pin": {"value": "ssh-ed25519 AAAA…", "fingerprint": "SHA256:…"}}}}
{"code": -32000, "message": "…", "data": {"kind": "untrusted", "detail": "identityChanged",
  "field": "hostKey", "params": {"pinned": "SHA256:old…", "presented": "SHA256:new…"}}}
```

## Server notifications

Sent without `id` at any time.

| method               | params | when |
|----------------------|--------|------|
| `transfer.progress`  | a transfer view (see `transfer.list`) | on state change and every 250 ms while running |
| `operation.progress` | `{"opId", "done", "total"}` (`total` −1 = unknown) | during long operations that were given an `opId` (≤ 5/s) |
| `job.event`          | a `Job` (see `job.get`) | on create/update, dry run, state change and stats (~1/s while running); for a job with a plan, after `connection.update` / `connection.delete` of a connection of its sides |
| `job.removed`        | `{"id"}` | after `job.delete` |
| `encryption.scan`    | a `Scan` (see `encryption.scan.start`) | on start, after every 100 examined objects, and at the end |
| `copy`               | a `Copy` (see `copy.start`) | on start, at most every 250 ms while running, and at the end |
| `buckets.changed`    | `{"connectionId"}` | after an agent created or deleted a bucket (see [Agent socket](#agent-socket)); not for the client's own calls |
| `lock.changed`       | `{"locked", "trigger"?}` (`trigger`: `manual`, `screenLock`, `idle`, `minimized`; set when it locked) | on every lock and unlock |
| `startupFailed`      | `{"code", "message"}` | instead of serving, right before `octod` exits (see [One backend per config directory](#one-backend-per-config-directory)) |

## Pagination

`object.list` takes `{"pageToken": "<opaque>", "pageSize": 1000}` and returns
`"nextToken"` (empty on the last page, which also says `"complete": true`). The UI requests the
next page on scroll. A listing is not sorted any other way than by name on the server: that would
need every page first.

## Methods

### `hello`

Params: `{"client": "octobucket/0.1.0", "protocolVersion": 1}`
Result: `{"name": "octod", "version": "…", "protocolVersion": 1, "pid": 1234}`
Errors: `protocol` with `data.detail` `protocolMismatch` and `data.params` `{client, backend}` on version mismatch; `invalidParams` without `protocolVersion`.

### `ping`

Result: `{"pong": true, "time": "<RFC 3339>"}`

### `shutdown`

Result: `{}`; the backend exits right after answering (after the cleanup of Lifecycle, 4).

### `app.activity`

No params. Result: `{active, uploads, downloads, queued, copies, moves, scans, deletions,
restores, jobs: [{name, queued?}]}` (`name` is `""` while the application is locked) — what is queued or running and quitting would cancel: uploads
and downloads (`queued`: of them, those not started yet), browser copies and moves (`copy.start`),
encryption checks (`encryption.scan.start`), sync jobs queued or running (by name, sorted), and
the calls being answered that delete or restore for as long as they last: `deletions`
(`object.delete`, `object.deleteVersion`, `bucket.delete`, and the kinds' methods that delete —
S3: `object.deleteVersionBypass`, `bucket.abortUploads`) and `restores` (`object.restore`,
`object.promoteVersion`); cancelled part-way, they leave what they already deleted or restored
that way. `active`: any of them. The same operations, restricted to what writes into one bucket, are what a method
that blocks writes refuses with `bucketWritesActive`.

### Application lock

While the lock is on and locked, the backend answers only `hello`, `ping`, `shutdown`,
`app.activity` and `lock.*`; every other method is refused with kind `appLocked` (detail
`appLocked`). Transfers, copies and jobs already running go on; the runtimes forget what they keep
of the connections. Unlocking is the platform's check of the user: on Linux polkit
(`org.octobucket.Octobucket.unlock`, `auth_self`, from the installed policy file) with the
desktop's agent asking for the user's password. A backend that starts with the lock on starts
locked. Settings: `<config>/applock.json`.

The macOS client does not use this lock: there is no polkit on macOS, so it locks itself
(LocalAuthentication: Touch ID or the login password) with the same settings, defaults and rules
(turning the lock on or off asks the user, a lock that cannot check the user is turned off without
a check, an app whose lock is on starts locked), and covers all its windows; the backend stays
unlocked and serves it. A deliberate exception to "all logic in the backend", for macOS only.

`Settings` = `{enabled, onScreenLock, idleMinutes, onMinimize}` (`idleMinutes` 0…720, 0 = no idle
lock; defaults: off, screen lock on, 15 minutes, minimize off). `State` = `{locked, settings}`.

- `lock.state` → `State`.
- `lock.profile` → `{unlock, screenLock}`, each `{status: "available"|"unavailable", reason?}`;
  reasons: `lockServiceUnavailable` (polkit cannot be reached, e.g. in a Flatpak),
  `lockNotInstalled` (the policy file is missing), `lockScreenWatchUnavailable`.
- `lock.setSettings {settings}` → `State`. Turning `enabled` on or off asks the user first (the
  system's dialog; the call lasts until it is answered, and can be canceled); turning it off
  needs no check when the user cannot be checked. Refused while locked (`appLocked`). Details:
  `unlockDenied`, `unlockInProgress`, `lockUnavailable` (`params.reason`: a reason above),
  `lockIdleMinutes` (field `idleMinutes`, `params.max`).
- `lock.lock` → `State`; `lockNotEnabled` when the lock is off.
- `lock.trigger {trigger: "idle"|"minimized"}` → `State`: what only the client sees (no input
  for `idleMinutes`, the window minimized); the backend locks if the settings ask for it. The
  backend watches the screen lock itself (`org.freedesktop.ScreenSaver.ActiveChanged`).
- `lock.unlock` → `State`; asks the user, cancelable. `unlockDenied` (dismissed or wrong
  password), `unlockInProgress`, `lockUnavailable`. A lock that came while the dialog was up wins.
- `lock.disable` → `State`: turns the lock off while locked without a check, only when the user
  cannot be checked (the policy was removed, or the last check found no agent); otherwise
  `lockAvailable`.

### Providers and connections

A connection is to a *provider* (Hetzner, AWS, …) of a *kind* of storage (today `s3`; with
`-debug-api` also the test kind `testdir`, see below). The
kind decides what the settings of its connections are, which secrets they have and how they are
checked; the provider fills in its preset (regions, endpoint template, …). Clients build the form
of every kind and provider from the schema in its descriptor and ask the backend for everything
derived or checked (`provider.resolve`); they keep no provider or kind rules of their own, and a
new provider or kind needs nothing in a client but the texts of its codes.

Secrets are only ever *sent* to the backend; no method returns them.

| method | params | result |
|---|---|---|
| `provider.list` | — | `{items: [Descriptor]}`, in the order the UI offers them |
| `provider.resolve` | `{draft: Draft, id?}` | `{settings, fieldErrors: [{field, reason, params?}], derived: [field], testable, warnings: [Warning]}`: the draft normalized without saving it and without a request to the storage (derived endpoint, default region, …), and **all** its problems (`reason`: a problem code below, `params`: the values its text shows); `derived`: the fields with `derived` in the form whose value in the draft is empty or the one the backend derives; `testable`: `connection.test` takes the draft (its only problems are of what saving needs: the name). With `id` (editing a saved connection) secrets not sent count as stored. `warnings`: what the normalized settings expose without being wrong (Connection warnings); a client shows them by their `field` and has the user acknowledge those with `needsAck` before saving. Secret values are only checked for presence: send a placeholder such as `"*"` instead of the real value; a file in `files` is only checked to be readable (its problems are those of `Draft.files`), not read, and the kind does not check the values of secrets here. Malformed settings → `invalidParams` |
| `connection.list` | — | `{items: [Connection], legacyIgnored?: true}` — `legacyIgnored`: a `connections.json` of an earlier version was set aside as `connections.v1.json` (not converted) and no connection was added since; show once that the old connections must be added again |
| `connection.get` | `{id}` | `Connection + {secretsMissing?: [name]}` (secrets the connection lists but the keyring has lost) |
| `connection.create` | `Draft` | `Connection`; settings with a warning that has `needsAck` (Connection warnings) whose code is not in `acknowledged` → `validation` `warningUnacknowledged` (`data.field`: the warning's field, `params`: `{warning}`), nothing saved |
| `connection.update` | `{id, ...Draft}` | `Connection`; the provider can change within its kind only; `acknowledged` as for `connection.create`, on every save of such settings |
| `connection.delete` | `{id}` | `{}` (keyring entries removed). The keys of the connection and its buckets stop being defaults; what `catalog.db` knew about its objects is dropped, except, per saved key and bucket, the number of objects known to be encrypted with the key, kept with the connection's name and `summary` (`key.list` `places`, `removed`) until the key is deleted. A connection removed whose keyring entries could not be removed → `internal` `connectionSecretsLeft`: it is gone all the same, with everything above |
| `connection.keyedObjects` | `{id}` | `{objects, keys: [{id, name, objects}]}`: the objects of the connection `catalog.db` knows to be encrypted with saved keys, per key (`key.list` `places` of the connection). The dialog of `connection.delete` says that these keys keep them |
| `connection.test` | `{id}` or `{draft: Draft}` or both (secrets the draft does not send are the stored ones; a draft needs no name) | `{bucketCount?, latencyMs, summary, warnings: [code], profile: Profile}`: `warnings` the codes of the runtime's test (`insecureTls`) and of Connection warnings; `bucketCount` for kinds with buckets; `profile` is the provider matrix checked against the server (S3: probed on the first bucket, `source: "probe"`, without bucket params) |

`Descriptor` = `{id, kind, name: Text, hint: Text, badge, keysUrl?, form: [Field], sections?:
[Section]}`:

- `Text` = `{key, text}`: `key` is a stable code a client translates (e.g. `provider.aws.hint`),
  `text` the English original it shows for a key it does not know. An empty `key` is a proper
  name or a value shown as it is (region names: the providers' own place names and AWS's region
  names). Never a reason to treat a provider differently.
- `badge`: a short mark shown next to the name; `keysUrl`: docs on creating credentials.
- `form`: the connection form, one input per field in this order: `Field` = `{id, type, label:
  Text, placeholder?, placeholderText?: Text, required?, secret?, choices?: [{id, label: Text}],
  editable?, default?, section?, half?, monospace?, derived?: {hint: Text, edit: Text}, clear?:
  Text, fromFile?: Text, warning?: Text, action?: Text}`.
  - `type`: `text`, `number` (a whole number), `password`, `bool`, `path` (a local folder), `url`,
    `pem` (PEM text: certificates, or a key where the field is `secret`: a multi-line secret; the
    kind gives the `placeholder`), `choice` (one of `choices`; `editable`: a value typed in that
    is none of them is taken as it is, the value of a choice shown is its `id`), `pin` (a trusted
    server identity `{value, fingerprint}`, set only from the `params.pin` of an `untrusted`
    error; shown read-only by its `fingerprint`; with `clear`, the label of the action that
    forgets it: the field is then not sent. The kind computes `fingerprint` from `value` and
    never takes the one a client sends), `signIn` (signing in to the service in the browser, see
    [Signing in](#signing-in): `action` labels the button; the value in `settings[id]` is the
    account signed in as, which the client shows as it is, from `provider.resolve`'s `settings`).
  - The value goes to `settings[id]`, or to `secrets[id]` when `secret`. An `id` with dots is a
    path into the settings: `params.accountId` is `settings.params.accountId`. The `field` of a
    problem is this `id`.
  - `default`: the value of a new connection (a value without a default stays empty and is not
    sent). `placeholder`: an example value shown as it is; `placeholderText`: one to translate.
    `required`: the provider needs a value (the problems say when it is missing).
  - `section`: the `id` of the section the field is in (none: before the first section). `half`:
    the field takes half a row where the form is wide enough, two such fields share one.
    `monospace`: a code or an address rather than words.
  - `derived`: the backend derives the value from the others (S3: the endpoint from the region and
    the provider's params). While the user has not entered one, the field is sent as `""` and
    shows the value of `provider.resolve`'s `settings`, read-only, with `hint` under it; the
    action labelled `edit` lets the user enter a value of their own (starting from the derived
    one), which is then sent as it is. A saved connection's value is sent as it is until the first
    answer of `provider.resolve`: if the field is in its `derived`, the value is the derived one
    and the field goes back to being derived.
  - `secret` fields never come back from the backend. A secret not typed in is not sent (the
    stored one stays; the client may say so in the placeholder). `clear`: the kind takes `""` as
    removing the stored secret; the label of the choice to do so, shown for a stored one.
  - `fromFile` (on a `secret` field): the secret may be taken from a local file instead of typed
    in; the label of the action that picks it. The client puts the file's absolute path into
    `Draft.files[id]` (not into `secrets`); the backend reads the file on `connection.test`,
    `create` and `update` and stores its content in the keyring as that secret, never the path.
  - `warning`: shown while a `bool` field is on.
  - Problems show under their field once it holds a value or the user changed it.
- `sections`: `Section` = `{id, title: Text, collapsed?}` in order after the fields without one.
  `collapsed`: only the title shows, as a toggle, until the user opens it; for a saved connection
  it is open when one of its fields holds a value other than its default or a stored secret.

Between providers of the same kind a client may keep what the user typed in fields both forms
have (S3: the keys); the fields' defaults are those of the new provider.

Connection warnings (`Warning` = `{code, field?, needsAck?}`, of a kind that is a `source.WarningsKind`): S3
`plainHttp` (field `endpoint`): an `http://` endpoint — the access key ID, a session token, the
signed (replayable) requests and all data travel unencrypted (SSE-C over http is refused
anyway); `needsAck` unless the host is an IP address that is loopback, private (RFC 1918, IPv6
ULA) or link-local, by the standard library's address classification: a host name, `localhost`
included, is not known to be local. `insecureTls` (field `insecureTls`): the certificate is not
verified; `insecureTlsCustomerKeys` (same field) as well where the provider's matrix offers SSE-C:
customer keys would go to a server whose identity is not verified. They come with
`provider.resolve`, `connection.test` (codes) and `connection.profile`; only `needsAck` ones
restrict saving. http is not forbidden: local MinIO and NAS setups use it.

`Draft` = `{name, provider, settings, secrets?: {name: value}, files?: {name: path}, signIn?, acknowledged?: [code]}`. A secret not
sent (or `null`) keeps the stored one; `""` removes it where the kind allows (the form marks such a
field with `clear`; S3: an empty `secretAccessKey` keeps the stored key, an empty `sessionToken`
removes the token). Unknown fields of `settings`
and unknown secret names → `invalidParams`. `files` takes secrets from local files (absolute
paths), only for `secret` fields with `fromFile`: the content of the file is the value of the
secret, as if it were sent in `secrets` (on `connection.update` it replaces the stored one). A
regular file of at most 64 KiB, not empty; otherwise the problem of the field (`fileNotReadable`
with `params.path`, `fileTooLarge` with `params.path` and `params.max` in bytes, `fileEmpty`).
A secret both in `secrets` (any value, `""` too) and in `files`, a relative path, or a field
without `fromFile` → `invalidParams`. The content goes where the typed value would (keyring, log
redaction); `connection.get` never returns it nor the path. `signIn` is the `signInId` of a
finished sign-in (see [Signing in](#signing-in)): its secrets and settings go into the draft
before the kind sees it. A sign-in the backend no longer has (restarted, expired, saved already,
of another provider) is `signInStale` on the `signIn` field; a provider without one →
`invalidParams`.

#### Signing in

A kind whose connections get their secrets by signing in to the service (OAuth 2.0 with PKCE:
Dropbox and the like) has a field of type `signIn`. The backend runs the sign-in and keeps its
result (the tokens and the account, a *grant*) in memory; a client only ever holds the opaque
`signInId` and puts it into the draft as `signIn`. Tokens never cross the protocol.

| method | params | result |
|---|---|---|
| `signin.start` | `{draft: Draft, id?, mode?}` | `{signInId, url, modes: ["browser", "code"], expiresAt}`: the draft is normalized as by `provider.resolve` (its problems do not stop a sign-in); `id` is the connection being edited; `mode` is `browser` (default: the service sends the browser back to a listener of the backend on `http://127.0.0.1:<port>`) or `code` (no redirect: the service shows a code to paste), one of the provider's `modes`. The client opens `url` in the browser and shows it too. `expiresAt`: when the sign-in stops waiting (10 minutes) |
| `signin.wait` | `{signInId}` | `{account, accountChanged}` once the sign-in has finished: `account` is who signed in, as shown to users; `accountChanged`: signed in to the edited connection (`id` of `start`) with an account that reaches other storage. A long request: `$/cancelRequest` ends the waiting, not the sign-in |
| `signin.complete` | `{signInId, code}` | as `signin.wait`: finishes with the code the service showed, or with the whole address the browser was sent to when it could not reach the listener (its `state` must be the sign-in's) |
| `signin.cancel` | `{signInId}` | `{}`: ends the sign-in and forgets it (an unknown one is fine) |

The listener takes only a `GET` of its random path with the sign-in's `state` (another state is
answered 400 and the sign-in waits on); the first right answer closes it, a second code changes
nothing. A finished sign-in waits 30 minutes for `connection.create` or `update`, which take it
(`connection.test` and `provider.resolve` only read it); at most 4 sign-ins wait at once, a new
one cancels the oldest. Errors of `wait` and `complete`: `signInDenied` (`auth`: the user
refused on the page of the service), `signInTimedOut` (`canceled`), `signInFailed` (`auth`: the
service refused the code, `params.message` in its words), `signInStale` (`validation`: unknown,
canceled or replaced).

A new connection needs a sign-in: without `signIn` and without a stored token the kind reports
`signInRequired` on its `signIn` field (the draft is not `testable`). Editing a saved connection
keeps its token until it is signed in again; `connection.update` with the new `signIn` replaces
it. The backend refreshes an access token before it expires and stores the new one itself (one
refresh per connection at a time; a refresh that started before the user signed in again loses
to the new sign-in); a refresh token the service no longer takes is `signInExpired`.

`Connection` = `{id, name, provider, kind, settings, secrets: [name], summary}`: `settings` as the
kind normalized them; `secrets` names the secrets stored in the keyring; `summary` tells
connections apart in a list, made of values only (S3: the endpoint's host, or the region where
the SDK picks the endpoint) — nothing to translate.

S3 (`kind: "s3"`): `settings` = `{endpoint, region, accessKeyId, params?: {id: value}, pathStyle,
caCert?, insecureTls?}` (`endpoint` empty: the SDK's endpoint of the region; `params`: the values
of the provider's params, which fill its endpoint template (R2: `accountId`, `jurisdiction`) and
are the fields `params.<id>` of its form, a param the provider does not declare →
`invalidParams`; `caCert`: PEM trusted in addition to the
system roots; a draft without `pathStyle` takes the preset's), secrets `secretAccessKey` (required) and `sessionToken`. They
are stored in the keyring under these names, scope = the connection id.

Test folder (`kind: "testdir"`, provider `testdir`): a kind that is not S3, offered only by a
backend started with `-debug-api` (tests). It shows that a client hides everything of S3 by the
profile and the descriptor alone. Its `form`: `root` (`path`,
required) and `token` (`password`, `secret`, optional and unused — it takes the kind through the
keyring). `settings` = `{root}` (an absolute path, cleaned), `summary` = the path.
`connection.test` checks that `root` is a folder (no `bucketCount`; `rootNotFound` /
`rootNotDirectory` otherwise). Its profile has every feature `unsupported`: `buckets`, `browse`,
`transfers` and `sync` with reason `notInThisVersion`, the S3 features with `notApplicable`. The
methods of buckets and versions on such a connection fail with `notImplemented` /
`featureUnsupported`, the methods of S3 with `notImplemented` / `kindNotS3`.

Test folder with paths (`kind: "testdir"`, provider `testpaths`, also `-debug-api` only): the
same kind and settings, a form with one more field: `key` (`pem`, `secret`, `fromFile`, `clear`,
optional), a multi-line secret that has to be PEM text. Its profile is that of FTP: `browse`, `transfers` and `sync`
`supported`, `serverCopy` `partial` with `copyThroughClient`, the rest `unsupported` /
`notApplicable`. Its addressing is `paths`: the browser, transfers, copies and jobs work on the
folder as on an FTP server, without one (rclone's `local` backend for jobs).

Test folder with an identity (`kind: "testdir"`, provider `testtrust`, also `-debug-api` only):
`testpaths` without the `key`, with trust on first use: the folder's "server identity" is the
file `.octo-identity` in it (made on the first check; replacing it is the server presenting
another key), the form has `hostKey` (`pin`, `clear`). Until `settings.hostKey` is the identity,
`connection.test`, the browser, transfers, copies and jobs fail with `untrusted`; the remotes of
its jobs carry the pin as a temporary file (`KNOWN_HOSTS_FILE`, which rclone's `local` backend
ignores).

FTP (`kind: "ftp"`, provider `ftpserver`): plain FTP and FTPS. `settings` = `{host, port, user, tls: "explicit"|"implicit"|"none", caCert?,
insecureTls?, root?}`: `host` without scheme, port or path (`hostRequired`, `hostInvalid`);
`port` 1–65535, 0 or absent for 21 (990 with `implicit`) (`portInvalid`); `user` empty for
`anonymous`; `tls` defaults to `explicit` (`tlsModeUnknown`); `caCert` and `insecureTls` are
dropped with `none`; `root` is the folder on the server the connection starts in (absolute; empty:
the folder the server logs the user into; `/`: the root of the server). Secret `password`
(optional; empty keeps the stored one). `summary` = `user@host:port/root`; the storage key is
host and port (user and encryption ignored) with `root` as the place in it; a connection starting
in the login folder is placed by the folder the server names after login (`PWD`), see
[sync jobs](#sync-jobs-rclone). `connection.test` logs in and enters `root`:
`auth` (refused user or password), `tls` (certificate), `network`, `notFound` with detail
`rootNotFound`; warning `insecureTls`. Its profile: `browse`, `transfers`, `sync` supported, `serverCopy` `partial`
with reason `copyThroughClient` (FTP has no copy command: copies are downloaded and uploaded
again; moves are renames on the server), everything of buckets and objects `notApplicable`.

SFTP (`kind: "sftp"`, provider `sftpserver`): files over SSH. `settings` = `{host, port, user,
root?, hostKey?}`: `host` and `port` as for FTP (`hostRequired`, `hostInvalid`, `portInvalid`;
0 or absent for 22); `user` is required (`userRequired`); `root` as for FTP (absolute; empty: the
folder the server logs the user into, the user's home or chroot); `hostKey` is the pinned host
key (a `pin`: `value` is the key as a line of `authorized_keys`, `"ssh-ed25519 AAAA…"`,
`fingerprint` its SHA-256 as `ssh-keygen -l` prints it, `"SHA256:…"`). Secrets `password`,
`privateKey` (a `pem` secret with `fromFile`: the text of a key file, OpenSSH or PEM — RSA,
ECDSA, Ed25519, PKCS #8 —, encrypted or not) and `passphrase` (of an encrypted key); each has
`clear`, so `""` removes the stored one. A connection logs in with a key, a password or both:
the key is offered first, then the password (also as keyboard-interactive), as `ssh` does.
Neither → `passwordOrKeyRequired` on `password` (a new connection, or an update removing both).
The key is checked with the passphrase sent with it on `connection.test`, `create` and
`update` (`privateKeyInvalid` on `privateKey`; `passphraseWrong` on `passphrase`); a pair of
which one part is stored (a new passphrase for a stored key, an encrypted key whose passphrase
is stored) is checked by `connection.test` and every method that logs in, with the same codes
(`passphraseRequired` too). `summary` = `user@host:port/root`; the storage key is host and port
(user ignored) with `root` as the place in it; a connection starting in the login folder is
placed by the folder the server resolves after login (`realpath .`), see [sync jobs](#sync-jobs-rclone). Trust on first use: until `settings.hostKey` is the server's key, every method that
reaches the server fails with `untrusted` before anything is sent (see [Errors](#errors)); the
first connection offers the host key types in the order of OpenSSH's client (Ed25519, ECDSA,
RSA), so the key to trust is the one `ssh` shows; once pinned, only the pinned key's type is
offered, and a server without a key of that type is `identityChanged` too. `connection.test`
logs in and checks `root` (`auth` for a refused login, `network`, `notFound` / `rootNotFound`,
`validation` / `rootNotDirectory`). Its profile is that of FTP: `browse`, `transfers`, `sync`
supported, `serverCopy` `partial` with `copyThroughClient` (moves are renames on the server; a
rename does not replace an existing file), everything of buckets and objects `notApplicable`.
Jobs use rclone's `sftp` backend with the pinned key as its known hosts and only its algorithms,
the key as a temporary file and no commands on the server (`shell_type none`: servers that
offer SFTP only refuse them; there are no checksums then, so a sync compares sizes and times).

Test folder with a sign-in (`kind: "testdir"`, provider `testsignin`, also `-debug-api` only):
`testpaths` without the `key` and the `token` field, with a sign-in to a fake authorization
server of the backend (on 127.0.0.1, started on first use): the form has `account` (`signIn`).
`settings` = `{root, account, accountId}` (the last two from the grant); its secret `token` is
the token as rclone keeps it (`{"access_token", "token_type", "refresh_token", "expiry"}`). Its
`connection.test`, browser, transfers and jobs check the access token at the fake first. The fake
signs in at once as the account `?account=` of the URL (default `ann`), refuses with `?deny=1`,
and in the `code` mode shows the code on its page; its access tokens live for an hour
(`OCTOD_DEBUG_TOKEN_TTL_MS`), and every refresh rotates the refresh token. The storage key is
that of the account.

`connections.json` = `{version: 2, connections: [Connection without summary]}`. Settings saved
in an earlier shape of their kind are upgraded when the backend loads the file, which it then
saves in the current shape (S3: settings saved before providers declared params had them next
to the endpoint — R2's `accountId` and `jurisdiction` — and get them under `params`; the saved
endpoint is kept, so the connection reaches the same storage). A file of
version 1 is renamed (`connections.v1.json`, or `.v1.json.2`, … not to overwrite an earlier
copy), a warning is logged and its connections are not loaded; their keyring entries stay. A
file of a newer version makes the backend refuse to start.

Policy risks (`bucket.checkPolicy`, enforced by `bucket.putPolicy`) are read from the structure
of each statement; the backend does not evaluate IAM and does not know which principal the
connection's keys are. The judged actions are `s3:PutBucketPolicy`, `s3:DeleteBucketPolicy` and
`s3:ListBucket` on the bucket, `s3:GetObject`, `s3:PutObject` and `s3:DeleteObject` on its
objects. Everyone is `Principal` `"*"` or a principal map with `"*"` among the values of a key
(`{"AWS": "*"}`, `{"AWS": ["…", "*"]}`); `NotPrincipal` is everyone but those named; a statement
without either counts as everyone. Actions match as IAM globs (`*`, `?`), case-insensitively;
`NotAction` covers what it does not match; neither covers everything. Resources match as globs
against the bucket's ARN of any partition and against any of its objects (`bucket/*`), a prefix
pattern (`bucket/public/*`) covers some objects; `NotResource` covers what it does not match;
neither, `"*"` or an entry that is not an S3 ARN covers everything. Then, per statement:
a Deny that covers the policy actions on the bucket, for anyone (named principals too: they may
be the connection's keys) → `policyLockout`; a Deny for everyone that covers a data action →
`policyDeniesEveryone`; an Allow for everyone (or everyone but some) → `policyPublic`, whatever
the actions. A statement with a `Condition` gets the `May` code instead (whether it applies
depends on the request). A Deny for named principals of data actions only, and a Deny of none of
the judged actions, are not reported.

Validation errors have kind `validation`, the field in `data.field` and the problem code in
`data.detail` (connection codes in the table at the end of [Profiles](#profiles)). Create,
update and test fail with the first problem; `provider.resolve` lists them all.

### Buckets

| method | params | result |
|---|---|---|
| `bucket.list` | `{connectionId}` | `{items: [{name, created}]}` |
| `bucket.info` | `{connectionId, bucket}` | `{name, versioning: "Enabled"\|"Suspended"\|"", objectLock, emptySince?, emptyExpected?, writesRefused?: {reason, params?}, unreadable: ["versioning"\|"objectLock"\|"emptying"]}` — a feature the server does not implement reads as off; what may be offered comes from `connection.profile`. `emptySince` / `emptyExpected` as in `bucket.getLifecycle`: the bucket is being emptied by `bucket.scheduleEmpty` (an enabled emptying rule; one disabled in the lifecycle settings deletes nothing and counts as no emptying), and writes into it are refused (`bucketEmptying`). `writesRefused` is then that refusal (`reason` a code, `params` the values of its text): a client does not offer uploads, drops, new folders, paste and restoring or promoting versions into the bucket, and shows its text. A client shows a setting listed in `unreadable` as unknown, not as off (no "Enable Versioning" for a bucket whose versioning could not be read). Each setting is read on its own: one the server does not show (no permission, a server error) is listed in `unreadable`, its fields are empty (unknown, not off), and the others are still reported; only an error about the bucket or the connection (no such bucket, network, TLS, credentials) fails the call. `"emptying"` in `unreadable`: the lifecycle rules cannot be read (the credentials may not, or a server error), so whether the bucket is being emptied is unknown (see `bucketEmptying` for what writes do then); a provider that cannot empty by rules is not asked and reports no emptying |
| `bucket.checkName` | `{connectionId, name}` | `{field?, reason?, params?}`: the provider's naming rules (no request is made); `reason` is a `bucketName*` code, absent for a valid name; `params`: the values its text shows (`bucketNameLength`: `{min, max}`) |
| `bucket.create` | `{connectionId, name, objectLock}` | `{name, created}` — name rules checked before the request: `validation`, detail a `bucketName*` code. Success means the bucket asked for was made: a name the account's bucket list shows already is refused before anything is sent (`conflict`, `bucketExists`; a list the credentials may not read is skipped), as is the provider's "you own it already" (S3 `BucketAlreadyOwnedByYou`); S3 in us-east-1 answers 200 to a create of a bucket the account owns, so after the create a creation date in the bucket list more than 5 minutes older than the provider's answer is `bucketExists` too, and with `objectLock` a bucket that does not show Object Lock enabled (or whose Object Lock setting cannot be read) is `conflict`, `bucketLockUnconfirmed`. The bucket of that name is then neither deleted nor changed: a client reloads the bucket list and shows the text of the code. A name another account owns stays `conflict` with the server's code (`BucketAlreadyExists`) |
| `bucket.delete` | `{connectionId, name, force, opId?}` | `{}`; non-empty without `force` → `conflict`, `bucketNotEmpty`; `force` removes all versions, markers and uploads first (`operation.progress` `done`: items removed so far, `total` -1), and the bucket still not empty after that (written to meanwhile, or the provider still lists what was deleted) → `conflict`, `bucketNotEmpty`; another operation on the bucket at the provider → `conflict`, `bucketBusy`; what was removed before an error or a cancel stays removed. `notFound` (`bucketNotFound`) only when the bucket is confirmed gone (deleted elsewhere, or by an earlier request whose answer was lost): a "no such bucket" the backend cannot confirm → `conflict`, `bucketGoneUnconfirmed` (see `FreshBucket` in [providers.md](providers.md)) |

`bucket.list`, `bucket.checkName`, `bucket.create` and `bucket.delete` on a connection without
buckets → `notImplemented` / `featureUnsupported` (`params.feature`: `buckets`).

### Objects

The methods of objects, transfers and copies have one form for every kind. A connection of a
kind without buckets but with `browse` in its profile (FTP, SFTP) takes no `bucket` (a bucket →
`invalidParams`): keys are paths in the connection (`a/b.txt`), folders are prefixes ending in
`/`, `object.list` returns the whole folder in one page (no `nextToken`), objects have no
`etag`, `storageClass` or `encryption`, and `keyId` is refused. Other connections need a
`bucket` (none → `invalidParams` `bucket is required`); a connection without buckets refuses it
with `notImplemented` / `featureUnsupported` (`params.feature`: `buckets`).

| method | params | result |
|---|---|---|
| `object.list` | `{connectionId, bucket, prefix, recursive?, search?, list?, pageToken?, pageSize?}` | `{prefixes: [...], objects: [{key, size, lastModified, etag, storageClass, encryption?}], nextToken, order: "name", complete, missing?}` — the current folder's own marker is hidden; `encryption` is what earlier checks remembered (no request is made for it); a bucket that is gone → `notFound`, detail `bucketNotFound`. `search`: the objects under `prefix` whose key goes on with the text, at any depth, without folders (every key beginning with `prefix` + `search`, case kept; paths: `prefix` + `search` up to its last `/` is a folder and the rest the start of a name in it, a missing folder gives no objects, but a `search` ending in `/` lists that folder: missing → `notFound`). `order`: the order kept across all pages: `prefixes` and `objects` each by key, ascending (bytes of UTF-8, as S3 lists); a client shows them as they come, folders first. `complete`: this page ends the listing (no `nextToken`); only then do the rows a client holds make the whole listing, and any other order (descending, by size, date, class) is a presentation of them; before that a client keeps the backend's order. `list`: a key list instead of a folder (`prefix`, `recursive` and `search` do not apply; with `search` → `invalidParams`): a key from the root per line, trimmed, empty lines dropped; a line ending in `*` is the prefix before it (every key that begins so, at any depth), one ending in `/` everything in that folder; folder markers are left out. The backend sorts the lines and drops those another covers (a repeat, a key or prefix under a prefix of the list), and lists them in key order, so `order` holds across pages; a page does at most 100 requests and may be short with a `nextToken`. `missing`: the lines this page found nothing for, a key as it is, a prefix with `*` (`photos/*` for `photos/`), absent when none; a client collects them over the pages. A bad list → `validation` with a `keyList*` code (`data.field`: `list`), see `object.checkList` |
| `object.head` | `{connectionId, bucket, key, versionId?, keyId?}` | `{key, size, lastModified, etag, storageClass, contentType, versionId?, metadata, lockMode?, retainUntil?, legalHold?, encryption: {mode: "sseC"\|"sseS3"\|"sseKms"\|"notDetected"\|"unknown", kmsKeyId?, keyId?}}` — `keyId`: the saved key the object was read with. Key: `keyId` if given (no fallback); else none, and if the object needs one, the key of the bucket. Kinds `keyRequired`, `keyMismatch` |
| `object.checkFolderName` | `{connectionId, bucket, prefix, name}` | `{field?, reason?}`: the name rules of `object.createFolder`; no request is made. `reason` is a `folderName*` code on `field` `name` |
| `object.createFolder` | `{connectionId, bucket, prefix, name}` | `{key: "<prefix><name>/"}` — `prefix`: the folder it is created in (`""` = the top); `name`: one folder, trimmed of surrounding spaces, judged by the kind (an S3 key element is kept byte for byte; a path element must not be `.` or `..` or hold `\`); a bad name → `validation` with a `folderName*` code (`data.field`: `name`). S3: a zero-byte marker, encrypted with the key of the bucket |
| `object.checkList` | `{list}` | `{field?, reason?, params?}`: the rules of `object.list`'s `list`; no request is made. `reason` is a `keyList*` code on `field` `list` |
| `object.count` | `{connectionId, bucket, prefix}` | `{objects, bytes, deleteReason?}` — `deleteReason`: for a folder (`prefix` ending in `/`), why `object.delete` would not delete it, a code a client shows instead of offering the delete (`folderNotEmpty`: the storage deletes only empty folders, SFTP; one more request); absent when it would |
| `object.delete` | `{connectionId, bucket, keys?, prefixes?, opId?}` | `{deleted, failed, errors: [{key, code, message, detail?}], errorsTruncated?}` — `failed` counts every key that could not be deleted, `errors` lists the first 100 of them (`errorsTruncated`: there are more); it goes on past the keys that fail, and an error that stops it (a listing or a request that fails, a cancel) carries what was done before as `data.partial` in the shape of the reply; prefixes are deleted recursively, where the storage can (`deleteFolders` `partial`, `emptyFoldersOnly`: a folder that is not empty is refused, `detail`: `folderNotEmpty`); a folder of a path storage whose tree holds a folder the kind cannot tell from a link to another folder is not deleted at all (`detail`: `folderLinked`; `object.count` of it fails the same way, kind `conflict`) |
| `object.exportList` | `{connectionId, bucket, prefix, path, opId?}` | `{objects, bytes}` — writes every object under `prefix` (recursively; `""` = the whole bucket) to the local file `path` as CSV: UTF-8, header `key,size,lastModified,etag,storageClass`, `size` in bytes, `lastModified` RFC 3339 UTC, empty where the storage does not tell (a kind with paths has no `etag` and `storageClass`). `path` must be absolute (`invalidParams`) in a folder that exists (`notFound`) and not a folder (`invalidParams`); a file already there is replaced (the client's save dialog asks). The file is written under a temporary name next to it and renamed at the end: a listing that fails or is canceled leaves nothing and keeps a file already there; a folder that cannot be written → `accessDenied`. `operation.progress` `done`: objects written so far, `total` −1 |

### Versioning

| method | params | result |
|---|---|---|
| `bucket.setVersioning` | `{connectionId, bucket, status: "Enabled"\|"Suspended"}` | `{}`; Object Lock bucket → `conflict`; `Suspended` where the profile says `canSuspend: false` → `validation` `versioningCannotSuspend` (`data.field`: `status`) |
| `object.listVersions` | `{connectionId, bucket, prefix, key?, recursive?, pageToken?, pageSize?}` | `{prefixes, versions: [Version], nextToken}` — with `key`: that key's history only; a `Version` carries a remembered `encryption?` like an object of `object.list` |
| `object.listDeleted` | `{connectionId, bucket, prefix, pageToken?, pageSize?}` | `{items: [Deleted], nextToken, scanned}` — recursive; may return a short page with a token (bounded work per call) |
| `object.restore` | `{connectionId, bucket, keys, opId?}` | `{restored, skipped: [{key, reason}], errors: [{key, kind, message}]}`: `restored` counts the keys made current again; a skipped key was not changed, `reason` a code the client translates like a `detail`: `notDeleted` (its current version is no delete marker: nothing to restore, e.g. restored or written meanwhile), `noVersions` (only delete markers are left: nothing can be restored) |
| `object.deleteVersion` | `{connectionId, bucket, key, versionId}` | `{}`; retention / legal hold → `locked`, detail `governanceRetention` (a bypass may help, see `object.deleteVersionBypass`), `complianceRetention` or `legalHold`. S3: after a refusal the backend reads the version's retention and legal hold (no customer key needed, so an SSE-C version is judged too); when they cannot be read, the refusal keeps its kind with detail `lockStateUnknown` |
| `object.promoteVersion` | `{connectionId, bucket, key, versionId, keyId?}` | `{versionId}` of the new current version (copy keeping metadata, content headers, tags, storage class and encryption; multipart above 5 GiB). An SSE-C version is read like `object.head` reads it. The new version is a new object of the bucket: it is encrypted with the bucket's key, or, when the bucket has none, with the key the version was read with |

`Version` = `{key, versionId, isLatest, isDeleteMarker, size, lastModified, etag?, storageClass?}`, newest first per key
(`versionId` is `"null"` for writes while versioning is suspended).
`Deleted` = `{key, deletedAt, markers, versionCount, lastVersionId, lastSize, lastModified, lastStorageClass, restoreBlocked?}`;
`restoreBlocked`: why `object.restore` would skip the key, its `reason` code (`noVersions`: only delete
markers are left, `versionCount` 0); absent when the key can be restored.
Restore removes every delete marker above the newest data version; nothing is copied.
`object.listVersions`, `object.listDeleted`, `object.restore`, `object.deleteVersion` and
`object.promoteVersion` on a connection without versions → `notImplemented` /
`featureUnsupported` (`params.feature`: `versioning`).
Page tokens are opaque (MinIO returns annotated key markers).

### Bucket administration

| method | params | result |
|---|---|---|
| `bucket.getLifecycle` | `{connectionId, bucket}` | `{rules: [Rule], emptySince?, emptyExpected?, revision}` (none configured → `[]`); `revision` is an opaque name of the stored rules as the client sees them (no configuration has one too), to send with `bucket.putLifecycle`; `Rule.extra` lists stored settings the editor does not show: `objectSize`, `expirationDate`, `transitions`, `noncurrentTransitions`; `Rule.managed: "empty"` marks the rules of `bucket.scheduleEmpty`, `emptySince` (`YYYY-MM-DD`) the day they were added — clients do not read rule IDs; `emptyExpected` (`YYYY-MM-DD`) the estimated day by which what was in the bucket then is gone: an expiration of 1 day is due at the first midnight UTC a day after an object was written, providers run lifecycle about once a day, so `emptySince` + 3 days, + 5 with versioning (expired objects first become delete markers) |
| `bucket.checkLifecycleRule` | `{connectionId, bucket, rule: Rule, tagsText?}` | `{field?, reason?, params?, tags?}`: optional line-separated `key=value` input overrides the tag map for this check and returns the parsed tags. Checks one rule as `bucket.putLifecycle` does, and that it has an action (a stored setting in `extra` counts); no request is made. `reason` is a `rule*` code |
| `bucket.putLifecycle` | `{connectionId, bucket, revision, rules}` | `{warnings: [string], revision?}` — rules are checked first (`validation`, detail a `rule*` code, field `rules[i].<field>`); the stored configuration is read first: when `revision` is missing or is not the one of the stored rules (they were not loaded, or changed elsewhere since), nothing is written → `conflict`, detail `lifecycleChanged`. Each rule is merged into the stored rule with the same ID: only the editor's fields change, `extra` settings are kept (`extra` in the request is ignored); stored rules missing from `rules` are removed. Rules are read back; settings the server dropped are reported; `[]` deletes the configuration. `revision` names the rules as read back, to save again over them; it is missing when they could not be read (the client loads them again) |
| `bucket.deleteLifecycle` | `{connectionId, bucket}` | `{}` |
| `bucket.scheduleEmpty` | `{connectionId, bucket}` | `{warnings: ["current"\|"versions"\|"markers"\|"uploads"\|"unconfirmed"], expected?}`: `expected` as `emptyExpected` of `bucket.getLifecycle`; adds the lifecycle rules `octobucket-empty-<YYYY-MM-DD>` (current + noncurrent versions, unfinished uploads after 1 day) and `…-markers` (expired delete markers); other rules are kept; warnings name what the provider did not keep, as read back after the write; `unconfirmed` (alone) when the read-back failed or did not show the rules (some providers apply lifecycle settings with a delay): the provider accepted them, but what it stored is not known, and a client does not say the emptying is scheduled. From then on writes into the bucket are refused (`bucketEmptying`) until `bucket.cancelEmpty` (which also removes emptying rules disabled in the lifecycle settings); the rules stay when the bucket has become empty (it is deleted with `bucket.delete`). Writes already under way were checked only when they started, so the call is refused (`conflict`, `bucketWritesActive`) while this application uploads (queued or running), copies or runs a job (queued or running) into the bucket: the user waits for them or cancels them first |
| `bucket.cancelEmpty` | `{connectionId, bucket}` | `{}`: removes only the `octobucket-empty-*` rules; writes are allowed again at once. What the provider has deleted already stays deleted |
| `bucket.emptyState` | `{connectionId, bucket}` | `{scheduled, since?, expected?, empty}` (`expected` as `emptyExpected` of `bucket.getLifecycle`): `empty` = no versions, delete markers or unfinished uploads |
| `bucket.getObjectLock` | `{connectionId, bucket}` | `{enabled, mode, days?, years?}` |
| `bucket.checkObjectLockDefault` | `{connectionId, bucket, mode, days?, years?}` | `{retainUntil?, days?, years?, requiresConfirmation?, field?, reason?, params?}`: judges a default retention as `bucket.setObjectLockDefault` does (no request is made). `retainUntil`: the date an object written now would get, by the backend's clock (a day is 24 hours, a year 365 days, as S3 counts default retention); `days` / `years`: the same period in both units (years rounded, at least 1, within the limits) for a client that switches the unit; `requiresConfirmation`: nobody can shorten the retention of the objects it locks (COMPLIANCE), a client has the user confirm it. `reason`: a `retention*` code |
| `bucket.setObjectLockDefault` | `{connectionId, bucket, mode: ""\|one of the profile's objectLock `modes`, days?, years?}` | `{}`; bucket without lock → `conflict`; refused as `bucket.checkObjectLockDefault` judges: `validation` `retentionModeUnknown` (`data.field` `mode`), `retentionPeriodRequired` (not exactly one of `days` / `years` above 0, `period`), `retentionTooManyDays` / `retentionTooManyYears` (more than the profile's `maxDays` / `maxYears`, `params` `{max}`, `days` / `years`) |
| `object.getRetention` | `{connectionId, bucket, key, versionId?}` | `{mode, retainUntil?, legalHold}` |
| `object.checkRetention` | `{connectionId, bucket, key, versionId?, mode, days? \| hours? \| years? \| retainUntil?, bypassGovernance?}` | `{retainUntil?, modes, requiresBypass?, requiresConfirmation?, confirmation?, field?, reason?, params?}`: reads the version's retention (one request) and judges the change as `object.putRetention` does. `retainUntil`: the date the change sets, counted from the backend's clock as for `bucket.checkObjectLockDefault` (hours: 60 minutes); `modes`: the modes the version may be given (an unexpired COMPLIANCE retention only keeps its own); `requiresBypass`: the change shortens or removes a retention only `bypassGovernance` may change (GOVERNANCE); `requiresConfirmation`: the version will be under a retention nobody can shorten (COMPLIANCE). `confirmation`: `{mode, versionId, retainUntil}`, with `requiresConfirmation` and no `reason`: what the user confirms; the client sends it unchanged with `object.putRetention` of the same inputs, and asks again (a new check) after any change of them. `reason`: a `retention*` code |
| `object.putRetention` | `{connectionId, bucket, key, versionId?, mode, days? \| hours? \| years? \| retainUntil?, bypassGovernance?, confirmation?}` | `{}`: `mode` `""` removes the retention, otherwise exactly one period: a number of days, hours or years from now by the backend's clock, or the date `retainUntil`. Refused as `object.checkRetention` judges: `validation` `retentionModeUnknown`, `retentionPeriodRequired`, `retentionNotFuture` (`data.field` `retainUntil`), `retentionTooLong` (beyond the profile's `maxYears`, `params` `{maxYears}`); `locked` `retentionNeedsBypass` (shortening or removing GOVERNANCE without `bypassGovernance`), `retentionCannotShorten`, `retentionCannotChangeMode` (an unexpired COMPLIANCE retention). A change with `requiresConfirmation` (COMPLIANCE) needs the `confirmation` of `object.checkRetention`: without it `validation` `retentionNeedsConfirmation`; one of another `mode` or `versionId`, or whose `retainUntil` the period does not give (counted at most 15 minutes before; a `retainUntil` param must equal it) → `validation` `retentionConfirmationMismatch` (both `data.field` `confirmation`). The retention is then set to the confirmed `retainUntil` exactly |
| `object.setLegalHold` | `{connectionId, bucket, key, versionId?, on}` | `{}` |
| `object.deleteVersionBypass` | `{connectionId, bucket, key, versionId}` | `{}`; COMPLIANCE or legal hold → `locked`; a lock that cannot be read → `lockStateUnknown`, as for `object.deleteVersion` (also for a refused `object.putRetention`) |
| `bucket.getPolicy` / `bucket.putPolicy` / `bucket.deletePolicy` | `{connectionId, bucket}` / `{connectionId, bucket, revision, policy, confirmRisks?}` / `{connectionId, bucket, revision}` | `{policy, revision}` (`""` = none) / `{revision}` / `{revision}`; `revision` is an opaque name of the stored policy, independent of its JSON layout (no policy has one too). `putPolicy` checks the policy as `bucket.checkPolicy` does before any request (`validation`, detail a `policy*` code, `data.field`: `policy`); `putPolicy` and `deletePolicy` read the stored policy first and change nothing when `revision` is missing or is not its revision (not loaded, or changed elsewhere since) → `conflict`, detail `policyChanged`; a policy with risks (`bucket.checkPolicy`) is refused before any request unless `confirmRisks` is the `confirmation` `bucket.checkPolicy` gave for this policy of this bucket → `validation` `policyRisksUnconfirmed`, `params`: `{risks}` (another text — its JSON layout aside — or another bucket needs its own); a policy the server refuses → `validation` `policyRejected`, `params`: `{message}` (the server's words). The answer's `revision` names the policy as read back after `putPolicy` (`""` when it could not be read: the client loads it again) and no policy after `deletePolicy` |
| `bucket.checkPolicy` | `{connectionId, bucket, policy}` | `{field?, reason?, params?, risks?, confirmation?, confirmByName?}`: the check `bucket.putPolicy` applies (JSON syntax, an object with a non-empty `Statement`); no request is made. `reason` is a `policy*` code; `policyJsonSyntax` has `params` `{line}`. A policy without a problem gets its risks, the statements saving needs confirmed: `risks` = `[{code, statement, principal, actions, resources?}]` — `statement` the `Sid` or `#<n>` (from 1), `principal` `everyone` / `everyoneExcept` (NotPrincipal) / `named`, `actions` the judged actions it covers (or, for public access of none of them, its own `Action` list; `NotAction` entries as `not <action>`), `resources` its `Resource` entries (`NotResource` as `not <arn>`); `confirmation` goes into `bucket.putPolicy` as `confirmRisks`; `confirmByName`: a lockout, the client has the bucket name typed. See Policy risks |
| `bucket.policyTemplates` | `{connectionId, bucket}` | `{items: [{id, policy}]}`: the ready policies offered for the bucket, in display order, with its ARN filled in (`policy` is the document as text). `id` names the template for the client to translate: `publicRead` (anyone may read `public/…`), `denyHttp` (refuse requests over plain HTTP), `requireSseC` (refuse uploads without a customer key; only where the provider evaluates that condition). A template the provider cannot apply is not listed |
| `bucket.keyGrants` | `{connectionId, bucket, policy}` | `{items: [{principal, values, level}]}`: the statements of the policy text (the editor's, saved or not) that give one access key of the provider access to the whole bucket — an Allow without conditions for one principal the provider names keys with, with exactly the actions of a level, on the bucket and all its objects; `values` are that key's values by field id (`keyGrants` params `fields`), `level` one of the params `levels`. Other statements are not listed; a text that does not parse has none. Needs `keyGrants`; no request is made |
| `bucket.checkKeyGrant` | `{connectionId, bucket, values, level}` | `{field?, reason?, params?}`: the check of the values of a key (`field` the field id) and the level (`field` `level`); codes `keyGrantFieldRequired`, `keyGrantFieldFormat`, `keyGrantLevelUnknown`. No request is made |
| `bucket.addKeyGrant` / `bucket.removeKeyGrant` | `{connectionId, bucket, policy, values, level}` / `{connectionId, bucket, policy, principal}` | `{policy}`: the policy text with the key's grant (its grants replaced by one at the place of the first, or one added at the end; an empty text becomes a new policy) / without the key's grants (`""` when no statement is left). The other statements stay as they are; the text comes indented. A text that is not a valid policy → its `policy*` problem; `addKeyGrant` with values or a level `checkKeyGrant` refuses → that problem. Nothing is saved: the client saves the text with `bucket.putPolicy` |
| `bucket.listUploads` | `{connectionId, bucket}` | `{items: [{key, uploadId, initiated, parts, size}]}` (parts counted for the first 200) |
| `bucket.planAbortUploads` | `{connectionId, bucket, uploads?: [{key, uploadId}], olderThanDays?}` | `{count, oldest?, newest?, parts, size, uncounted?, plan}`: what `bucket.abortUploads` with the same filter would abort now, from a fresh listing — the given uploads that still exist, or those initiated more than `olderThanDays` days ago (uploads of other programs included); `oldest` / `newest` the initiated times, `parts` and `size` summed over the uploads whose parts were counted (`uncounted`: those that were not, past the first 200 of the listing); `plan` names the set (an opaque string, independent of order). The client shows it for confirmation. Params as `bucket.abortUploads` |
| `bucket.abortUploads` | `{connectionId, bucket, uploads?: [{key, uploadId}], olderThanDays?, plan}` | `{aborted, alreadyGone, errors}`; lists the uploads again and aborts them only when they are the set of `plan` (`bucket.planAbortUploads` with the same filter): another set (the listing changed, or no `plan`) → `conflict`, detail `abortPlanChanged`, `params`: `{count}` (what would be aborted now), nothing aborted — the client plans again and asks again. `alreadyGone`: uploads that no longer existed when aborted (`NoSuchUpload`: finished or aborted elsewhere meanwhile), not counted in `aborted`. `olderThanDays` over the `multipartUploads` `maxOlderThanDays` → `invalidParams` |

`Rule` = `{id, enabled, prefix, tags?, expirationDays?, expiredDeleteMarker?, noncurrentDays?, noncurrentNewerVersions?, abortIncompleteDays?, extra?, managed?}`
(`extra` and `managed` are output only). Days are at most the profile's lifecycle `maxDays`, kept
versions at most `maxNewerVersions`.

### Profiles

A profile is everything a client may do with a provider, a connection or a bucket. **All
availability logic lives in the backend**; a client (the Qt GUI today, others later) makes no
decision of its own about providers. It:

- hides only features with status `unsupported` (an action such a feature would allow may
  instead stay visible but disabled, with the text of the `reason`: the Qt GUI does so for
  `move`);
- shows `partial` and `disabled` features, with the text of their `reason`;
- translates the `reason` codes itself (the list below; an unknown code is a newer backend: show
  the feature without a reason text) — the backend sends no prose meant for users here;
- takes limits and values from `params` instead of knowing them (no provider ids, no hardcoded
  limits in clients).

| method | params | result |
|---|---|---|
| `provider.profile` | `{provider}` | `Profile` from the provider's documented matrix, of any kind; unknown provider → `invalidParams` |
| `connection.profile` | `{connectionId, bucket?, fresh?}` | `Profile` + `warnings?: [Warning]` (Connection warnings of the saved settings). Without `bucket`: the matrix, no request is made (any kind). With `bucket`: the matrix merged with a side-effect-free probe of the bucket, plus the bucket's params; cached per connection and bucket until `fresh`, `connection.update` or `connection.delete`. With `bucket`, a connection without buckets → `notImplemented` / `featureUnsupported` (`params.feature`: `buckets`) |

`Profile` = `{kind, provider: Descriptor, addressing, features: [Feature]}`.
`addressing` is how the connection names places, decided from the provider's matrix and its kind,
and followed by the browser methods themselves: `buckets` (buckets, then keys in them; a client
lists buckets), `paths` (paths from the connection's root; the browser methods take no bucket, a
client opens the connection itself), `none` (nothing to browse; a client shows the reason of
`buckets`). A client reads it instead of combining feature statuses.
`Feature` = `{id, status, reason?, source: "matrix"|"probe", params?}`, in display order.

Feature ids: `buckets`, `browse`, `transfers` (also what a copy into another connection needs of
both sides), `serverCopy` (copying and moving objects within a connection on the server, `copy.*`), `move` (`copy.*` with mode `move`; `unsupported`: a move is
refused, copies are not; `partial`, `moveNoReplace`: an existing destination file is not
replaced but reported; in a bucket's profile also `unsupported`, `moveVersionedBucket` for a
bucket that has or had versioning, and `unknown` when its versioning could not be read, so
that a client still offers the move and `copy.check` decides; `bucket.setVersioning` makes
the backend forget the bucket's cached profile, and a client loads it again), `replaceFiles` (writing over an existing file with `onConflict`
`replace`, uploads and copies; `unsupported`, `replaceRefused`: such files are reported and
stay; a client says so where it asks to allow replacing), `deleteFolders` (`object.delete` of folders with what is in them), `sync`, `syncKeys` (customer keys on a bucket side of a job, which
also needs `sseC`; a client offers a key for a side only where both are available), `versioning`, `deleteMarkers`, `objectLock`,
`lifecycle`, `policies`, `keyGrants`, `multipartUploads`, `storageClasses`, `sseC`. Every provider's matrix
covers all of them, whatever its kind: a kind without buckets says so with `buckets`
`unsupported`, and a client then lists no buckets for the connection (it shows the reason
instead) and offers none of the bucket features.

Statuses:

| status | meaning |
|---|---|
| `supported` | available |
| `partial` | available with limits; `reason` says which |
| `disabled` | the provider can, but the bucket's own settings forbid it (the user can change them); `reason` says which |
| `unsupported` | not available; hide it |
| `unknown` | not documented and not probed (e.g. a custom server); treat as available |

Merging the probe: a refusal by the server (`NotImplemented` and the like) always wins
(`unsupported`); SSE-C blocked by the bucket's encryption settings is `disabled`; a working API
upgrades `unknown` and `unsupported` to `supported`; `partial` stays `partial` (the probe only
shows the API exists). Inconclusive answers (access denied, a bucket in another region) keep the
matrix entry. For `sseC` the probe can only find a refusal: a server that accepts the key cannot
be told from one that ignores it, so `supported` there stays a documented value.

Reason codes (`source.Reasons()` in Go is the complete list):

| reason | feature | meaning |
|---|---|---|
| `probeNotImplemented` | any probed | the server answered NotImplemented |
| `sseCRefusedByServer` | `sseC` | the server refused a request with a customer key |
| `sseCBlockedByBucket` | `sseC` (`disabled`) | the bucket's encryption settings block customer keys; allow SSE-C in its default encryption settings |
| `sseCBlockedByDefault` | `sseC` | blocked by default on new buckets; allow it in the bucket's encryption settings |
| `sseCHttpsOnly` | `sseC` | only over HTTPS |
| `sseCEmptyPlain` | `sseC` | empty objects (folder markers, empty files) written with a customer key are stored unencrypted; such writes succeed and the objects show as not encrypted (R2) |
| `markersDoNotStack` | `deleteMarkers` | repeated deletes do not stack markers |
| `hideMarkers` | `deleteMarkers` | the provider calls them hide markers |
| `versioningAlwaysOn` | `versioning` | always on; cannot be suspended |
| `lockOutsideS3Api` | `objectLock` | bucket locks are configured outside the S3 API |
| `lifecycleNoAbortIncomplete` | `lifecycle` | rules cannot abort incomplete uploads |
| `lifecycleRuleSubset` | `lifecycle` | a subset of rule types |
| `lifecycleExpirationAndAbortOnly` | `lifecycle` | only expiration and aborting uploads |
| `lifecycleOutsideS3Api` | `lifecycle` | rules are set outside the S3 API (web UI / native API) |
| `policyConditionSubset` | `policies` | a subset of conditions |
| `policiesViaApiTokens` | `policies` | access is managed with API tokens |
| `keyGrantsNotByKey` | `keyGrants` | bucket policies do not name access keys |
| `storageClassesSubset` | `storageClasses` | only the classes in `params.classes` |
| `notInThisVersion` | any (`unsupported`) | the kind of storage could have it, this version does not offer it |
| `notApplicable` | any (`unsupported`) | the feature belongs to another kind of storage (S3 features of a non-S3 kind) |
| `moveNoReplace` | `move` (`partial`) | FTP, SFTP: a move renames only onto a free name; an existing file is not replaced (its access permissions could not be kept): it is reported in `errors` and stays, as does its source |
| `replaceRefused` | `replaceFiles` (`unsupported`) | FTP: an existing file is not written over by an upload or a copy (its access permissions could not be kept): it is reported and stays |
| `emptyFoldersOnly` | `deleteFolders` (`partial`) | only empty folders can be deleted (SFTP: RMDIR is the only removal that cannot be redirected by a folder changed meanwhile); `object.count` tells which |
| `copyThroughClient` | `serverCopy` (`partial`) | copies pass through this computer: the protocol has no copy on the server (FTP, SFTP) |
| `keysForwardedOnRedirect` | `syncKeys` (`unsupported`) | S3: the job runner (rclone) can forward a customer key on a redirect; the browser's copy, upload and download protect it |
| `moveVersionedBucket` | `move` (`unsupported`, a bucket's profile) | S3: the bucket has or had versioning; a move would leave the history of each removed source behind (the meaning of `copyMoveVersioned`), so it is not offered there |
| `moveNeedsConditionalDelete` | `move` (`unsupported`) | S3: the provider cannot delete a copied source only if it is still the object copied (`s3kind.Quirks.ConditionalDelete`), so a move could delete newer data |

Params (only on features that are not `unsupported`). What limits input (`canSuspend`, `abortIncomplete`, `tagFilters`, `noncurrent`, the maximums) is enforced by the backend with the problem codes below; the params only describe it:

| feature | params |
|---|---|
| `versioning` | `{canSuspend: bool}` |
| `objectLock` | `{modes: ["GOVERNANCE", "COMPLIANCE"], maxDays: 36500, maxYears: 100}` — the modes and the longest default retention the backend accepts |
| `lifecycle` | `{abortIncomplete: bool, emptyByRules: bool, maxDays: 36500, maxNewerVersions: 100}` — rules can abort incomplete uploads; a bucket can be emptied by lifecycle rules (`bucket.scheduleEmpty`); the most days of a rule's action and the most old versions a rule keeps |
| `policies` | `{arn?, customerKeyPolicy: bool, delaySeconds}` — `arn`: the bucket's ARN (only with a bucket); `customerKeyPolicy`: a policy can refuse uploads without an SSE-C key; `delaySeconds`: how long a change takes to apply (0: at once). The templates built from them come ready from `bucket.policyTemplates` |
| `keyGrants` | `{fields: [field], levels: ["read", "readWrite"]}` — the fields that name an access key of the provider (the shape of the connection form's fields; values go to the key grant methods as strings by field id) and the access levels a grant gives: `read` lists and reads objects, `readWrite` also writes and deletes them (multipart uploads included) |
| `storageClasses` | `{classes: [string]}` when the provider limits them |
| `multipartUploads` | `{olderThanDays: 7, maxOlderThanDays: 3650}` — the age `bucket.abortUploads` suggests for aborting old uploads, and the most days it accepts |

Problem codes meant for users: the `data.detail` of errors and the `reason` of the check methods
(`bucket.checkName`, `bucket.checkLifecycleRule`, `bucket.checkPolicy`, `bucket.checkObjectLockDefault`, `object.checkFolderName`, `object.checkRetention`, `job.validate`, `copy.check`, `provider.resolve`, `key.check`), translated by the client like
the reason codes. The rules behind them live in the backend only: a client asks the check method
while the user types (it makes no request to the storage, but for `object.checkRetention`, which
reads the version's retention once, `job.validate`, which asks a bucket destination whether it
takes writes (`bucketEmptying`, at most once a minute per bucket), and `copy.check`, which asks
the destination bucket the same and, for a move from a bucket, reads its versioning once); so it can run on every change,
e.g. 250 ms after the last one) and shows the text of the code; it does not repeat the rules. Codes are
unique across all methods.

| detail | kind | meaning |
|---|---|---|
| `sseCBlocked` | `accessDenied` | the bucket's encryption settings refuse requests with a customer key |
| `writeUnconfirmed` | `protocol` | S3: a write with a customer key (upload, copy, `object.createFolder`, `object.promoteVersion`) was accepted, but a HEAD with the key afterwards did not show the written object (its version, else its ETag) encrypted with that key: it was replaced meanwhile, is gone, or the storage ignored the key. The object may exist; nothing is written again and the source of a move is kept |
| `bucketWritesActive` | `conflict` | a method after which a bucket refuses writes (`bucket.scheduleEmpty`) while this application writes into it: uploads (queued or running), copies, jobs (queued or running) with the bucket as destination. `params`: `{uploads, copies, jobs: [name]}` |
| `bucketEmptyingUnchecked` | kind of the failure (`network`, `internal`, …) | S3: where `bucketEmptying` is asked, the lifecycle rules could not be read for a reason that may pass (network, a 5xx answer, throttling): whether the bucket is being emptied is unknown, so nothing is written; trying again may tell. `params`: `{reason}` (the error's message) |
| `kindNotS3` | `notImplemented` | a method of the S3 kind (lifecycle, policies, Object Lock, uploads, `bucket.info`, `bucket.setVersioning`) on a connection of another kind |
| `featureUnsupported` | `notImplemented` | a method on a connection that lacks the feature it needs; `params.feature` is the feature id (`buckets`: the methods of buckets, `connection.profile` with `bucket`, `bucket` given to a connection without buckets or paths; `versioning`: the methods of versions; `versioning`, `objectLock`, `lifecycle`, `policies`, `keyGrants` or `multipartUploads` where the provider's matrix lists it `unsupported`: the methods of S3 that change that feature or check a change of it, such as `bucket.setVersioning`, `bucket.checkObjectLockDefault`, `object.putRetention`, `bucket.putLifecycle`, `bucket.checkPolicy`, `bucket.planAbortUploads`, `bucket.abortUploads`; the methods that only read it are answered) |
| `bucketNotFound` | `notFound` | the bucket does not exist (S3 `NoSuchBucket`), e.g. deleted elsewhere; other S3 codes stay as they are in `detail` |
| `bucketExists`, `bucketLockUnconfirmed` | `conflict` | `bucket.create`: the account has a bucket of that name already (listed before the create, answered as owned, or listed with an older creation date after a create the provider answered with success); the bucket the provider answered as created does not show Object Lock enabled although it was asked for (it may have existed before, or the provider did not enable it). The existing bucket is not changed |
| `bucketNotEmpty`, `bucketBusy` | `conflict` | `bucket.delete`: the provider did not delete the bucket because it holds objects (written meanwhile, or still listed after their deletion; S3 `BucketNotEmpty`), or because another operation on it is under way (S3 `OperationAborted`) |
| `bucketGoneUnconfirmed` | `conflict` | `bucket.delete`: the provider answered "no such bucket", but that is not confirmed (the bucket is young enough for the provider to answer so although it exists, a HEAD or the bucket list still shows it): the bucket and its data may still be there; nothing is reported as deleted |
| `bucketEmptying` | `conflict`; `validation` from the job methods | S3: a write into a bucket that `bucket.scheduleEmpty` is emptying — the provider would delete it a day later. `params`: `{since, expected?}` (`YYYY-MM-DD`, as `emptySince` / `emptyExpected`). Asked once per operation before anything is written: `transfer.upload` (in a batch: per path in `errors`), `copy.start` (its destination bucket; a source being emptied is only read), `object.createFolder`, `object.restore`, `object.promoteVersion`, and `job.validate` / `job.create` / `job.update` / `job.dryRun` / `job.run` for a bucket destination (`data.field`: `dest`; a run that refuses has it as `run.detail`). The user stops the emptying (`bucket.cancelEmpty`) first. The backend reads the lifecycle rules for it at most once a minute per bucket; `bucket.scheduleEmpty`, `cancelEmpty`, `putLifecycle`, `deleteLifecycle`, `bucket.delete`, `bucket.info` and an edit of the connection renew what it knows at once, so only a change made by another client is seen up to a minute late. A provider whose profile cannot empty a bucket by rules (`lifecycle` unsupported, or its `emptyByRules` false) is not asked at all. Otherwise a failed read of the rules (`s3x.lifecycleReadFailure`) allows writes when the server has no lifecycle API (`NotImplemented` and the like, or a 400/404/405 answer about the request other than a missing bucket) and when the credentials may not read the rules (`accessDenied`: such credentials could not have scheduled the emptying here, and write-only credentials must still upload); credentials the server rejects, a missing bucket, a region or TLS problem refuse with that error; anything that may pass (network, a server error, throttling) refuses with `bucketEmptyingUnchecked`; `job.validate`, `job.create` and `job.update` then accept the job, and `job.dryRun` / `job.run` refuse it. Saving writes nothing: `job.update` of a job whose destination stays the same saves it, and `job.validate` with that job's `id` reports the code as its `warning` instead of refusing (a new job, or one moved into such a bucket, is refused) |
| `warningUnacknowledged` | `validation` | `connection.create` / `connection.update` of settings with a warning that needs acknowledging (`params.warning`: its code; `data.field`: its field) without its code in `acknowledged` |
| `connectionNameRequired`, `providerUnknown` | `validation` | a connection without a name; an unknown provider (`data.field`: `name`, `provider`) |
| `endpointRequired`, `endpointNotHttp` | `validation` | S3: no endpoint where the provider derives none; not an http(s) URL with a host |
| `regionInvalid`, `hostLabelInvalid`, `accountIdInvalid`, `endpointNotDerived` | `validation` | S3: a value that goes into the host of the endpoint and is not of the pattern its preset declares (region and text params: lower-case letters, digits and inner hyphens unless the provider declares a stricter one — R2's account ID: 32 hex digits, `accountIdInvalid`); `endpointNotDerived` (`data.field`: `endpoint`): the values pass, yet the endpoint made of them is not of the template's shape, so none is derived (docs/providers.md) |
| `fieldRequired`, `choiceUnknown` | `validation` | a field of the form without the value the provider needs (S3: a required param while the endpoint is to be derived); a value that is none of the field's choices (`data.field`: the field, e.g. `params.accountId`) |
| `accessKeyIdRequired`, `secretAccessKeyRequired` | `validation` | S3: no access key ID; no secret key for a new connection (`data.field`: `secretAccessKey`) |
| `caCertInvalid` | `validation` | S3, FTP: `caCert` holds no valid PEM certificate |
| `rootRequired`, `rootNotAbsolute` | `validation` | testdir: no folder; not an absolute path (`data.field`: `root`) |
| `fileNotReadable`, `fileTooLarge`, `fileEmpty` | `validation` | a file of `Draft.files`: missing, not a regular file or not readable (`params.path`); larger than `params.max` bytes (64 KiB); empty (`data.field`: the secret) |
| `pinInvalid` | `validation` | the value of a `pin` field cannot be read by the kind (`data.field`: the pin field) |
| `identityUnknown`, `identityChanged` | `untrusted` | the server's identity is not pinned yet (`params.pin` to trust); it is not the pinned one (`params.pinned`, `params.presented`) — see [Errors](#errors) |
| `signInRequired`, `signInStale` | `validation` | a connection of a kind with a sign-in has neither a token nor a sign-in (`data.field`: the `signIn` field); the sign-in of the draft is gone (see [Signing in](#signing-in)) |
| `signInDenied`, `signInTimedOut`, `signInFailed` | `auth`, `canceled`, `auth` | `signin.wait` / `signin.complete`: refused at the service; not finished in 10 minutes; the service refused the code (`params.message`) |
| `signInExpired` | `auth` | the service no longer takes the sign-in of a saved connection (the refresh token was revoked or expired): from any method that reaches the service, `job.dryRun` and `job.run` included; the user edits the connection and signs in again |
| `testKeyNotPem` | `validation` | testpaths: the key is not PEM text (checked on `connection.test`, `create` and `update`, not by `provider.resolve`) (`data.field`: `key`) |
| `folderNameEmpty`, `folderNameSlash`, `folderNameUnsupported` | `validation` | `object.checkFolderName` / `object.createFolder`: no name; a `/` in it (one folder at a time); a name the kind cannot keep as it is (read as typed text, `source.Kind.NormalizePrefix` would refuse or change it: S3 `.`, `..`, control characters, rclone's escape characters; a path `.`, `..` or `\`) (`data.field`: `name`) |
| `keyListEmpty`, `keyListTooMany`, `keyListBarePrefix` | `validation` | `object.checkList` / `object.list` with `list`: no line that is not empty; more lines than `params.max` (1000); a line that is `*` only (the whole bucket) (`data.field`: `list`) |
| `rootNotFound`, `rootNotDirectory` | `notFound`, `validation` | testdir, FTP, SFTP, `connection.test`: the folder does not exist (or cannot be entered); it is not a folder |
| `hostRequired`, `hostInvalid`, `portInvalid` | `validation` | every kind reaching a server by host and port (FTP, SFTP): no server; a server with scheme, user, port or path; a port outside `params` `{min, max}` (1–65535) |
| `tlsModeUnknown` | `validation` | FTP: an unknown encryption |
| `userRequired` | `validation` | SFTP: no user |
| `passwordOrKeyRequired` | `validation` | SFTP: neither a password nor a private key (`data.field`: `password`) |
| `privateKeyInvalid` | `validation` | SFTP: `privateKey` is no private key in a format OpenSSH writes |
| `passphraseRequired`, `passphraseWrong` | `validation` | SFTP: the key is encrypted and there is no passphrase; the passphrase does not decrypt it (`data.field`: `passphrase`; checked on `connection.test`, `create` and `update` when the key is sent with it, else by the test and every method that logs in) |
| `MissingNamespaceHeader` | `validation` | a bucket name of an account's own namespace (`-<account id>-<region>-an`) was not accepted as such |
| `bucketNameLength` | `validation` | too short or too long (`params`: `{min, max}`, the provider's bounds: 3 and 63 for S3) |
| `bucketNameChars` | `validation` | other than lowercase letters, digits, dots and hyphens, or not starting and ending with a letter or digit |
| `bucketNameAdjacent` | `validation` | dots and hyphens next to each other |
| `bucketNameIp` | `validation` | looks like an IP address |
| `bucketNameReserved` | `validation` | a prefix or suffix the provider keeps for itself (AWS: `xn--`, `sthree-`, `amzn-s3-demo-`, `-s3alias`, `--ol-s3`, `.mrap`, `--x-s3`, `--table-s3`) |
| `ruleIdRequired`, `ruleIdTooLong`, `ruleIdDuplicate` | `validation` | the rule ID is missing, longer than `params.max` (255) characters, used twice |
| `ruleNegativeDays` | `validation` | a negative number of days or versions |
| `ruleTooManyDays`, `ruleTooManyNewerVersions` | `validation` | more than the lifecycle `maxDays` / `maxNewerVersions` |
| `ruleExpirationWithMarkers` | `validation` | expiring objects and removing expired delete markers in one rule |
| `ruleNewerNeedsNoncurrent` | `validation` | keeping newer versions without days for old versions |
| `ruleAbortWithTags` | `validation` | aborting uploads in a rule filtered by tags |
| `ruleAbortUnsupported` | `validation` | `abortIncompleteDays` where the lifecycle `abortIncomplete` is `false` (`data.field`: `abortIncompleteDays`) |
| `versioningCannotSuspend` | `validation` | `bucket.setVersioning` to `Suspended` where the versioning `canSuspend` is `false` |
| `ruleNoAction` | `validation` | a rule without an action |
| `policyEmpty`, `policyJsonSyntax`, `policyNotObject`, `policyTrailingData` | `validation` | a bucket policy that is empty; not valid JSON (`params`: `{line}`); not a JSON object; followed by more text (`data.field`: `policy`) |
| `policyNoStatement`, `policyStatementEmpty`, `policyStatementType` | `validation` | a policy without `Statement`; with an empty `Statement` list; with a `Statement` that is neither an object nor a list |
| `policyRejected` | `validation` | the server refused the policy (`params`: `{message}`, the server's words) |
| `policyLockout`, `policyMayLockout`, `policyDeniesEveryone`, `policyMayDenyEveryone`, `policyPublic`, `policyMayBePublic` | — | codes of `bucket.checkPolicy` `risks` (Policy risks) |
| `policyRisksUnconfirmed` | `validation` | `bucket.putPolicy` of a policy with risks without the `confirmation` of this text (`params`: `{risks}`); nothing was written |
| `abortPlanChanged` | `conflict` | `bucket.abortUploads`: the uploads it would abort now are not the set of its `plan` (or none was given); `params`: `{count}`; nothing was aborted |
| `localFileChanged` | `conflict` | `transfer.upload`: the `error` of a transfer whose file is no longer the one listed when the upload was asked for (replaced, or reached through a link now); nothing of it was sent |
| `lifecycleChanged`, `policyChanged` | `conflict` | `bucket.putLifecycle`; `bucket.putPolicy`, `bucket.deletePolicy`: the save is not based on the stored rules / policy (`revision` missing or of another state: not loaded, or changed elsewhere since); nothing was written, the client loads them again |
| `notDeleted`, `noVersions` | — | `object.restore` `skipped[].reason`: the key is not deleted (nothing to restore); only delete markers are left (nothing can be restored) |
| `governanceRetention`, `complianceRetention`, `legalHold` | `locked` | why a version cannot be deleted |
| `lockStateUnknown` | kind of the refusal (`accessDenied`, `internal`, …) | S3: the storage refused `object.deleteVersion`, `object.deleteVersionBypass` or `object.putRetention`, and the retention and legal hold of the version could not be read to tell whether Object Lock is why (never reported as not locked then). `params`: `{message, reason}`: the refusal, and why the lock could not be read |
| `retentionModeUnknown`, `retentionPeriodRequired`, `retentionNotFuture` | `validation` | Object Lock (`object.checkRetention` / `object.putRetention`, `bucket.checkObjectLockDefault` / `bucket.setObjectLockDefault`): a mode the provider does not offer (`data.field`: `mode`); not exactly one period above 0 (`period`); a date that is not in the future (`retainUntil`) |
| `retentionTooLong`, `retentionTooManyDays`, `retentionTooManyYears` | `validation` | a version's retention beyond the objectLock `maxYears` (`params`: `{maxYears}`, `data.field` `period`); a default over `maxDays` / `maxYears` (`params`: `{max}`, `days` / `years`) |
| `retentionNeedsBypass`, `retentionCannotShorten`, `retentionCannotChangeMode` | `locked` | what the version's unexpired retention forbids: shortening or removing GOVERNANCE without `bypassGovernance` (`data.field` `bypassGovernance`); shortening COMPLIANCE (`period`); another mode for or the removal of COMPLIANCE (`mode`) |
| `retentionNeedsConfirmation`, `retentionConfirmationMismatch` | `validation` | `object.putRetention` of a retention nobody can undo (COMPLIANCE) without the `confirmation` of `object.checkRetention`; with one that is not of these inputs (changed since, or confirmed more than 15 minutes ago) (`data.field` `confirmation`) |
| `jobNameRequired`, `jobMode`, `jobEndpointType`, `jobPathNotAbsolute`, `jobConnectionNotFound`, `jobBucketRequired`, `jobPathOutside` | `validation` | an input of a job is missing or wrong |
| `jobPathNotDirectory` | `validation` | a local side is a file, or a file stands where a destination folder (or a folder above it) would be (`data.field`: `source` / `dest`) |
| `jobPrefixUnsupported` | `validation` | a side's path the storage cannot be addressed with unchanged (S3: a leading `/`, empty, `.` or `..` elements, control characters, rclone's escape characters `‛` and U+2400–U+2421, longer than 1024 bytes) |
| `jobSyncUnsupported` | `validation` | the provider of a side's connection cannot sync (its `sync` feature is `unsupported`) |
| `jobBothLocal`, `jobSame`, `jobOverlap` | `validation` | both sides are folders; source and destination are the same; one is inside the other in the same bucket or storage |
| `jobTransfers`, `jobRetries`, `jobBandwidth`, `jobMaxDelete` | `validation` | an option outside its range in `job.defaults` `limits`; `params`: `{min, max}` (`data.field`: `transfers`, `retries`, `bwLimitMBps`, `maxDelete`) |
| `jobSourceNotFound` | `validation` | the source folder does not exist (`job.validate` / `job.create` / `job.update`, and again at `job.dryRun` / `job.run`) |
| `jobActive` | `conflict` | `job.run`, `job.update`, `job.delete` or `job.dryRun` of a job that is queued or running; also a job's `runBlocked` |
| `jobNoDryRun`, `jobDryRunStale` | `conflict` | `job.run` of a sync: no dry run; the dry run is past its `expiresAt`, or the job or the settings of its connections (server, root, user, access key; not the name or secrets alone) changed since; also a job's `runBlocked`. `jobDryRunStale` also refuses a `job.dryRun` whose result no longer describes the job (see there) |
| `jobSourceEmpty`, `jobMostDeleted`, `jobTooManyDeletes` | `conflict` | `job.run` of a sync whose plan has this `confirmReason`, without `confirmDeletes` equal to `plan.delete`: the source has no files (`sourceEmpty`); the sync deletes more than half of the destination's files; the plan is `overThreshold`. Also the `confirmReason` of a plan |
| `jobMaxDeleteReached` | — | `run.detail` of a failed sync: it would have deleted more than its dry run showed |
| `jobKeyNotFound`, `jobKeyUnsupported` | `validation` | a side's `keyId` is not a saved key; a key on a folder or on a connection without `sseC` |
| `jobDestKeyRequired` | `validation` | the destination bucket has a key and the job names none (where the side's runtime refuses keys in jobs, that refusal instead, e.g. `jobSseCUnsafeRedirect`) |
| `jobChecksumWithKey` | `validation` | `checksum` with a key on either side (`data.field`: `checksum`) |
| `jobFilterPattern`, `jobFilterDirPattern`, `jobFilterTooMany` | `validation` | a pattern that does not compile (or holds a `{{regexp}}`, or more stars in a row than `params.maxStars`, 2); one ending in `/`; more patterns in a list than `params.max` (100) (`data.field`: `filters.include` / `filters.exclude`) |
| `jobFilterSize`, `jobFilterAge` | `validation` | a negative size or age limit, or a minimum over the maximum (`data.field`: `filters.minSizeBytes`, `filters.maxAgeSeconds`, …) |
| `jobDeleteExcludedMode` | `validation` | `filters.deleteExcluded` on a copy or move |
| `jobSourceKeys`, `jobDestEncrypted`, `jobDestKeys` | `conflict` | `run.detail` of a run refused by its key checks: source objects the source key does not open; encrypted destination objects and no destination key; destination objects under another key |
| `jobSourceKeys`, `jobDestEncrypted` | `validation` | also from `job.validate` / `job.create` / `job.update` / `job.dryRun` / `job.run` (and `run.detail`): a side without a key whose path the catalog remembers objects under a customer key in (`data.field`: `source` / `dest`), where jobs can use customer keys (otherwise `jobCustomerKeyObjects`). `params`: `{count, example?}` |
| `jobCustomerKeyObjects` | `validation`; `conflict` from `job.dryRun` / `job.run` (and `run.detail`) | a side without a key where jobs cannot use customer keys at all (S3: `jobSseCUnsafeRedirect`), with objects under its path that need one: the catalog remembers them, or the sample read before a run found them (`data.field`: `source` / `dest`). Naming a key would not help; the text points to the browser's encryption check of the folder (`encryption.scan.start`, `full`: it forgets what is gone), another folder, or the file browser. When the catalog remembers at most 20 such objects under the path, each is asked again (a HEAD) before the refusal: what is gone is forgotten, what is now stored without a customer key is remembered as such, and the job is accepted when none remain; an object that cannot be asked, and more than 20, still refuse. `params`: `{count, example?}` (an object key) |
| `jobVerifyFailed` | — | `run.detail`: files the run wrote do not open with the destination key |
| `jobSseCUnsafeRedirect` | `validation` | the external job transport cannot protect a supplied customer key across redirects: a key on an S3 side, or no key for a destination bucket that has one (the profile's `syncKeys` is `unsupported`) |
| `jobKeyInUse` | `conflict` | `key.delete` of a key a job reads or writes with |
| `connectionSecretsLeft` | `internal` | `connection.delete`: the connection is removed (its key defaults and catalog records as well), but its secrets could not be removed from the keyring |
| `keyInUse` | `conflict` | `key.delete` of a key a running operation holds: a queued or running transfer (upload or download), or an object copy, version promotion, folder creation or HEAD while it runs. No confirmation overrides it: the user waits or stops the operation |
| `keyNameRequired`, `keyNameTaken` | `validation` | `key.check` / `key.import` / `key.rename`: no name; a name another key has (`params`: `{name}`) (`data.field`: `name`) |
| `keyMaterialRequired`, `keyMaterialEncoding`, `keyMaterialLength` | `validation` | `key.check` / `key.import`: no key text; neither hex nor base64; not 256 bits (`params`: `{format, bits, wantBits}`) (`data.field`: `key`) |
| `keyDuplicate` | `conflict` | `key.check` / `key.import`: the material is saved already (`params`: `{name, fingerprint}` of that key) |
| `keyKnownObjects` | `conflict` | `key.delete` of a key with `knownObjects` > 0 or `places` without `confirmObjects` and `confirmPlaces` equal to those numbers (`params`: `{objects, places}`, the current numbers; `objects` 0 with `places` > 0: objects were encrypted with the key there, none is known now) |
| `folderNotEmpty` | `conflict` | `object.delete` (in `errors`), and `object.count`'s `deleteReason`: the storage deletes only empty folders and the folder holds something |
| `copyNothing` | `validation` | `copy.check` / `copy.start`: nothing is selected (`data.field`: `keys`) |
| `copySameFolder`, `copyIntoItself` | `validation` | the destination is the folder of the selection; a selected folder or one inside it (`data.field`: `destPrefix`) |
| `copyUnsupported` | `validation` | the connection's `serverCopy` feature is `unsupported` (`data.field`: `connectionId`); into another connection, the `transfers` feature of a side (`data.field`: `connectionId` or `destConnectionId`) |
| `copyKeyNotPath` | `validation` | in a `Copy`'s `errors`: a key of a bucket copied into a file storage is not a path as it stands (an empty, `.` or `..` element), so the file would get another name (`data.field`: `key`) |
| `copySourceChanged` | `conflict` | in a `Copy`'s `errors`: a copy into another connection found the source changed after it was downloaded; nothing was written |
| `copyTempNoSpace` | `internal` | in a `Copy`'s `errors`: a copy into another connection had no room for the object in the temporary folder |
| `copyDestLeadingSlash`, `copyDestEmptyElement`, `copyDestDotElement` | `validation` | `copy.check` / `copy.start` with `destTyped`: the typed folder begins with `/`; has an empty element (`//`); has a `.` or `..` element. On S3 these would be literal key prefixes, on a file storage another folder or an error; the user types the folder from the root without them, or picks a listed one (`data.field`: `destPrefix`) |
| `copyOverlap` | `validation` | `copy.start` only (it takes a listing): an object would be copied onto another selected object, e.g. moving `a/x` and `a/a/x` from `a/` to the bucket root (`data.field`: `destPrefix`) |
| `copyMoveUnsupported` | `validation` | `copy.check` / `copy.start` of a move where the connection's `move` feature is `unsupported` (`data.field`: `mode`) |
| `copyMoveVersioned` | `validation` | `copy.check` / `copy.start` of a move from a bucket that has or had versioning (`Enabled` or `Suspended`): removing a source would leave its history behind, so nothing is moved (`data.field`: `mode`) |

The Qt GUI keeps these translations in `frontend/qml/BackendTexts.js`; a Go test
(`provider/builtin/texts_test.go`) fails when a feature, status, reason, descriptor `Text` key,
policy template id or one of these codes has no case there, or when a code is used twice.

### Encryption keys (SSE-C)

Key material crosses the IPC only in `key.check` (examined, kept nowhere) and `key.import`;
it is stored in the keyring, never in `keys.json`, and other methods name a key by `id`.

| method | params | result |
|---|---|---|
| `key.list` | — | `{items: [Key + {uses: [{connectionId, bucket?}], knownObjects, places: [{connectionId, bucket, objects, removed?, connectionName?, where?}]}]}` — `uses`: where the key is a default; `knownObjects`: how many objects `catalog.db` knows to be encrypted with the key or remembered for it (all connections and buckets; the versions of one object count once), the sum of `places`. Records of objects deleted elsewhere stay until a listing drops them, so the number may be too high, never too low for what the application saw; objects it never saw are not counted. `places`: every bucket where objects were known to be encrypted with the key, those of connections deleted since last, kept until the key is deleted. `objects`: how many are known there now, 0 once their records went (the current object was replaced without the key, deleted, or found plain) while other versions or copies the application did not see may still need the key. `removed`: the connection was deleted, `objects` is the number known then, `connectionName` and `where` (its `summary`) are what it was |
| `key.check` | `{name?, key}` | `{format: "hex"\|"base64"\|"", bits, fingerprint?, problems: [{field: "name"\|"key", reason, params?}]}`: judges the name (when sent) and the key text as `key.import` does, with the same functions; nothing is saved or logged (a whole key is added to the log redactor, as `key.import` does). `format` and `bits`: what the text decodes to (the first encoding that reads it when none gives a whole key); `fingerprint`: of a whole key; `problems`: every problem, at most one per field (none: `key.import` would take it). `reason`: `keyNameRequired`, `keyNameTaken` (`params` `{name}`), `keyMaterialRequired`, `keyMaterialEncoding`, `keyMaterialLength` (`params` `{format, bits, wantBits}`), `keyDuplicate` (`params` `{name, fingerprint}` of the saved key). A client asks it as the user types and shows the answer |
| `key.import` | `{name, key}` — `key`: 256 bits as base64 or hex, whitespace ignored | `Key`; importing the original name and matching material restores a missing or damaged keyring entry under the same id. Otherwise refused with the first problem `key.check` finds: the same material twice → `conflict` `keyDuplicate`; a bad name or key → `validation` with the code in `data.detail`, `data.field` `name` \| `key` |
| `key.rename` | `{id, name}` | `Key`; an empty or taken name → `validation` `keyNameRequired` / `keyNameTaken` |
| `key.delete` | `{id, confirmObjects?, confirmPlaces?}` | `{}`; a key that is a default somewhere, that a job uses (`jobKeyInUse`), or that a running operation holds (`keyInUse`: from taking the material until what it wrote with it is in the catalog; queued transfers count) → `conflict`. A key with `knownObjects` > 0 or with `places` is deleted only with `confirmObjects` and `confirmPlaces` equal to `knownObjects` and the number of `places` at the time of the call (else `conflict` `keyKnownObjects`, `params` `{objects, places}`): the material leaves the keyring and the application keeps no other copy, so those objects become unreadable. The key leaves `keys.json` first, then the catalog forgets it, then the material leaves the keyring: a catalog failure puts the key back as it was (`internal`, nothing deleted); a keyring failure leaves the key deleted and the catalog updated (`internal`, the material stays in the keyring). Defaults of connections that no longer exist are dropped before (and at startup), so they never keep a key. After a delete, what the catalog knew about objects read with the key becomes `sseCNoKey` (they still need a key, one the application no longer has); keys remembered for objects are dropped |
| `key.defaults` | `{connectionId}` | `{items: [Default]}`: of the connection and of its buckets |
| `key.setDefault` | `{connectionId, bucket?, keyId?}` | `{}` — without `bucket`: the connection default |
| `key.clearDefault` | `{connectionId, bucket?}` | `{}` — the bucket follows its connection again |

`Key` = `{id, name, fingerprint, created}` (`fingerprint`: 16 hex digits of SHA-256 of the key).
`Default` = `{connectionId, bucket?, keyId?}`: new objects of the bucket are encrypted with the
key, and it is tried on objects that need one. A bucket default replaces the connection default;
an empty id means no key. A bucket has one key: to change it, copy the objects to another bucket
with a native copy. Deleting a connection drops its defaults.

See Sync jobs for the external runner’s customer-key restrictions.

### Encryption overview

A listing does not say how an object is encrypted; a HEAD request does (two for an object under
a customer key: without a key, then with one). Answers are kept in `catalog.db` and stay valid
while the listing shows the same `etag` and `lastModified` (a version never changes), so each
object is asked about once.

`Encryption` = `{mode, kmsKeyId?, keyId?}`. `mode`: `sseC` (read with the saved key `keyId`),
`sseCKeyMismatch` (the server wants a customer key and `keyId` did not fit), `sseCNoKey` (it wants
one and there is none to try), `sseS3`, `sseKms`, `notDetected` (the server reports none — not
proof of plain storage), `unknown` (a scheme this build does not know). No entry = not checked.

The key tried for an object that needs one: the key remembered for it, else the key
of its bucket. No other key is tried. `sseCNoKey` and `sseCKeyMismatch` are looked at again once
another key would be tried.

| method | params | result |
|---|---|---|
| `encryption.check` | `{connectionId, bucket, objects: [{key, versionId?, etag?, lastModified?}], refresh?}` — 1–200 objects as listed; `refresh` ignores remembered answers | `{items: [{key, versionId?, encryption?, error?, cached?}], requests}` — up to 4 HEAD requests at a time; an object that could not be examined has `error` and is not remembered; cancel with `$/cancelRequest` |
| `encryption.verify` | `{connectionId, bucket, key, versionId?, keyId, remember?}` | `{encryption}` after reading the object with that key (`keyMismatch` if it does not fit); `remember` makes it the key for this object or version from now on |
| `encryption.scan.start` | `{connectionId, bucket, prefix, kind: "full"\|"sample", sampleSize?}` | `Scan`; one scan per prefix (`conflict`), one running at a time. `full` examines every object, 16 requests at a time, and forgets remembered objects the listing no longer shows; `sample` lists the prefix and examines `sampleSize` (default 500) random objects |
| `encryption.scan.cancel` | `{id}` | `{}`; what was found stays remembered, so the next scan continues |
| `encryption.scan.list` | — | `{items: [Scan]}`: running scans and the last outcome per prefix |
| `encryption.summary` | `{connectionId, bucket, prefix}` | `{counts: {mode: n}, known}` from remembered answers; the number of objects under the prefix is not part of it |
| `encryption.find` | `{connectionId, bucket, prefix, mode, after?, limit?}` | `{items: [{key, encryption}], next}` — remembered objects with that mode, in key order; `next` is the `after` of the next page |

`Scan` = `{id, connectionId, bucket, prefix, kind, state: "running"|"done"|"failed"|"canceled",
listed, selected, checked, cached, failed, requests, counts: {mode: n}, message?}`.

### Sync jobs (rclone)

Credentials reach rclone only through its environment (`RCLONE_CONFIG_SRC_*` / `RCLONE_CONFIG_DST_*`);
rclone runs with `--config ""` and never writes a config file.

A saved job rechecks the destination bucket key requirement when execution starts, including
for an empty bucket. A job that omits a required destination key fails before writing. While a plain job is running, changing its effective destination default to a customer key returns a conflict.
A side without a key in a bucket whose provider offers `sseC` is refused, with or without a
default key, when the catalog remembers objects under a customer key below its path (on save,
dry run and run; a stale entry refuses until an encryption scan or a write drops it) or when the
sample of `keyChecks` meets one (at run). The sample reads at most 20 objects per side: it cannot
show that a large bucket has none, so a job without a key may still meet objects under a
customer key that neither the catalog nor the sample has seen.
The external S3 runner follows redirects with customer key headers. A job that explicitly
needs a customer key on either S3 side is refused with `jobSseCUnsafeRedirect` during
validation and execution, and so is one without a key into a bucket that has one; the profile
says so ahead (`syncKeys` `unsupported`, `keysForwardedOnRedirect`). Native browser copy, upload and download use the protected S3 transport. After a keyed write, the backend checks with a HEAD with the key that the object there is the written one (its version, else its ETag, compared by the backend) with that encryption algorithm and key fingerprint. If the check fails (`protocol`, detail `writeUnconfirmed`), the destination may already contain the object and a Move keeps its source.

Filters select the files of a job; dry run and run get the same rclone flags. Patterns are
rclone globs over the path below each side's root (bucket prefix or folder): `*` stays within a
name, `**` crosses folders, `?`, `[...]`, `{a,b}`; a leading `/` anchors to the root, otherwise a
pattern matches at any depth. A pattern ending in `/` is refused: write `folder/**`. Exclusions
win over inclusions; with any inclusion everything else is excluded (`--filter` rules
`- exclude…`, `+ include…`, `- **`). Excluded destination files are left alone unless
`deleteExcluded` (sync only): then they are deletions in the plan like any other, under the same
threshold and `--max-delete`. The source key check samples only objects the filters select
(the age by `LastModified`), the destination one the whole prefix.

| method | params | result |
|---|---|---|
| `local.stat` | `{path, filters?}` (path absolute; `filters` as in a job) | `{exists, isDir, files, bytes, truncated, filtered?}` — bounded walk (200 000 entries / 2 s) for the job dialog's hints only (whether a side will do is `job.validate`'s answer); with filters only the files they select are counted (`filtered: true`), invalid filters → `invalidParams` |
| `rclone.info` | — | `{path, version}`; missing / older than 1.60 → `notImplemented` |
| `job.list` / `job.get` | — / `{id}` | `{items: [Job]}` / `Job` |
| `job.defaults` | — | `{mode, options, limits: {transfers, retries, bwLimitMBps, maxDelete}}`: what a new job starts with, and each option's `{min, max}` that `job.validate` accepts (today 1–64 transfers, 0–10 retries, 0–10000 MB/s, a threshold of 0–1000000) |
| `job.validate` | `{id?, ...JobInput}` | `{field?, reason?, params?, warning?: {field, reason, params?}}`: the first problem `job.create` (or with `id`, `job.update` of that job) would refuse; `warning` is a problem that does not stop saving (`bucketEmptying` of a saved job's unchanged destination). Nothing is saved; the requests to a storage are whether a bucket destination takes writes (`bucketEmptying`) and the HEADs of `jobCustomerKeyObjects`; `field`: `name`, `mode`, `source`, `dest`, `transfers`, `retries`, `bwLimitMBps`, `maxDelete`, `filters.*`; `reason`: a `job*` code; `params`: the values its text shows. A local side is checked on disk: a source must be an existing folder (`jobSourceNotFound`, `jobPathNotDirectory`); a destination may not exist yet (the run creates it) but must not be a file or lie under one (`jobPathNotDirectory`); a path must be absolute for the platform (`jobPathNotAbsolute`) |
| `job.create` | `JobInput` | `Job`; validation errors: detail a `job*` code, `data.field` as in `job.validate`. Two bucket sides in the same bucket with nested prefixes (also through different connections to the same storage) → `jobOverlap`, field `dest`; `job.dryRun`/`job.run` refuse such jobs saved earlier, and jobs whose sides only the server can place (login folders, below) |
| `job.update` | `{id, ...JobInput}` | `Job`; clears the stored dry run when the job changes (anything but `name`); queued or running → `conflict` `jobActive`; a destination that refuses writes (`bucketEmptying`) does not stop saving while it stays the job's destination |
| `job.delete` | `{id}` | `{}`; queued or running → `conflict` `jobActive` |
| `job.dryRun` | `{id}` | `PlanSummary` (also stored in the job until the next run or change); `sourceEmpty`: a sync would delete and has nothing to copy or keep (unmounted disk?); `confirmReason`: the run needs `confirmDeletes`. Queued or running → `conflict` `jobActive`. The plan is of the job as it was when the dry run started: when it ends after the job or the settings of its connections changed, after a run of the job started, or after a dry run started later stored its plan, it is dropped and the call fails with `conflict` `jobDryRunStale` (the stored plan stays as it was); a job deleted meanwhile → `notFound`. If the latest preview fails, any previous deletion allowance is cleared |
| `job.run` | `{id, confirmDeletes?}` | `Job` (state `queued`); progress via `job.event`; already queued or running → `conflict` `jobActive`. A sync needs a dry run that has not expired (`plan.expiresAt`, 30 minutes after it) of the job and the settings of its connections as they are now (else `conflict` `jobNoDryRun` / `jobDryRunStale`). A plan with a `confirmReason` runs only with `confirmDeletes` equal to `plan.delete` (else `conflict` with that code as detail); both are checked again when a queued run starts. Nothing starts a run but `job.run`: there is no schedule or automatic run that could pass the confirmation for the user. A sync deletes at most `plan.delete` files (rclone `--max-delete`: deletions up to the cap happen, then the run fails with `run.detail` `jobMaxDeleteReached`) |
| `job.cancel` | `{id}` | `{}`; not running → `conflict` |

`JobInput` = `{name, mode: "sync"|"copy"|"move", source: Endpoint, dest: Endpoint, options: {transfers, bwLimitMBps, retries, checksum, maxDelete}, filters?: Filters}`;
`Filters` = `{include?: [pattern], exclude?: [pattern], minSizeBytes?, maxSizeBytes?, minAgeSeconds?, maxAgeSeconds?, deleteExcluded?}`
(0 / absent = no limit; patterns are trimmed and empty ones dropped; a job without filters has no `filters` key);
`maxDelete`: the delete threshold of a sync (0 = none; a sync from an empty source or deleting
most of the destination needs the confirmation anyway, see `confirmReason`). Options without any transfer setting
(only `maxDelete`, or none) get the defaults of `job.defaults` (4 transfers, 3 retries); a zero
`transfers` gets its default;
`Endpoint` = `{type: "local", path}` or `{type: "connection", connectionId, bucket?, prefix, prefixTyped?, keyId?}`
(one side must be a connection). A connection of a kind with buckets needs `bucket`
(`jobBucketRequired`); one without takes none (any given is dropped) and `prefix` is a path in it
(`..` → `jobPathOutside`). The kind normalizes `prefix`: a path is cleaned (no leading `/`,
`//` or `.`), an S3 key prefix is kept byte for byte (`reports\2026/` stays) and one rclone
would change is refused (`jobPrefixUnsupported`). `prefix` is an address: the prefix of a
listing (`object.list`) or of a saved `Job` names the same folder after it, so a path keeps
a `\` as a character of a name (`reports\2026/` is the folder a server listed so, not `2026`
in `reports`). `prefixTyped: true` (input only, a `Job` never has it) marks a `prefix` a
person typed, which the kind reads as text first: in a path `\` separates folders as `/`
does (`reports\2026` → `reports/2026/`); S3 has no other reading. A client sets it for the
text of a field the person edited and for nothing else. `prefix` comes back, unless empty,
with a trailing `/`. Nested sides in one bucket, or in one storage without buckets (also through
two connections with different roots, e.g. FTP roots `/data` and `/data/archive`), →
`jobOverlap`; paths are compared by elements (`a/b/` is not inside `a/bc/`). FTP and SFTP
sides that start in a login folder (empty `root`) are compared on saving only with sides
starting in the login folder of the same user; against any other side of the same server (a
root such as `/home/alice/archive`, another user's login folder) only the server knows where
they are, so the job is saved and `job.dryRun`/`job.run` compare the folders the server names
after login: nested ones → `jobOverlap` (field `dest`), and a server that cannot be reached
refuses them with its error (`network`, `auth`, …) instead of skipping the check. Users locked
into folders of their own (a chroot) that the server names alike (`/`) are taken as one
folder: such jobs between two users are refused too. A `type` other
than `local` or `connection` → `jobEndpointType`; the old `type: "s3"` of a `jobs.json` is
still read from the file (and saved as `connection`), not taken from clients. With a CA certificate on a side, rclone gets it after
the system's trusted certificates (its `--ca-cert` replaces them for both sides). Skipping TLS
verification on a side applies to that side's remote only.
`Job` = `JobInput + {id, run: {state, started?, finished?, stats, errors: [{path, message}], skipped: Skipped, message?, detail?, verify?}, plan?: PlanSummary, canRun?, runBlocked?}`;
`Skipped` = `{paths: [{path, reason}] (≤ 100), counts: {reason: n}, truncated?}`: the entries of
the source the run left out (in a plan: would leave out) without an error — a run that is `done`
may still not have copied them, so a client shows them; `reason`: `symlink` (symbolic links are
not followed: they could lead out of the chosen folder) or `special` (a socket, pipe or device);
`counts` covers them all, `truncated`: there are more than `paths` lists;
`canRun` (absent = `false`): `job.run` would start the job now, by the backend's clock; otherwise
`runBlocked` says why, as the detail `job.run` would refuse with: `jobActive`, `jobNoDryRun`,
`jobDryRunStale` (a plan with a `confirmReason` still needs `confirmDeletes`, see `job.run`). Both are
computed for every answer and `job.event`, never stored; when a dry run reaches its `expiresAt`
the backend sends a `job.event` with `canRun` false, so a client needs no clock of its own;
`run.verify` = `{keyId, written, checked, failed: [path] (≤ 5), failedCount}`;
`run.message` is English (logs); `run.detail`, when present, is a code to show instead: a `job*`
code, or a code of the table at the end of [Profiles](#profiles) that a side's kind sent when its
remote was made (an `untrusted` server: `identityUnknown`, `identityChanged`; a problem of its
settings); the params of such a code do not travel with it, and an error code of a storage's API
is never a detail (the message tells it);
run states: `idle`, `queued`, `running`, `done`, `failed`, `canceled`, `interrupted` (backend stopped mid-run).
`PlanSummary` = `{at, add, update, delete, same, deleteSource?, deleteDirs?, bytes, items: [{op: "add"|"update"|"delete"|"deleteSource"|"deleteDir", path, size}] (≤ 1000), truncated, errors, skipped: Skipped, deletesRecoverable, sourceEmpty?, overThreshold, confirmReason?, expiresAt, keyChecks?}`;
`deleteSource` counts source files removed by a move, including identical files; an identical file removed from the source has the item action `deleteSource`. A moved file written to the destination has an `add` or `update` item. `deleteDirs` counts directory removals on the source for move and the destination for sync. `delete` counts only destination files. Paths preserve embedded newlines. A move checks its plan again at execution. For matches based only on size or time it tries checksum comparison; if the remotes still cannot supply a matching content digest, the move transfers all selected source files before removing them. On a versioned destination this can create versions for identical data. These comparisons do not lock either side against independent writers.
`keyChecks` = `[{side: "source"|"dest", keyId?, checked, needKey, otherKey, examples: [key] (≤ 5)}]`:
one per bucket side whose provider offers `sseC`, also when the job names no key (a bucket keeps
what was written under a default key after the default is cleared);
`needKey` objects are encrypted while the side has no key, `otherKey` objects the side's key does not open;
`overThreshold`: a sync with `maxDelete` > 0 would delete more than `maxDelete` files;
`sourceEmpty`: a sync would delete and the source has no file to copy or keep (`add`, `update`
and `same` are 0). rclone compares files only, so a source of empty folders, or one none of whose
files the filters select, is empty too; an unmounted disk or share looks the same and cannot be
told apart;
`confirmReason` (absent = none): why `job.run` needs `confirmDeletes` equal to `delete`, the
first that applies of `jobSourceEmpty` (`sourceEmpty`, whatever `maxDelete`), `jobMostDeleted`
(at least 10 deletions and more than half of the destination's files: `delete` > `same` +
`update`, the files of the destination the sync compares, those its filters select; whatever
`maxDelete`) and `jobTooManyDeletes` (`overThreshold`); only syncs have one. A client shows the
code's text and asks for the number;
`expiresAt`: from then on `job.run` refuses the plan.
At most 3 jobs run at once; more wait as `queued`.

### Transfers

Single objects via the AWS SDK transfer manager (multipart above 16 MiB), or through the
connection's files for kinds without buckets (FTP, SFTP: one session per transfer; uploads keep the
modification time where the server can set it; a file is written under a hidden temporary name
next to it and replaces the old one only when complete, so a canceled or failed upload keeps the old
file and leaves nothing behind; in a folder that takes no new file an existing file is written in
place). A folder is uploaded or downloaded as one transfer per file (`transfer.downloadFolder`);
folder sync is rclone's job (Stage 3).

| method | params | result |
|---|---|---|
| `transfer.upload` | `{connectionId, bucket, prefix, localPath \| localPaths, onConflict?: "ask"\|"skip"\|"replace", keyId?}` — `localPath`: an absolute file or directory (not a root); `prefix`: the folder it goes into (`""` = the top; a missing trailing `/` is added). The backend names the objects: a file keeps its name (`<prefix><name>`), a directory its name and tree (`<prefix><name>/<relative path>`, `/` between elements on every platform). A `localPath` that is a symbolic link is followed (the user named it) and uploaded under the link's own name; symbolic links inside a directory are not followed (they could lead out of it, to unrelated data or in a loop) but skipped, as are special files (sockets, pipes, devices) and empty directories (no object or folder marker is made for them): nothing is skipped without being reported in `skipped`. Each file is sent only if it is still the file listed when the upload was asked for: when its transfer starts, a file that is no longer a regular file or is another file (replaced since, also by a new file renamed over it, or reached through a link put in its place or in place of a folder above it) fails the transfer with `conflict`, `data.detail: "localFileChanged"`, and nothing of it is sent; a file removed since fails it with `notFound`. A path with no file to upload (an empty directory, everything in it skipped, a special file) is refused: `validation`, `data.detail: "nothingToUpload"`, `data.field: "localPath"`, `data.params` the skipped counts by reason. An unreadable directory inside refuses its whole path (`internal`, nothing of it is queued); on a kind without buckets the result is a cleaned path (`..` → `invalidParams`). Objects are encrypted with `keyId`, else with the key of the bucket | `{items: [Transfer], conflicts: [key], conflictsTruncated?, skipped: [{localPath, reason}], skippedTruncated?, skippedCounts: {reason: n}}` — `conflicts` are existing keys (up to 100). `skipped`: the local entries not uploaded, sorted by path, up to 100 (`skippedTruncated`: there were more); `reason`: `symlink`, `special` or `emptyFolder`; `skippedCounts` counts them all. While a path waits for an answer about its conflicts (`ask`), its skipped entries are reported when it is sent again. `ask` (default): if any exist, nothing is queued; `skip`: only new keys are uploaded; `replace`: existing keys are overwritten. For ask and skip the provider must publish only if the key is still absent. A refused existence lookup or late conflict fails safely. When conditional publication is unavailable, ask queues nothing for that path and returns `requiresReplace: true` even if no key exists now. A batch flags these paths in `conflictPaths`. The user may explicitly authorize replace after reviewing that risk. Explicit replace can use write-only bucket credentials. A batch (`localPaths`, several files and directories, instead of `localPath`) uploads each path as a request of its own would and answers once: `{items, conflicts, conflictsTruncated?, conflictPaths: [localPath], errors: [{localPath, error}], skipped, skippedTruncated?, skippedCounts}` — `conflicts`: the existing keys (sorted, up to 100); `conflictPaths`: with `ask`, the paths not queued because some of their keys exist (the others are queued; what to ask the user about, then send again with `skip` or `replace`); `errors`: the paths refused, including paths with nothing to upload and paths that collide inside the batch: two paths of it that would be stored under the same key (`/a/report.pdf` and `/b/report.pdf`), or a file and a folder of the same name (key `up/x` and `up/x/…`), are each refused with `validation`, `data.detail: "uploadBatchCollision"`, `data.field: "localPaths"`, `data.params: {key, paths}` (the key, and all local paths of the batch that collide with this one, itself included, sorted), whatever `onConflict` is and before anything is uploaded; nothing of them is uploaded nor counted in `conflicts`, the other paths go on (two folders of the same name whose files do not collide are merged); `skipped`: of all paths queued or refused with `nothingToUpload` |
| `transfer.download` | `{connectionId, bucket, key, versionId?, folder, keyId?}` (key as in `object.head`; a key ending in `/`, or one whose last element this OS cannot store as a file name (on Windows: `\ : * ? " < > |`, control characters, a trailing dot or space, `CON`/`NUL`/`COM1`-style device names; everywhere: NUL) → `invalidParams`) | `Transfer` — `folder`: an existing absolute folder (else `notFound`). The file is named by the last element of the key; a name taken on disk or by another download of this backend that has not ended gets the smallest free number: `report.pdf` → `report (1).pdf`, `a.tar.gz` → `a (1).tar.gz`, `.bashrc` → `.bashrc (1)`. The name is chosen when the request is answered, so two downloads of one batch never collide; `localPath` of the `Transfer` is the file written. A file appearing there from elsewhere before the end is not replaced: the transfer fails with `conflict` |
| `transfer.downloadFolder` | `{connectionId, bucket, prefix, folder}` — `prefix`: the folder to download, ending in `/` (a prefix without it, or whose last element this OS cannot store as a folder name → `invalidParams`); `folder`: as in `transfer.download`. Only current versions; there is no `keyId`: each object is read as `transfer.download` would read it alone (the key remembered for it, else, if it needs one, the key of the bucket), the key held while it downloads | `{localPath, items: [Transfer], skipped: [{key, reason}], skippedTruncated?, skippedCounts: {reason: n}}` — the folder goes into a new folder in `folder`, named by the last element of `prefix` (taken on disk or by a download of this backend that has not ended → the smallest free number, as files: `photos (1)`), made when the request is answered: `localPath`. In it the subfolders are made at once, empty ones (folder markers) included, then one `Transfer` per object (`items`, in key order); each reads the object again (HEAD) when it starts and writes as `transfer.download` does. Objects that cannot be placed are left out and reported: `badKey` (an empty, `.` or `..` element), `badName` (an element this OS cannot store as a name, as in `transfer.download`), `fileFolderClash` (an object at the path of a folder of the download, `x` next to `x/…`: the folder is kept), `caseClash` (on macOS and Windows, a path that differs only in case from one earlier in key order); `skipped` sorted by key, up to 100 (`skippedTruncated`: there were more), `skippedCounts` counts them all. A folder with no object at all → `notFound`; one whose objects are all left out → `validation`, `data.detail: "nothingToDownload"`, `data.field: "prefix"`, `data.params` the counts by reason; in both cases nothing is made on disk. A listing that fails refuses the request (on kinds without buckets, a link to a folder inside → `conflict`) |
| `transfer.cancel` | `{id}` | `{}` |
| `transfer.list` | — | `{items: [Transfer]}` |
| `transfer.clearFinished` | — | `{items: [Transfer]}`: forgets the ended transfers and answers with the others, oldest first (a client shows this list instead of removing rows itself) |

`Transfer` = `{id, kind: "upload"|"download", connectionId, bucket, key, localPath, state: "queued"|"running"|"done"|"failed"|"canceled", bytes, total, error?, started, finished?, waitingUntil?, active, ended}` — `key`: the object written or read; `waitingUntil`: while the storage asked the transfer to wait (a rate limit), until when (RFC 3339, by the backend's clock): a client shows that it waits and until when, not that it hangs; gone when the wait is over; `localPath`: the file read or written (for a download the name the backend chose); `active`: it may still change (queued or running); `ended`: it changes no more (done, failed or canceled; `finished` is when). A client counts, shows progress and clears by `active` / `ended`, not by the state ids, which it only names.
Transfer ids are unique within one run of the backend: a restarted backend lists none of the
transfers before it and starts its ids again. The Qt GUI keeps such rows as lost (never matched
by a new id); one that was still active is shown as interrupted, with the client-side error kind
`backendCrashed`.
Upload progress counts bytes sent over the wire; cancelled multipart uploads are aborted;
partial downloads (`*.octopart`) are removed.

### Copying and moving objects

Server-side copies within one connection (`serverCopy` feature): objects are not downloaded, and
any bucket of the connection can be the destination (other regions included). A copy keeps the
content, metadata, content headers, tags and storage class; objects over 5 GiB are copied in
parts. Each multipart copy uses the source version or a provider-supported ETag condition on every part.
With `ask` and `skip`, a copy is published only while the destination is absent: by CopyObject
with the provider's condition, else by a multipart copy completed with `If-None-Match`; an empty
object (such as a folder marker, which MinIO cannot upload in parts) is written anew by a
conditional PutObject with the source's metadata, content headers, tags, storage class and the
destination's encryption, once the source is seen unchanged after its tags were read. A provider
with none of these refuses the item (`notImplemented`).
A move on a file storage uses rename. A bucket move requires conditional removal of the confirmed
source. The backend retains the source and reports an error if the provider cannot safely perform
the move, the source is versioned, or the source content changed during the operation.

Copies into another connection (`destConnectionId` other than `connectionId`) pass through this
computer: each object is downloaded into a temporary file (a folder of the backend under the
system's temporary folder, removed when the backend exits) and uploaded from it; both
connections need the `transfers` feature, neither `serverCopy`. The source is read by HEAD before
and after the download, and an object that changed in between is not written (`conflict`,
`copySourceChanged`); a full temporary folder fails the object with `copyTempNoSpace`. `ask` and
`skip` publish as an upload does (`If-None-Match`, an exclusive write on a file storage); a
provider that cannot for the object's size refuses the item (`notImplemented`). Folders of a
file storage are made in the destination first (S3: folder markers); a folder marker of a bucket
is made with `object.createFolder`'s semantics. Content type and modification time are kept;
metadata, tags and storage class are those of a new upload. A key of a bucket copied into a
file storage must be a path as it stands (no empty, `.` or `..` element), else the object fails
with `copyKeyNotPath`. A move removes each source after its copy, by what the HEAD showed: S3
as within a connection (conditional delete, no versioning), a file storage by setting the file
aside under a hidden name, comparing size and modification time there and deleting it (a file
that changed is put back, or kept under the hidden name when a new file took its place, and
reported); emptied source folders are removed at the end. The source's `move` feature applies.
Customer keys: the source is read as within its connection, the copy is written with the
destination bucket's key or without one, never with a key of the source's connection.

| method | params | result |
|---|---|---|
| `copy.check` | `CopyInput` | `{field?, reason?, params?}`: the first problem `copy.start` would refuse before it lists the selection (a `copy*` code, see [Profiles](#profiles), or `bucketEmptying` with `field` `destBucket`), so it can run while the user picks the destination. Into a bucket it asks whether the destination takes writes (`bucketEmptying`, at most one request a minute per bucket; `bucketEmptyingUnchecked` and the like are the call's error); for a move from a bucket whether the provider and the source bucket let a move remove its sources (`copyMoveUnsupported`, `copyMoveVersioned`) costs one request (the bucket's versioning); a refusal to read it is the call's error (e.g. `accessDenied`), as `copy.start` would fail. A storage without buckets is not opened; into another connection the destination's connection is opened only for a bucket, the source's only for a move from a bucket. Malformed input (a key outside `prefix`, an unknown `mode`) → `invalidParams` |
| `copy.start` | `CopyInput + {onConflict?: "ask"\|"skip"\|"replace"}` | `{copy?: Copy, conflicts: [key], conflictsTruncated?, requiresReplace?}` — the selection is listed first (cancel with `$/cancelRequest`); `conflicts`: destination keys that exist (up to 100; existing folder markers do not count, they are merged into and left as they are). `ask` (default): if any exist, nothing is started and `copy` is absent; `skip`: only new keys are copied; `replace`: existing ones are overwritten (in a versioned bucket they get a new version). When `requiresReplace` is true there is no running copy. The server could not establish that the destination is absent, or the provider cannot guarantee exclusive publication. The client can ask for explicit replacement or cancel. Otherwise `copy` is the started copy; its progress follows as `copy` notifications |
| `copy.cancel` | `{id}` | `{}`; stops pending work. A stopped move can leave a confirmed copy at the destination and retain its source (`kept`). Not running → `conflict` |
| `copy.list` | — | `{items: [Copy]}`: running copies and the last 50 finished ones, oldest first |

`CopyInput` = `{connectionId, bucket, prefix, keys?, prefixes?, destConnectionId?, destBucket,
destPrefix, destTyped?, mode: "copy"|"move"}`. `destTyped`: the user typed `destPrefix` rather
than picked it from a listing (navigation, paste, drop); such a folder is refused when its spelling
would be a guess (`copyDestLeadingSlash`, `copyDestEmptyElement`, `copyDestDotElement`), on every
kind of storage. A picked folder is taken as it is: on S3 a listed key prefix starting with `/`
is a real folder and can be copied into. `destConnectionId`: the connection of the destination
(default `connectionId`); `destBucket` is then one of its buckets, empty where it has none. `prefix` is the folder the selection is in (`""` for the bucket root); `keys` and
`prefixes` (folders, ending in `/`, copied with everything under them) are under it. An object
keeps its path relative to `prefix`: from `prefix` `a/`, the key `a/x` and the folder `a/f/` go to
`<destPrefix>x` and `<destPrefix>f/…`. A nonempty `destPrefix` gets a trailing slash. A leading slash in a bucket key is preserved. File storage paths are relative to the selected root.

`Copy` = `{id, connectionId, bucket, prefix, destConnectionId?, destBucket, destPrefix, mode, state:
"running"|"done"|"failed"|"canceled", total, copied, bytes, skipped, deleted, kept, failed, errors:
[{key, kind, detail?, message}], errorsTruncated?, message?, started, finished?, waitingUntil?}` — `destConnectionId`:
only for a copy into another connection; `waitingUntil`:
as for a `Transfer`; `total`:
objects to copy (skipped ones not counted); `bytes`: the size of those copied; `deleted`: sources
a move removed; `kept`: objects a move copied but did not remove the source of because it was
stopped (`copy.cancel`) in between — they are now in both places, counted in `copied` and not in
`failed` (a removal already under way when the move is stopped is finished and counts in
`deleted` or `failed`); `failed`: objects with an error, the first 100 errors in
`errors`. A copy whose objects fail is still `done`; `failed` with `message` is for the copy as a
whole. Up to 3 copies run at once, 4 objects at a time each.

Encryption keys (SSE-C): a source is read with the key remembered for it, else with the key
of its bucket; it is not examined first, so a plain object of a bucket with a key is
tried with the key and then without. The copy is a new object of the destination bucket: it is
encrypted with that bucket's key, else with the key the source was read with (and
the destination remembers its actual key). An object that
needs a key there is none for fails with `keyRequired`.

A native S3 move needs both a supported conditional delete (the `move` feature; otherwise
`copyMoveUnsupported`) and permission to check bucket versioning. From a bucket that has or had
versioning, even the same ETag can belong to a new version, so the backend refuses the move
before anything is copied (`copyMoveVersioned`) rather than leave a delete marker. A lock or
legal hold also prevents the move of that object.

### Debug methods (`octod -debug-api` or `OCTOD_DEBUG_API=1`, tests only)

- The test kind `testdir` and its providers `testdir`, `testpaths`, `testtrust` and `testsignin` are offered (see [Providers and connections](#providers-and-connections)).
- `debug.sleep {"ms": N}` → `{"sleptMs": N}`; honours cancellation.
- `debug.panic` → internal error (the server survives).
- `debug.keyringDump` → all entries of the in-memory keyring (`OCTOD_KEYRING=memory`).
- `debug.jobPid {"id"}` → `{"pid"}` of a running job's rclone.
- `debug.setUnlockResult {"result": "allow"|"deny"|"unavailable"|"noDialog"}` → `{}`: how the
  stand-in of polkit answers the application lock (`allow` until set); answered while locked.
- `debug.revokeSignIns` → `{}`: the fake authorization server of `testsignin` forgets every token
  it issued (the next request of such a connection is `signInExpired`);
  `debug.signInRefreshes` → `{"count"}`: the refreshes it answered. Both are methods of the
  `testdir` kind.
- `OCTOD_KEYRING=file:<path>` keeps test secrets across backend restarts.
- Environment knobs: `OCTOD_DEBUG_PROGRESS_MS` (progress interval), `OCTOD_DEBUG_TRANSFER_BPS` (rate limit),
  `OCTOD_DEBUG_COPY_LIMIT` (multipart copy threshold of `object.promoteVersion` and `copy.start`),
  `OCTOD_DEBUG_COPY_DELAY_MS` (wait before each object `copy.start` copies),
  `OCTOD_DEBUG_TOKEN_TTL_MS` (lifetime of the access tokens of the fake authorization server),
  `OCTOD_DEBUG_TOKEN_DELAY_MS` (how long it holds every refresh back), `OCTOD_DEBUG_THROTTLE=n`
  (every n-th call of the files of `testpaths`, `testtrust` and `testsignin` is answered as a rate
  limit: wait 2 seconds, shown as `waitingUntil`).
