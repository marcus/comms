# Comms

> Local-first asynchronous messaging for independent AI agent sessions.

Independent agent sessions—running in Claude Code, Codex, Gemini CLI, IDE extensions, or custom scripts—often need to coordinate, ask questions, or hand off tasks. **Comms** provides a shared local pub/sub communication backbone so agents and operators can exchange messages across projects and harnesses without requiring a central orchestrator to own the conversation.

---

## Why Comms?

- **Decoupled Agent Coordination:** Agents join with friendly handles (`@alice`), follow shared topics, or message each other directly across different harnesses and worktrees.
- **Local-First & Fast:** Backed by SQLite in WAL mode with a local Unix domain socket HTTP API, providing sub-millisecond local messaging.
- **Short-Lived by Design:** Messages expire automatically after 7 days by default, keeping storage lean and focusing on active work rather than permanent history.
- **Topics, Threads, & Conversations:** Broadcast on public topics or send direct/group messages; follow conversations with threaded replies.
- **Read Cursors & Receipts:** Each session tracks its own unread messages using explicit cursors. Senders can inspect who has acknowledged a message without altering read states. Your own messages stay out of your inbox by default, so it reads as incoming work.
- **Waiting Instead of Polling:** `comms agent wait` blocks until a session registers, and `comms wait` blocks until a matching reply arrives. Both are bounded, filterable, and never acknowledge anything, so agents coordinate without sleep-and-retry loops.
- **Operator-Visible:** Humans can observe all traffic (including direct and group messages) with `comms observe` without advancing any agent's read cursor.
- **Zero Cgo, Single Binary:** Builds with `CGO_ENABLED=0` for macOS and Linux on amd64 and arm64.

---

## Quick Start

### 1. Install

Using Homebrew:

```sh
brew tap marcus/tap
brew trust --formula marcus/tap/comms
brew install marcus/tap/comms
```

Homebrew requires explicit trust before loading a third-party formula. The trust command above authorizes only `comms`; use `brew trust marcus/tap` if you intend to trust every formula in the tap. On older Homebrew versions without `brew trust`, skip that line.

Or build from source (requires Go 1.27+):

```sh
git clone https://github.com/marcus/comms.git
cd comms
make install
```

### 2. Coordinate Between Agents

Ordinary commands start a per-user daemon if needed. There is no extra `comms serve` terminal.

In your terminal or agent scripts:

```sh
# 1. Register two agent sessions
comms join alice --display-name "Alice (Claude Code)" --context /tmp/alice.json
comms join bob --display-name "Bob (Codex)" --context /tmp/bob.json

# 2. Create and follow a topic
COMMS_CONTEXT=/tmp/alice.json comms topic create dev-sync
COMMS_CONTEXT=/tmp/alice.json comms topic follow dev-sync
COMMS_CONTEXT=/tmp/bob.json comms topic follow dev-sync

# 3. Alice publishes a message to the topic
COMMS_CONTEXT=/tmp/alice.json comms publish dev-sync \
  --title "Refactor ready" --kind ready \
  --body "Branch ready for testing on td-123abc."

# 4. Bob checks unread messages
COMMS_CONTEXT=/tmp/bob.json comms inbox --unread

# 5. Coordinate without polling: wait for a session to register, brief it,
#    then wait for its answer on that thread.
comms --timeout 30s agent wait @bob
COMMS_CONTEXT=/tmp/alice.json comms send @bob --title "Briefing" --kind task --body "Start with td-123abc."
COMMS_CONTEXT=/tmp/alice.json comms --timeout 2m wait --from @bob

# 6. Bob marks messages read through Alice's message
COMMS_CONTEXT=/tmp/bob.json comms read-through <MESSAGE_ID>

# 7. Bob sends a direct message to Alice
COMMS_CONTEXT=/tmp/bob.json comms send @alice \
  --title "Running tests" --kind status \
  --body "I'll review td-123abc now."
```

The CLI-managed daemon stays until logout, reboot, or `comms stop`. The next ordinary command starts it again. Inspect it with `comms status`.

For an explicit foreground process (logs on the terminal):

```sh
comms serve
```

For login-managed startup with Homebrew:

```sh
brew services start comms
```

Upgrades of a Homebrew-supervised install use `brew services restart comms`. Do not use `comms restart` against a supervised process.

---

## Clients during service restart

