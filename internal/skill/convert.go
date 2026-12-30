package skill

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"zmora/internal/core"
)

// Upstream says where foreign text comes from and what it needs here. The caller
// has to know: upstream files do not state it, and guessing a licence or a
// capability would be worse than asking.
type Upstream struct {
	Source   string   // like "example (someone), https://..."
	Licence  string   // like MIT
	Notice   string   // the full licence text with its copyright line
	Author   string   // upstream author; defaults to Source
	Version  string   // defaults to 1.0.0
	Tier     string   // defaults to orchestrator
	Needs    []string // defaults to read
	Evidence []string
}

// Convert turns an upstream file into ours: a SKILL.md with name and description
// (the common agent-skill format, as in pstack), or a playbook that is a "# Playbook: Title"
// heading over a checklist. The body is kept word for word. The result is always
// an untested draft: a person reads it and sets status to active.
func Convert(p, text string, up Upstream) (string, error) {
	if up.Source == "" || up.Licence == "" || strings.TrimSpace(up.Notice) == "" {
		return "", errors.New("upstream text needs its source, licence and licence notice")
	}
	return convert(p, text, up)
}

// ConvertOwn is Convert for text of the person's own, which has no licence to
// keep: what they wrote for another program.
func ConvertOwn(p, text, author string) (string, error) {
	return convert(p, text, Upstream{Author: author})
}

func convert(p, text string, up Upstream) (string, error) {
	def := func(v, d string) string {
		if v == "" {
			return d
		}
		return v
	}
	s := Skill{Version: def(up.Version, "1.0.0"), Status: Draft, Tier: core.NormalizeTier(def(up.Tier, core.TierOrchestrator)), Needs: up.Needs, Evidence: up.Evidence,
		Author: def(up.Author, up.Source), Eval: Untested, Source: up.Source, Licence: up.Licence, Notice: up.Notice}
	if s.Needs == nil {
		s.Needs = []string{"read"}
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.HasPrefix(text, "---\n") {
		front, body, err := split(text)
		if err != nil {
			return "", err
		}
		vals, bad := frontmatter(front, []string{"name", "description"})
		if len(bad) > 0 {
			return "", errors.New(strings.Join(bad, "; "))
		}
		s.Kind, s.Name, s.Description, s.Body = KindSkill, vals["name"].s, vals["description"].s, body
	} else {
		first, _, _ := strings.Cut(text, "\n")
		title, ok := strings.CutPrefix(first, "# Playbook:")
		if !ok {
			return "", errors.New(`neither frontmatter nor a "# Playbook:" heading`)
		}
		s.Kind, s.Body = KindPlaybook, text
		s.Name = strings.TrimSuffix(path.Base(p), ".md")
		s.Description = "Playbook: " + strings.TrimSpace(title)
	}
	out := Render(s)
	back, err := Parse(out)
	if err != nil {
		return "", err
	}
	if back.Body != s.Body {
		return "", fmt.Errorf("%s: the body did not survive conversion", p)
	}
	return out, nil
}
