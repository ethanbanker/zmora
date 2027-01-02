package daemon

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"zmora/internal/core"
)

// BriefError lists what is wrong with a brief, one message per field.
type BriefError []string

func (b BriefError) Error() string { return "brief refused: " + strings.Join(b, "; ") }

// Create admits a brief from a person. A refused one is logged and never
// reaches a model.
func (e *Engine) Create(profile string, raw json.RawMessage) (string, error) {
	if profile == "" {
		return "", errors.New("profile is required")
	}
	sp, bad := core.ParseBrief(raw)
	return e.admit(profile, sp, bad)
}

// Follow starts a task that goes on from one that ended, with the same rights. A
// check of the earlier task is not taken along: it may not fit what is asked now.
func (e *Engine) Follow(profile string, t core.Task, brief string) (string, error) {
	sp, err := following(t, brief)
	if err != nil {
		return "", err
	}
	return e.admit(profile, sp, nil)
}

func following(t core.Task, brief string) (sp core.Spec, err error) {
	was := t.Spec
	if brief = strings.TrimSpace(brief); brief == "" {
		return sp, errors.New("say what should be done next")
	}
	if !t.Terminal() || was.ParentID != "" || was.Job != nil {
		return sp, errors.New("only a task of your own that has ended can be followed up")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\nThis follows an earlier task. What is above is what to do now; what is below is only what happened then.\nEARLIER GOAL: %s\nEARLIER BRIEF: %s\nIT ENDED: %s\n",
		brief, was.Goal, core.Ends(was.Brief, 3000), t.State)
	if t.Reason != "" {
		fmt.Fprintf(&b, "WHY: %s %s\n", t.Reason, core.Ends(t.Detail, 1000))
	}
	if r := t.Result; r != nil {
		fmt.Fprintf(&b, "ITS REPORT: %s\n", core.Ends(r.Summary, 4000))
		if len(r.Artifacts) > 0 {
			fmt.Fprintf(&b, "ITS FILES: %s\n", core.Ends(strings.Join(r.Artifacts, ", "), 1000))
		}
	}
	return core.Spec{Brief: b.String(), Tier: was.Tier, Lifetime: core.Board, Scope: was.Scope, Output: was.Output, OwnCopy: was.OwnCopy, ChangesNothing: was.ChangesNothing, Sandboxed: was.Sandboxed, Verification: byEye,
		Capabilities: was.Capabilities, Skills: was.Skills, Notes: was.Notes, NotesWrite: was.NotesWrite, Follows: t.ID, Hand: was.Hand, Project: was.Project, Attached: was.Attached}, nil
}

const byEye = "I will look at the result myself"

func (e *Engine) admit(profile string, sp core.Spec, bad []string) (string, error) {
	if err := noKeys(sp.Goal, core.Said(sp)); err != nil {
		return "", err
	}
	if strings.TrimSpace(sp.Goal) == "" {
		sp.Goal, sp.Untitled = firstLine(sp.Brief), true
	}
	bad = append(bad, e.closed(profile, sp)...)
	if sp.ToAgent != "" && sp.Agent == nil {
		// A brief naming a seat (API/MCP delegation) runs under it, same
		// as an @mention or a delegate brief.
		if k, err := e.seatNamed(profile, sp.ToAgent); err != nil {
			bad = append(bad, err.Error())
		} else {
			bad = append(bad, e.applySeat(k, &sp, profile)...)
		}
	}
	id := newID("t_")
	if err := e.create(profile, id, e.normal(profile, sp), bad); err != nil {
		return "", err
	}
	return id, nil
}

// normal fills in what a brief leaves out, with the budget the owner set for that.
func (e *Engine) normal(profile string, sp core.Spec) core.Spec {
	d, b := e.cfg.Settings.Config().RulesFor(profile).TaskBudget, &sp.Budget
	b.MaxTokens = cmp.Or(b.MaxTokens, d.MaxTokens)
	b.MaxWallSeconds = cmp.Or(b.MaxWallSeconds, d.MaxWallSeconds)
	b.MaxCostUSD = cmp.Or(b.MaxCostUSD, d.MaxCostUSD)
	return core.Normalize(sp)
}

