package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
)

const (
	asideTime     = 3 * time.Minute // a task waits no longer for a side question
	remindOf      = 5               // records a task is given
	recallFrom    = 20              // records the memory picker chooses from
	judgeSteps    = 8               // last steps a judge sees
	judgeStepSize = 3000
)

// judges says whether this task's result is read by the judge before it
// counts as done. Ethan, Jan 1 2027: local models can do the work, but
// a frontier model verifies before anything reaches the person — a dog
// gallery with broken tiles and a fabricated evidence command reached
// him because the judge was text-only, command-verified work skipped
// it, and the evidence gate had a second-door hole. So the default is
// on for substantial helpers/small work (media, files, code, research,
// account/host, judgment) even when a command verifies part of it — a
// command proves tests pass, not that the result is what was asked —
// and for unverifiable local/light work generally. Trivial exact
// answer-only slices keep their deterministic format check and no judge
// call: a judge per fanout slice is the tax that contract removes.
// The judge chain is configurable in Settings (RoleJudge) and follows
// the orchestrator chain until chosen otherwise, so a Sonnet
// orchestrator means Sonnet verifies; a future local orchestrator can
// point the judge chain at a frontier model explicitly. The person can
// turn the judge off entirely, or on for every tier. Material is
// bounded (brief, report, deterministic checks, named files, last
// steps), so cost per judgment is one capped call. With no model to
// judge on, the default does not block work nobody could check; an
// explicit on still does, visibly. A fail is refused back to the
// worker to fix internally; only an unresolved judge blocks visibly.
func (e *Engine) judges(t core.Task, tier string) bool {
	if t.Spec.Job != nil || !e.does(t.Profile, core.RoleJudge) {
		return false
	}
	cfg := e.cfg.Settings.Config()
	switch cfg.RoleSwitch(t.Profile, core.RoleJudge) {
	case model.On:
		return true
	case model.Off:
		return false
	}
	if core.AnswerOnlyWork(t) {
		return false
	}
	if core.CheckerReport(t.Spec) {
		// The checker is the review. Judging it too looped the live
		// dog test (keep/drop report refused over a gallery artifact,
		// escalated, re-searched); the producer is judged and the
		// orchestrator merges. Explicit judge-on above still judges.
		return false
	}
	if tier != core.TierHelpers && tier != core.TierSmall {
		return false
	}
	if core.VerifyCommand(t.Spec) != "" && !core.SubstantialWork(t.Spec) {
		return false // mechanical exact work a command fully checks
	}
	return len(cfg.Chain(t.Profile, core.RoleJudge).Steps) > 0
}

// question is what has to be asked about a task before it can go on, or "".
func (e *Engine) question(t core.Task, next core.Intent) (key, role string) {
	if t.Spec.Job != nil {
		return "", ""
	}
	on := func(key, role string) bool { return !t.Aside(key).Done && e.does(t.Profile, role) }
	switch in := next.(type) {
	case core.AskJudge:
		return core.AsideJudge(in.Step), core.RoleJudge
	case core.CallModel:
		if len(t.Steps) == 0 {
			if t.Tier == core.TierHelpers && t.Spec.Tier == core.TierAuto && t.Small != nil && on(core.AsideSize, core.RoleSize) {
				return core.AsideSize, core.RoleSize
			}
			if t.Spec.Untitled && on(core.AsideTitle, core.RoleTitle) {
				return core.AsideTitle, core.RoleTitle
			}
			if e.reminds(t.Tier, t.Spec) {
				if on(core.AsideRecall, core.RoleRecall) {
					return core.AsideRecall, core.RoleRecall
				} else if on(core.AsideRecall, core.RoleEmbed) {
					return core.AsideRecall, core.RoleEmbed
				}
			}
		}
		if !e.does(t.Profile, core.RoleSummary) {
			return "", ""
		}
		if core.Unshortened(t) >= 2 {
			return "", "" // its model cannot do it; the oldest steps are left out instead
		}
		if upto, _ := model.ToShorten(e.asShown(t), e.history(t)); upto > 0 && on(core.AsideHistory(t.AttemptStart, upto), core.RoleSummary) {
			return core.AsideHistory(t.AttemptStart, upto), core.RoleSummary
		}
	}
	return "", ""
}

func (e *Engine) history(t core.Task) int {
	return e.cfg.Settings.Config().History(t.Profile, t.Tier)
}

