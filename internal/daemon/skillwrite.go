package daemon

import (
	"cmp"
	"encoding/json"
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
// trusted owner's task, written by a paid model, the skill goes into use
// at once (their standing scope; recorded, visible under Skills,
// retire/rollback there). Written by a free/local model — which can serve
// a worker-tier task on fallback or a model lock, so the tier label does
// not say who wrote it — it stays a proposal for the person, as does
// anybody else's. The authoring provider/model/billing is recorded on
// the skill file and the proposal either way.

type skillWrite struct {
	Name, Description, Body, Why, Kind, Tier, Needs, Evidence, Tasks string
}

func (e *Engine) skillList(t core.Task, name string) (string, error) {
	if name = strings.TrimSpace(name); name != "" {
		// Reading a skill to use it is reuse, and counts: pinned by the
		// brief or read here, the tally and the outcome follow the task.
		// (Before this, a chat that read the skill and did the work left
		// the tally at 0/0, however much the reuse saved.)
		err := e.record(func() ([]core.Event, error) {
			lib := e.learned.Skills()
			cur, ok := lib.Current(t.Profile, name)
			if !ok {
				return nil, fmt.Errorf("there is no skill called %s in use here", name)
			}
			if lib.Used(t.ID, cur.Hash) {
				return nil, nil // pinned already, or read before: counted once
			}
			return one(lib.Reuse(t.Profile, t.ID, cur, "skill_list"))
		})
		if err != nil {
			return "", err
		}
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	lib := e.learned.Skills()
	if name != "" {
		cur, ok := lib.Current(t.Profile, name)
		if !ok {
			return "", fmt.Errorf("there is no skill called %s in use here", name)
		}
		tally := lib.Runs(t.Profile, cur.Hash)
		var earlier []string
		for _, x := range lib.List(t.Profile) {
			if x.Name == name && x.Hash != cur.Hash && x.Status != skill.Draft {
				earlier = append(earlier, x.Ref())
			}
		}
		kept := ""
		if len(earlier) > 0 {
			kept = "; earlier versions kept: " + strings.Join(earlier, ", ")
		}
		by := ""
		if plain := cur.Authoring.Plain(); plain != "" {
			by = "; " + plain
		}
		return fmt.Sprintf("%s (%s, %s tier or above, needs %s; used in %d finished tasks, %d passed%s%s)\n%s\n\n%s",
			cur.Ref(), cur.Kind, cur.Tier, cmp.Or(strings.Join(cur.Needs, ", "), "nothing"),
			tally.Runs, tally.Passed, kept, by, cur.Description, strings.TrimSpace(cur.Body)), nil
	}
	var lines []string
	for _, x := range lib.List(t.Profile) {
		if !x.Current || x.Status != skill.Active {
			continue
		}
		tally := lib.Runs(t.Profile, x.Hash)
		by := ""
		if plain := x.Authoring.Plain(); plain != "" {
			by = "; " + plain
		}
		lines = append(lines, fmt.Sprintf("- %s (%s, %s tier or above, needs %s; %d/%d passed%s): %s",
			x.Name, x.Kind, x.Tier, cmp.Or(strings.Join(x.Needs, ", "), "nothing"), tally.Passed, tally.Runs, by, x.Description))
	}
	for _, p := range e.learned.Proposals(t.Profile) {
		if p.Status == learn.StatusDraft || p.Status == learn.StatusEvaluated {
			by := ""
			if plain := p.Authoring.Plain(); plain != "" {
				by = " (" + plain + ")"
			}
			lines = append(lines, fmt.Sprintf("- %s@%s is a proposal waiting for %s to decide%s: %s", p.Skill, p.To, t.Profile, by, p.Why))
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
	authoring := e.authoring(t)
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
		tier := core.NormalizeTier(cmp.Or(strings.TrimSpace(in.Tier), core.TierOrchestrator))
		needs := csv(in.Needs)
		evidence := csv(in.Evidence)
		if exists {
			version, parent = bumpMinor(cur.Version), cur.Version
			// An update keeps the shape of what it replaces unless it says
			// otherwise, and may not drop required evidence (learn checks).
			kind = cmp.Or(strings.TrimSpace(in.Kind), cur.Kind)
			tier = core.NormalizeTier(cmp.Or(strings.TrimSpace(in.Tier), cur.Tier))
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
		// Who actually wrote it, host-recorded: the gate below and the
		// Skills page read this, so a free/local author is visible and
		// never adopts itself on standing scope. Quoted, as Render does,
		// because a model name may hold characters frontmatter minds.
		for _, kv := range [][2]string{{"author_provider", authoring.Provider}, {"author_model", authoring.Model}, {"author_billing", authoring.Billing}} {
			if kv[1] != "" {
				q, _ := json.Marshal(kv[1])
				fmt.Fprintf(&b, "%s: %s\n", kv[0], q)
			}
		}
		if parent != "" {
			fmt.Fprintf(&b, "parent: %s\n", parent)
		}
		fmt.Fprintf(&b, "eval: untested\n---\n%s\n", body)
		evs, err := e.learned.Propose(learn.Config{Drafting: true}, t.Profile, learn.Draft{
			Target: learn.TargetSkill, Text: b.String(), Author: "agent:" + t.ID, Authoring: authoring,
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
	// The recorded author decides, not whoever re-presents the same
	// write after a crash: a free-authored proposal does not become
	// paid-authored because a paid model repeated it.
	if proposal.Authoring.Known() {
		authoring = proposal.Authoring
	}
	if !e.trustedNow(t) || t.Spec.DraftOnly || !authoring.Paid() {
		// A drafting task the harness made from trouble findings proposes
		// for review even in a trusted owner's name: nobody asked for
		// this skill yet, so nobody's standing scope adopts it. The same
		// holds for a free/local author, however trusted the task: the
		// local model can serve a worker-tier task on fallback, and
		// standing instructions from it are the person's call. Paid
		// authorship is what the instant path is for.
		by := ""
		if plain := authoring.Plain(); plain != "" {
			by = " (" + plain + ")"
		}
		if e.trustedNow(t) && !t.Spec.DraftOnly {
			e.noteChange(t.Profile, "the agent in task %s proposed the skill %s%s; it is not in use until %s approves it under Skills", t.ID, ref, by, t.Profile)
		}
		return fmt.Sprintf("%s is kept as a proposal (%s)%s with its evidence tasks; %s decides under Skills, and it is not in use until they do", ref, proposal.ID, by, t.Profile), nil
	}
	// Trusted owner scope, paid author: adopt now, on the record. By is
	// the person whose standing scope this is; why names the drafting
	// task and the authoring model, so the Skills page and the log say
	// exactly who wrote it and on what evidence.
	err = e.record(func() ([]core.Event, error) {
		for _, x := range e.learned.Proposals(t.Profile) {
			if x.ID == proposal.ID {
				return one(e.learned.AdoptUntried(t.Profile, x.ID, x.Hash, t.Profile,
					fmt.Sprintf("adopted at once under %s's trusted scope; drafted by agent:%s, %s, from %s", t.Profile, t.ID, authoring.Plain(), strings.Join(tasks, ", "))))
			}
		}
		return nil, fmt.Errorf("the proposal for %s could not be found to adopt", ref)
	})
	if err != nil {
		return "", fmt.Errorf("%s is kept as a proposal but could not be adopted: %w", ref, err)
	}
	e.noteChange(t.Profile, "the agent in task %s kept the skill %s (%s), in use now; retire or roll it back under Skills", t.ID, ref, authoring.Plain())
	return fmt.Sprintf("%s is kept and in use now. Name it in a brief's skills to give it to a helper, or skill_list %s to read it. %s can retire or roll it back under Skills.", ref, name, t.Profile), nil
}

// skillRevokeTool retires a skill in use, or drops its waiting proposal,
// from inside a task. Trusted owner scope only (an owner's task or their
// full-access seat, re-checked now; a plain seat is refused), recorded in
// the log with the task and the reason, and reversible by the person under
// Skills. Before this only the owner's UI could retire a skill, so an
// agent that found one wrong could not stop it being used.
func (e *Engine) skillRevokeTool(t core.Task, name, why string) (string, error) {
	name, why = strings.TrimSpace(name), strings.TrimSpace(why)
	if name == "" || why == "" {
		return "", fmt.Errorf("skill_revoke needs the skill's name and why it should stop being used")
	}
	if !e.trustedNow(t) || t.Spec.DraftOnly {
		return "", fmt.Errorf("skill_revoke: only an owner's task or a full-access seat can retire a skill")
	}
	var done string
	err := e.record(func() ([]core.Event, error) {
		lib := e.learned.Skills()
		if cur, ok := lib.Current(t.Profile, name); ok {
			// Every active version: retiring only the current one would
			// let the version before it quietly become current again.
			var evs []core.Event
			for _, x := range lib.List(t.Profile) {
				if x.Name != name || x.Status != skill.Active || x.Profile != t.Profile {
					continue
				}
				ev, err := lib.Retire(t.Profile, x.Ref(), t.Profile,
					fmt.Sprintf("revoked by the agent in task %s: %s", t.ID, why), "")
				if err != nil {
					return nil, err
				}
				evs = append(evs, ev)
			}
			if len(evs) == 0 {
				return nil, fmt.Errorf("%s is shared; only its owner can retire it", cur.Ref())
			}
			done = cur.Ref() + " is retired and no longer used; " + t.Profile + " can bring it back under Skills"
			return evs, nil
		}
		for _, p := range e.learned.Proposals(t.Profile) {
			if p.Skill == name && (p.Status == learn.StatusDraft || p.Status == learn.StatusEvaluated) {
				ev, err := e.learned.Reject(t.Profile, p.ID, p.Hash, t.Profile,
					fmt.Sprintf("revoked by the agent in task %s: %s", t.ID, why))
				if err == nil {
					done = fmt.Sprintf("the proposal %s@%s is dropped; nothing was in use", name, p.To)
				}
				return one(ev, err)
			}
		}
		return nil, fmt.Errorf("there is no skill called %s in use here, and no proposal for it waiting", name)
	})
	if err != nil {
		return "", err
	}
	e.noteChange(t.Profile, "the agent in task %s revoked the skill %s: %s", t.ID, name, short(why, 200))
	return done, nil
}

// Auto-attach: a task whose goal matches the catalogue is given the skill
// at admission, pinned exactly like a named one, with the matched words in
// Spec.AutoSkills and on its timeline. Before this a skill only reached a
// task whose brief named it or whose model thought to read it, so reuse
// depended on the model remembering the catalogue exists.

const (
	autoAttachMost = 2 // skills one task gets unprompted
	// autoAttachScore is distinct telling words in common. It stays 3
	// until the recorded scores say otherwise: every attach records its
	// score and threshold in Spec.AutoSkills, and the best one-under
	// near miss in Spec.AutoNearMiss, so a change can be judged against
	// task outcomes instead of guessed.
	autoAttachScore = 3
)

// tellingWords are the words of a text that can say what it is about:
// lower-case, at least four letters, not stopwords, stemmed by dropping a
// trailing s so "reports" meets "report".
func tellingWords(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		w = strings.TrimSuffix(w, "s")
		if len(w) >= 4 && !skillStopwords[w] {
			out[w] = true
		}
	}
	return out
}

var skillStopwords = map[string]bool{
	"this": true, "that": true, "with": true, "from": true, "when": true,
	"what": true, "work": true, "task": true, "using": true, "used": true,
	"every": true, "each": true, "into": true, "about": true, "before": true,
	"after": true, "then": true, "than": true, "them": true, "they": true,
	"your": true, "have": true, "will": true, "only": true, "same": true,
	"make": true, "made": true, "keep": true, "kept": true, "read": true,
	"give": true, "given": true, "need": true, "needs": true, "want": true,
	"like": true, "over": true, "under": true, "more": true, "most": true,
	"also": true, "once": true, "twice": true, "full": true, "list": true,
}

// skillGenericWords are words half of all briefs and skill descriptions
// share. They may count toward a match but can never carry one: measured
// live, kb-status-report attached to nearly every task on the word
// "report" alone (name word counted double, description word again —
// one distinct word scoring the whole threshold), inflating its tally
// with tasks it never helped.
var skillGenericWords = map[string]bool{
	"report": true, "status": true, "statu": true, // stemmed status "check": true, "update": true,
	"summary": true, "result": true, "review": true, "fix": true,
	"write": true, "create": true, "change": true, "show": true,
	"tell": true, "find": true, "look": true, "help": true,
	"guide": true, "version": true, "thing": true, "stuff": true,
}

// nameWords are a skill name's words, short ones included: "kb" in
// kb-status-report is the distinctive word, and dropping it for being
// two letters left only the generic ones to match on.
func nameWords(name string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.ReplaceAll(name, "-", " ")), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		w = strings.TrimSuffix(w, "s")
		if len(w) >= 2 && !skillStopwords[w] {
			out[w] = true
		}
	}
	return out
}

// autoAttach picks the catalogue skills a goal is about. The score is
// distinct matched words, with a bonus for a non-generic name word; a
// word in both name and description counts once, not three times. A
// match needs at least two distinct words and at least one that is not
// generic, so "report" — or "status report" — alone attaches nothing,
// while "kb status report" and "knowledge base report" still do. Only
// skills the brief could have named go in (tier, capabilities, no
// completion evidence imposed unprompted), best first. The score,
// threshold and matched words are recorded either way (attach or
// one-under near miss), so the threshold stays judgeable from outcomes.
func (e *Engine) autoAttach(profile string, sp core.Spec) (refs []string, why []string, near []string) {
	if sp.Job != nil || sp.Private() || sp.Outside() || len(sp.Skills) > 0 {
		return nil, nil, nil // named skills are the brief's choice; jobs and private work get none
	}
	goal := tellingWords(sp.Goal + "\n" + sp.Brief)
	for w := range nameWords(sp.Goal + " " + sp.Brief) {
		goal[w] = true // short words too, so "kb" in a goal can match a name
	}
	if len(goal) == 0 {
		return nil, nil, nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	lib := e.learned.Skills()
	type scored struct {
		ref   string
		score int
		words []string
	}
	var all, misses []scored
	for _, x := range lib.List(profile) {
		if !x.Current || x.Status != skill.Active || len(x.Evidence) > 0 {
			continue
		}
		matched := map[string]bool{}
		for w := range tellingWords(x.Description) {
			if goal[w] {
				matched[w] = true
			}
		}
		bonus := 0
		for w := range nameWords(x.Name) {
			if goal[w] {
				matched[w] = true
				if !skillGenericWords[w] {
					bonus++
				}
			}
		}
		if len(matched) == 0 {
			continue
		}
		if bad := lib.Check(skill.Brief{Profile: profile, Spec: sp}, []string{x.Ref()}); len(bad) > 0 {
			continue // it could not have been named for this brief either
		}
		words := make([]string, 0, len(matched))
		distinctive := false
		for w := range matched {
			words = append(words, w)
			distinctive = distinctive || !skillGenericWords[w]
		}
		slices.Sort(words)
		score := len(matched) + bonus
		if score < autoAttachScore || len(matched) < 2 || !distinctive {
			if score >= autoAttachScore-1 && len(matched) >= 2 {
				misses = append(misses, scored{x.Ref(), score, words})
			}
			continue
		}
		all = append(all, scored{x.Ref(), score, words})
	}
	slices.SortFunc(all, func(a, b scored) int {
		if a.score != b.score {
			return b.score - a.score
		}
		return strings.Compare(a.ref, b.ref)
	})
	for _, s := range all[:min(len(all), autoAttachMost)] {
		refs = append(refs, s.ref)
		why = append(why, fmt.Sprintf("%s: score %d (threshold %d), matched %s", s.ref, s.score, autoAttachScore, strings.Join(s.words, ", ")))
	}
	if len(refs) == 0 && len(misses) > 0 {
		slices.SortFunc(misses, func(a, b scored) int {
			if a.score != b.score {
				return b.score - a.score
			}
			return strings.Compare(a.ref, b.ref)
		})
		m := misses[0]
		near = []string{fmt.Sprintf("%s: score %d (threshold %d), matched %s", m.ref, m.score, autoAttachScore, strings.Join(m.words, ", "))}
	}
	return refs, why, near
}