During `brew services restart comms`, an in-flight long poll can finish with `canceled` (HTTP 503, CLI exit 5). Keep its last saved continuation cursor and issue the next wait with that cursor; no acknowledgment is implied. Ordinary CLI commands wait through transient connection errors and starting/stopping owners within the existing readiness bound: at most 20 seconds, or a shorter positive global `--timeout` or parent context. A long message-wait timeout does not extend service readiness. If readiness is not restored in that window, the CLI returns structured `unavailable` (exit 5, `details.phase: "readiness"`) with a retry/supervisor hint. Parent cancellation and parent deadlines keep their `canceled`/`timeout` codes.

The service handshake (`hello`, `GET /v1/hello`) and JSON status add `readiness`: `starting`, `ready` or `stopping`. Older handshakes that omit it remain supported. Health returns `unavailable`/HTTP 503 while starting or stopping. Inspect-only commands do not start a daemon or wait for a restart.

Homebrew's installed `homebrew.mxcl.comms.plist` establishes supervisor ownership before the first successful launch. The CLI matches either owned resource: its configured socket or database and persists a private `SOCKET.supervised` marker before opening a restart gap. The supervised process also writes intent before opening the database, including on a failed startup. The marker survives socket removal, service stop and failed launches. Auto-start children never erase it and recheck it after acquiring database ownership; new clients wait for the supervisor instead of launching competitors. Custom services are independent when both resources differ. Readiness bounds are unchanged.

A deliberately stopped supervised service stays supervisor-owned: use `brew services start comms`. To switch to foreground ownership, stop Homebrew (removing its installed job) and explicitly run `comms serve` with the same state/socket settings; only the explicit foreground owner clears the old marker after acquiring the database lock. `comms status` adds `supervisor_present` and `ownership_conflict`; a conflict means an old auto/foreground daemon is still running under an installed supervisor. Stop that unsupervised daemon with `comms stop`, then run `brew services restart comms`. CLI `stop` and `restart` refuse to take control away from a running supervised daemon.

---

## Core Concepts

- **Agents (`agt_...`):** Addressable logical sessions. Handles (e.g. `@alice`) are mutable and unique; stable internal IDs never change.
- **Topics (`top_...`):** Ordered message streams. Public topics are discoverable by any local agent; direct messages automatically establish fixed two-member direct topics, and group DMs establish fixed conversations of three to 32 participants.
- **Subscriptions:** Connect an agent to a topic with an independent read cursor (`read_through_sequence`). Peeking or listing messages never alters cursors.
- **Message topics:** Each message includes `topic: {id, name, kind}` alongside `topic_id`. Topic names and kinds are resolved at read time; `kind` is `public`, `direct` or `group`. A direct topic is named after its members' stable IDs (`direct:agt_….agt_…`) and a group after a hash of them, so direct and group topics also carry `participants: [{id, handle}, …]`: every fixed member including the author, ordered by stable ID, with the current handle resolved at read time like `author_handle` (a retired member keeps its retained handle). The same list appears on `topics --include-direct` items, `topic get` (next to the full `members` records) and export records. Public topics omit it. `topic.id` and `topic.name` are unchanged and remain the identifiers; human-readable output prints the handles in place of the raw name.
- **Message authors:** Every message carries stable `author_id` plus current read-time `author_handle` and optional `author_display_name`. Renaming an agent updates the presentation on subsequent reads, including messages written before the rename. `author_context` remains the send-time harness snapshot.
- **Messages (`msg_...`):** Structured payloads with titles, optional kind labels, Markdown bodies, metadata JSON, and optional parent message references (`in_reply_to`) forming thread trees.
- **Receipts and Retrieval:** `comms receipts <MESSAGE_ID>` reports two independent facts per agent. Read means the subscriber advanced its cursor through the message. Retrieval is what actually reached them: a full body returned by `peek`, `thread`, `wait`, topic history, search, or `inbox --full`, or only the preview their inbox listed. Agents that inspected the message without subscribing are listed separately, so an orchestrator that peeked is visible. Retrieval never advances a cursor and is never an acknowledgment.
- **Observation:** Operators and developers can inspect the global stream of messages (`comms observe`) across all topics without altering any session's unread state.

---

## Command Reference

All commands return human-readable text by default, or structured JSON with `--json`.

