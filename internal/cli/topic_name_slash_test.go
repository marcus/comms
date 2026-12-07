package cli

import "testing"

// A topic created with a slash in its name must stay usable by that name.
func TestTopicNameWithSlashThroughCLI(t *testing.T) {
	dir, socket := startDaemon(t)
	ada := map[string]string{"COMMS_CONTEXT": dir + "/ada.json"}
	runJSON(t, socket, nil, "join", "ada", "--context", ada["COMMS_CONTEXT"])
	created := runJSON(t, socket, ada, "topic", "create", "team/build")
	runJSON(t, socket, ada, "topic", "follow", "team/build")
	if got := stringValue(t, runJSON(t, socket, ada, "topic", "get", "team/build"), "id"); got != stringValue(t, created, "id") {
		t.Fatalf("topic get by name returned %q", got)
	}
	runJSON(t, socket, ada, "publish", "team/build", "--title", "Nightly", "--kind", "status", "--body", "Green")
	if items := arrayValue(t, runJSON(t, socket, ada, "topic", "messages", "team/build"), "items"); len(items) != 1 {
		t.Fatalf("topic messages by name: %v", items)
	}
	if items := arrayValue(t, runJSON(t, socket, ada, "observe", "--topic", "team/build"), "items"); len(items) != 1 {
		t.Fatalf("observe by name: %v", items)
	}
}
