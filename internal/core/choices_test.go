package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestChoicesTakeOnlyWhatCanBeShown(t *testing.T) {
	long := strings.Repeat("x", 81)
	for in, want := range map[string]string{
		`["9","14"]`: "9|14",
		`[{"label":"A","about":"first"},{"label":"B"}]`: "A|B",
		`"[\"A\",\"B\"]"`:                        "A|B", // a list in quotes
		`["only one"]`:                           "",
		`["1","2","3","4","5","6","7"]`:          "",
		`["Same","same"]`:                        "", // nobody could tell them apart
		`["","B"]`:                               "",
		`["` + long + `","B"]`:                   "",
		`[1,2]`:                                  "",
		`{"label":"A"}`:                          "",
		`null`:                                   "",
		"[\"Yes\\u202eon\",\"No\\u200b\\nway\"]": "Yeson|No way", // nothing unseen gets through
		`["\u200b","B"]`:                         "",
	} {
		var a Action
		if err := json.Unmarshal([]byte(`{"kind":"blocked","reason":"which?","choices":`+in+`}`), &a); err != nil || a.Reason != "which?" {
			t.Errorf("%s: the question is lost: %v", in, err)
		}
		var got []string
		for _, c := range a.Choices {
			got = append(got, c.Label)
		}
		if strings.Join(got, "|") != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}