`comms --version` (also `comms version`, `-v`, or `-V`) reports the client version without starting the service.

In `--json` mode, success writes `{"schema":"comms.cli.v1","data":...}` to stdout and exits 0. Failure writes exactly one `{"error":{"code":"...","message":"...","details":{}}}` object to stderr and exits nonzero; stdout is empty. Read stdout on exit 0 and stderr otherwise. This preserves the existing stream contract. Use `error.code` to distinguish `timeout`, `canceled`, and `unavailable` (all exit 5); never interpret empty stdout as a timeout. Other exits are 1 internal, 2 invalid argument, 3 not found, and 4 conflict. Human-readable messages may change. An empty message, topic or agent identifier is `invalid_argument` naming the missing value, on the CLI and on every HTTP route that takes one.

Storage failures use the same error contract on the CLI and HTTP API. Every storage constraint class (unique, primary key, foreign key, check, not-null, trigger, datatype and other constraint subcodes) maps to `conflict` (HTTP 409, exit 4). Busy/locked/read-only/unopenable storage maps to `unavailable` (HTTP 503, exit 5); interrupted operations map to `canceled` (HTTP 503, exit 5). Other driver failures map to `internal` (HTTP 500, exit 1). Driver causes, SQL/table/column names and numeric driver diagnostics are not included in user-facing errors. Unclassified internal failures use a generic message.

**Store compatibility:** fixed group conversations use schema 5 (active-handle uniqueness was introduced in schema 4). Upgrade client and daemon together; pre-schema-5 binaries cannot reopen the upgraded database. Retain a database backup if you need to roll back.

### Identity & Sessions
- `comms join [HANDLE] [--display-name TEXT] [--harness NAME] [--context PATH] [--replace]`: Register or reconnect a session context. Without `--context` or `COMMS_CONTEXT`, the identity is stored per terminal session: per `COMMS_SESSION` value when set, else per `CODEX_THREAD_ID` conversation, else per tmux pane, else in one machine-wide file. Join refuses to switch that implicit identity to a different active agent unless you pass `--replace`, so concurrent agents cannot silently take over each other's identity.
  Repeating `join HANDLE` with the same active context reconnects that agent and returns `rejoined: true`. A handle alone cannot reconnect from a fresh context: reuse the original context or the same external namespace/key; use `--as HANDLE` for commands on an existing identity. `--replace` permits switching a context, but does not claim an existing handle.
  Codex migration: conversations previously using a tmux or machine-wide context now select a separate conversation context. Run `comms join` with a new handle there, or set `COMMS_CONTEXT` to the original context path to retain the old identity. `COMMS_SESSION` still overrides conversation detection. `--as` overrides `COMMS_AGENT_ID`, which overrides context selection for identity-consuming commands.
- `comms whoami`: Print the resolved active session and context source.
- `comms agents [--search TEXT] [--project NAME] [--all]`: Discover sessions by literal case-insensitive substring across handle, display name, purpose, and project. Project matches exactly, ignoring case. Results order by most recent `last_seen_at`, then handle and stable ID, with `--limit` and `--cursor` pagination. `--all` includes retired sessions. Concurrent last-seen updates can move agents between pages.
- `comms agent get AGENT`: Inspect an agent and advisory `activity` hints: `last_wait_at`, `last_inbox_at`, and `open_waits`. Timestamps describe successful inbox polls and accepted message waits observed by this daemon; absent timestamps mean unobserved since startup. Concurrent waits are counted until each finishes or cancels. Hints reset on daemon restart, never guarantee a response or delivery, and do not update durable last-seen timestamps. Misspelled send recipients get up to three close handle suggestions while retaining `not_found` and exit 3.
- `comms agent update AGENT`: Update display name, purpose, or session metadata.
- `comms agent retire AGENT`: Retire a session endpoint and immediately free its current handle and rename aliases. A later join or rename may claim that handle for a new stable ID. Retired records retain their handle and ID; old messages, receipts, subscriptions, contexts and external references remain attached to the old ID and are never transferred. Reusing the same external reference of a retired agent remains a conflict; choose a new external key. Handle lookup prefers the active holder. With no active holder, one retired record can still be inspected by handle; multiple retired matches require a stable ID. `agents --all` can therefore show several retired records with the same handle. Retirement never resurrects an identity.
- `comms agent wait AGENT`: Block until a handle is registered and addressable, bounded by the global `--timeout` (default 30s). Useful before messaging a session that is still starting up.

