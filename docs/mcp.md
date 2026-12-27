# MCP server for LLM agents

`octod mcp` is an MCP server (stdio) over the Octobucket backend: an agent such as Claude Code can
list connections and buckets, work with objects, give access keys access to a bucket, transfer files
and run sync jobs.

## Setup

The path of `octod` depends on the installation (`build/bin/octod` in a development build):

```sh
# Flatpak
claude mcp add --scope user octobucket -- \
    flatpak run --command=/app/libexec/octobucket/octod io.github.kazmikro.octobucket mcp
# installed from source
claude mcp add --scope user octobucket -- /usr/libexec/octobucket/octod mcp
```

`--scope user` adds the server for all projects; without it, only for the current folder.

Any other MCP client starts the same command. Connections and encryption keys are added in the
application, not by the agent: secrets must not pass through a model.

## With and without the application

Only one backend can hold the config directory ([rpc.md](rpc.md#one-backend-per-config-directory)):

- **The application is open**: the agent works through its backend
  ([agent socket](rpc.md#agent-socket)). Its transfers and jobs show in the application and go on when
  the agent leaves, and buckets it creates or deletes show in the sidebar. While the application is locked, the agent is refused too.
- **It is closed**: `octod mcp` starts a backend of its own and ends it after 15 seconds without
  calls or running operations. An application opened meanwhile takes over at once, and the agent goes
  on through it; only while the agent's transfer, copy or job runs does the application ask to wait.
  What had finished before is then no longer in the lists.
  When the agent's session ends, what still runs is canceled. Further agent sessions share this
  backend, so what they run ends with it too; their next call starts another.
- **macOS**: only with the application closed.

An application of an older version, without the socket, has to be updated or closed.

## Tools

| | tools | asks the user |
|---|---|---|
| Overview | `list_connections`, `get_capabilities`, `list_buckets`, `bucket_info` | – |
| Objects | `list_objects`, `object_info`, `count_objects`, `list_versions`, `list_deleted`, `create_folder`, `restore_objects` | – |
| | `delete_objects`, `delete_version` | always |
| Access | `list_bucket_access`, `get_bucket_policy` | – |
| | `grant_bucket_access`, `revoke_bucket_access`, `set_bucket_policy` | always |
| Buckets | `create_bucket` | – |
| | `delete_bucket`, `set_versioning`, `set_lifecycle` | always |
| Transfers | `download`, `list_operations`, `cancel_operation` | – |
| | `upload`, `copy_objects` | to replace or move |
| Sync | `list_jobs`, `create_job`, `preview_job` | – |
| | `run_job` (needs a fresh `preview_job`) | always |

Not offered: connections, encryption keys, Object Lock and retention.

### Access

`grant_bucket_access` gives an existing access key `read` or `readWrite` access to one bucket by a
statement in its policy. It needs the `keyGrants` feature, today Hetzner only. Elsewhere
`set_bucket_policy` takes a whole policy, where the provider has policies; R2 manages access with API
tokens, outside this application. A change of access may take the provider some seconds to apply
(seen on Hetzner: a revoked key still read for a moment). No tool creates users or keys.

## Confirmation

The server asks the person through the client (MCP elicitation) and shows what will change: names,
counts, the statements a policy gains and loses, its risks. Deleting a bucket with its content, or a
policy that may lock its owner out, needs the bucket's name typed.

- No tool has a parameter that confirms: a model cannot answer for the user.
- An answer counts once, for that call and the state it showed. If the state changed meanwhile, the
  user is asked again.
- Claude Code shows the first three lines of a question, each cut at the width of the terminal, and
  how many more there are. What decides (what, how much, the risks, who gets access) comes first; the
  whole arguments of the call, a policy's text too, are in its transcript (ctrl+o).
- A client that cannot ask, a refusal, a closed dialog: nothing is changed. `claude -p` has nobody to
  ask, so these tools refuse there.
- An `Elicitation` hook in Claude Code can answer in the user's place. Whoever sets one up gives this
  protection away.

Uploads read any file the user may read, and downloads write into any folder the user may write to
(under a free name, never over a file), without a question. Leave these two tools out of the
client's allowed list to be asked by the client.
