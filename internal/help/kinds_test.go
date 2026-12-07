package help

import (
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestMessageKindAndNullableReplyTitleContract(t *testing.T) {
	paths := OpenAPIDocument()["paths"].(map[string]any)
	for _, path := range []string{"/v1/messages", "/v1/direct-messages", "/v1/messages/{message}/replies"} {
		op := paths[path].(map[string]any)["post"].(map[string]any)
		schema := op["requestBody"].(map[string]any)["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
		properties := schema["properties"].(map[string]any)
		kind := properties["kind"].(map[string]any)
		if kind["maxLength"] != 64 || kind["pattern"] != "^([a-z0-9][a-z0-9_.-]{0,63})?$" {
			t.Fatalf("kind contract=%#v", kind)
		}
		title := properties["title"].(map[string]any)
		if path == "/v1/messages/{message}/replies" && !reflect.DeepEqual(title["type"], []string{"string", "null"}) {
			t.Fatalf("reply title=%#v", title)
		}
	}
	for _, path := range []string{"/v1/inbox", "/v1/wait"} {
		op := paths[path].(map[string]any)["get"].(map[string]any)
		found := false
		for _, raw := range op["parameters"].([]any) {
			parameter := raw.(map[string]any)
			if parameter["name"] == "kind" {
				found = true
				description, _ := parameter["description"].(string)
				if !strings.Contains(description, "_none") {
					t.Fatalf("%s kind filter omits the reserved label: %q", path, description)
				}
			}
		}
		if !found {
			t.Fatalf("%s missing kind", path)
		}
	}
}

// Agents learn kinds from generated text, so every surface must say that a
// filter skips unlabelled messages and model labelled sends.
func TestKindGuidanceCoversUnlabelledMessages(t *testing.T) {
	for _, command := range [][]string{{"inbox"}, {"wait"}, {"publish"}, {"send"}, {"reply"}} {
		text, err := CommandHelp("comms", command...)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(text, "_none") || !strings.Contains(text, "without a kind") {
			t.Errorf("comms %s --help omits unlabelled-message guidance:\n%s", command[0], text)
		}
	}
	instructions := InstructionsText()
	for _, want := range []string{
		"A kind filter never returns a message sent without a kind",
		"--kind ready,blocked,_none",
		"--title 'Review ready' --kind ready",
		"--title 'Briefing' --kind task",
	} {
		if !strings.Contains(instructions, want) {
			t.Errorf("instructions omit %q", want)
		}
	}
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"`_none`", "wait --kind ready,blocked,_none"} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("README omits %q", want)
		}
	}
	// Every example that sends a message carries a kind.
	for _, example := range AgentInstructions().Examples {
		sends := strings.Contains(example, "comms publish ") || strings.Contains(example, "comms send ") || strings.Contains(example, "comms reply ")
		if sends && !strings.Contains(example, "--kind ") {
			t.Errorf("example sends without a kind: %s", example)
		}
	}
}
