package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestMissingEvidence(t *testing.T) {
	got := MissingEvidence([]string{"command", "output", "n"}, json.RawMessage(`{"command":"make","output":["", null],"n":0}`))
	if len(got) != 1 || !strings.Contains(got[0], "output") {
		t.Fatal(got)
	}
	if got := MissingEvidence([]string{"a"}, json.RawMessage(`"all good"`)); len(got) != 1 {
		t.Fatal(got)
	}
}
