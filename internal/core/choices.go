package core

import (
	"encoding/json"
	"strings"
	"unicode"
)

const (
	maxChoices = 6
	maxLabel   = 80  // letters
	maxAbout   = 200 // letters
)

// Choice is one ready answer to a question of a task. It is plain text, and picking it
// is the same as typing its label: it approves nothing and grants nothing.
type Choice struct {
	Label string `json:"label"`
	About string `json:"about,omitempty"`
}

// Choices reads what a model wrote. What does not fit leaves the question without
// buttons, never without the question: some of the choices only would mislead.
type Choices []Choice

func (c *Choices) UnmarshalJSON(b []byte) error {
	*c = nil
	var text string // some models put a list in quotes
	if json.Unmarshal(b, &text) == nil {
		b = []byte(text)
	}
	var raw []json.RawMessage
	if json.Unmarshal(b, &raw) != nil || len(raw) < 2 || len(raw) > maxChoices {
		return nil
	}
	var out Choices
	had := map[string]bool{}
	for _, r := range raw {
		var x Choice
		if json.Unmarshal(r, &x.Label) != nil && json.Unmarshal(r, &x) != nil {
			return nil
		}
		x.Label, x.About = oneLine(x.Label), oneLine(x.About)
		if n := len([]rune(x.Label)); n == 0 || n > maxLabel || had[strings.ToLower(x.Label)] {
			return nil
		}
		if r := []rune(x.About); len(r) > maxAbout {
			x.About = string(r[:maxAbout]) + "..."
		}
		had[strings.ToLower(x.Label)] = true
		out = append(out, x)
	}
	*c = out
	return nil
}

// oneLine leaves out what cannot be seen, so that what is read is what is sent.
func oneLine(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if !unicode.IsPrint(r) || r == '\uFFFD' {
			return -1
		}
		return r
	}, s)
	return strings.Join(strings.Fields(s), " ")
}

// Asked is a task's question with its choices, for whoever reads it as text.
func Asked(t Task) string {
	if len(t.Choices) == 0 {
		return t.Detail
	}
	var b strings.Builder
	b.WriteString(t.Detail)
	for _, c := range t.Choices {
		b.WriteString("\n- " + c.Label)
		if c.About != "" {
			b.WriteString(": " + c.About)
		}
	}
	return b.String()
}
