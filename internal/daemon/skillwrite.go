package daemon

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/skill"
)

// skill_list and skill_write: how the agent keeps what it learned as a skill
// and finds it again. The model writes instructions and names the tasks that
// show they work; the host writes the file format, the version and the
// author, and the learn loop checks the evidence against the log. In a
// trusted owner's task the skill goes into use at once (their standing
// scope; recorded, visible under Skills, retire/rollback there). Anybody
// else's waits as a proposal for the person.

type skillWrite struct {
	Name, Description, Body, Why, Kind, Tier, Needs, Evidence, Tasks string
}

func (e *Engine) skillList(t core.Task, name string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	lib := e.learned.Skills()
	if name = strings.TrimSpace(name); name != "" {
		cur, ok := lib.Current(t.Profile, name)
		if !ok {
			return "", fmt.Errorf("there is no skill called %s in use here", name)
		}
		tally := lib.Runs(t.Profile, cur.Hash)
		return fmt.Sprintf("%s (%s, %s tier or above, needs %s; used in %d finished tasks, %d passed)\n%s\n\n%s",
			cur.Ref(), cur.Kind, cur.Tier, cmp.Or(strings.Join(cur.Needs, ", "), "nothing"),
			tally.Runs, tally.Passed, cur.Description, strings.TrimSpace(cur.Body)), nil
	}
	var lines []string
	for _, x := range lib.List(t.Profile) {
		if !x.Current || x.Status != skill.Active {
			continue
		}
		tally := lib.Runs(t.Profile, x.Hash)
		lines = append(lines, fmt.Sprintf("- %s (%s, %s tier or above, needs %s; %d/%d passed): %s",
			x.Name, x.Kind, x.Tier, cmp.Or(strings.Join(x.Needs, ", "), "nothing"), tally.Passed, tally.Runs, x.Description))
	}
	for _, p := range e.learned.Proposals(t.Profile) {
		if p.Status == learn.StatusDraft || p.Status == learn.StatusEvaluated {
			lines = append(lines, fmt.Sprintf("- %s@%s is a proposal waiting for %s to decide: %s", p.Skill, p.To, t.Profile, p.Why))
		}
	}
	if len(lines) == 0 {
		return "no skills are kept here yet; skill_write keeps the first one", nil
	}
	return strings.Join(lines, "\n"), nil
}

func csv(s string) []string {
	var out []string
	for _, x := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' }) {
		if !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	return out
}

// bumpMinor is the next version of a skill being updated.
func bumpMinor(v string) string {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return "1.0.0"
	}
	n, _ := strconv.Atoi(parts[1])
	return fmt.Sprintf("%s.%d.0", parts[0], n+1)
}

