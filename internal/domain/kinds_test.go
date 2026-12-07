package domain

import (
	"errors"
	"strings"
	"testing"
)

func TestKindFilterNoneIsValidOnlyInFilters(t *testing.T) {
	for _, filter := range []string{"", "ready", "_none", "ready,_none", "_none,ready,blocked"} {
		if err := ValidateMessageKinds(filter); err != nil {
			t.Errorf("filter %q: %v", filter, err)
		}
	}
	for _, filter := range []string{"ready,", ",_none", "_none,,ready", "_None", "_nope", "_none "} {
		if err := ValidateMessageKinds(filter); !errors.Is(err, ErrInvalid) {
			t.Errorf("filter %q accepted: %v", filter, err)
		}
	}
	// The hint names the reserved label so a caller can repair the filter.
	if err := ValidateMessageKinds("ready,"); err == nil || !strings.Contains(err.Error(), KindFilterNone) {
		t.Errorf("empty label hint=%v", err)
	}
	// A stored kind can never equal the reserved label.
	err := ValidateMessageKind(KindFilterNone)
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "reserved for filters") {
		t.Fatalf("message kind %q: %v", KindFilterNone, err)
	}
	for _, kind := range []string{"", "none", "ready", "custom.result"} {
		if err := ValidateMessageKind(kind); err != nil {
			t.Errorf("kind %q: %v", kind, err)
		}
	}
}
