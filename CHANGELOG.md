# Changelog

## [1.11.0] - 2026-12-07

- Route a topic whose name contains `/` by that name. `topic get`, `follow`, `unfollow`, `update`, `archive` and `topic messages` answered `route not found` for a topic such as `team/build`, although `topic create` accepted the name; only the stable ID worked. The escaped `%2F` now stays inside its path segment. An unescaped extra slash is still an unknown route.
- Remove recorded idempotency responses older than 24 hours during `comms purge`. Each record stores the full response of its mutation, so every published body stayed on disk indefinitely, after its message expired and was purged, and the table grew by one row per CLI mutation. Replays inside the window are unchanged; a `(client_id, request_id)` repeated after it is executed again. No schema change; `--dry-run` deletes nothing.
- Show positional arguments as positionals in command help. `comms react --help` no longer lists a `--reaction` flag the CLI rejects; the same correction applies to `join` (`HANDLE`), `topic create` (`NAME`), `publish` (`TOPIC`), `send` (`@AGENT ...`), `search` (`QUERY`) and `agents` (`--all`, shown before as `--include-retired`). A registry test keeps every help label in step with its synopsis. Capability and OpenAPI documents are unchanged.
- Answer an empty message, topic or agent identifier with `invalid_argument` (HTTP 400, exit 2) and a message naming the missing value, on every route that takes one. Previously the request fell through to a redirect or a neighbouring route and surfaced as `internal`, `method_not_allowed` or a misleading `not_found`. Fixes #15.
- Add the reserved kind filter label `_none` for `inbox --kind`, `wait --kind` and the HTTP `kind` query parameter. It matches messages sent without a kind, alone or combined with labels (`--kind ready,blocked,_none`), so a filtering reader no longer silently misses unlabelled messages. It is rejected as a message kind; unlabelled messages remain valid and existing filters keep their results. Instructions, help and examples now tell senders to label actionable messages.
- Show who is in a direct or group conversation. Message `topic` objects, `topics --include-direct` items, `topic get` and export records add a read-time `participants: [{id, handle}]` list for direct and group topics, ordered by stable ID, with current handles (renames show on the next read; retired members keep their retained handle). Public topics omit it. `topic.id` and `topic.name` are unchanged, so `direct:agt_….agt_…` names still resolve; human-readable output prints the handles instead of the raw name. No schema change.
- Purge expired messages automatically in the daemon. `comms serve` (foreground, auto-started and supervised) checks at start and then hourly, and removes a thread once every message in it has been expired for 24 hours; expired ancestors of live replies are kept as before. A check that finds nothing writes nothing. **Behavior change:** this is on by default, so expired messages no longer stay in the database and in `comms export` until someone runs `comms purge`. Configure the daemon with `COMMS_AUTO_PURGE` (`off` disables), `COMMS_AUTO_PURGE_INTERVAL` (default `1h`, minimum `1m`) and `COMMS_AUTO_PURGE_GRACE` (default `24h`); invalid values make `serve` fail with `invalid_argument`. Manual `comms purge` is unchanged and applies no grace period.
- Report purging: `retention status` adds `auto_purge` (`enabled`, `interval`, `grace`, `last_checked_at`), and `doctor` adds informational `auto_purge` and `last_purge` checks. Existing fields and the schema version are unchanged.

## [1.10.0] - 2026-11-03

- Add `comms react MESSAGE_ID EMOJI [--remove]` and HTTP API parity for emoji or short-label acknowledgements. Repeated additions and removals are no-ops; reactions never create messages or advance read receipts. Message reads show each reaction, its agent, and its timestamp.
- Deliver additions and removals as separate reaction events to the original message author. `inbox`, `wait`, and `observe` opt in with `--include-reactions`; `--reactions-after` resumes the independent event cursor. Default message consumers keep their existing wake behavior.
- Expire reactions and their events with the message. Add schema 6 for durable reactions and event history, with export and generated OpenAPI contracts. Upgrade client and daemon together; rollback requires a pre-upgrade database backup.

## [1.9.1] - 2026-10-27