// material is what the question is about. Nil means there is nothing to ask.
func (e *Engine) material(ctx context.Context, t core.Task, role string) (*core.Job, error) {
	what := "THE TASK\n" + t.Spec.Goal + "\n\n" + t.Spec.Brief
	switch role {
	case core.RoleTitle:
		return &core.Job{Kind: core.JobTitle, Items: []core.JobItem{{ID: "r1", Text: core.Ends(t.Spec.Brief, 6000)}}}, nil
	case core.RoleSize:
		return &core.Job{Kind: core.JobSize, Items: []core.JobItem{{ID: "r1", Text: core.Ends(t.Spec.Goal+"\n\n"+t.Spec.Brief, 8000)}}}, nil
	case core.RoleRecall:
		hits, err := e.relevant(ctx, t, recallFrom)
		if err != nil || len(hits) == 0 {
			return nil, err
		}
		j := &core.Job{Kind: core.JobRecall, About: core.Ends(what, 8000)}
		for i, h := range hits {
			j.Items = append(j.Items, core.JobItem{ID: fmt.Sprintf("r%d", i+1), Ref: h.ID, Text: h.String()})
		}
		return j, nil
	case core.RoleSummary:
		_, items := model.ToShorten(e.asShown(t), e.history(t))
		return &core.Job{Kind: core.JobSummary, About: core.Ends(what, 6000), Items: items}, nil
	case core.RoleJudge:
		s := t.Steps[len(t.Steps)-1]
		a := core.PresentedAction(t, s.Response.Action)
		j := &core.Job{Kind: core.JobJudge, About: core.Ends(what, 20000) + "\n\nHOW TO CHECK IT: " + t.Spec.Verification + "\nWHERE IT WRITES: " + t.Spec.Output +
			"\nBRIEF CONTRACT: the brief's Return line controls the shape. A keep/drop checker report is complete without a gallery block or artifact; a gallery-only return is complete without prose, evidence narration or a drop list. Gallery rows are inserted/canonicalised by the harness from image_search, so address copying is not the worker's to fail. Do not fail for a shape the brief did not ask for."}
		j.Items = []core.JobItem{{ID: "report", Text: core.Ends(a.Summary+"\nEvidence: "+string(a.Evidence)+"\nFiles: "+strings.Join(a.Artifacts, ", "), 12000)}}
		if checks := deterministicChecks(t, a); checks != "" {
			j.Items = append(j.Items, core.JobItem{ID: "checks", Text: checks})
		}
		if s.GateChecked != nil && s.GateChecked.Read != "" {
			j.Items = append(j.Items, core.JobItem{ID: "files", Text: s.GateChecked.Read})
		}
		done := t.Steps[t.AttemptStart : len(t.Steps)-1]
		for _, x := range done[max(0, len(done)-judgeSteps):] {
			if x.Response != nil {
				j.Items = append(j.Items, core.JobItem{ID: fmt.Sprintf("step%d", x.N), Text: core.Ends(model.StepText(x), judgeStepSize)})
			}
		}
		return j, nil
	}
	return nil, fmt.Errorf("nothing is known about %q", role)
}

// deterministicChecks are facts the harness itself established about a
// result, for the judge: a text-only judge cannot load gallery tiles or
// notice an evidence command that never ran, so those checks travel as
// records and a mismatch is a fail, not a warning to the person.
func deterministicChecks(t core.Task, a core.Action) string {
	var lines []string
	probe := t
	probe.Result = &core.Completed{Summary: a.Summary, Evidence: a.Evidence, Artifacts: a.Artifacts}
	if u := core.Unconfirmed(probe); u != "" {
		lines = append(lines, "EVIDENCE MISMATCH: "+u)
	}
	if n := strings.Count(a.Summary, "```gallery"); n > 0 {
		lines = append(lines, fmt.Sprintf("GALLERY: %d gallery block(s) in the report; image_search verifies every tile loads through the same proxy chat uses and backfills broken ones before returning, so a gallery from image_search is load-checked — fail it only for relevance, count, duplicates or selection-bar misses you can see in titles/sources.", n))
	}
	if len(a.Artifacts) > 0 {
		lines = append(lines, "ARTIFACTS: named files were checked to exist by the harness before this review.")
	}
	if cmd := core.VerifyCommand(t.Spec); cmd != "" {
		lines = append(lines, "VERIFY COMMAND: the brief's command ("+cmd+") is also run by the harness; your job is whether the result is what was asked, beyond what a command can prove.")
	}
	return strings.Join(lines, "\n")
}

// put is a checked answer in the form the task uses it in.
func (e *Engine) put(t core.Task, j core.Job, evidence json.RawMessage, to *core.AsideAnswered) error {
	switch j.Kind {
	case core.JobTitle:
		var a core.TitleAnswer
		if err := json.Unmarshal(evidence, &a); err != nil {
			return err
		}
		to.Used = strings.TrimSpace(a.Title)
	case core.JobSize:
		var a core.SizeAnswer
		if err := json.Unmarshal(evidence, &a); err != nil {
			return err
		}
		to.Used = a.Size
	case core.JobRecall:
		var a core.RecallAnswer
		if err := json.Unmarshal(evidence, &a); err != nil {
			return err
		}
		if len(a.Keep) > 0 {
			text := map[string]string{}
			for _, it := range j.Items {
				text[it.ID] = it.Text
			}
			var kept []string
			for _, id := range a.Keep {
				kept = append(kept, text[id])
			}
			to.Used = memory.Brief(kept)
		}
	case core.JobSummary:
		var a core.SummaryAnswer
		if err := json.Unmarshal(evidence, &a); err != nil {
			return err
		}
		good, dropped := j.Notes(a)
		to.Used = "- " + strings.Join(good, "\n- ")
		if dropped > 0 {
			to.Used += fmt.Sprintf("\n(%d more notes were left out because they named something the steps do not have)", dropped)
		}
	case core.JobJudge:
		var a core.JudgeAnswer
		if err := json.Unmarshal(evidence, &a); err != nil {
			return err
		}
		to.Pass, to.Used = a.Verdict == core.JudgePass, strings.Join(a.Reasons, "; ")
	}
	return nil
}

