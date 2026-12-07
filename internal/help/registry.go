// Package help owns Comms' transport-neutral capability registry and the
// human- and machine-readable projections generated from it.
package help

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

const (
	// CapabilitySchema identifies the compatibility contract for capability
	// descriptions. Additive fields may be introduced without changing it.
	CapabilitySchema = "comms.capabilities.v1"
	// InstructionsSchema identifies the compatibility contract for structured
	// agent instructions.
	InstructionsSchema = "comms.instructions.v1"
	// ResponseSchema identifies the versioned HTTP success envelope.
	ResponseSchema = "comms.response.v1"
	// ProtocolVersion is the HTTP/RPC protocol described by this registry.
	ProtocolVersion = "v1"
)

// ParameterLocation describes where an HTTP adapter carries an operation
// input. MCP inputs are always exposed as one object regardless of location.
type ParameterLocation string

const (
	PathParameter  ParameterLocation = "path"
	QueryParameter ParameterLocation = "query"
	BodyParameter  ParameterLocation = "body"
)

// Parameter describes one transport-neutral operation input and its HTTP
// projection.
type Parameter struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Type        string            `json:"type"`
	Format      string            `json:"format,omitempty"`
	Location    ParameterLocation `json:"location"`
	Required    bool              `json:"required,omitempty"`
	Enum        []string          `json:"enum,omitempty"`
	// CLI names the command-line spelling when it differs from the parameter
	// name: a differently named flag ("--all") or a positional ("@AGENT ...").
	// Help rendering uses it; machine-readable catalogs are unchanged.
	CLI string `json:"-"`
}

// HTTPBinding maps an operation onto the versioned service API.
type HTTPBinding struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// Operation is the authored unit in the registry. Adapters project this
// metadata into their own discovery formats; they do not maintain parallel
// command or tool catalogs.
type Operation struct {
	ID               string       `json:"id"`
	Category         string       `json:"category"`
	Summary          string       `json:"summary"`
	Description      string       `json:"description"`
	CLI              string       `json:"cli,omitempty"`
	HTTP             *HTTPBinding `json:"http,omitempty"`
	MCPName          string       `json:"mcp_tool,omitempty"`
	Mutating         bool         `json:"mutating,omitempty"`
	RequiresIdentity bool         `json:"requires_identity,omitempty"`
	UnixOnly         bool         `json:"unix_only,omitempty"`
	Parameters       []Parameter  `json:"parameters,omitempty"`
}

func p(name, description, typ string, location ParameterLocation, required bool) Parameter {
	return Parameter{Name: name, Description: description, Type: typ, Location: location, Required: required}
}

// onCLI records the command-line spelling of a parameter whose flag or
// positional is not derivable from its name.
func onCLI(parameter Parameter, spelling string) Parameter {
	parameter.CLI = spelling
	return parameter
}

func route(method, path string) *HTTPBinding { return &HTTPBinding{Method: method, Path: path} }

