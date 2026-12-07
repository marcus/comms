package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/marcus/comms/internal/httpapi"
)

// Issue 15: an empty identifier is a caller mistake and must say so, so a
// client can tell it from a server fault.
func TestEmptyReferencesAreInvalidArguments(t *testing.T) {
	dir, socket := startDaemon(t)
	ada := map[string]string{"COMMS_CONTEXT": dir + "/ada.json"}
	runJSON(t, socket, nil, "join", "ada", "--context", ada["COMMS_CONTEXT"])
	for _, tc := range []struct {
		args    []string
		message string
	}{
		{[]string{"react", "", "👍"}, "message id is required"},
		{[]string{"peek", ""}, "message id is required"},
		{[]string{"reply", "", "--body", "text"}, "message id is required"},
		{[]string{"read-through", ""}, "message id is required"},
		{[]string{"receipts", ""}, "message id is required"},
		{[]string{"thread", ""}, "message id is required"},
		{[]string{"topic", "get", ""}, "topic is required"},
		{[]string{"topic", "follow", ""}, "topic is required"},
		{[]string{"topic", "messages", ""}, "topic is required"},
		{[]string{"agent", "get", ""}, "agent is required"},
		{[]string{"agent", "retire", ""}, "agent is required"},
		{[]string{"--timeout", "1s", "agent", "wait", ""}, "agent is required"},
	} {
		code, stderr := runCode(t, socket, ada, append([]string{"--json"}, tc.args...)...)
		var envelope httpapi.ErrorEnvelope
		if err := json.Unmarshal([]byte(stderr), &envelope); err != nil {
			t.Fatalf("%v: stderr is not one error object: %q", tc.args, stderr)
		}
		if code != 2 || envelope.Error.Code != "invalid_argument" || !strings.Contains(envelope.Error.Message, tc.message) {
			t.Errorf("%v: exit=%d error=%+v, want exit 2 invalid_argument %q", tc.args, code, envelope.Error, tc.message)
		}
	}
}

func TestReactRejectsTheFlagFormWithUsage(t *testing.T) {
	dir, socket := startDaemon(t)
	ada := map[string]string{"COMMS_CONTEXT": dir + "/ada.json"}
	runJSON(t, socket, nil, "join", "ada", "--context", ada["COMMS_CONTEXT"])
	code, stderr := runCode(t, socket, ada, "react", "msg_example", "--reaction", "👍")
	if code != 2 || !strings.Contains(stderr, "react requires MESSAGE_ID REACTION [--remove]") {
		t.Fatalf("exit=%d stderr=%q", code, stderr)
	}
}