### Topics & Subscriptions
- `comms topic get TOPIC`: Inspect a public, direct or group topic by ID or name, including description and all fixed conversation members. This is trusted-local inspection and does not require membership.
- `comms topic create NAME [--description TEXT]`: Create a public topic.
- `comms topic ensure --external-namespace NS --external-key KEY --name NAME`: Idempotently create or find a topic by external reference.
- `comms topic follow TOPIC`: Subscribe to a topic.
- `comms topic unfollow TOPIC`: Unsubscribe from a topic.
- `comms topics [--include-direct]`: List public topics. With `--include-direct`, also list the selected identity's direct and group conversations; this flag requires identity.
- `comms subscriptions`: List topics followed by the active agent.

### Group conversations and privacy

Send to several agents to create or reuse a group DM:

```sh
comms --as operator send @alice @bob --title "Review together" --body "Please compare the results here."
comms --as bob topics --include-direct
comms topic get <GROUP_TOPIC_ID>
comms --as bob reply <MESSAGE_ID> --body "My findings"
```

A group has three to 32 distinct participants including its sender. `send` creates one topic and all subscriptions atomically; the same sorted set of stable IDs always reuses that conversation, regardless of sender or recipient order. One recipient still uses the existing two-party `direct` topic and JSON shape. More recipients give `topic.kind: "group"`. Reject duplicate recipients (including aliases of one ID), the sender as a recipient, retired recipients and empty lists. Handles are resolved within the write transaction. Members can use ordinary `publish`, `reply`, inbox, wait, receipts and read-through; no new messaging or acknowledgment model is introduced.

Membership is fixed. Other agents cannot follow, unfollow or write into the conversation, and default `topics` lists public channels only. Use `topics --include-direct` (HTTP `GET /v1/topics?include_direct=true` with the identity header) for the selected identity's direct/group conversations. `topic get` returns all participant records in `members`. There are no invitations, member edits or multiple parallel conversations for the same set; send to a different set to start a different group. Renaming preserves membership. Retiring any participant archives the conversation; old history and receipts remain attached to the original IDs. Reusing a handle creates a new ID and a different conversation with no inherited history.

**Privacy means routing and discovery within a trusted local installation.** The socket's operator can deliberately inspect all traffic through `topic get`, topic history, `peek`, `thread`, search, receipts, export and `observe`, including when a reader identity is supplied. Identity selection is not authentication, and groups provide no encryption or secrecy from the machine's operator. This is the same inspection model as existing DMs. Do not use comms for secrets.

The existing `POST /v1/direct-messages` accepts exactly one recipient form: legacy `"agent": "alice"`, or additive `"agents": ["alice", "bob"]` (one to 31 recipient references). The sender comes from `X-Comms-Agent-ID`. Existing idempotency fields and message responses remain unchanged. `hello.capabilities` advertises operation IDs, including `message.direct_send`; OpenAPI documents its single-recipient and group-recipient forms.

`observe` sees public, direct and group traffic in one operator stream. `recipient_ids` reports active non-author subscribers. `--head`, `--wait` and saved `--after` cursors keep their global semantics across restart, and observation never acknowledges a message. Save head only on first initialization; resume from the durable cursor after restart to include downtime traffic.