// registry is the single authored catalog. CLI usage, capability JSON,
// OpenAPI, MCP tools, and agent instructions are all generated from it.
var registry = []Operation{
	{ID: "service.serve", Category: "Service", Summary: "Run the local Comms service", Description: "Runs the process that exclusively owns the SQLite store. --daemon-child and --supervised are launch-mode markers for CLI-managed and Homebrew-supervised processes; they are not alternate database owners.", CLI: "serve [--socket PATH] [--db PATH] [--listen ADDRESS]"},
	{ID: "service.status", Category: "Service", Summary: "Show whether the local service is running", Description: "Reports live handshake facts for the local service. Does not start a stopped service. A stopped service is a successful running:false result.", CLI: "status"},
	{ID: "service.stop", Category: "Service", Summary: "Stop the local service", Description: "Stops a lifecycle-aware auto or foreground service. Already stopped is success. Supervised Homebrew processes must be stopped with brew services stop comms; a legacy server must be stopped once by the operator.", CLI: "stop"},
	{ID: "service.restart", Category: "Service", Summary: "Restart the local service", Description: "Stops a lifecycle-aware auto or foreground service if present, then starts a CLI-managed auto daemon. Supervised Homebrew processes must be restarted with brew services restart comms. --no-auto-start does not prevent this explicit restart.", CLI: "restart"},
	{ID: "service.shutdown", Category: "Service", Summary: "Shut down a matching service incarnation", Description: "Requests a graceful stop of the Unix-socket service identified by server_instance_id. The route is not exposed by a TCP listener. Shutdown begins after the response is committed.", HTTP: route("POST", "/v1/admin/shutdown"), UnixOnly: true, Parameters: []Parameter{
		p("server_instance_id", "Expected process incarnation from GET /v1/hello.", "string", BodyParameter, true),
	}},
	{ID: "store.handshake", Category: "Service", Summary: "Inspect the server handshake", Description: "Returns store, protocol, schema, server version, process incarnation, launch mode, readiness (starting/ready/stopping), and capability information. Older handshakes may omit readiness.", CLI: "hello", HTTP: route("GET", "/v1/hello"), MCPName: "comms_handshake"},
	{ID: "capability.describe", Category: "Service", Summary: "Describe supported capabilities", Description: "Returns this versioned operation catalog for client feature discovery.", CLI: "capabilities", HTTP: route("GET", "/v1/capabilities"), MCPName: "comms_describe_capabilities"},
	{ID: "api.openapi", Category: "Service", Summary: "Render the HTTP OpenAPI contract", Description: "Returns the generated OpenAPI 3.1 contract for the versioned HTTP interface.", CLI: "openapi", HTTP: route("GET", "/v1/openapi.json")},
	{ID: "instructions.generate", Category: "Service", Summary: "Show agent instructions", Description: "Describes Comms capabilities, guarantees, boundaries, and optional usage examples.", CLI: "instructions", HTTP: route("GET", "/v1/instructions"), MCPName: "comms_instructions"},
	{ID: "health.get", Category: "Service", Summary: "Check service health", Description: "Returns a lightweight readiness result. Starting/stopping services return unavailable (HTTP 503); ready services return status ok.", CLI: "health", HTTP: route("GET", "/v1/health"), MCPName: "comms_health"},
	{ID: "doctor.run", Category: "Service", Summary: "Diagnose the service and store", Description: "Runs non-destructive operational checks and reports actionable findings. Informational checks auto_purge (the daemon's automatic purge policy) and last_purge (when messages were last removed, or never) do not affect healthy.", CLI: "doctor", HTTP: route("GET", "/v1/doctor"), MCPName: "comms_doctor"},
	{ID: "version.get", Category: "Service", Summary: "Show the client version", Description: "Returns build version and commit information without requiring the service. Aliases: --version, -v, -V.", CLI: "version"},

	{ID: "agent.join", Category: "Agents", Summary: "Join or reconnect a session", Description: "Creates an addressable logical session, or reconnects one by external reference. A retired handle can be reused for a new stable ID; historical attribution and inbox state remain with the retired ID. Retired external references cannot reconnect. Without --context or COMMS_CONTEXT the CLI stores the identity per terminal session (COMMS_SESSION, else the tmux pane), falling back to one machine-wide file; it refuses to switch such an implicit identity to a different active agent unless --replace is given.", CLI: "join [HANDLE] [--display-name TEXT] [--purpose TEXT] [--harness NAME] [--project NAME] [--session-ref REF] [--external-namespace NAME --external-key KEY] [--context PATH] [--replace]", HTTP: route("POST", "/v1/agents/join"), MCPName: "comms_join", Mutating: true, Parameters: []Parameter{
		p("handle", "Friendly, case-insensitively unique session handle.", "string", BodyParameter, false),
		p("display_name", "Optional human-readable session name.", "string", BodyParameter, false),
		p("purpose", "Optional description of the session's purpose.", "string", BodyParameter, false),
		p("harness", "Optional harness name.", "string", BodyParameter, false),
		p("project", "Optional project description.", "string", BodyParameter, false),
		p("session_ref", "Optional harness-owned session reference.", "string", BodyParameter, false),
		p("external_namespace", "Integration namespace; must accompany external_key.", "string", BodyParameter, false),
		p("external_key", "Integration-owned key; must accompany external_namespace.", "string", BodyParameter, false),
	}},
	{ID: "agent.whoami", Category: "Agents", Summary: "Resolve the active session identity", Description: "Returns the selected agent and the source used to select it.", CLI: "whoami", HTTP: route("GET", "/v1/whoami"), MCPName: "comms_whoami", RequiresIdentity: true},
	{ID: "agent.get", Category: "Agents", Summary: "Get an agent", Description: "Returns an active or retired agent by stable ID or friendly handle, plus advisory daemon-lifetime activity: last_wait_at, last_inbox_at and open_waits. Missing timestamps mean no observed request since daemon startup. Hints reset on restart and never guarantee process liveness, delivery, or a response.", CLI: "agent get AGENT", HTTP: route("GET", "/v1/agents/{agent}"), MCPName: "comms_get_agent", Parameters: []Parameter{p("agent", "Stable agent ID or current friendly handle.", "string", PathParameter, true)}},
	{ID: "agent.update", Category: "Agents", Summary: "Update an agent", Description: "Updates mutable presentation and session metadata without changing stable identity.", CLI: "agent update AGENT [--handle HANDLE] [--display-name TEXT] [--purpose TEXT] [--harness NAME] [--project NAME] [--session-ref REF]", HTTP: route("PATCH", "/v1/agents/{agent}"), MCPName: "comms_update_agent", Mutating: true, Parameters: []Parameter{
		p("agent", "Stable agent ID or current friendly handle.", "string", PathParameter, true),
		p("handle", "New friendly handle.", "string", BodyParameter, false),
		p("display_name", "New display name.", "string", BodyParameter, false),
		p("purpose", "New purpose.", "string", BodyParameter, false),
		p("harness", "New harness description.", "string", BodyParameter, false),
		p("project", "New project description.", "string", BodyParameter, false),
		p("session_ref", "New harness-owned session reference.", "string", BodyParameter, false),
	}},
	{ID: "agent.retire", Category: "Agents", Summary: "Retire an agent", Description: "Retires the endpoint and frees its handle and rename aliases. A later join or rename may claim that handle with a new stable ID. Retired records retain their handle and ID; messages, subscriptions, receipts, contexts and external references stay with the old ID. Active holders win handle lookup; multiple retired matches require a stable ID. A retired external reference cannot reconnect.", CLI: "agent retire AGENT", HTTP: route("POST", "/v1/agents/{agent}/retire"), MCPName: "comms_retire_agent", Mutating: true, Parameters: []Parameter{p("agent", "Stable agent ID or current friendly handle.", "string", PathParameter, true)}},
	{ID: "agent.list", Category: "Agents", Summary: "List discoverable agents", Description: "Lists non-retired agents by last_seen_at descending, then handle and stable ID. Search matches handle, display name, purpose, or project by case-insensitive literal substring; project is an exact case-insensitive filter. Pagination uses the ordering tuple; concurrent last-seen updates may move agents between pages.", CLI: "agents [--search TEXT] [--project NAME] [--all] [--limit N] [--cursor CURSOR]", HTTP: route("GET", "/v1/agents"), MCPName: "comms_list_agents", Parameters: append(pagingParameters(), p("search", "Literal case-insensitive substring across handle, display name, purpose, and project.", "string", QueryParameter, false), p("project", "Exact case-insensitive project name.", "string", QueryParameter, false), onCLI(p("include_retired", "Include retired agents (CLI --all).", "boolean", QueryParameter, false), "--all"))},
	{ID: "agent.wait", Category: "Agents", Summary: "Wait for an agent handle to join", Description: "Blocks until the reference resolves to an active agent and returns it; an already registered agent returns immediately. The predicate is logical registration in Comms only: it does not assert that the session's process is alive, idle, has read a message, or will answer. It never creates, renames, retires, or takes over an identity, and sends or queues nothing. The wait is always bounded. A missing agent ends as timeout, a caller that goes away ends as canceled, and both use exit 5; a reference that resolves to a retired agent is a conflict rather than an endless wait.", CLI: "agent wait AGENT [--timeout DURATION]", HTTP: route("GET", "/v1/agents/{agent}/wait"), MCPName: "comms_wait_agent", Parameters: []Parameter{
		p("agent", "Stable agent ID or expected friendly handle.", "string", PathParameter, true),
		waitTimeoutParameter(),
	}},

	{ID: "topic.get", Category: "Topics and subscriptions", Summary: "Inspect a topic", Description: "Returns a public, direct or group topic by stable ID or current name, including description and the fixed direct/group participants: full agent records in members, and the same set as participants ({id, handle}) in the shape messages and topic listings use. Trusted-local inspection does not require membership or change subscriptions.", CLI: "topic get TOPIC", HTTP: route("GET", "/v1/topics/{topic}"), MCPName: "comms_get_topic", Parameters: []Parameter{p("topic", "Stable topic ID or current name.", "string", PathParameter, true)}},
	{ID: "topic.create", Category: "Topics and subscriptions", Summary: "Create a public topic", Description: "Creates a named, discoverable public topic.", CLI: "topic create NAME [--description TEXT]", HTTP: route("POST", "/v1/topics"), MCPName: "comms_create_topic", Mutating: true, Parameters: []Parameter{
		p("name", "Friendly, case-insensitively unique topic name.", "string", BodyParameter, true),
		p("description", "Optional topic description.", "string", BodyParameter, false),
	}},
	{ID: "topic.ensure", Category: "Topics and subscriptions", Summary: "Ensure an integration topic", Description: "Finds or creates the one topic associated with an integration-owned external reference.", CLI: "topic ensure --external-namespace NAME --external-key KEY --name NAME [--description TEXT]", HTTP: route("PUT", "/v1/topics/by-external-reference"), MCPName: "comms_ensure_topic", Mutating: true, Parameters: []Parameter{
		p("external_namespace", "Integration namespace.", "string", BodyParameter, true),
		p("external_key", "Integration-owned key.", "string", BodyParameter, true),
		p("name", "Preferred display name.", "string", BodyParameter, true),
		p("description", "Optional topic description.", "string", BodyParameter, false),
	}},
	{ID: "topic.update", Category: "Topics and subscriptions", Summary: "Update a topic", Description: "Updates a topic's mutable name or description without changing its stable or external identity.", CLI: "topic update TOPIC [--name NAME] [--description TEXT]", HTTP: route("PATCH", "/v1/topics/{topic}"), MCPName: "comms_update_topic", Mutating: true, Parameters: []Parameter{
		p("topic", "Stable topic ID or current name.", "string", PathParameter, true),
		p("name", "New friendly topic name.", "string", BodyParameter, false),
		p("description", "New topic description.", "string", BodyParameter, false),
	}},
	{ID: "topic.archive", Category: "Topics and subscriptions", Summary: "Archive a topic", Description: "Hides a topic from ordinary discovery while preserving its records.", CLI: "topic archive TOPIC", HTTP: route("POST", "/v1/topics/{topic}/archive"), MCPName: "comms_archive_topic", Mutating: true, Parameters: []Parameter{p("topic", "Stable topic ID or current name.", "string", PathParameter, true)}},
	{ID: "topic.list", Category: "Topics and subscriptions", Summary: "List public topics", Description: "Lists public topics by default. include_direct adds direct and group conversations for the selected identity, never conversations belonging only to other agents. Direct and group items add participants ({id, handle}, current handles, ordered by stable ID); their name still encodes stable IDs. Explicit operator inspection can still read all traffic.", CLI: "topics [--include-direct] [--limit N] [--cursor CURSOR]", HTTP: route("GET", "/v1/topics"), MCPName: "comms_list_topics", Parameters: append(pagingParameters(), p("include_direct", "Include the selected identity's direct and group conversations (CLI --include-direct requires identity).", "boolean", QueryParameter, false))},
	{ID: "subscription.follow", Category: "Topics and subscriptions", Summary: "Follow a public topic", Description: "Creates or resumes the selected agent's subscription and cursor.", CLI: "topic follow TOPIC", HTTP: route("PUT", "/v1/topics/{topic}/subscription"), MCPName: "comms_follow_topic", Mutating: true, RequiresIdentity: true, Parameters: []Parameter{p("topic", "Stable topic ID or current name.", "string", PathParameter, true)}},
	{ID: "subscription.unfollow", Category: "Topics and subscriptions", Summary: "Unfollow a public topic", Description: "Stops ordinary inbox routing while preserving the subscription cursor.", CLI: "topic unfollow TOPIC", HTTP: route("DELETE", "/v1/topics/{topic}/subscription"), MCPName: "comms_unfollow_topic", Mutating: true, RequiresIdentity: true, Parameters: []Parameter{p("topic", "Stable topic ID or current name.", "string", PathParameter, true)}},
	{ID: "subscription.list", Category: "Topics and subscriptions", Summary: "List subscriptions", Description: "Lists the selected agent's active and optionally former subscriptions.", CLI: "subscriptions [--all] [--limit N] [--cursor CURSOR]", HTTP: route("GET", "/v1/subscriptions"), MCPName: "comms_list_subscriptions", RequiresIdentity: true, Parameters: append([]Parameter{p("all", "Include unfollowed subscriptions.", "boolean", QueryParameter, false)}, pagingParameters()...)},

	{ID: "message.publish", Category: "Messages", Summary: "Publish a topic message", Description: "Appends a titled root message to one topic. The author must already follow it; run comms topic follow TOPIC before publishing. Publishing never follows implicitly. CLI stdin marker - may precede flags; --body-file - is an alias.", CLI: "publish TOPIC --title TEXT [--body TEXT | --body-file PATH | -] [--expires-at TIME | --expires-in DURATION | --never-expires] [--kind LABEL] [--metadata-json JSON]", HTTP: route("POST", "/v1/messages"), MCPName: "comms_publish", Mutating: true, RequiresIdentity: true, Parameters: messageParameters(true, true)},
	{ID: "message.direct_send", Category: "Messages", Summary: "Send a direct message", Description: "Creates or reuses a conversation keyed by the fixed participant IDs: direct for two, group for three to 32 including the sender. Supply exactly one of agent or agents. Rejects duplicate/self/retired recipients. Group membership cannot be edited; retirement closes the conversation. Operator inspection remains possible in the trusted-local model. CLI stdin marker - may precede flags; --body-file - is an alias.", CLI: "send @AGENT [@AGENT ...] --title TEXT [--body TEXT | --body-file PATH | -] [--expires-at TIME | --expires-in DURATION | --never-expires] [--kind LABEL] [--metadata-json JSON]", HTTP: route("POST", "/v1/direct-messages"), MCPName: "comms_send", Mutating: true, RequiresIdentity: true, Parameters: append([]Parameter{p("agent", "Single recipient stable ID or current handle; mutually exclusive with agents.", "string", BodyParameter, false), onCLI(p("agents", "One to 31 distinct recipient IDs or handles excluding the sender; mutually exclusive with agent.", "array", BodyParameter, false), "@AGENT ...")}, messageContentParameters(true)...)},
	{ID: "message.reply", Category: "Messages", Summary: "Reply in a thread", Description: "Appends a reply in the same topic and thread as its parent. CLI stdin marker - may precede flags; --body-file - is an alias.", CLI: "reply MESSAGE_ID [--title TEXT] [--body TEXT | --body-file PATH | -] [--expires-at TIME | --expires-in DURATION | --never-expires] [--kind LABEL] [--metadata-json JSON]", HTTP: route("POST", "/v1/messages/{message}/replies"), MCPName: "comms_reply", Mutating: true, RequiresIdentity: true, Parameters: append([]Parameter{p("message", "Parent message ID.", "string", PathParameter, true)}, messageContentParameters(false)...)},
	{ID: "message.react", Category: "Messages", Summary: "React to a message without sending a reply", Description: "Adds or removes the selected agent's emoji or short label on a live message. The (message, agent, reaction) tuple is unique: repeating an add or remove is a no-op, and changed reports whether state changed. Reactions never create messages or advance read-through cursors. They expire with the message. Reaction events reach its author only when include_reactions is requested; ordinary inbox, wait and observe remain message-only.", CLI: "react MESSAGE_ID REACTION [--remove]", HTTP: route("POST", "/v1/messages/{message}/reactions"), MCPName: "comms_react", Mutating: true, RequiresIdentity: true, Parameters: []Parameter{
		p("message", "Message ID to annotate.", "string", PathParameter, true),
		p("reaction", "An emoji or free-form label of 1–128 UTF-8 bytes, without controls or surrounding whitespace.", "string", BodyParameter, true),
		p("remove", "Remove this agent's matching reaction; absent is a no-op.", "boolean", BodyParameter, false),
	}},
	{ID: "message.inbox", Category: "Messages", Summary: "List routed messages", Description: "Lists messages routed to the selected agent without advancing any read cursor. Bodies are previews by default, cut to the lead paragraph and at most 160 characters and marked body_truncated; pass full to get complete bodies. Triage from previews and peek or thread what you intend to act on. The inbox is an attention surface, so the agent's own messages are excluded unless include_self is set; they remain in topic history, thread, peek, search, receipts, observe, and export. Thread summaries collapse to the earliest still-visible message of each thread, so an incoming reply still appears in a thread the reader started. Opt in with include_reactions to receive reaction_events separately from message items; reactions never create a message. Persist reactions_after and pass it as reactions_after on the next request; this forward cursor is independent of message after/next_cursor and read-through. Omitted reactions_after starts from retained reaction history. Each list is independently bounded by limit. Kind filters apply to the reacted-to message. Events are addressed to the selected author regardless of its message inbox filters unread/threads; no read cursor acknowledges events.", CLI: "inbox [--kind LABELS] [--unread] [--threads] [--include-self] [--full] [--limit N] [--cursor CURSOR] [--include-reactions] [--reactions-after CURSOR]", HTTP: route("GET", "/v1/inbox"), MCPName: "comms_inbox", RequiresIdentity: true, Parameters: []Parameter{
		p("unread", "Return only messages beyond their topic read cursor.", "boolean", QueryParameter, false),
		kindFilterParameter(),
		p("threads", "Collapse results to thread summaries.", "boolean", QueryParameter, false),
		p("include_self", "Include the selected agent's own messages, which are excluded by default.", "boolean", QueryParameter, false),
		p("full", "Return complete message bodies instead of previews.", "boolean", QueryParameter, false),
		p("limit", "Maximum number of results to return (default 20, maximum 500).", "integer", QueryParameter, false),
		p("cursor", "Opaque continuation cursor, distinct from a subscription read cursor.", "string", QueryParameter, false),
		p("include_reactions", "Include separate reaction_events; default false. Ordinary message items and read cursors are unchanged.", "boolean", QueryParameter, false), p("reactions_after", "Forward reaction-event cursor from reactions_after; requires include_reactions. Independent of all message cursors.", "string", QueryParameter, false),
	}},
	{ID: "message.wait", Category: "Messages", Summary: "Wait for matching incoming messages", Description: "Blocks until at least one unread message routed to the selected agent matches the optional author, thread, and kind filters, then returns that bounded batch with an after cursor for the next call. Preexisting unread matches return immediately. In a watcher loop, pass the returned after as --after on the next call to avoid repeating unread results. The wait continuation cursor and durable topic read cursors are independent. Any message ID names its thread and is normalized to the thread root; author handles are resolved to stable IDs once, before waiting. Waiting is a read: it does not mark messages read, advance a read-through cursor, send or auto-reply, or promise the recipient acted. Own messages do not satisfy a wait unless include_self is set. Bounded timeout defaults to 30s and must not exceed 1h. Exit behavior: matching messages exit 0, timeout and cancellation both exit 5, invalid arguments exit 2. Opt in with include_reactions to receive reaction_events separately from message items; reactions never create a message. Persist reactions_after and pass it as reactions_after on the next request; this forward cursor is independent of message after/next_cursor and read-through. Omitted reactions_after starts from retained reaction history. Each list is independently bounded by limit. Kind filters apply to the reacted-to message. From filters the reacting agent for events, and thread filters the target thread. A matching reaction can satisfy an opted-in wait even when no message matches.", CLI: "wait [--kind LABELS] [--from AGENT] [--thread MESSAGE_ID] [--after CURSOR] [--include-self] [--limit N] [--timeout DURATION] [--include-reactions] [--reactions-after CURSOR]", HTTP: route("GET", "/v1/wait"), MCPName: "comms_wait", RequiresIdentity: true, Parameters: []Parameter{
		p("from", "Only match messages written by this agent ID or handle.", "string", QueryParameter, false),
		kindFilterParameter(),
		p("thread", "Only match messages in the thread containing this message ID.", "string", QueryParameter, false),
		p("after", "Opaque continuation cursor from a previous wait; distinct from a subscription read cursor.", "string", QueryParameter, false),
		p("include_self", "Let the selected agent's own messages satisfy the wait.", "boolean", QueryParameter, false),
		p("limit", "Maximum number of matching messages to return (default 50, maximum 500).", "integer", QueryParameter, false),
		waitTimeoutParameter(),
		p("include_reactions", "Include separate reaction_events; default false. Ordinary message items and read cursors are unchanged.", "boolean", QueryParameter, false), p("reactions_after", "Forward reaction-event cursor from reactions_after; requires include_reactions. Independent of all message cursors.", "string", QueryParameter, false),
	}},
	{ID: "message.topic", Category: "Messages", Summary: "Read a topic", Description: "Lists visible messages in one topic without advancing a cursor. Defaults to ascending sequence order from the beginning of history; --latest returns the most recent message window. Cursors are opaque sequence tokens that continue in the requested direction.", CLI: "topic messages TOPIC [--latest] [--limit N] [--cursor CURSOR]", HTTP: route("GET", "/v1/topics/{topic}/messages"), MCPName: "comms_topic_messages", Parameters: append([]Parameter{
		p("topic", "Stable topic ID or current name.", "string", PathParameter, true),
		p("latest", "Return the most recent visible messages window instead of starting from the oldest.", "boolean", QueryParameter, false),
	}, pagingParameters()...)},
	{ID: "message.thread", Category: "Messages", Summary: "Read a message thread", Description: "Returns a thread with live descendants and retained expired ancestors needed for context. Defaults to ascending sequence order; --latest returns the most recent message window. Cursors are opaque sequence tokens that continue in the requested direction.", CLI: "thread MESSAGE_ID [--latest] [--limit N] [--cursor CURSOR]", HTTP: route("GET", "/v1/messages/{message}/thread"), MCPName: "comms_thread", Parameters: append([]Parameter{
		p("message", "Any message ID in the thread.", "string", PathParameter, true),
		p("latest", "Return the most recent visible messages window instead of starting from the oldest.", "boolean", QueryParameter, false),
	}, pagingParameters()...)},
	{ID: "message.peek", Category: "Messages", Summary: "Inspect one message", Description: "Returns a message without advancing a read cursor.", CLI: "peek MESSAGE_ID", HTTP: route("GET", "/v1/messages/{message}"), MCPName: "comms_peek", Parameters: []Parameter{p("message", "Message ID.", "string", PathParameter, true)}},
	{ID: "message.read_through", Category: "Messages", Summary: "Acknowledge through a message", Description: "Advances the selected agent's topic cursor through the message sequence, acknowledging all earlier visible messages.", CLI: "read-through MESSAGE_ID", HTTP: route("POST", "/v1/messages/{message}/read-through"), MCPName: "comms_read_through", Mutating: true, RequiresIdentity: true, Parameters: []Parameter{p("message", "Message ID whose sequence becomes the new cursor floor.", "string", PathParameter, true)}},
	{ID: "message.read_through_all", Category: "Messages", Summary: "Acknowledge across followed topics", Description: "Atomically advances every active followed topic, including direct topics. Without before, captures current stored high-water marks inside the writer transaction; subsequently committed messages remain unread. With before, accepts an inclusive created-at/message-ID cursor from wait or inbox and advances only contiguous topic sequence prefixes within that bound. This is a time bound across all followed topics, not a selection of returned page items or wait filters. Inbox pages descend in time: their next_cursor is the oldest returned boundary, so it does not acknowledge newer page items. Expired messages may advance a cursor but are excluded from newly_acknowledged; counts include own messages. Cursors never move backwards. Purged messages cannot be counted. No subscriptions are created or resumed.", CLI: "read-through --all [--before CURSOR]", HTTP: route("POST", "/v1/read-through"), MCPName: "comms_read_through_all", Mutating: true, RequiresIdentity: true, Parameters: []Parameter{p("all", "Must be true to acknowledge every active followed topic.", "boolean", BodyParameter, true), p("before", "Inclusive created-at/message-ID cursor from wait or inbox; omit to capture current high-water marks.", "string", BodyParameter, false)}},
	{ID: "message.receipts", Category: "Messages", Summary: "Inspect cursor acknowledgments and retrieval activity", Description: "Reports two independent facts per agent. State is the cursor fact: read means the subscriber advanced its cursor through this message. Retrieval is what actually reached the agent: inspected_at means a full body was returned to it, seen_at without inspected_at means it only saw an inbox preview, and seen_count counts return visits. Subscribers lists relevant subscribers; inspectors lists identified readers that are not subscribed, such as an orchestrator that peeked. Retrieval is not an acknowledgment.", CLI: "receipts MESSAGE_ID [--detailed]", HTTP: route("GET", "/v1/messages/{message}/receipts"), MCPName: "comms_receipts", Parameters: []Parameter{p("message", "Message ID.", "string", PathParameter, true)}},
	{ID: "message.search", Category: "Messages", Summary: "Search messages", Description: "Searches visible message titles and bodies without changing any cursor.", CLI: "search QUERY [--from AGENT] [--topic TOPIC] [--limit N] [--cursor CURSOR]", HTTP: route("GET", "/v1/search"), MCPName: "comms_search", Parameters: append([]Parameter{
		p("query", "Text query.", "string", QueryParameter, true),
		p("from", "Optional author ID or handle filter.", "string", QueryParameter, false),
		p("topic", "Optional topic ID or name filter.", "string", QueryParameter, false),
	}, pagingParameters()...)},
	{ID: "message.observe", Category: "Messages", Summary: "Observe all traffic", Description: "Lists public, direct and group traffic for trusted-local inspection without advancing read cursors or recording retrieval. With wait=true or an after cursor, returns a forward batch in commit order and an after continuation token. Without after, waiting begins with existing live history. Use head=true (CLI --head) once to return items: [] and the current committed global after cursor without reading history. Save that cursor before the first wait, then reuse and advance the saved cursor across restarts; taking a new head on restart deliberately skips downtime traffic. Head cannot be combined with wait, after or backward cursor. Resume with the returned after, including after timeout. One operator stream covers all agents without an identity. Message recipient_ids are current active subscribers excluding the author and retired agents, not delivery history or unread status. Backward cursor is incompatible with wait/after. Wait timeout defaults to 30s, maximum 1h; timeout and cancellation exit 5. Ordinary history stays newest-first with next_cursor. Opt in with include_reactions to receive reaction_events separately from message items; reactions never create a message. Persist reactions_after and pass it as reactions_after on the next request; this forward cursor is independent of message after/next_cursor and read-through. Omitted reactions_after starts from retained reaction history. Each list is independently bounded by limit. Observation includes all reaction events, optionally filtered by topic. With include_reactions, head initializes both cursors without returning history; save both across restarts.", CLI: "observe [--head] [--wait] [--after CURSOR] [--topic TOPIC] [--limit N] [--cursor CURSOR] [--timeout DURATION] [--include-reactions] [--reactions-after CURSOR]", HTTP: route("GET", "/v1/observe"), MCPName: "comms_observe", Parameters: append(pagingParameters(), p("head", "Return an empty batch and current committed global after cursor for first-time initialization. Mutually exclusive with wait, after and cursor.", "boolean", QueryParameter, false), p("wait", "Block for a forward batch if no matching traffic is available.", "boolean", QueryParameter, false), p("after", "Opaque forward observation token returned as data.after; distinct from backward history and agent wait cursors.", "string", QueryParameter, false), p("topic", "Optional topic ID or current name.", "string", QueryParameter, false), waitTimeoutParameter(), p("include_reactions", "Include separate reaction_events; default false. Ordinary message items and read cursors are unchanged.", "boolean", QueryParameter, false), p("reactions_after", "Forward reaction-event cursor from reactions_after; requires include_reactions. Independent of all message cursors.", "string", QueryParameter, false))},

	{ID: "retention.status", Category: "Maintenance", Summary: "Inspect retention state", Description: "Reports expiration and purge status without changing stored data: live, expired and purgeable counts, the latest purge run as last_run, and auto_purge with the daemon's automatic purge policy (enabled, interval, grace) plus last_checked_at once this daemon has completed a check. purgeable_messages counts what a manual purge would remove now; the automatic purge additionally waits out its grace period.", CLI: "retention status", HTTP: route("GET", "/v1/retention"), MCPName: "comms_retention_status"},
	{ID: "retention.purge", Category: "Maintenance", Summary: "Purge eligible expired messages", Description: "Removes expired messages while retaining ancestors required by live descendants. The daemon also purges automatically (COMMS_AUTO_PURGE, default on) after a grace period; this manual operation applies no grace period. Also removes recorded idempotency responses (client_id/request_id) older than 24 hours, which otherwise keep a copy of each created message; a request repeated after that window is executed again. A dry run deletes nothing.", CLI: "purge [--dry-run]", HTTP: route("POST", "/v1/purge"), MCPName: "comms_purge", Mutating: true, Parameters: []Parameter{p("dry_run", "Report eligible removals without deleting them.", "boolean", BodyParameter, false)}},
	{ID: "diagnostic.export", Category: "Maintenance", Summary: "Export diagnostic JSONL", Description: "Streams deterministic, versioned inspection records; it is not a backup, replication, or import contract.", CLI: "export [--output PATH]", HTTP: route("GET", "/v1/export"), MCPName: "comms_export"},
}