func (e *Engine) skillWriteTool(t core.Task, in skillWrite) (string, error) {
	name := strings.TrimSpace(in.Name)
	body := strings.TrimSpace(in.Body)
	desc := strings.Join(strings.Fields(in.Description), " ")
	if len(desc) > 300 {
		desc = strings.ToValidUTF8(desc[:300], "")
	}
	tasks := csv(in.Tasks)
	if !slices.Contains(tasks, t.ID) {
		tasks = append([]string{t.ID}, tasks...)
	}
	if len(tasks) > 20 {
		tasks = tasks[:20]
	}
	var ref, hash string
	var already bool
	err := e.record(func() ([]core.Event, error) {
		lib := e.learned.Skills()
		for _, p := range e.learned.Proposals(t.Profile) {
			if p.Skill == name && (p.Status == learn.StatusDraft || p.Status == learn.StatusEvaluated) {
				if draft, ok := lib.ByHash(t.Profile, p.ToHash); ok && strings.TrimSpace(draft.Body) == body {
					ref, hash = name+"@"+p.To, p.ToHash // this same write, run again after a crash
					return nil, nil
				}
				return nil, fmt.Errorf("%s@%s is already a proposal waiting for %s to decide under Skills; do not pile up another", name, p.To, t.Profile)
			}
		}
		cur, exists := lib.Current(t.Profile, name)
		if exists && strings.TrimSpace(cur.Body) == body {
			ref, already = cur.Ref(), true
			return nil, nil
		}
		version, parent := "1.0.0", ""
		kind := cmp.Or(strings.TrimSpace(in.Kind), skill.KindSkill)
		tier := cmp.Or(strings.TrimSpace(in.Tier), core.TierWorker)
		needs := csv(in.Needs)
		evidence := csv(in.Evidence)
		if exists {
			version, parent = bumpMinor(cur.Version), cur.Version
			// An update keeps the shape of what it replaces unless it says
			// otherwise, and may not drop required evidence (learn checks).
			kind = cmp.Or(strings.TrimSpace(in.Kind), cur.Kind)
			tier = cmp.Or(strings.TrimSpace(in.Tier), cur.Tier)
			if len(needs) == 0 {
				needs = cur.Needs
			}
			if len(evidence) == 0 {
				evidence = cur.Evidence
			}
			if desc == "" {
				desc = cur.Description
			}
		}
		if len(needs) == 0 {
			needs = []string{"read", "work"}
		}
		var b strings.Builder
		fmt.Fprintf(&b, "---\nname: %s\nversion: %s\nkind: %s\ndescription: %s\nstatus: draft\ntier: %s\nneeds: [%s]\n",
			name, version, kind, desc, tier, strings.Join(needs, ", "))
		if len(evidence) > 0 {
			fmt.Fprintf(&b, "evidence: [%s]\n", strings.Join(evidence, ", "))
		}
		fmt.Fprintf(&b, "author: agent:%s\n", t.ID)
		if parent != "" {
			fmt.Fprintf(&b, "parent: %s\n", parent)
		}
		fmt.Fprintf(&b, "eval: untested\n---\n%s\n", body)
		evs, err := e.learned.Propose(learn.Config{Drafting: true}, t.Profile, learn.Draft{
			Target: learn.TargetSkill, Text: b.String(), Author: "agent:" + t.ID,
			Why: strings.TrimSpace(in.Why), Class: learn.Worked, Tasks: tasks})
		if err == nil {
			ref, hash = name+"@"+version, skill.Hash(b.String())
		}
		return evs, err
	})
	if err != nil {
		return "", err
	}
	if already {
		return ref + " already says exactly this; nothing changed", nil
	}
	e.mu.Lock()
	proposal, found := e.learned.ProposalOf(t.Profile, hash)
	e.mu.Unlock()
	if !found {
		return "", fmt.Errorf("%s was recorded but its proposal could not be found", ref)
	}
	if !e.trustedNow(t) {
		return fmt.Sprintf("%s is kept as a proposal (%s) with its evidence tasks; %s decides under Skills, and it is not in use until they do", ref, proposal.ID, t.Profile), nil
	}
	// Trusted owner scope: adopt now, on the record. By is the person whose
	// standing scope this is; why names the drafting task, so the Skills
	// page and the log say exactly who wrote it and on what evidence.
	err = e.record(func() ([]core.Event, error) {
		for _, x := range e.learned.Proposals(t.Profile) {
			if x.ID == proposal.ID {
				return one(e.learned.AdoptUntried(t.Profile, x.ID, x.Hash, t.Profile,
					fmt.Sprintf("adopted at once under %s's trusted scope; drafted by agent:%s from %s", t.Profile, t.ID, strings.Join(tasks, ", "))))
			}
		}
		return nil, fmt.Errorf("the proposal for %s could not be found to adopt", ref)
	})
	if err != nil {
		return "", fmt.Errorf("%s is kept as a proposal but could not be adopted: %w", ref, err)
	}
	e.noteChange(t.Profile, "the agent in task %s kept the skill %s, in use now; retire or roll it back under Skills", t.ID, ref)
	return fmt.Sprintf("%s is kept and in use now. Name it in a brief's skills to give it to a helper, or skill_list %s to read it. %s can retire or roll it back under Skills.", ref, name, t.Profile), nil
}