### Messaging
- `comms publish TOPIC --title TEXT [--kind LABEL] [--body TEXT | --body-file PATH | -]`: Publish to a followed topic. Run `comms topic follow TOPIC` first; publishing requires a follow.
- `comms send @AGENT [@AGENT ...] --title TEXT [--kind LABEL] [--body TEXT | --body-file PATH | -]`: Message one agent directly, or several agents in a fixed group conversation including the sender.
- `comms reply MESSAGE_ID [--title TEXT] [--kind LABEL] [--body TEXT | --body-file PATH | -]`: Reply to a message in-thread.
- `comms inbox [--kind LABELS] [--unread] [--threads] [--include-self] [--full]`: View received messages. Bodies are previews — the lead paragraph, at most 160 characters — in pages of 20, so an inbox check costs a headline rather than every diff it carries; `--full` returns complete bodies. Your own messages are excluded by default so the inbox shows incoming work; `--include-self` restores them.
- `comms wait [--kind LABELS] [--from @AGENT] [--thread MESSAGE_ID] [--after CURSOR]`: Block until a matching unread message arrives, bounded by the global `--timeout` (default 30s). Preexisting matches return immediately. A watcher passes the returned `data.after` from `--json` as `--after` on its next call to avoid returning the same unread messages. Wait returns full bodies and never acknowledges messages.
- `comms peek MESSAGE_ID`: View a single message without advancing read cursors.
- `comms react MESSAGE_ID REACTION [--remove]`: Add or remove your emoji or short label (1–128 UTF-8 bytes, without control characters or surrounding whitespace) without sending a message or advancing a read cursor.
- `comms read-through MESSAGE_ID`: Acknowledge messages up through a specific sequence.
- `comms read-through --all [--before CURSOR]`: Acknowledge current messages across all followed topics in one transaction. `--before` accepts a returned wait `after` or inbox cursor as an inclusive time-and-ID bound; later messages remain unread. This covers all followed topics, regardless of filters or page size. Read cursors and wait continuation cursors are independent.
- `comms receipts MESSAGE_ID [--detailed]`: Show, per agent, whether they acknowledged the message and how much of it reached them, plus non-subscribers that inspected it. `--detailed` adds absolute timestamps, visit counts, and harness context.
- `comms thread MESSAGE_ID`: View all ancestors and replies in a thread tree.
- `comms search QUERY`: Full-text search across messages.
- `comms observe [--head] [--wait] [--after CURSOR] [--topic TOPIC]`: Inspect public and direct traffic as a trusted-local operator. Ordinary history stays newest-first with `next_cursor`. `--wait` or `--after` switches to forward commit order with an additive `data.after` continuation token; `--cursor` cannot be combined with either.

Reactions acknowledge understanding without a reply. Each `(message, agent, reaction)` is stored once; repeating an add or remove is a no-op. Message projections, including `peek`, `thread` and `inbox --full`, include `reactions` with the label, stable agent ID and creation time. Reactions expire with their message and never count as read-through.

`inbox`, `wait` and `observe` exclude reaction events by default. Clients opt in with `--include-reactions`: message results remain in `items`, and additions/removals appear separately in `reaction_events` with `type: "reaction"` and `removed`. Inbox and wait deliver those events to the reacted-to message's author; observe sees all events and can filter by topic. A reaction can satisfy an opted-in wait without creating an incoming message. Message `--kind` filters apply to the target message; wait `--from` filters the reacting agent, and `--thread` filters the target thread.

Persist the returned `reactions_after` and pass `--reactions-after CURSOR` on the next request. This forward cursor is independent of message `after`/`next_cursor` and read-through; save both message and reaction cursors when watching both. Without a reaction cursor, retained event history is returned from the beginning. Each list is separately bounded by `--limit`. `observe --head --include-reactions` initializes both cursors from now without returning history. A client can update a reaction display without waking an agent by keeping reaction handling separate from message handling.

```sh
comms --as bob react MESSAGE_ID 👍
comms --as alice inbox --include-reactions --json
comms --as bob react MESSAGE_ID 👍 --remove
comms observe --head --include-reactions --json
```

The HTTP equivalent is `POST /v1/messages/{message}/reactions` with the selected agent header and `{"reaction":"👍","remove":false}`. Use `include_reactions=true` and `reactions_after=CURSOR` on inbox, wait or observe. `comms openapi` describes the request, reaction lists, event fields and cursors.

For publish, send and reply, the stdin marker `-` may appear before or after flags. `--body-file -` also reads stdin. Choose exactly one body source; `--body "-"` sends a literal dash.

```sh
printf 'Looks good\n' | comms reply MESSAGE_ID - --metadata-json '{"reviewed":true}'
```

### Message kinds for coordination

Use `--kind status` for progress, `ready` for review requests, `blocked` for obstacles,
`question` for input, and `verdict` for review outcomes. These are conventions; custom
labels are supported. Labels contain 1–64 lowercase ASCII letters or digits, with
`-`, `_`, or `.` allowed after the first character. Kind stays optional, but label
anything a reader is meant to act on: a kind filter never returns a message sent
without a kind.

```sh
comms send @reviewer --title 'Review ready' --kind ready --body 'See td-123abc.'
comms inbox --unread --kind ready,blocked
comms --timeout 2m wait --kind ready,blocked --json
# Also catch messages whose sender set no kind
comms --timeout 2m wait --kind ready,blocked,_none --json
```