func waitTimeoutParameter() Parameter {
	return p("timeout", "Bounded wait duration such as 30s or 2m. Defaults to 30s and must not exceed 1h; there is no unbounded mode.", "string", QueryParameter, false)
}

func pagingParameters() []Parameter {
	return []Parameter{
		p("limit", "Maximum number of results to return (default 50, maximum 500).", "integer", QueryParameter, false),
		p("cursor", "Opaque continuation cursor, distinct from a subscription read cursor.", "string", QueryParameter, false),
	}
}

// kindFilterParameter is shared by every operation that filters on kind, so
// their help, capability and OpenAPI descriptions cannot drift apart.
func kindFilterParameter() Parameter {
	return p("kind", "Comma-separated exact kind labels; omitted matches all messages. A label never matches a message sent without a kind: add _none to include those (ready,blocked,_none).", "string", QueryParameter, false)
}

func messageContentParameters(titleRequired bool) []Parameter {
	return []Parameter{
		p("kind", "Optional label: 1–64 lowercase ASCII letters/digits, with hyphen, underscore, or dot after the first character. Suggested: status, ready, blocked, question, verdict. Label anything a reader is meant to act on: kind filters skip messages without a kind unless the reader adds _none.", "string", BodyParameter, false),
		p("title", "Root messages require a title. Replies may omit it or pass null; responses omit empty titles, so parsers must accept absent or null title.", "string", BodyParameter, titleRequired),
		p("body", "UTF-8 message body, conventionally Markdown.", "string", BodyParameter, true),
		p("expires_at", "Explicit expiration instant; mutually exclusive with expires_in and never_expires.", "string", BodyParameter, false),
		p("expires_in", "Expiration duration; mutually exclusive with expires_at and never_expires.", "string", BodyParameter, false),
		p("never_expires", "Disable expiration for this message.", "boolean", BodyParameter, false),
		p("metadata", "Optional namespaced metadata object.", "object", BodyParameter, false),
	}
}