// ask puts one question to a model and records what came of it. When that cannot be
// done the task goes on without, except past a judge; either way the log says so.
func (e *Engine) ask(ctx context.Context, id, provider, key, role string, emit func(string, any) error) error {
	t, _ := e.Task(id)
	was := t.Aside(key)
	out := core.AsideAnswered{Key: key, Role: role}
	if was.Open && was.Attempts >= core.MaxAsides {
		out.Attempt, out.Final, out.Error = was.Attempts, true, "cut off by restarts again and again"
		return emit(core.EvAsideAnswered, out)
	}
	open := func() { // nothing new was asked; an old question that was cut off is closed
		if was.Open {
			out.Attempt = was.Attempts
		}
	}
	if role == core.RoleEmbed { // no model to ask, only a better search
		hits, err := e.relevant(ctx, t, remindOf)
		if ctx.Err() != nil {
			return nil
		}
		if open(); err != nil {
			out.Final, out.Error = true, err.Error()
		}
		out.Used = memory.ForBrief(hits)
		return emit(core.EvAsideAnswered, out)
	}
	j, err := e.material(ctx, t, role)
	if err != nil || j == nil {
		if open(); err != nil {
			out.Final, out.Error = true, err.Error()
		}
		return emit(core.EvAsideAnswered, out)
	}
	about := t
	about.Spec = core.Spec{Goal: core.JobGoal(j.Kind), Job: j, Tier: role, Lifetime: core.Ephemeral, ParentID: t.ID, Budget: t.Spec.Budget,
		LockedProvider: t.Spec.LockedProvider, LockedModel: t.Spec.LockedModel, LocalOnly: t.Spec.LocalOnly}
	about.Tier, about.Steps, about.AttemptStart, about.Prior, about.Asides = role, nil, 0, nil, nil
	if was.Error != "" {
		about.Prior = []string{was.Error}
	}

	callCtx, cancel := context.WithTimeout(ctx, asideTime)
	defer cancel()
	if d := e.deadline(t); time.Until(d) < asideTime {
		callCtx, cancel = context.WithDeadline(ctx, d)
		defer cancel()
	}
	e.mu.Lock()
	e.calling[id] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.calling, id)
		e.mu.Unlock()
	}()

	req := core.AsideRequested{Key: key, ModelRequested: core.ModelRequested{Attempt: was.Attempts + 1, Tier: role}}
	switch why, err := e.bookAside(about, provider, &req, emit); {
	case err != nil:
		return err
	case why != "":
		open()
		out.Final, out.Error = true, why
		return emit(core.EvAsideAnswered, out)
	}
	out.Attempt = req.Attempt
	t0 := time.Now()
	rep, callErr := e.model.Call(callCtx, about, req.ModelRequested)
	if ctx.Err() != nil {
		return nil // stays open in the log; asked again after the restart
	}
	if t, _ := e.Task(id); t.State == core.StateKilled {
		return nil
	}
	if err := e.sayGone(t.Profile, callErr, rep.Rest); err != nil {
		return err
	}
	out.Usage, out.Model = rep.Usage, rep.Model
	out.Usage.LatencyMS = time.Since(t0).Milliseconds()
	switch {
	case callErr != nil:
		out.Error = callErr.Error()
	case rep.Action.Kind != core.ActComplete:
		out.Error = "no usable answer: " + short(rep.Action.Reason, 200)
	default:
		if bad := j.Problems(rep.Action.Evidence); len(bad) > 0 {
			out.Error = short(strings.Join(bad, "; "), 400)
		} else if err := e.put(t, *j, rep.Action.Evidence, &out); err != nil {
			out.Error = err.Error()
		}
	}
	return emit(core.EvAsideAnswered, out)
}

// bookAside chooses the provider for a side question and logs the question, or says
// why it cannot be asked.
func (e *Engine) bookAside(about core.Task, provider string, req *core.AsideRequested, emit func(string, any) error) (why string, err error) {
	e.booking.Lock()
	defer e.booking.Unlock()
	c, err := e.model.Choose(about, req.Tier, e.store.Spent)
	var no *model.Unavailable
	switch {
	case errors.As(err, &no) && no.Hold && req.Tier == core.RoleJudge:
		return "", errElsewhere
	case err != nil:
		if no != nil && no.OverBudget {
			if err := e.tellSpent(about.Profile, no.Why); err != nil {
				return "", err
			}
		}
		return err.Error(), nil
	case c.Provider != provider:
		return "", errElsewhere
	}
	req.Model, req.Plan = c.Model, c.Plan
	if err := e.sayRoute(about.Profile, req.Tier, c); err != nil {
		return "", err
	}
	return "", emit(core.EvAsideRequested, *req)
}