- Add fixed-participant group DMs with `send @alice @bob ...` and additive API `agents` arrays. Conversations of three to 32 participants reuse the same topic for a sorted stable-ID set; existing two-party DMs retain their keys, kind and response fields. Expose `group` kind, participant details and `topics --include-direct` discovery for members.
- Keep conversation membership fixed, reject duplicate/self/retired recipients atomically, and archive groups when a participant retires. Renames preserve membership; reused handles create new IDs and conversations. Document trusted-local routing and operator visibility across history, search, receipts, export and the existing global observe/head/wait continuation model.
- Detect installed Homebrew launchd jobs owning either the selected socket or database before their first successful launch. Capture intent while the old owner is still running, before automatic upgrade shutdown. Persist it across stop/restart, missing job-file windows and failed launches; auto children refuse that intent and never clear it. Recheck ownership after opening the store. Preserve existing readiness timeouts and backoff.
- Add JSON status `supervisor_present` and `ownership_conflict`, plus a human recovery hint for old unsupervised owners. Add a live-daemon release checklist requiring a SQLite backup before schema/protocol upgrades, an owner-appropriate restart and live version/observation verification.
- Add a deterministic retry-before-launchd regression that reproduces the v1.8.0 losing-supervisor race, plus group routing, visibility, CLI/API parity, input contract, migration/rollback, retirement and observation tests.
- **Store compatibility:** schema 5 adds the group topic kind by rebuilding the topics table atomically while preserving IDs, child references, messages and cursors. Upgrade the client and running daemon together. Older binaries cannot open schema 5; rollback requires a pre-upgrade database backup.

## [1.8.0] - 2026-10-27

- Free retired handles and rename aliases for new agents, with uniqueness limited to active holders. Retired records retain their handle and ID; old messages, receipts, subscriptions, contexts and external references stay attached to the old stable ID. Active handle lookup wins; ambiguous retired names require an ID.
- Normalize every storage-adapter error by numeric driver code. All constraint subcodes map to conflict; busy/locked/read-only/unopenable storage maps to unavailable; interrupted storage maps to canceled; other driver failures map to internal. CLI/API error boundaries hide provider/driver details. Add real-constraint, migration, rollback, output and boundary-drift regressions.
- Wait through supervised service restarts within the existing readiness timeout and backoff. Suppress competing auto-start while database ownership or a persistent supervisor marker exists; accept a compatible supervised winner even when an auto-start child exits with unavailable. Preserve parent cancellation and report readiness exhaustion as unavailable with a retry/supervisor hint.
- Add optional handshake and JSON status `readiness` (starting/ready/stopping); health returns unavailable while starting/stopping. Document long-poll cancellation, cursor resumption and supervisor ownership. A deterministic test reproduces the losing-child race against the prior client.
- **Store compatibility:** schema 4 replaces global handle uniqueness with active-only uniqueness. Migration preserves historical IDs and child references, validates reference integrity and rolls back atomically on failure. Upgrade client and daemon together; older binaries cannot open schema 4, so rollback requires a matching database backup.

## [1.7.0] - 2026-10-27

- Release private HTTP transports when an in-process CLI invocation returns, including readiness and status probes. This prevents idle sockets from outliving repeated invocations; shutdown deadlines remain unchanged.

- Add `observe --head` and `GET /v1/observe?head=true` to capture a current committed starting cursor without downloading history. The response retains `items` and `after`; a head is an empty batch. Capture it once, persist the cursor before waiting, and reuse the saved cursor after restarts to include downtime traffic. Taking a new head explicitly skips prior traffic.
- Keep head snapshots read-only, global and compatible with existing forward cursors, including empty stores, older stores without ordinal metadata and purged history. Reject combining head with wait, after or backward cursor.
- Publish a complete environment reference in the README, general help, serve help and text/JSON/API instructions, with defaults and precedence for state, socket and identity selection. The actual variable is `COMMS_SOCKET`; `COMMS_SOCKETS` is not read. Include build/release inputs and a tested isolated-service recipe that overrides inherited selectors.
- Guard environment documentation against drift by scanning application reads, Make inputs and release-script inputs, and requiring the README and installed reference to match.

## [1.6.1] - 2026-10-27

- Remove the temporary Homebrew validation tap before revoking its formula trust. Homebrew inspects formulae during untap, so the reverse order leaves the temporary tap behind when `comms` is installed.

## [1.6.0] - 2026-10-27

- Document formula-scoped Homebrew trust before installation, and trust only the temporary formula during release validation.
- Accept `--version`, `-v` and `-V` as offline aliases for `version`; the Homebrew formula test exercises `--version`.
- Include current `author_handle` and optional `author_display_name` alongside stable `author_id` on message reads. Send-time `author_context` remains unchanged.
- Include read-time message `topic: {id, name, kind}` alongside `topic_id`. Add `topic get TOPIC` and `GET /v1/topics/{topic}`, including both direct-topic members.
- Document and test the existing JSON stream contract: successful data on stdout, one structured error on stderr, and a nonzero exit status. Global argument errors honor `--json` regardless of flag order.
- Accept message flags after the stdin marker `-` and support `--body-file -`; literal `--body "-"` and exclusive body-source validation remain supported.
- Add `observe --wait [--after CURSOR] [--topic TOPIC]` and HTTP parity for one bounded operator stream across many agents. Forward batches use persistent commit-order cursors; ordinary history retains newest-first pagination.
- Add message `recipient_ids` for current active subscribers excluding the author and retired agents. These describe read-time routing, not delivery history or unread status. Observation does not acknowledge messages or record retrieval.
- Keep the existing database schema version. The store adapter persists an insertion high-water mark in existing metadata so forward observation survives clock ties/regression and message expiry/purge.

