package help

import (
	"strings"
	"testing"
)

// Help must name every parameter the way the command line accepts it. A flag
// that the synopsis does not have is a flag the CLI rejects.
func TestCommandHelpLabelsMatchSynopsis(t *testing.T) {
	for _, op := range Operations() {
		if op.CLI == "" {
			continue
		}
		words := synopsisWords(op.CLI)
		has := func(word string) bool {
			for _, candidate := range words {
				if candidate == word {
					return true
				}
			}
			return false
		}
		for _, parameter := range op.Parameters {
			label := formatParameterLabel(parameter, op.CLI)
			if positional, ok := strings.CutSuffix(label, " (positional)"); ok {
				if !strings.Contains(op.CLI, positional) {
					t.Errorf("%s: %s is labelled %q, absent from synopsis %q", op.ID, parameter.Name, label, op.CLI)
				}
				continue
			}
			flagName, _, _ := strings.Cut(label, " ")
			if !strings.HasPrefix(flagName, "--") || !has(flagName) {
				t.Errorf("%s: %s is labelled %q, but synopsis %q has no such flag", op.ID, parameter.Name, label, op.CLI)
			}
		}
	}
}

func TestCommandHelpShowsPositionalsNotInventedFlags(t *testing.T) {
	for _, tc := range []struct {
		command []string
		want    []string
		reject  []string
	}{
		{[]string{"react"}, []string{"MESSAGE_ID (positional)", "REACTION (positional)", "--remove"}, []string{"--reaction"}},
		{[]string{"send"}, []string{"@AGENT (positional)", "@AGENT ... (positional)"}, []string{"--agent ", "--agents"}},
		{[]string{"publish"}, []string{"TOPIC (positional)", "--title TEXT"}, []string{"--topic"}},
		{[]string{"search"}, []string{"QUERY (positional)", "--topic TOPIC"}, []string{"--query"}},
		{[]string{"join"}, []string{"HANDLE (positional)"}, []string{"--handle"}},
		{[]string{"topic", "create"}, []string{"NAME (positional)"}, []string{"--name"}},
		{[]string{"topic", "ensure"}, []string{"--name NAME"}, []string{"NAME (positional)"}},
		{[]string{"agents"}, []string{"--all "}, []string{"--include-retired"}},
		{[]string{"agent", "update"}, []string{"AGENT (positional)", "--handle HANDLE"}, nil},
	} {
		text, err := CommandHelp("comms", tc.command...)
		if err != nil {
			t.Fatal(err)
		}
		_, parameters, _ := strings.Cut(text, "Parameters / Flags:")
		for _, want := range tc.want {
			if !strings.Contains(parameters, want) {
				t.Errorf("%v help omits %q:\n%s", tc.command, want, parameters)
			}
		}
		for _, reject := range tc.reject {
			if strings.Contains(parameters, reject) {
				t.Errorf("%v help still shows %q:\n%s", tc.command, reject, parameters)
			}
		}
	}
}

// The CLI spelling is a rendering hint; capability JSON keeps its shape.
func TestCLISpellingStaysOutOfCapabilities(t *testing.T) {
	data, err := CapabilitiesJSON()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), `"CLI"`) || strings.Contains(string(data), "@AGENT ...\"") {
		t.Fatal("parameter CLI spelling leaked into capabilities")
	}
}