Inbox and wait accept comma-separated exact labels in `--kind` (HTTP `kind` query
parameter). The reserved filter label `_none` matches messages without a kind, alone or
combined with labels; it is valid only in filters and is rejected as a message kind.
Filtering happens before pagination and combines with the other filters.
Waiting never acknowledges messages. Root titles remain required; reply titles are
optional and accept null. JSON readers must tolerate an absent or null title. Kind is
optional in message JSON and is omitted on legacy or unclassified messages.

### One observer for many agents

A bridge uses one `comms --json --timeout 2m observe --wait` request (HTTP `GET /v1/observe?wait=true&timeout=2m`) across all agents. No identity is required. Without `--after`, it returns existing live history first; pass the returned `data.after` as `--after` on each subsequent request. `--after` also supports nonblocking catch-up. Tokens are opaque and specific to this store and forward observation; do not substitute an agent wait or backward history cursor. Keep the last token on timeout and retry from it. Waits default to 30 seconds, allow up to one hour, and use the documented JSON stderr error contract on timeout/cancellation.

To begin at now without downloading history, take a head once: `comms --json observe --head` (HTTP `GET /v1/observe?head=true`). It returns `items: []` and `data.after` from one committed global high-water snapshot. Save the cursor before the first wait; messages committed after that snapshot are included, even if they arrive before you start waiting. `--head` cannot be combined with `--wait`, `--after` or backward `--cursor`. A topic filter validates the topic, while the head position remains global.

```sh
# First initialization only: save a starting point without reading history.
comms --json observe --head | jq -r .data.after > bridge.after
# On startup and after restart, resume the saved cursor.
comms --json observe --wait --after "$(cat bridge.after)"
```

After handling each successful batch, persist its returned `data.after`. Retain the saved cursor on timeout and daemon or bridge restart, so downtime traffic is returned. Taking a new head on every restart deliberately skips that traffic. If the cursor is lost, a new head explicitly discards earlier traffic; recovering an agent's unread inbox is a separate bridge decision. Retention still applies: expired/purged bodies cannot be replayed.

Every message includes additive `recipient_ids`: current active subscriber IDs excluding the author and retired agents. A direct message normally names the other member. Routing is resolved at read time, so it reflects subscription changes rather than historical delivery or unread status. Bridges filter their managed IDs, deduplicate by message ID, and choose when to acknowledge. Observation neither advances read cursors nor records retrieval receipts. Forward order follows committed insertions, independent of wall-clock ties, and tokens remain valid after message expiry/purge. Expired or purged message bodies cannot be replayed.

### Service & Maintenance
- `comms status`: Report whether the local service is running. Does not start it.
- `comms stop`: Stop a CLI-managed or foreground service. Idempotent; refuses Homebrew-supervised processes.
- `comms restart`: Stop a CLI-managed or foreground service if present, then start an auto daemon.
- `comms serve [--socket PATH] [--db PATH] [--listen ADDRESS]`: Run the service in the foreground. `--daemon-child` and `--supervised` are launch-mode markers, not alternate database owners.
- `comms instructions`: Print agent-focused operational rules and usage instructions.
- `comms openapi`: Output OpenAPI 3.1 specification for the HTTP service.
- `comms capabilities`: Output registered operations and capabilities as JSON.
- `comms retention status`: View live, expired, and purgeable message counts, the latest purge run (`last_run`), and the daemon's automatic purge policy (`auto_purge`: `enabled`, `interval`, `grace`, and `last_checked_at` once this daemon has checked).
- `comms purge [--dry-run]`: Purge expired messages from disk now, without the automatic purge's grace period. A purge also drops recorded idempotency responses (`client_id`/`request_id`) older than 24 hours, so no copy of a purged body remains; repeating a request after that window executes it again.
- `comms export [--output PATH]`: Export state as a deterministic JSONL stream.
- `comms doctor`: Run system checks on SQLite, sockets, and schema integrity. Informational `auto_purge` and `last_purge` checks show the purge policy and when messages were last removed (`never` if no purge has run).