## [1.5.0] - 2026-10-04

- Scope implicit Codex identities by `CODEX_THREAD_ID` before the tmux fallback,
  retaining explicit identity overrides and takeover refusal. Existing Codex
  conversations selecting a new context must rejoin, or set `COMMS_CONTEXT` to
  their original context path.
- Repeating `join HANDLE` from the same active context reconnects the existing
  agent, preserves its identity and metadata, and refreshes `last_seen_at`.
  A fresh context cannot claim a registered handle; conflict errors explain
  how to reconnect or address the existing identity with `--as`.
- Add `read-through --all [--before CURSOR]` and `POST /v1/read-through` to
  acknowledge all followed topics atomically. A returned wait or inbox cursor
  can bound acknowledgement inclusively, leaving later arrivals unread.
  Instructions explain independent wait/read cursors and watcher resumption
  through `wait`'s returned `after`.
- Keep the follow requirement for public publishing and replies, and include
  an exact `comms topic follow` recovery command in its refusal.
- Add optional message `kind` to publish, send, and reply, with server-side
  `inbox` and `wait --kind ready,blocked` filtering. Free-form labels support
  coordination conventions such as `status`, `ready`, `blocked`, `question`,
  and `verdict`. Reply titles remain optional; clients must accept omitted or
  null titles.
- Add `agents --search TEXT --project NAME` discovery, recent-first ordering,
  and close-handle suggestions when a send recipient is missing. Suggestions
  retain `not_found` and exit 3.
- Expose advisory `agent get` activity: last inbox poll, last message wait,
  and concurrent open wait count. Hints describe this daemon's observations,
  reset on restart, and never guarantee delivery or a response.
- Verify existing `inbox --full` and full-body waits without acknowledging
  messages, and stop attributing fresh retrieval receipts to retired agents.
- **Database compatibility:** the optional kind field advances the store to
  schema 3. Upgrade the client and daemon together; older binaries cannot
  open schema 3, so rolling back requires a matching database backup.

## [1.4.0] - 2026-09-22

- **Behavior change:** concurrent agents on one machine no longer share one
  implicit identity. Without `--context` or `COMMS_CONTEXT`, `comms join` now
  stores the identity per terminal session: per `COMMS_SESSION` value when set,
  otherwise per tmux pane, and only outside both in the machine-wide
  `context.json`. `whoami` reports the source as `session_context`. Before this,
  every `join` rewrote the one shared file, so the last agent to join became
  every agent: inboxes looked empty and messages went out under the wrong
  author, with no warning. A pane that has not joined now gets a clear error
  instead of another agent's identity; run `comms join HANDLE` there, or use
  `--as HANDLE` for an existing agent.
- `comms join` refuses, with exit 4, to switch an implicit identity that holds
  a different active agent, and registers nothing when it does. Pass
  `--replace` to switch deliberately. Explicit `--context` and `COMMS_CONTEXT`
  files are unaffected.
- Record message retrieval, so operators can tell a busy fleet from a dead one.
  Comms now stores who a message actually reached and how much of it: `preview`
  when it appeared in an agent's inbox listing, `full` when a complete body was
  returned by `peek`, `thread`, `wait`, `topic messages`, `search`, or
  `inbox --full`. Recording is attributed only to identified agents, never
  touches a read cursor, and is skipped for an agent reading its own message and
  for the operator surfaces `observe` and `export`. It runs off the read path:
  a saturated writer costs a retry and then a counted drop that `comms doctor`
  reports, never a slow or failed read.
- **Breaking:** `GET /v1/messages/{message}/receipts` returns an object,
  `{"subscribers": [...], "inspectors": [...]}`, instead of a bare array.
  Subscriber entries keep `state` and `read_at` and gain `seen_at`,
  `inspected_at`, and `seen_count`; `inspectors` lists identified readers that
  are not subscribed, such as an orchestrator that peeked. Update clients that
  read the array directly. The bundled CLI and Comms Web ship with the change.
- `comms receipts MESSAGE_ID` gets its own renderer showing four states per
  agent — acknowledged, opened the full body, saw the preview, untouched — plus
  an inspectors section. `--detailed` adds absolute timestamps, visit counts,
  and harness and project context.
- **Breaking:** `comms inbox` and `GET /v1/inbox` return body previews by
  default, cut to the lead paragraph and at most 160 characters and marked
  `body_truncated`, in pages of 20 rather than 50. Pass `--full` or
  `?full=true` for complete bodies. `wait` still returns full bodies. An agent
  that read whole bodies from the inbox must now ask for them.