// firstLine is a title until there is a better one.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if s = strings.TrimSpace(s); len(s) <= core.MaxTitle {
		return s
	}
	s = strings.ToValidUTF8(s[:core.MaxTitle-3], "")
	if i := strings.LastIndexByte(s, ' '); i > core.MaxTitle/2 {
		s = s[:i]
	}
	return s + "…"
}

func (e *Engine) create(profile, id string, sp core.Spec, bad []string) error {
	if sp.Lead == nil {
		sp.SetLead(false) // lead mode is explicit in the log, never inferred later
	}
	e.stampTrusted(profile, &sp)
	if len(bad) == 0 {
		bad = core.Validate(sp, true)
	}
	if c := e.cfg.Settings.Config(); len(c.People) > 0 {
		if _, ok := c.Person(profile); !ok {
			bad = append(bad, fmt.Sprintf("profile: there is no %q here", profile))
		}
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	if len(bad) == 0 {
		bad = e.equip(profile, &sp)
	}
	if len(bad) == 0 {
		bad = e.placeHand(profile, &sp, "")
	}
	if len(bad) == 0 {
		if other := e.writer(sp, id, ""); other != "" {
			bad = []string{fmt.Sprintf("output: %s is being written by %s", sp.Output, other)}
		}
	}
	if len(bad) > 0 {
		refusal := map[string]any{"goal": sp.Goal, "reasons": bad}
		if err := e.commit(core.EvBriefRefused, profile, "", refusal); err != nil {
			return err
		}
		return BriefError(bad)
	}
	if err := e.commit(core.EvTaskCreated, profile, id, sp); err != nil {
		return err
	}
	e.wake()
	return nil
}

// related reports whether a is b or one of b's ancestors.
func related(tasks map[string]core.Task, a, b string) bool {
	for ; b != ""; b = tasks[b].Spec.ParentID {
		if a == b {
			return true
		}
	}
	return false
}

// writer returns the active task whose output overlaps, if any. A task's own
// ancestors do not count: an output inside the parent's is the normal case.
func (e *Engine) writer(sp core.Spec, id, parent string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, t := range e.tasks {
		if t.ID != id && core.Active(t) && t.Spec.Hand == sp.Hand && core.Collide(sp, t.Spec) && // files of another machine are others
			!related(e.tasks, t.ID, parent) && !related(e.tasks, id, t.ID) {
			return t.ID
		}
	}
	return ""
}

// othersWrite lists what other tasks are writing now, as this one sees it. A brief that may
// touch the whole folder is no reason to change what somebody else is making. A task
// with its own copy is held up only when its changes come in, and only by those who write
// the real files.
func (e *Engine) othersWrite(t core.Task) (out []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, o := range e.tasks {
		place := core.Place(o.Spec)
		if o.ID == t.ID || !core.Active(o) || place == "" || place == core.ReadOnly || o.Spec.Hand != t.Spec.Hand ||
			related(e.tasks, o.ID, t.ID) || related(e.tasks, t.ID, o.ID) ||
			o.Spec.IsLead() || o.Spec.OwnCopy && (t.Spec.OwnCopy || core.Overlap(place, core.Place(t.Spec))) {
			continue
		}
		if f := t.Spec.Folder; f != "" {
			var in bool
			if place, in = strings.CutPrefix(place, f+"/"); !in {
				continue // it does not see that at all
			}
		}
		if place = path.Clean(place); place != "." {
			out = append(out, place)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// childID is fixed by parent, step and position, so delegating again after a
// crash finds the children that already exist.
func childID(parent string, step, i int) string {
	h := sha256.Sum256(fmt.Appendf(nil, "%s/%d/%d", parent, step, i))
	return "t_" + hex.EncodeToString(h[:6])
}

// ask is one child a model wants: a brief, or one of the attempts at it.
type ask struct {
	sp   core.Spec
	bad  []string
	name string
}

// delegate admits each brief on its own: a bad one is refused with its reasons
// and the others still run.
// top is the task a person started, which this one is a part of.
func (e *Engine) top(t core.Task) string {
	for t.Spec.ParentID != "" {
		up, ok := e.Task(t.Spec.ParentID)
		if !ok {
			break
		}
		t = up
	}
	return t.ID
}

func (e *Engine) delegate(p core.Task, in core.Delegate, emit func(string, any) error) error {
	e.admission.Lock()
	defer e.admission.Unlock()

	depth, live := 1, 0
	for id := p.Spec.ParentID; id != ""; depth++ {
		a, _ := e.Task(id)
		id = a.Spec.ParentID
	}
	for _, t := range e.Tasks() {
		if t.Spec.ParentID == p.ID && core.Active(t) {
			live++
		}
	}
	limits := e.cfg.Settings.Config().RulesFor(p.Profile).Limits
	briefs := []ask{}
	for i, raw := range core.Briefs(in.Input) {
		sp, bad := core.ParseBrief(raw)
		// A delegate brief is written by a model: it may flag work
		// sensitive, but it cannot grant the owner override that
		// keeps sensitive work on a local model. That is the
		// person's own call (a top-level brief, a model lock, or
		// /local), and stripping it here keeps the reroute honest.
		sp.SensitiveLocalOK = false
		sp = briefDefaults(p, sp)
		sp = e.normal(p.Profile, sp)
		if len(bad) == 0 {
			bad = core.Validate(sp, false)
		}
		// A substantial brief a blind worker would have to guess at
		// is refused with the missing pieces named, so the
		// orchestrator rewrites it this round (core/briefquality.go).
		// The harness's own jobs (heartbeats) brief themselves.
		if len(bad) == 0 && p.Spec.Job == nil {
			if why := core.BriefTooThin(sp); why != "" {
				bad = append(bad, why)
			}
		}
		n := 1
		if len(bad) == 0 {
			n = max(1, sp.Attempts)
		}
		for try, race := 1, childID(p.ID, in.Step, len(briefs)); try <= n; try++ {
			a := ask{sp: sp, bad: bad, name: fmt.Sprintf("brief %d", i+1)}
			if n > 1 {
				a.sp.Race, a.sp.Try, a.name = race, try, fmt.Sprintf("%s, attempt %d", a.name, try)
			}
			briefs = append(briefs, a)
		}
	}
	// Admission: what fits the execution concurrency starts, the rest queue
	// visibly, and only past core.MaxLiveChildren live helpers is the excess
	// refused (core.PlanDelegation). No budget refusal here: pre-flight
	// decides per call (core/budget.go) — an explicit cap counts list
	// price on subscription routes too and falls through to free, a
	// default/split cap counts metered spend only.
	plan := core.PlanDelegation(live, limits.Children(), len(briefs))
	admitted := 0

	var children []core.Child
	var refusals []string
	for i, a := range briefs {
		sp, bad := a.sp, append([]string(nil), a.bad...)
		id := childID(p.ID, in.Step, i)
		if t, ok := e.Task(id); ok { // created before a crash
			children = append(children, core.Child{ID: id, Goal: t.Spec.Goal, Board: t.Spec.Lifetime == core.Board})
			continue
		}
		if depth > limits.Depth() {
			bad = append(bad, fmt.Sprintf("depth: this would be level %d, the limit is %d", depth, limits.Depth()))
		}
		for _, c := range sp.Capabilities {
			// A lead may always look into the memory of its person.
			if !has(p.Spec.Capabilities, c) && !(c == "memory" && p.Spec.IsLead() && !p.Spec.Private()) {
				bad = append(bad, "capabilities: you do not hold "+c+", so you cannot grant it")
			}
		}
		for _, path := range sp.Scope {
			if !core.Within(path, p.Spec.Scope) {
				bad = append(bad, "scope: "+path+" is outside your own scope")
			}
		}
		if sp.ChangesNothing = sp.ChangesNothing || p.Spec.ChangesNothing; p.Spec.ChangesNothing && sp.Output != core.ReadOnly {
			bad = append(bad, "output: nothing may be changed for this request; use read-only")
		}
		if p.Spec.Folder == "" && len(e.cfg.Settings.Config().People) > 1 {
			bad = append(bad, reachesOthers(sp, p.Spec)...)
		}
		for _, path := range sp.Notes {
			if !core.Within(path, p.Spec.Notes) {
				bad = append(bad, "notes: you may not read "+path+", so you cannot grant it")
			}
		}
		for _, path := range sp.NotesWrite {
			if !core.Within(path, p.Spec.NotesWrite) {
				bad = append(bad, "notes_write: you may not change "+path+", so you cannot grant it")
			}
		}
		for _, t := range e.Tasks() {
			if core.DidNotManage(t) && core.SameBrief(t.Spec, sp) && e.top(t) == e.top(p) && (sp.Failed == "" || core.Above(t.Tier, sp.Failed)) {
				sp.Failed = t.Tier
			}
		}
		if sp.Failed != "" && core.NextTier(sp.Failed) == "" {
			bad = append(bad, "brief: the same one already failed at "+sp.Failed+", the highest tier; change it, or end blocked and say what a person has to decide")
		}
		sp.Agent, sp.Project, sp.Attached = p.Spec.Agent, p.Spec.Project, p.Spec.Attached
		sp.LockedProvider, sp.LockedModel, sp.LocalOnly = p.Spec.LockedProvider, p.Spec.LockedModel, p.Spec.LocalOnly // a helper stays where its chat is locked
		sp.DraftOnly = sp.DraftOnly || p.Spec.DraftOnly                                                               // a helper cannot launder a draft into an adoption
		// A helper inherits its parent's trust; it may ask for the jail, and a
		// sandboxed or untrusted parent's helpers can never leave it.
		sp.Sandboxed = sp.Sandboxed || p.Spec.Sandboxed
		sp.Trusted = p.Spec.IsTrusted() && !sp.Sandboxed
		// Delegating to a configured agent seat ("agent_name" in the
		// brief): the child runs under that seat's rights, folder and
		// budget instead of inheriting the parent's. Fan-out is the
		// same delegate call with several briefs naming the seat; the
		// parent waits and collects as for any helpers. A seat can
		// never widen what the parent holds: capabilities were checked
		// against the parent above, and the seat's own refusals apply
		// on top in applySeat.
		var seat *APIKey
		if sp.ToAgent != "" {
			if k, err := e.seatNamed(p.Profile, sp.ToAgent); err != nil {
				bad = append(bad, err.Error())
			} else {
				seat = &k
				if !k.Agent.all().Full {
					sp.Trusted = false // a plain seat's work stays in the jail
				}
			}
		}
		// A small/helpers slice whose brief says no tools in words is
		// materialised as answer-only in the record, before equip can
		// auto-attach a skill (whose evidence fields would break
		// summary-only completion) or recall memory into it. An
		// explicit answer-only slice likewise does not inherit the
		// parent's attached files: the brief is its whole input, and
		// listing files it cannot read only invites it to try.
		if len(bad) == 0 && !sp.AnswerOnly &&
			core.AnswerOnlyWork(core.Task{Tier: sp.Tier, Spec: func() core.Spec { c := sp; c.ParentID = p.ID; return c }()}) {
			sp.AnswerOnly = true
			sp = core.Normalize(sp)
		}
		if sp.AnswerOnly {
			sp.Attached = nil
		}
		if len(bad) == 0 {
			bad = e.equip(p.Profile, &sp)
		}
		if len(bad) == 0 {
			bad = e.placeHand(p.Profile, &sp, p.Spec.Hand) // where its parent runs, unless it names another
		}
		if len(bad) == 0 && admitted >= plan.Admit+plan.Queue {
			bad = append(bad, "children: "+plan.Note)
		}
		if other := e.writer(sp, id, p.ID); len(bad) == 0 && other != "" {
			bad = append(bad, fmt.Sprintf("output: %s is being written by %s", sp.Output, other))
		}
		if len(bad) > 0 {
			children = append(children, core.Child{Goal: sp.Goal, Refused: bad})
			refusals = append(refusals, fmt.Sprintf("%s: %s", a.name, strings.Join(bad, "; ")))
			continue
		}
		// The child's dollar budget: the parent's remaining budget shared
		// out, floored so a split cannot starve it — except under an
		// explicit parent cap, which no child may exceed (core/budget.go).
		// An explicit brief budget, or an explicit parent, makes the
		// child's cap explicit too.
		sp.Budget.MaxCostUSD = core.ChildCostBudget(p, sp.Budget.MaxCostUSD, len(briefs))
		sp.Budget.ExplicitCost = sp.Budget.ExplicitCost || p.Spec.Budget.ExplicitCost
		if seat != nil {
			// Seat caps apply last, over the child split: the seat's
			// per-task and remaining-day allowance bound the child.
			if bad = e.applySeat(*seat, &sp, p.ID); len(bad) > 0 {
				children = append(children, core.Child{Goal: sp.Goal, Refused: bad})
				refusals = append(refusals, fmt.Sprintf("%s: %s", a.name, strings.Join(bad, "; ")))
				continue
			}
			// External seat work runs elsewhere: never trusted here,
			// however full the seat (applySeat cleared it; do not
			// stamp it back).
			sp.Trusted = seat.Agent.Full && !seat.Agent.External && e.ownerPerson(p.Profile) && !sp.Sandboxed
		}
		sp.ParentID, sp.Given = p.ID, core.PassedOn(p, sp)
		if err := e.commit(core.EvTaskCreated, p.Profile, id, sp); err != nil {
			return err
		}
		live++
		child := core.Child{ID: id, Goal: sp.Goal, Board: sp.Lifetime == core.Board}
		if admitted >= plan.Admit {
			child.Queued, child.Note = true, plan.Note
		}
		admitted++
		children = append(children, child)
	}
	if len(refusals) == len(briefs) {
		return emit(core.EvGateRefused, core.GateRefused{Step: in.Step, Reasons: refusals})
	}
	return emit(core.EvTaskDelegated, core.Delegated{Step: in.Step, Children: children})
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// childrenSettled reports whether every child the parent waits for has ended or
// needs a person. An external child stopped on a question for its person
// is the exception: the parent keeps waiting, because the answer sends
// the outside agent back to work and its report is still the child's
// result. Collecting the question as a result would orphan the answer.
func (e *Engine) childrenSettled(children []core.Child) bool {
	for _, c := range children {
		if c.ID == "" || c.Board {
			continue
		}
		if t, _ := e.Task(c.ID); !core.Settled(t) || askingPerson(t) {
			return false
		}
	}
	return true
}

// askingPerson: an external task stopped on a question only its
// person can answer.
func askingPerson(t core.Task) bool {
	return t.Spec.External && t.State == core.StateBlocked && t.Reason == core.ReasonPerson
}

func (e *Engine) results(children []core.Child) []core.ChildResult {
	out := []core.ChildResult{}
	for _, c := range children {
		r := core.ChildResult{ID: c.ID, Goal: c.Goal}
		switch {
		case c.ID == "":
			r.State, r.Reason = "refused", strings.Join(c.Refused, "; ")
		case c.Board:
			r.State = core.StateQueued // on the board; its cost is its own
		default:
			t, _ := e.Task(c.ID)
			r.State, r.Tier, r.CostUSD = t.State, t.Tier, t.Usage.CostUSD+t.ChildCost
			r.Provider, r.Model = t.Serving()
			if t.Spec.External && t.Spec.Agent != nil {
				r.Provider, r.Model = "external", "@"+t.Spec.Agent.Name
			}
			r.ModelDisplay = e.modelDisplay(r.Provider, r.Model)
			r.UsageEstimated = t.Usage.Estimated || t.ChildEstimated
			r.MeteredUSD = t.MeteredSpent()
			r.Refused = t.Refused
			if t.Reason != "" {
				r.Reason = t.Reason + ": " + t.Detail
			}
			// The judge's verdict travels with the result — pass, fail
			// or could-not-check, with reasons — even when the child
			// ended without a result, so a flagged failure is never
			// silently accepted by the parent.
			r.Judge, r.JudgeWhy, r.JudgeModel = t.JudgeVerdict()
			if t.Result != nil {
				r.Summary, r.Evidence, r.Artifacts = t.Result.Summary, t.Result.Evidence, t.Result.Artifacts
				r.Unconfirmed, r.CheckedBy = core.Unconfirmed(t), core.CheckedBy(t)
			}
		}
		out = append(out, r)
	}
	return out
}

// orphaned reports whether nobody is waiting for this child any more.
func (e *Engine) orphaned(t core.Task) bool {
	if askingPerson(t) {
		// The person can always still answer, even if the parent
		// timed out and moved on: the outside agent is waiting on
		// the answer, not on the parent.
		return false
	}
	if t.Spec.ParentID == "" || t.Spec.Lifetime == core.Board {
		return false
	}
	p, _ := e.Task(t.Spec.ParentID)
	if p.State != core.StateRunning {
		return true
	}
	for _, s := range p.Steps {
		for _, c := range s.Children {
			if c.ID == t.ID && s.Returned != nil {
				return true
			}
		}
	}
	return false
}

// endOrphans stops helpers nobody is waiting for any more: their parent
// ended (or reported their result and moved on) while they sat blocked
// asking a question, queued, or waiting. Left alone they sit in
// needs_answer for ever, looking live. Board helpers are their own and
// stay; a running helper is left to block, where drive ends it then.
// Their result was already reported to the parent, so stopping loses
// nothing the parent did not see.
func (e *Engine) endOrphans() error {
	all := e.Tasks()
	byID := map[string]core.Task{}
	for _, t := range all {
		byID[t.ID] = t
	}
	for _, t := range all {
		if t.Spec.ParentID == "" || t.Spec.Lifetime == core.Board || t.Terminal() ||
			t.State == core.StateRunning || askingPerson(t) {
			// An outside agent's open question is the person's to
			// answer, not an orphan to stop.
			continue
		}
		p, ok := byID[t.Spec.ParentID]
		if !ok {
			continue
		}
		// Only when nobody can come back for it: the parent ended, or it
		// already took this helper's result and moved on. A parent merely
		// blocked itself may resume and still be waiting.
		returned := false
		for _, st := range p.Steps {
			for _, c := range st.Children {
				if c.ID == t.ID && st.Returned != nil {
					returned = true
				}
			}
		}
		if !p.Terminal() && !returned {
			continue
		}
		err := e.commit(core.EvTaskKilled, t.Profile, t.ID, core.Killed{By: "zmora",
			Reason: "the task that asked for this has finished and already has its result; nobody is waiting for this any more"})
		if err := ignoreLate(err); err != nil {
			return err
		}
	}
	return nil
}

// choiceKey names one choice of the question that is open now. The step is in it, so a
// press on a page that is out of date cannot answer a later question.
func choiceKey(t core.Task, n int) string { return fmt.Sprintf("%d-%d", len(t.Steps), n) }

// Choose answers a question with one of its choices. What the task is told is the label
// it offered, taken from the record and not from the page.
func (e *Engine) Choose(ctx context.Context, id, key, by string) error {
	t, _ := e.Task(id)
	for i, c := range t.Choices {
		if choiceKey(t, i) == key {
			return e.resolve(ctx, id, core.Resolved{Decision: core.ResolveRetry, By: by, Note: c.Label}, func(now core.Task) error {
				if now.State != core.StateBlocked || now.Reason != core.ReasonWorker && now.Reason != core.ReasonPerson || i >= len(now.Choices) || choiceKey(now, i) != key {
					return errGone
				}
				return nil
			})
		}
	}
	return errGone
}

var errGone = errors.New("this question is not open any more. Look at the page again")

// Resolve records a person's decision about a blocked task.
func (e *Engine) Resolve(ctx context.Context, id string, r core.Resolved) error {
	return e.resolve(ctx, id, r, nil)
}

// resolve does that if may, asked while nothing else can change it, has no objection.
func (e *Engine) resolve(ctx context.Context, id string, r core.Resolved, may func(core.Task) error) error {
	if err := noKeys(r.Note); err != nil {
		return err
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	t, ok := e.Task(id)
	if !ok {
		return errors.New("unknown task")
	}
	if may != nil {
		if err := may(t); err != nil {
			return err
		}
	}
	if r.Decision != core.ResolveFail {
		if e.orphaned(t) {
			return errors.New("the parent task has moved on without it; only fail is possible")
		}
		if other := e.writer(t.Spec, id, t.Spec.ParentID); other != "" {
			return fmt.Errorf("%s is being written by %s now", t.Spec.Output, other)
		}
	}
	if (r.Decision == core.ResolveRetry || r.Decision == core.ResolveAllow) && (t.Reason == core.ReasonModel || t.Reason == core.ReasonFallback) {
		if err := e.checkAccounts(ctx); err != nil { // perhaps someone just signed in
			return err
		}
	}
	if err := e.commit(core.EvTaskResolved, t.Profile, id, r); err != nil {
		return err
	}
	if r.Decision == core.ResolveFail {
		if err := e.endOrphans(); err != nil {
			return err
		}
	}
	e.wake()
	return nil
}

// briefDefaults fills what a delegate brief left out with the sensible
// default instead of refusing the whole round. Measured live: both waves
// of a swarm lost their first delegate call to missing scope/verification
// even when the parent was told to include them — an extra model call
// and 6-20s each, the dominant parent overhead. The defaults are the
// safe ones a parent would have written: the parent's own scope, a
// read-only output (or the one file in scope), and a verification that
// proves that output. A brief with neither goal nor brief still refuses:
// there is no work to default. Top-level briefs from a person keep the
// strict validation; this is only for a model handing work to a helper.
func briefDefaults(p core.Task, sp core.Spec) core.Spec {
	if strings.TrimSpace(sp.Goal) == "" && strings.TrimSpace(sp.Brief) != "" {
		sp.Goal = firstLine(sp.Brief)
	}
	if strings.TrimSpace(sp.Brief) == "" && strings.TrimSpace(sp.Goal) != "" {
		sp.Brief = sp.Goal
	}
	if len(sp.Scope) == 0 {
		switch {
		case sp.Output != "" && sp.Output != core.ReadOnly:
			sp.Scope = []string{sp.Output}
		case len(p.Spec.Scope) > 0:
			sp.Scope = slices.Clone(p.Spec.Scope)
		default:
			sp.Scope = []string{"."}
		}
	}
	if sp.Output == "" {
		sp.Output = core.ReadOnly
		if len(sp.Scope) == 1 && !strings.HasSuffix(sp.Scope[0], "/") &&
			strings.Contains(path.Base(sp.Scope[0]), ".") && sp.Scope[0] != "." {
			sp.Output = sp.Scope[0] // the one file it may touch is what it writes
		}
	}
	if strings.TrimSpace(sp.Verification) == "" {
		if sp.Output == core.ReadOnly {
			sp.Verification = "report what you found, with the evidence for it"
		} else {
			sp.Verification = "$ test -s " + sp.Output
		}
	}
	return sp
}