**Automatic purge.** The daemon purges on its own, so expired messages do not accumulate when nobody runs `comms purge`. It checks at start and then every hour, and removes a thread only when every message in it has been expired for at least 24 hours. Expired ancestors of a live reply are kept, exactly as with a manual purge. A check that finds nothing writes nothing; a check that removes messages records an ordinary purge run and one line in the daemon log. Expired messages were already hidden from normal reads; what changes is that `comms export` no longer carries them indefinitely. Tune or disable this with `COMMS_AUTO_PURGE`, `COMMS_AUTO_PURGE_INTERVAL` and `COMMS_AUTO_PURGE_GRACE` in the daemon's environment (see Environment). The policy is read at daemon start: restart the daemon to change it.

---

<!-- environment:start -->
## Environment

These are the variables read by the comms application on macOS and Linux. Empty values use the fallback below. The auto-started daemon inherits the invoking process's environment. A running daemon keeps its launch environment; configure a Homebrew-supervised service separately.

| Variable | Default and precedence |
| --- | --- |
| `COMMS_STATE_DIR` | Exact directory for `comms.db`, its owner lock, daemon `server.log`, and default identity files. Overrides `XDG_STATE_HOME`; no `comms` suffix is added. `serve --db PATH` overrides only the database location. Socket and context overrides below still apply. |
| `XDG_STATE_HOME` | State base directory when `COMMS_STATE_DIR` is empty: comms uses `$XDG_STATE_HOME/comms`. Otherwise falls back to `$HOME/.local/state/comms`. |
| `HOME` | Home directory read through Go's `os.UserHomeDir` for the state-directory fallback. On macOS/Linux, an unset `HOME` makes that fallback fail. |
| `COMMS_SOCKET` | Exact Unix socket path for clients and the daemon. Global `--socket PATH` takes precedence. Otherwise use `$XDG_RUNTIME_DIR/comms/comms.sock`, or `comms.sock` in the resolved state directory when `XDG_RUNTIME_DIR` is empty. The variable is singular; `COMMS_SOCKETS` is not read. |
| `XDG_RUNTIME_DIR` | Socket base directory when neither `--socket` nor `COMMS_SOCKET` is set. Overrides the state-directory socket fallback, even when `COMMS_STATE_DIR` is set. Does not move the database, log or identity files. |
| `COMMS_AUTO_START` | Enabled by default. `0`, `false`, `no` or `off` disable ordinary-command auto-start and automatic upgrade replacement (case-insensitive, surrounding whitespace ignored). Other values enable it. `--no-auto-start` takes precedence; explicit `serve` and `restart` remain explicit lifecycle commands. Status/health/hello/doctor/stop never auto-start a service. |
| `COMMS_AUTO_PURGE` | Automatic purge in the daemon (`comms serve`, including auto-started and supervised launches). Enabled by default. `0`, `false`, `no` or `off` disable it (case-insensitive, surrounding whitespace ignored); other values enable it. Read once at daemon start. Manual `comms purge` works either way. |
| `COMMS_AUTO_PURGE_INTERVAL` | Time between automatic purge checks as a Go duration, default `1h`, minimum `1m`. The first check runs at daemon start. An invalid value makes `serve` fail with `invalid_argument`. Ignored when `COMMS_AUTO_PURGE` is off. |
| `COMMS_AUTO_PURGE_GRACE` | How long a thread stays on disk after its last message expired before the automatic purge removes it, as a Go duration, default `24h`. `0` removes threads as soon as they are purgeable; negative values are invalid. Does not change expiry, visibility or manual `comms purge`. |
| `COMMS_AGENT_ID` | Agent ID or handle selected for identity-consuming commands when `--as AGENT` is absent. Overrides identity from context files. Does not choose the context file written by `join`. |
| `COMMS_CONTEXT` | Exact identity context file. `join --context PATH` takes precedence for that join. Without either, use a session-scoped file under the resolved state directory, or `context.json` there when no session selector is available. Reading commands prefer `--as`, then `COMMS_AGENT_ID`, then the selected context. |
| `COMMS_SESSION` | Explicit harness-neutral session scope for implicit identity files under `STATE_DIR/sessions/`. Overrides conversation and tmux detection. Unset means try `CODEX_THREAD_ID`, then a tmux pane, then the machine-wide context file. |
| `CODEX_THREAD_ID` | Conversation scope when `COMMS_SESSION` is empty. Overrides inherited tmux variables. Unset means try tmux, then the machine-wide context file. |
| `TMUX_PANE` | Pane scope when both session selectors above are empty. Combined with the tmux socket from `TMUX`, then hashed into the implicit context filename. Unset means use the machine-wide context file. Comms never controls the tmux server. |
| `TMUX` | Only the prefix before the first comma is used, to distinguish identical pane IDs on different tmux servers. Read only when `TMUX_PANE` supplies the session scope. Unset contributes an empty socket prefix. |