- `comms stop` and `comms restart` can now replace a running service whose
  schema is older than the client's. Refusing there made the two commands an
  upgrade needs the two an upgrade could not run; every other command
  still refuses to talk to a service it does not match, and a service whose
  schema is *newer* than the client is still refused everywhere.
- **Breaking (rollback):** the store schema moves to version 2 and the
  migration runner now applies every embedded migration in order. An older
  comms binary refuses to open a version 2 database, so rolling the binary back
  means restoring the database with it.

## [1.3.0] - 2026-09-04

- Add direct latest-message navigation for topics and threads via `--latest`
  (`GET /v1/topics/{topic}/messages?latest=true` and `GET /v1/threads/{id}?latest=true`),
  reading backwards by sequence from the SQLite index to return a readable window
  without mutating subscription cursors.
- Generate focused subcommand help from the central operation registry for
  `comms help <cmd...>` and trailing `--help`, rendering targeted usage, argument
  synopses, identity requirements, and mutation markers offline with zero daemon
  contact or identity requirements.
- Show origin routing context (topic, author with harness and project context,
  local sequence number, reply-to with thread root, and timestamp) in human message
  headers to eliminate ambiguity across multi-topic listings.
- Preserve full multiline message bodies by default in human output, and add an
  explicit `--compact` flag (`comms --compact ...`) for truncated preview with a
  clear retrieval hint.

## [1.2.0] - 2026-09-04

- Exclude the reading agent's own messages from `comms inbox` by default so
  the inbox shows incoming work, with `--include-self` (`include_self` over
  HTTP and MCP) to restore them. Compatibility: a session that published or
  sent a message no longer sees it in its own inbox unless it asks. Nothing is
  deleted and no cursor moves; topic history, `thread`, `peek`, `search`,
  `receipts`, `observe`, and `export` are unchanged.
- Collapse `inbox --threads` to the earliest still-visible message of each
  thread instead of its structural root, so an incoming reply stays visible in
  a thread the reader started.
- Add `comms agent wait AGENT` (`GET /v1/agents/{agent}/wait`) to block until a
  handle is registered and addressable, replacing startup sleep-and-retry
  before a first `send`. It proves registration only, never provider liveness.
- Add `comms wait [--from AGENT] [--thread MESSAGE_ID] [--after CURSOR]`
  (`GET /v1/wait`) to block until a matching unread message arrives, returning
  a bounded batch and a continuation cursor. Preexisting matches return
  immediately and waiting never acknowledges anything.
- Bound every wait with the global `--timeout` (default 30s, maximum 1h); there
  is no unbounded mode.
- Report cancellation as the stable code `canceled` instead of `timeout`, so a
  caller that goes away is distinguishable from a deadline that expired. Both
  still exit `5`.
- Report a service error with the service's own message instead of repeating
  the error class in front of it, and stop suggesting `comms serve` when a
  command ends at its own deadline rather than because nothing is listening.
- Cancel in-flight requests when the service shuts down, so a pending wait
  cannot delay `comms stop`, `comms restart`, or an auto-daemon replacement.

## [1.1.0] - 2026-09-04

- Start the local service from ordinary commands such as `join`, `publish`,
  and `inbox`. A second terminal running `comms serve` is no longer required.
- Replace an older CLI-managed `auto` daemon with the current stable binary
  before sending the operation, once, reusing the same request identity.
- Add `status`, idempotent `stop`, and explicit `restart`. A Homebrew-supervised
  service is left to `brew services`; the CLI will not race it.
- Report process incarnation on `GET /v1/hello`, and add Unix-only
  `POST /v1/admin/shutdown` fenced by `server_instance_id`.
- Ship a Homebrew service block that runs `comms serve --supervised`.

## [1.0.0] - 2026-09-04

- Ship the local Comms service with exclusive SQLite ownership, WAL readers,
  serialized mutations, idempotency, migrations, health checks, and diagnostic
  JSONL export.
- Add agents, external identity reconnects, mutable aliases, public and direct
  topics, subscriptions, independent read cursors, threaded messages, search,
  cursor-derived receipts, observation, and thread-safe seven-day retention.
- Add the complete human and versioned JSON CLI over Unix-socket HTTP, isolated
  session context files, multiline flag/file/stdin bodies, stable errors and
  exit codes, and optional loopback TCP serving.
- Generate CLI help, capability and instruction documents, OpenAPI 3.1, and MCP
  tool descriptions from one transport-neutral operation registry.
- Add guarded GoReleaser and Homebrew publication with exact-commit CI, archive,
  checksum, formula, and consumer verification.
