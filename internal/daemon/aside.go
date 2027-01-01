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
// counts as done. The default is on for unverifiable local/light work
// only — helpers and small-tier results no command can check, whose
// evidence is the word of a small (often free/local, refusal-removed)
// model. A result a brief's command can verify skips the judge: the
// command is the check, and judging it too would only add cost. The
// person can turn the judge off entirely, or on for every tier, in
// Settings; an explicit on keeps judging worker/deep/chat results as it
// always did. The judge runs on its own chain, which follows the worker
// (Everyday) chain until chosen otherwise — paid first where that chain
// is paid, local fallback where it falls back — and its material is
// bounded (brief, report, named files, last steps), so cost per judgment
// is one capped call. With no model to judge on, the default does not
// block work nobody could check; an explicit on still does, visibly.
func (e *Engine) judges(t core.Task, tier string) bool {
	if t.Spec.Job != nil || core.VerifyCommand(t.Spec) != "" || !e.does(t.Profile, core.RoleJudge) {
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
		// The parent briefed a slice with a format contract and checks
		// what comes back; a judge call per fanout slice is the tax
		// (and loop) this contract exists to remove. A person who
		// turned the judge explicitly on still gets it, above.
		return false
	}
	if tier != core.TierHelpers && tier != core.TierSmall {
		return false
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
		a := s.Response.Action
		j := &core.Job{Kind: core.JobJudge, About: core.Ends(what, 20000) + "\n\nHOW TO CHECK IT: " + t.Spec.Verification + "\nWHERE IT WRITES: " + t.Spec.Output}
		j.Items = []core.JobItem{{ID: "report", Text: core.Ends(a.Summary+"\nEvidence: "+string(a.Evidence)+"\nFiles: "+strings.Join(a.Artifacts, ", "), 12000)}}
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
