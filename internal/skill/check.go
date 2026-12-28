package skill

import (
	"errors"
	"fmt"
	"strings"

	"zmora/internal/core"
)

// Brief is a delegation brief as far as skills are concerned. Evidence names the
// fields its report must carry.
type Brief struct {
	Profile  string
	Spec     core.Spec
	Evidence []string
}

var rank = map[string]int{core.TierLocal: 1, core.TierLight: 2, core.TierWorker: 3, core.TierOrchestrator: 3, core.TierDeep: 4}

// Check returns why these skills cannot go with this brief; none means they can.
// refs are name@version. It only ever refuses: a skill never adds a capability.
func (l *Library) Check(b Brief, refs []string) []string {
	var bad []string
	seen := map[string]bool{}
	tier, _ := core.Route(b.Spec) // where it will really run
	for _, ref := range refs {
		add := func(format string, a ...any) { bad = append(bad, ref+": "+fmt.Sprintf(format, a...)) }
		e, err := l.ref(b.Profile, ref)
		if err != nil {
			bad = append(bad, err.Error())
			continue
		}
		if seen[e.Name] {
			add("%s is attached twice", e.Name)
		}
		seen[e.Name] = true
		switch e.Status {
		case Active:
		case Draft:
			add("is a draft; drafts run only in evaluations")
		default:
			add("is %s", e.Status)
		}
		if (e.Tier == core.TierOrchestrator && tier != core.TierOrchestrator) || rank[tier] < rank[e.Tier] {
			add("needs the %s tier, and this task runs on %s", e.Tier, tier)
		}
		for _, n := range e.Needs {
			if !granted(b.Spec, tier, n) {
				add("needs the %s capability, which the brief does not grant", n)
			}
		}
		for _, f := range e.Evidence {
			if !in(f, b.Evidence) {
				add("needs %q as evidence, which the brief does not ask for", f)
			}
		}
	}
	return bad
}

// granted follows core.ToolProblem, which has the last word when a tool is called.
func granted(sp core.Spec, tier, need string) bool {
	if tier == core.TierOrchestrator {
		return false // it has no tools of its own
	}
	caps := core.Normalize(sp).Capabilities
	return in(need, caps) || (need == core.ClassExternalRead && in("web-read", caps))
}

// EvidenceFor lists the fields these skills want, for building a brief.
func (l *Library) EvidenceFor(profile string, refs []string) []string {
	var out []string
	for _, ref := range refs {
		e, _ := l.ref(profile, ref)
		for _, f := range e.Evidence {
			if !in(f, out) {
				out = append(out, f)
			}
		}
	}
	return out
}

// Attach is the whole step before dispatch: check, then the text for the brief and
// the event saying exactly which versions went in and how large they were.
func (l *Library) Attach(taskID string, b Brief, refs []string) (text string, ev core.Event, refused []string) {
	if refused = l.Check(b, refs); len(refused) > 0 {
		return "", ev, refused
	}
	var out strings.Builder
	at := Attached{Skills: []Pin{}}
	for _, ref := range refs {
		e, _ := l.ref(b.Profile, ref)
		t := e.ForBrief()
		out.WriteString(t)
		at.Skills = append(at.Skills, Pin{e.Name, e.Version, e.Hash, len(t), (len(t) + 3) / 4})
	}
	ev = event(b.Profile, EvAttached, at)
	ev.TaskID = taskID
	if _, err := l.step(ev); err != nil {
		return "", core.Event{}, []string{err.Error()}
	}
	return out.String(), ev, nil
}

// Rendered gives the text of an attached event again, for later steps and after a
// restart.
func (l *Library) Rendered(ev core.Event) (string, error) {
	p, err := decode[Attached](ev)
	if err != nil || ev.Type != EvAttached {
		return "", errors.New("not a skill.attached event")
	}
	var out strings.Builder
	for _, s := range p.Skills {
		_, e, err := l.named(ev.Profile, s.Name, s.Version, s.Hash)
		if err != nil {
			return "", err
		}
		out.WriteString(e.ForBrief())
	}
	return out.String(), nil
}

// ForBrief is what a worker sees: the body, labelled, without the frontmatter.
func (s Skill) ForBrief() string {
	return fmt.Sprintf("<skill name=%q version=%q hash=%q>\n%s\n</skill>\n", s.Name, s.Version, s.Hash[:12], strings.TrimSpace(s.Body))
}