func messageParameters(topic, titleRequired bool) []Parameter {
	parameters := make([]Parameter, 0, 1+len(messageContentParameters(titleRequired)))
	if topic {
		parameters = append(parameters, p("topic", "Stable topic ID or current name.", "string", BodyParameter, true))
	}
	return append(parameters, messageContentParameters(titleRequired)...)
}

// Operations returns a defensive copy of the ordered operation registry.
func Operations() []Operation {
	operations := make([]Operation, len(registry))
	for i, operation := range registry {
		operations[i] = operation
		operations[i].Parameters = append([]Parameter(nil), operation.Parameters...)
		for j := range operations[i].Parameters {
			operations[i].Parameters[j].Enum = append([]string(nil), operation.Parameters[j].Enum...)
		}
		if operation.HTTP != nil {
			binding := *operation.HTTP
			operations[i].HTTP = &binding
		}
	}
	return operations
}

var pathPlaceholder = regexp.MustCompile(`\{([^}]+)\}`)

// Validate reports catalog mistakes that would make generated surfaces drift or
// become ambiguous.
func Validate() error {
	ids := make(map[string]struct{}, len(registry))
	commands := make(map[string]string, len(registry))
	routes := make(map[string]string, len(registry))
	tools := make(map[string]string, len(registry))
	for _, operation := range registry {
		if operation.ID == "" || operation.Category == "" || operation.Summary == "" || operation.Description == "" {
			return fmt.Errorf("operation %q has incomplete descriptive metadata", operation.ID)
		}
		if _, exists := ids[operation.ID]; exists {
			return fmt.Errorf("duplicate operation id %q", operation.ID)
		}
		ids[operation.ID] = struct{}{}
		if operation.CLI != "" {
			command := strings.Fields(operation.CLI)[0]
			if previous, exists := commands[operation.CLI]; exists {
				return fmt.Errorf("operations %q and %q have duplicate CLI synopsis %q", previous, operation.ID, operation.CLI)
			}
			if strings.HasPrefix(command, "-") {
				return fmt.Errorf("operation %q has invalid CLI command %q", operation.ID, command)
			}
			commands[operation.CLI] = operation.ID
		}
		if operation.HTTP != nil {
			routeKey := strings.ToUpper(operation.HTTP.Method) + " " + operation.HTTP.Path
			if previous, exists := routes[routeKey]; exists {
				return fmt.Errorf("operations %q and %q have duplicate HTTP route %q", previous, operation.ID, routeKey)
			}
			routes[routeKey] = operation.ID
			pathParameters := make(map[string]bool)
			for _, parameter := range operation.Parameters {
				if parameter.Location == PathParameter {
					pathParameters[parameter.Name] = parameter.Required
				}
			}
			for _, match := range pathPlaceholder.FindAllStringSubmatch(operation.HTTP.Path, -1) {
				if !pathParameters[match[1]] {
					return fmt.Errorf("operation %q path placeholder %q lacks a required path parameter", operation.ID, match[1])
				}
				delete(pathParameters, match[1])
			}
			if len(pathParameters) != 0 {
				names := make([]string, 0, len(pathParameters))
				for name := range pathParameters {
					names = append(names, name)
				}
				sort.Strings(names)
				return fmt.Errorf("operation %q has path parameters absent from route: %s", operation.ID, strings.Join(names, ", "))
			}
		}
		if operation.MCPName != "" {
			if previous, exists := tools[operation.MCPName]; exists {
				return fmt.Errorf("operations %q and %q have duplicate MCP tool %q", previous, operation.ID, operation.MCPName)
			}
			tools[operation.MCPName] = operation.ID
		}
		parameterNames := make(map[string]struct{}, len(operation.Parameters))
		for _, parameter := range operation.Parameters {
			if _, exists := parameterNames[parameter.Name]; exists {
				return fmt.Errorf("operation %q has duplicate parameter %q", operation.ID, parameter.Name)
			}
			parameterNames[parameter.Name] = struct{}{}
		}
	}
	return nil
}
