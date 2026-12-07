package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestConversationParticipantsInJSONAndHumanOutput(t *testing.T) {
	iso := newIsolatedRoots(t)
	start := inProcessAutoStart(t)
	run := func(args ...string) string {
		t.Helper()
		var out, err bytes.Buffer
		code := Run(Env{Args: append([]string{"--socket", iso.socket}, args...), Stdout: &out, Stderr: &err, Stdin: strings.NewReader(""), Getenv: iso.getenv(nil), StartDaemon: start})
		if code != 0 || err.Len() != 0 {
			t.Fatalf("%v: exit=%d %s", args, code, err.String())
		}
		return out.String()
	}
	type topicJSON struct {
		ID           string `json:"id"`
		Name         string `json:"name"`
		Kind         string `json:"kind"`
		Participants []struct {
			ID     string `json:"id"`
			Handle string `json:"handle"`
		} `json:"participants"`
	}
	data := func(args ...string) json.RawMessage {
		t.Helper()
		var envelope struct{ Data json.RawMessage }
		if err := json.Unmarshal([]byte(run(append([]string{"--json"}, args...)...)), &envelope); err != nil {
			t.Fatal(err)
		}
		return envelope.Data
	}
	for _, handle := range []string{"ada", "brook", "cleo"} {
		run("join", handle, "--context", iso.root+"/"+handle+".json")
	}
	run("topic", "create", "launch-notes")
	run("--as", "ada", "topic", "follow", "launch-notes")
	run("--as", "brook", "topic", "follow", "launch-notes")

	var sent struct {
		ID      string    `json:"id"`
		TopicID string    `json:"topic_id"`
		Topic   topicJSON `json:"topic"`
	}
	if err := json.Unmarshal(data("--as", "ada", "send", "@brook", "--title", "pair", "--body", "direct body"), &sent); err != nil {
		t.Fatal(err)
	}
	// Existing fields keep their values; participants is purely additive.
	if !strings.HasPrefix(sent.Topic.Name, "direct:agt_") || sent.Topic.Kind != "direct" || sent.Topic.ID != sent.TopicID {
		t.Fatalf("existing topic fields changed: %+v", sent.Topic)
	}
	if len(sent.Topic.Participants) != 2 {
		t.Fatalf("participants=%+v", sent.Topic.Participants)
	}
	handles := map[string]bool{}
	for _, participant := range sent.Topic.Participants {
		if !strings.HasPrefix(participant.ID, "agt_") || !strings.Contains(sent.Topic.Name, participant.ID) {
			t.Fatalf("participant ID is not the stable ID in the name: %+v", sent.Topic)
		}
		handles[participant.Handle] = true
	}
	if !handles["ada"] || !handles["brook"] {
		t.Fatalf("handles=%v", handles)
	}
	// The raw name remains a valid reference.
	var byName topicJSON
	if err := json.Unmarshal(data("topic", "get", sent.Topic.Name), &byName); err != nil || byName.ID != sent.TopicID || len(byName.Participants) != 2 {
		t.Fatalf("topic get by name=%+v %v", byName, err)
	}

	data("--as", "ada", "send", "@brook", "@cleo", "--title", "trio", "--body", "group body")
	var published struct {
		Topic json.RawMessage `json:"topic"`
	}
	if err := json.Unmarshal(data("--as", "ada", "publish", "launch-notes", "--title", "broadcast", "--body", "public body"), &published); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(published.Topic), "participants") {
		t.Fatalf("public topic gained participants: %s", published.Topic)
	}

	var listed struct {
		Items []topicJSON `json:"items"`
	}
	if err := json.Unmarshal(data("--as", "brook", "topics", "--include-direct"), &listed); err != nil || len(listed.Items) != 3 {
		t.Fatalf("topics=%+v %v", listed, err)
	}
	for _, topic := range listed.Items {
		want := map[string]int{"public": 0, "direct": 2, "group": 3}[topic.Kind]
		if len(topic.Participants) != want {
			t.Fatalf("listed %s topic participants=%+v", topic.Kind, topic.Participants)
		}
	}

	// Human output names people instead of printing stable IDs as a name, and
	// keeps the stable topic ID.
	inbox := run("--as", "brook", "inbox")
	if strings.Contains(inbox, "direct:agt_") || strings.Contains(inbox, "group:") {
		t.Fatalf("human inbox still shows raw conversation names:\n%s", inbox)
	}
	for _, want := range []string{"topic:" + sent.TopicID + " (", "@ada", "@brook", "; direct)", "@cleo", "; group)", "(launch-notes; public)"} {
		if !strings.Contains(inbox, want) {
			t.Fatalf("human inbox lacks %q:\n%s", want, inbox)
		}
	}
	topics := run("--as", "brook", "topics", "--include-direct")
	if strings.Contains(topics, "direct:agt_") || !strings.Contains(topics, "(direct)\t"+sent.TopicID+"\n") || !strings.Contains(topics, "(group)\t") || !strings.Contains(topics, "launch-notes\ttop_") {
		t.Fatalf("human topics:\n%s", topics)
	}

	// A rename is reflected on the next read of the same message.
	run("agent", "update", "brook", "--handle", "brook-reviewer")
	var peeked struct {
		Topic topicJSON `json:"topic"`
	}
	if err := json.Unmarshal(data("peek", sent.ID), &peeked); err != nil {
		t.Fatal(err)
	}
	renamed := false
	for _, participant := range peeked.Topic.Participants {
		renamed = renamed || participant.Handle == "brook-reviewer"
	}
	if !renamed || peeked.Topic.Name != sent.Topic.Name {
		t.Fatalf("after rename=%+v", peeked.Topic)
	}
}

// A newer CLI against an older service receives no participants and must keep
// the previous rendering.
func TestHumanTopicRenderingWithoutParticipants(t *testing.T) {
	var out bytes.Buffer
	message := map[string]any{"id": "msg_example", "body": "hello", "topic_id": "top_example", "topic": map[string]any{"id": "top_example", "name": "direct:agt_a.agt_b", "kind": "direct"}}
	if err := renderHuman(&out, message, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "topic:top_example (direct:agt_a.agt_b; direct)") {
		t.Fatalf("message header=%q", out.String())
	}
	out.Reset()
	if err := renderHuman(&out, map[string]any{"id": "top_example", "name": "direct:agt_a.agt_b", "kind": "direct"}, false); err != nil {
		t.Fatal(err)
	}
	if out.String() != "direct:agt_a.agt_b\ttop_example\n" {
		t.Fatalf("topic line=%q", out.String())
	}
}