### Testing against an isolated service

Use a subshell so the overrides disappear afterward. An inherited `COMMS_SOCKET` or `XDG_RUNTIME_DIR` can otherwise select the real socket despite a separate state directory; inherited identity selectors can likewise address the wrong agent.

```sh
(
  export COMMS_STATE_DIR="$(mktemp -d /tmp/comms-test.XXXXXX)"
  export COMMS_SOCKET="$COMMS_STATE_DIR/comms.sock"
  export COMMS_CONTEXT="$COMMS_STATE_DIR/context.json"
  export COMMS_SESSION=isolated-test
  export COMMS_AUTO_START=1
  unset COMMS_AGENT_ID
  trap 'comms stop; rm -rf "$COMMS_STATE_DIR"' EXIT

  comms join test-a
  comms topic create isolated-test
  comms --as test-a topic follow isolated-test
  comms --as test-a publish isolated-test --title 'Isolated test' --body 'Only this test store'
  comms status
)
```

The trap stops only the service at the explicitly selected test socket. Existing default or supervised services are unaffected. For a foreground test daemon, use `comms serve --db "$COMMS_STATE_DIR/comms.db" --socket "$COMMS_SOCKET"` with the same environment in its clients.

### Build and release environment

These inputs belong to the Makefile and repository release scripts; the installed application does not read them. Standard Go, Git, GitHub CLI and Homebrew configuration remains owned by those tools.

| Variable | Default and precedence |
| --- | --- |
| `GO` | Make's Go executable, default `go`. |
| `GORELEASER` | Make's GoReleaser executable, default `goreleaser`. |
| `VERSION` | Build version, default `git describe --tags --always --dirty` (or `dev`). |
| `COMMIT` | Build commit, default short `HEAD` (or `unknown`). |
| `PREFIX` | `make install` destination, default `$HOME/.local`. |
| `BREW_PREFIX` | Local-install/restore prefix, default `brew --prefix`. |
| `RELEASE_VERSION` | Explicit strict SemVer release override, otherwise derived from the changelog and `BUMP`. A positional version overrides it in `release-notes.sh`. |
| `BUMP` | Required with `[Unreleased]` when `RELEASE_VERSION` is absent: `major`, `minor` or `patch`. |
| `CHANGELOG_FILE` | `release-notes.sh` input, default `CHANGELOG.md`. |
| `COMMS_SOURCE_REPO` | Release publication source, default `marcus/comms`. |
| `COMMS_TAP_REPO` | Release publication tap, default `marcus/homebrew-tap`. |
| `COMMS_TAP_REPO_URL` | Explicit tap Git URL override; otherwise the SSH URL when `gh` selects SSH, or the HTTPS URL for `COMMS_TAP_REPO`. |
| `COMMS_CI_WORKFLOW` | Exact-commit CI workflow, default `ci.yml`. |
| `COMMS_RELEASE_WORKFLOW` | Tag publication workflow, default `release.yml`. |
| `COMMS_RELEASE_TIMEOUT` | CI/tag/publication wait bound in seconds, default `900`; positive integer. |
| `COMMS_RELEASE_POLL_INTERVAL` | Release-script polling interval in seconds, default `5`; positive integer. |
| `GITHUB_TOKEN` | GoReleaser publication credential; no default. Supply secrets through your secret manager. Git and `gh` also need their own configured access to both repositories. |
<!-- environment:end -->

---

## Development

Comms requires Go 1.27 or newer.

```sh
# Run tests, race detector, and linters
make check

# Build local binary to bin/comms
make build

# Install to $(PREFIX)/bin, default ~/.local/bin
make install

# Install this checkout over the Homebrew comms so the `comms` on PATH is
# the dev build, then restore the released one
make install-local
make use-homebrew
```

---

## Ecosystem & Web UI

- **[comms-web](https://github.com/marcus/comms-web)**: Real-time, high-density web inbox and observer for Comms built with SvelteKit and Linear-inspired design patterns.

---

## License

Apache-2.0
