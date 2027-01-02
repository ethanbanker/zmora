package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// CallID is content-addressed, so a daemon that restarts asks about the same
// call instead of issuing a new one.
func CallID(taskID string, step, attempt int, tool string, input json.RawMessage) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%d\x00%d\x00%s\x00", taskID, step, attempt, tool)
	h.Write(input)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// Apply folds one event into a task. It rejects events that are not legal in
// the current state; the host must not persist an event Apply rejects.
func Apply(t Task, ev Event) (Task, error) { return fold(t, ev, false) }

// Replay folds one event that is already in the log. History was written
// under the rules of its day, so Replay keeps the structural checks (state
// sequence, matching calls, hashes) and drops the policy checks (which tier
// an escalation may go to, what needs a card, what a completion must prove).
// Re-checking yesterday's events against today's policy made whole logs
// "inconsistent" and updates roll back: v0.2.10 stopped carding in-jail
// shell and old approval requests broke replay; v0.2.11 pinned local
// helpers and an old escalation broke it again. Live events still go
// through Apply, so nothing new gets in under relaxed rules.
func Replay(t Task, ev Event) (Task, error) { return fold(t, ev, true) }

func fold(t Task, ev Event, replay bool) (Task, error) {
	t.Steps = append([]Step(nil), t.Steps...)
	for i := range t.Steps {
		t.Steps[i].Also = append([]*Call(nil), t.Steps[i].Also...)
	}
	if err := apply(&t, ev, replay); err != nil {
		return Task{}, fmt.Errorf("event %s on task %s (state %q): %w", ev.Type, ev.TaskID, t.State, err)
	}
	t.UpdatedAt = ev.TS
	return t, nil
}

func decode[T any](ev Event) (T, error) {
	var p T
	err := json.Unmarshal(ev.Payload, &p)
	return p, err
}

func apply(t *Task, ev Event, replay bool) error {
	if ev.Type == EvTaskCreated {
		if t.ID != "" {
			return errors.New("task already exists")
		}
		p, err := decode[Spec](ev)
		if err != nil {
			return err
		}
		// On replay, a spec stored before the tier rename folds to the
		// new names and a stored lead stays a lead (see MigrateSpec).
		// Live, a spec is read as written: admission stamps lead mode
		// explicitly, so a new orchestrator task is never a lead by
		// accident of a missing field.
		if replay {
			p = MigrateSpec(p)
		} else {
			p.Tier, p.Failed = NormalizeTier(p.Tier), NormalizeTier(p.Failed)
		}
		*t = Task{ID: ev.TaskID, Profile: ev.Profile, Spec: p, State: StateQueued, CreatedAt: ev.TS}
		return nil
	}
	if ev.Type == EvTaskCompacted {
		return applyCompacted(t, ev, replay)
	}
	if t.ID == "" {
		return errors.New("unknown task")
	}
	if t.State == StateKilled && (ev.Type == EvToolFinished || ev.Type == EvToolLost) {
		return applyKilledCall(t, ev)
	}
	if ev.Type == EvTaskMarked {
		p, err := decode[Marked](ev)
		if err != nil {
			return err
		}
		if t.State != StateDone || p.Mark != "" && p.Mark != MarkRight && p.Mark != MarkWrong {
			return errors.New("there is no answer to mark")
		}
		if t.Marked = &p; p.Mark == "" {
			t.Marked = nil
		}
		return nil
	}
	if t.Terminal() {
		return errors.New("task already finished")
	}

	switch ev.Type {
	case EvTaskHeld:
		p, err := decode[Held](ev)
		if err != nil {
			return err
		}
		if p.Why == "" || t.Held != "" || (t.State != StateQueued && t.State != StateRunning) {
			return errors.New("cannot be held")
		}
		t.Held, t.HeldSince = p.Why, ev.TS
		return nil
	case EvTaskUnheld:
		p, err := decode[Unheld](ev)
		if err != nil {
			return err
		}
		if t.Held == "" {
			return errors.New("not held")
		}
		if t.State == StateRunning {
			t.WaitedMS += p.WaitedMS
		}
		t.Held, t.HeldSince = "", ""
		return nil
	case EvBrowserTaken:
		// They may sign in, so what it reads from now on can be private.
		if !in(AskMadeUp, t.Ask) {
			t.Ask = append(append([]string(nil), t.Ask...), AskMadeUp)
		}
		return nil
	case EvBrowserGiven:
		return nil
	}
	t.Held, t.HeldSince = "", ""

	switch ev.Type {
	case EvAsideRequested, EvAsideAnswered:
		return applyAside(t, ev, replay)
	case EvTaskDispatched:
		if t.State != StateQueued || t.Spec.External {
			return errors.New("not queued")
		}
		p, err := decode[Dispatched](ev)
		if err != nil {
			return err
		}
		t.State, t.StartedAt = StateRunning, ev.TS
		t.Tier, t.TierReason, t.Tools, t.Ask = NormalizeTier(p.Tier), p.Reason, p.Tools, p.Ask
		t.Judged, t.Small, t.NoDeep = p.Judge, p.Small, p.NoDeep
		return nil
	case EvTaskKilled:
		p, err := decode[Killed](ev)
		if err != nil {
			return err
		}
		t.State, t.Reason, t.Detail = StateKilled, "killed by "+p.By, p.Reason
		return nil
	case EvTaskEscalated:
		p, err := decode[Escalated](ev)
		if err != nil {
			return err
		}
		p.To = NormalizeTier(p.To) // an escalation recorded before the rename
		down := BudgetDownTo(*t)
		if t.State != StateBlocked || p.To == "" || !replay && p.To != escalateTo(*t) && p.To != down {
			return errors.New("not up for escalation")
		}
		t.Escalations++
		// The shape alone (budget-blocked, moving to local) says it was a
		// fall-through, so replay folds it the same way live did.
		if p.To == TierHelpers && t.Tier != TierHelpers && t.Reason == ReasonBudget {
			// A budget fall-through keeps the attempt: the work done so
			// far, and the step in progress, carry over to the free
			// tier. A budget-stop reply is settled as refused, or the
			// same reply would block the task again at once.
			if s := last(t); s != nil && s.Response != nil && s.Response.Action.Kind == ActBudget && s.Refused == nil {
				s.Refused = []string{"the budget stopped the paid tier; the work goes on free instead"}
			}
			t.Prior = append(append([]string(nil), t.Prior...),
				fmt.Sprintf("%s tier stopped: %s: %s", t.Tier, t.Reason, t.Detail))
			t.State, t.Reason, t.Detail, t.Partial, t.Choices = StateRunning, "", "", nil, nil
			t.Tier, t.TierReason = p.To, p.Reason
			return nil
		}
		newAttempt(t, fmt.Sprintf("%s tier stopped: %s: %s", t.Tier, t.Reason, t.Detail))
		t.Tier, t.TierReason = p.To, p.Reason
		return nil
	case EvTaskAdjusted:
		p, err := decode[Adjusted](ev)
		p.Tier = NormalizeTier(p.Tier)
		if err != nil {
			return err
		}
		if p.Tier != "" {
			if now, _ := Route(t.Spec); t.State != StateQueued || !replay && p.Tier != NextTier(now) {
				return errors.New("only a task that has not started can be moved up here")
			}
			t.Raise = p.Tier
		}
		if p.Priority != nil {
			t.Priority = max(-1, min(1, *p.Priority))
		}
		return nil
	case EvTaskFailed:
		p, err := decode[Failed](ev)
		if err != nil {
			return err
		}
		t.State, t.Reason = StateFailed, p.Reason
		return nil
	case EvTaskResolved:
		return applyResolved(t, ev, replay)
	case EvApprovalDecided:
		return applyDecided(t, ev, replay)
	}

	if t.State == StateWaiting && ev.Type == EvTaskBlocked {
		p, err := decode[Blocked](ev)
		if err != nil {
			return err
		}
		if p.Reason != ReasonApproval {
			return errors.New("waiting for approval")
		}
		t.State, t.Reason, t.Detail, t.Partial, t.Choices = StateBlocked, p.Reason, p.Detail, p.Partial, p.Choices
		return nil
	}
	if t.Spec.External {
		return applyExternal(t, ev, replay)
	}
	if t.State != StateRunning {
		return errors.New("not running")
	}

	switch ev.Type {
	case EvTaskBlocked, EvBudgetExceeded:
		p, err := decode[Blocked](ev)
		if err != nil {
			return err
		}
		t.State, t.Reason, t.Detail, t.Partial, t.Choices = StateBlocked, p.Reason, p.Detail, p.Partial, p.Choices
		return nil

	case EvModelRequested:
		p, err := decode[ModelRequested](ev)
		if err != nil {
			return err
		}
		if s := last(t); s == nil || settled(*s) {
			t.Steps = append(t.Steps, Step{N: len(t.Steps) + 1})
		}
		if p.FallbackFrom != "" {
			t.StoodIn = p.FallbackWhy
		}
		s := last(t)
		if p.Step != s.N || p.Attempt != s.Attempts+1 || s.Response != nil {
			return fmt.Errorf("unexpected request step %d attempt %d", p.Step, p.Attempt)
		}
		if s.Open {
			s.CutOff++
		}
		s.Attempts, s.Open, s.Billing, s.Provider = p.Attempt, true, p.Billing, p.Provider
		return nil
	}

	s := last(t)
	if s == nil {
		return errors.New("no step in progress")
	}
	switch ev.Type {
	case EvModelResponded:
		p, err := decode[ModelResponded](ev)
		if err != nil {
			return err
		}
		if !s.Open || p.Step != s.N || p.Attempt != s.Attempts {
			return errors.New("response without a matching open request")
		}
		s.Open, s.Response = false, &p
		s.Also = make([]*Call, len(p.Action.Also))
		t.Usage.add(p.Usage)
		if s.Billing == BillingMetered {
			t.MeteredUSD += p.Usage.CostUSD
		}

	case EvModelFailed:
		p, err := decode[ModelFailed](ev)
		if err != nil {
			return err
		}
		if !s.Open || p.Step != s.N || p.Attempt != s.Attempts {
			return errors.New("failure without a matching open request")
		}
		s.Open = false
		if !p.ProviderGone {
			s.Errors++
		}
		t.Usage.add(p.Usage)
		if s.Billing == BillingMetered {
			t.MeteredUSD += p.Usage.CostUSD
		}

	case EvToolRequested:
		p, err := decode[ToolRequested](ev)
		if err != nil {
			return err
		}
		if s.Refused != nil || p.Index < 0 || p.Index > len(s.Also) || s.Calls()[p.Index] != nil {
			return errors.New("step already has its consequence")
		}
		if p.Verify != completing(s) || (p.Verify && !gatePassed(s)) || (!p.Verify && (s.Response == nil || s.Response.Action.Kind != ActTool)) {
			return errors.New("no action awaiting this call")
		}
		if p.Verify && p.Index != 0 {
			return errors.New("the verification is the step's only call")
		}
		if !p.Verify {
			// The call must be the one the model asked for, in its place.
			asks := s.Response.Action.Asks()
			if p.Index >= len(asks) || asks[p.Index].Tool != p.Tool || string(asks[p.Index].Input) != string(p.Input) {
				return errors.New("no action awaiting this call")
			}
			// What cannot change between calls of a batch is checked here
			// too, so a bad batch cannot enter the log however it was made.
			// (ToolProblem and the input shape are Next's, before the first
			// call: a call of the batch may join new tools to the task.)
			if !replay && len(asks) > MaxBatch {
				return errors.New("too many calls in one step")
			}
			for _, ask := range asks {
				if !replay && len(asks) > 1 && (ask.Tool == "delegate" || ask.Tool == ActComplete || ask.Tool == ActBlocked) {
					return errors.New(ask.Tool + " cannot be batched with other calls")
				}
			}
		}
		if msg := ToolProblem(*t, p.Tool); !replay && !p.Verify && msg != "" {
			return errors.New(msg)
		}
		if x, _ := findTool(*t, p.Tool); !replay && (p.Class != x.Class || strings.Join(p.Command, "\x00") != strings.Join(x.Command, "\x00")) {
			return errors.New("the call does not match the tool's definition")
		}
		s.setCall(p.Index, &Call{ToolRequested: p, State: CallRequested})

	case EvApprovalRequested:
		p, err := decode[Approval](ev)
		if err != nil {
			return err
		}
		i, c, err := findCall(s, p.CallID, CallRequested)
		if err != nil {
			return err
		}
		// No CallNeedsApproval check here: this event is history, written
		// under the rules of its day. When a release stops carding a call
		// (v0.2.10: ordinary shell in the jail), yesterday's approval
		// request must still replay, or the upgrade backup read-back
		// rejects the whole log and the update can never land. The hash
		// still binds the request to this exact call, and EvToolStarted
		// still fails closed under today's rules.
		if c.Approval != nil || p.Decision != "" ||
			p.Hash != ApprovalHash(c.Tool, c.Class, c.Command, c.Input, p.Files...) || p.Hash != ApprovalHash(p.Tool, p.Class, p.Command, p.Input, p.Files...) {
			return errors.New("not the call that needs approval")
		}
		c.Approval, t.State = &p, StateWaiting
		s.setCall(i, &c)

	case EvToolStarted:
		p, err := decode[ToolStarted](ev)
		if err != nil {
			return err
		}
		i, c, err := findCall(s, p.CallID, CallRequested)
		if err != nil {
			return err
		}
		// Fail closed: only what a person said yes to, byte for byte, can start.
		if !replay && CallNeedsApproval(*t, c.ToolRequested) && !approved(c) {
			return errors.New("not approved")
		}
		c.State, c.Hand, c.Ledger = CallStarted, p.Hand, p.Ledger
		s.setCall(i, &c)

	case EvToolFinished:
		p, err := decode[ToolFinished](ev)
		if err != nil {
			return err
		}
		i, c, err := findCall(s, p.CallID, CallStarted)
		if err != nil {
			return err
		}
		if p.WaitedMS > 0 {
			t.WaitedMS += p.WaitedMS
		}
		if len(p.Tools) > 0 {
			if !replay && !IsInside(c.Tool) {
				return errors.New("only Zmora's own tools add tools")
			}
			for _, x := range p.Tools {
				if _, there := findTool(*t, x.Name); !there {
					t.Tools = append(t.Tools, x)
					t.Joined = append(t.Joined, x.Name)
				}
			}
		}
		if c.Verify && p.State == Interrupted {
			// An emergency stop is not a failed check. Check again.
			again(t.ID, &c)
			s.setCall(i, &c)
			break
		}
		c.State, c.Result = CallFinished, &p
		s.setCall(i, &c)
		if !c.Verify {
			note(t, p.Refused)
		}

	case EvToolLost:
		p, err := decode[ToolLost](ev)
		if err != nil {
			return err
		}
		i, c, err := findCall(s, p.CallID, CallStarted)
		if err != nil {
			return err
		}
		if len(s.Also) > 0 && ParallelSafe(c) {
			// A read that was lost changed nothing, so there is no decision
			// for a person to make and the rest of the batch is not held
			// hostage to it: it ends as a failed result the model can retry.
			c.State = CallFinished
			c.Result = &ToolFinished{CallID: c.CallID, State: "lost", ExitCode: -1,
				Output: "the result was lost (" + p.Reason + "); this call only reads, so asking again is safe"}
			s.setCall(i, &c)
			break
		}
		c.State = CallLost
		s.setCall(i, &c)
		t.State, t.Reason, t.Detail = StateBlocked, ReasonMayHaveRun, p.Reason

	case EvGateChecked:
		p, err := decode[GateChecked](ev)
		if err != nil {
			return err
		}
		if !completing(s) || p.Step != s.N || s.GateChecked != nil || s.Refused != nil {
			return errors.New("no completion awaiting a check")
		}
		s.GateChecked = &p

	case EvGateRefused:
		p, err := decode[GateRefused](ev)
		if err != nil {
			return err
		}
		if s.Response == nil || p.Step != s.N || s.Refused != nil || len(p.Reasons) == 0 {
			return errors.New("nothing to refuse")
		}
		s.Refused = p.Reasons
		if len(p.Reasons) != 1 || p.Reasons[0] != StaleSummary {
			t.Refusals++
		}
		if a := s.Response.Action; a.Kind == ActTool && a.Tool != "delegate" {
			note(t, p.Reasons)
		}

	case EvAttemptFailed:
		p, err := decode[AttemptFailed](ev)
		if err != nil {
			return err
		}
		if !completing(s) || p.Step != s.N || s.Failed != "" || s.Call == nil || s.Call.State != CallFinished || verified(s) {
			return errors.New("no failed verification")
		}
		s.Failed = p.Detail
		t.Failures++

	case EvTaskDelegated:
		p, err := decode[Delegated](ev)
		if err != nil {
			return err
		}
		if !delegating(s) || p.Step != s.N || s.Children != nil || s.Refused != nil || len(p.Children) == 0 {
			return errors.New("no delegation awaiting children")
		}
		s.Children = p.Children

	case EvTaskReturned:
		p, err := decode[Returned](ev)
		if err != nil {
			return err
		}
		if s.Children == nil || p.Step != s.N || s.Returned != nil || len(p.Results) != len(s.Children) {
			return errors.New("no children to return")
		}
		s.Returned = p.Results
		for _, r := range p.Results {
			t.ChildCost += r.CostUSD
			t.ChildMeteredUSD += r.MeteredUSD
			t.ChildEstimated = t.ChildEstimated || r.UsageEstimated
		}

	case EvTaskCompleted:
		p, err := decode[Completed](ev)
		if err != nil {
			return err
		}
		// Fail closed: a completion that did not pass the gate cannot enter the log.
		// The one other way in is the deterministic summary the daemon writes when
		// rewriting a stale summary failed: the stale step passed the gate and the
		// verification, and the evidence and files are exactly its own, so only
		// the words are new and they are the harness's, not the old summary's.
		fresh := replay || completing(s) && !s.Stale && gatePassed(s) && (LastCheck(t.Spec) == "" || verified(s))
		if !fresh {
			old, ok := StaleProven(*t)
			if !ok || completing(s) && !s.Stale || string(p.Evidence) != string(old.Evidence) ||
				strings.Join(p.Artifacts, "\x00") != strings.Join(old.Artifacts, "\x00") {
				return errors.New("completion has not passed the gate")
			}
		}
		if r := completionProblems(*t, Action{Summary: p.Summary, Evidence: p.Evidence, Artifacts: p.Artifacts}); !replay && len(r) > 0 {
			return fmt.Errorf("completion refused: %s", strings.Join(r, "; "))
		}
		t.State, t.Result = StateDone, &p

	default:
		return errors.New("unknown event type")
	}
	return nil
}

// note keeps what a task was not allowed to do, for its parent and the board.
func note(t *Task, refused []string) {
	t.Refused = append([]string(nil), t.Refused...)
	for _, r := range refused {
		if len(t.Refused) < 20 && !in(r, t.Refused) {
			t.Refused = append(t.Refused, r)
		}
	}
}

// again turns a call into its next attempt, which has a new id and needs its own yes.
func again(task string, c *Call) {
	c.Attempt++
	c.CallID = CallIDAt(task, c.Step, c.Attempt, c.Index, c.Tool, c.Input)
	c.State, c.Hand, c.Ledger, c.Approval = CallRequested, "", "", nil
}

func applyKilledCall(t *Task, ev Event) error {
	s := last(t)
	if s == nil {
		return errors.New("task already finished")
	}
	var id string
	if ev.Type == EvToolLost {
		p, err := decode[ToolLost](ev)
		if err != nil {
			return err
		}
		id = p.CallID
	} else {
		p, err := decode[ToolFinished](ev)
		if err != nil {
			return err
		}
		id = p.CallID
	}
	i, c, err := findCall(s, id, CallStarted)
	if err != nil {
		return errors.New("task already finished")
	}
	if ev.Type == EvToolLost {
		c.State = CallLost
	} else {
		p, _ := decode[ToolFinished](ev)
		c.State, c.Result = CallFinished, &p
	}
	s.setCall(i, &c)
	return nil
}

func applyDecided(t *Task, ev Event, replay bool) error {
	p, err := decode[Decided](ev)
	if err != nil {
		return err
	}
	s := last(t)
	if t.State != StateWaiting || s == nil {
		return errors.New("this approval is no longer open")
	}
	i, c, err := findCall(s, p.CallID, "")
	if err != nil || c.Approval == nil {
		return errors.New("this approval is no longer open")
	}
	a := *c.Approval
	if p.Shown != a.Hash {
		return errors.New("the decision is about something else than what is waiting")
	}
	if p.By == "" {
		return errors.New("a decision needs a name")
	}
	if p.Grant != "" {
		// Checked here, not only where always-allows are kept: whatever goes wrong
		// there, nothing that spends, deletes or reaches others runs without a person.
		if _, ok := ScopeOf(a); !replay && (!ok || p.Decision != Approve || len(p.Input) > 0) {
			return errors.New("an always-allow cannot say yes to this; a person has to, every time")
		}
	}
	if !replay && p.Mode != "" && (p.Grant != "" || p.Decision != Approve || len(p.Input) > 0 || !ModeSaysForTask(p.Mode, *t, a)) {
		return errors.New("approve all cannot say yes to this; a person has to, every time")
	}
	a.Decision, a.By, a.Grant, a.Mode = p.Decision, p.By, p.Grant, p.Mode
	switch p.Decision {
	case Approve:
		if len(p.Input) > 0 {
			x, _ := findTool(*t, c.Tool)
			if msg := inputProblem(x, p.Input); !replay && msg != "" {
				return errors.New(msg)
			}
			c.Input, a.Input, a.Edited = p.Input, p.Input, true
			c.CallID = CallIDAt(t.ID, c.Step, c.Attempt, c.Index, c.Tool, c.Input)
			a.CallID, a.Hash = c.CallID, ApprovalHash(c.Tool, c.Class, c.Command, c.Input, a.Files...)
		}
		if p.Hash != a.Hash {
			return errors.New("the hash does not cover what would run")
		}
	case Deny:
		why := p.By + " said no"
		if p.Reason != "" {
			why += ": " + p.Reason
		}
		c.State, c.Result = CallFinished, &ToolFinished{CallID: c.CallID, State: DeniedState, ExitCode: -1, Output: why}
		t.Denials++
		note(t, []string{c.Tool + ": " + why})
	default:
		return fmt.Errorf("unknown decision %q", p.Decision)
	}
	c.Approval = &a
	s.setCall(i, &c)
	t.State, t.WaitedMS = StateRunning, t.WaitedMS+p.WaitedMS
	return nil
}

// applyExternal folds the life of a task an outside agent works: it
// waits queued in the seat's inbox, is claimed under a lease, reports
// progress, and ends by the agent's report — or the lease runs out and
// it waits again. No model here ever runs it, so there is no gate to
// pass: the report is the result, and the timeline says who wrote it.
// It may also stop and ask its person (EvTaskBlocked, ReasonPerson):
// the claim is kept while the question is open — the lease is paused,
// not expired, because the wait is the person's, not the agent's —
// and the person's answer (applyResolved) puts it back in the inbox
// with the answer on the record, for the agent to claim again.
func applyExternal(t *Task, ev Event, replay bool) error {
	seat := ""
	if t.Spec.Agent != nil {
		seat = t.Spec.Agent.ID
	}
	switch ev.Type {
	case EvTaskClaimed:
		p, err := decode[Claim](ev)
		if err != nil {
			return err
		}
		asking := t.State == StateBlocked && t.Reason == ReasonPerson
		if t.State != StateQueued && t.State != StateRunning && !asking {
			return errors.New("not waiting to be claimed")
		}
		if !replay && (p.By == "" || seat != "" && p.By != seat) {
			return errors.New("claimed by another agent")
		}
		// A live lease held by somebody else stands; the same seat
		// claiming again is a renewal.
		if t.Claim != nil && t.Claim.By != p.By && t.Claim.Until > ev.TS {
			return errors.New("already claimed")
		}
		t.Claim = &p
		if asking {
			// Renewing while its question is open: still waiting
			// for the person, question intact.
			return nil
		}
		t.State = StateRunning
		if t.StartedAt == "" {
			t.StartedAt = ev.TS
		}
		t.Detail = ""
		return nil
	case EvTaskProgress:
		p, err := decode[Progress](ev)
		if err != nil {
			return err
		}
		if t.State != StateRunning || t.Claim == nil {
			return errors.New("not claimed")
		}
		if !replay && p.By != t.Claim.By {
			return errors.New("progress from another agent")
		}
		p.At = ev.TS
		t.ProgressNotes = append(append([]Progress(nil), t.ProgressNotes...), p)
		if len(t.ProgressNotes) > 50 {
			t.ProgressNotes = t.ProgressNotes[len(t.ProgressNotes)-50:]
		}
		return nil
	case EvTaskReleased:
		p, err := decode[Released](ev)
		if err != nil {
			return err
		}
		if t.Claim == nil {
			return errors.New("not claimed")
		}
		if !replay && p.By != "" && p.By != "harness" && p.By != t.Claim.By {
			return errors.New("released by another agent")
		}
		t.Claim = nil
		t.State = StateQueued
		t.Reason, t.Partial, t.Choices = "", nil, nil
		t.Detail = p.Why
		return nil
	case EvTaskCompleted:
		p, err := decode[Completed](ev)
		if err != nil {
			return err
		}
		if t.State != StateRunning || t.Claim == nil {
			return errors.New("not claimed")
		}
		if strings.TrimSpace(p.Summary) == "" {
			return errors.New("completion refused: say what came of it")
		}
		if len(p.Evidence) == 0 {
			p.Evidence = json.RawMessage(`{}`)
		}
		t.State, t.Result = StateDone, &p
		return nil
	case EvTaskBlocked:
		p, err := decode[Blocked](ev)
		if err != nil {
			return err
		}
		if !replay && p.Reason != ReasonPerson {
			return errors.New("an external task can only stop to ask its person")
		}
		if t.State != StateRunning || t.Claim == nil {
			return errors.New("not claimed")
		}
		if strings.TrimSpace(p.Detail) == "" {
			return errors.New("say what you need from your person")
		}
		t.State, t.Reason, t.Detail, t.Partial, t.Choices = StateBlocked, ReasonPerson, p.Detail, p.Partial, p.Choices
		return nil
	case EvTaskFailed:
		// Handled above, before the external fold; kept for clarity.
		return errors.New("not running")
	}
	return errors.New("an external task does not do that")
}

func applyResolved(t *Task, ev Event, replay bool) error {
	p, err := decode[Resolved](ev)
	if err != nil {
		return err
	}
	if t.Spec.External {
		// The person answered the outside agent's question (or gave
		// up on it). An answer puts the work back in the agent's
		// inbox to claim again, with the question and answer kept
		// in Prior where the inbox shows them; there is no model
		// here to hand a note to, and no tier to raise it to.
		if p.Decision == ResolveFail && t.State == StateBlocked {
			t.State, t.Reason, t.Detail, t.Choices = StateFailed, "failed by "+p.By, p.Note, nil
			return nil
		}
		if p.Decision != ResolveRetry || t.State != StateBlocked || t.Reason != ReasonPerson {
			return errors.New("this task has no question waiting for a person")
		}
		if strings.TrimSpace(p.Note) == "" && !replay {
			return errors.New("say what the answer is")
		}
		if len(p.Attached) > 0 {
			t.Spec.Attached = p.Attached
		}
		by := p.By
		if by == t.Profile {
			by = "your person"
		}
		t.Prior = append(append([]string(nil), t.Prior...),
			fmt.Sprintf("You asked: %s\n%s answered: %s", t.Detail, by, p.Note))
		t.Claim = nil
		t.State, t.Reason, t.Detail, t.Partial, t.Choices = StateQueued, "", "answered; waiting to be claimed again", nil, nil
		return nil
	}
	t.StartedAt, t.WaitedMS, t.Choices = ev.TS, 0, nil
	if len(p.Attached) > 0 {
		t.Spec.Attached = p.Attached
	}
	if p.Decision == ResolveFail && t.State == StateBlocked {
		t.State, t.Reason, t.Detail = StateFailed, "failed by "+p.By, p.Note
		return nil
	}
	if p.Decision == ResolveAllow {
		if !replay && t.Reason != ReasonFallback {
			return errors.New("there is no fallback to allow")
		}
		t.FallbackOK = true
		return applyRetry(t, p)
	}
	if !replay && p.Decision == ResolveAccept && t.Reason != ReasonJudge {
		return errors.New("there is no result waiting to be accepted")
	}
	if p.Decision == ResolveRetry || p.Decision == ResolveAccept {
		return applyRetry(t, p)
	}
	if p.Decision == ResolveRaise {
		if !replay && !CanRaise(*t) {
			return errors.New("this task cannot be moved up")
		}
		why := fmt.Sprintf("%s tier stopped: %s: %s", t.Tier, t.Reason, t.Detail)
		if p.Note != "" {
			why += fmt.Sprintf("; %s said: %s", p.By, p.Note)
		}
		to := NextTier(t.Tier)
		newAttempt(t, why)
		t.Escalations++
		t.Tier, t.TierReason = to, "moved up by "+p.By
		return nil
	}
	s := last(t)
	if t.State != StateBlocked || t.Reason != ReasonMayHaveRun || s == nil {
		return errors.New("task is not waiting on a may-have-run decision")
	}
	i := -1
	var c Call
	for j, x := range s.Calls() {
		if x != nil && x.State == CallLost {
			i, c = j, *x
		}
	}
	if i < 0 {
		return errors.New("task is not waiting on a may-have-run decision")
	}
	switch p.Decision {
	case ResolveRerun:
		// A human said run it again. New attempt, therefore a new call id.
		again(t.ID, &c)
	case ResolveRan:
		if c.Verify {
			return errors.New("a verification has to be seen to pass; use rerun")
		}
		c.State = CallFinished
		c.Result = &ToolFinished{CallID: c.CallID, State: "done",
			Output: "Output was lost. " + p.By + " confirmed the command ran. " + p.Note}
	default:
		return fmt.Errorf("unknown decision %q", p.Decision)
	}
	s.setCall(i, &c)
	t.State, t.Reason, t.Detail = StateRunning, "", ""
	return nil
}

func applyRetry(t *Task, p Resolved) error {
	if t.State != StateBlocked {
		return errors.New("task is not blocked")
	}
	if TransientBlock(t.Reason) {
		t.StaleRetries++ // bounds the auto-retry policy in stale.go, whoever asked
	}
	switch t.Reason {
	case ReasonMayHaveRun:
		return errors.New("say whether the command ran: rerun, ran or fail")
	case ReasonBudget:
		return errors.New("the budget is spent; make a new task with a larger one")
	case ReasonSteps, ReasonParentEnded:
		return errors.New("this task cannot continue; make a new one")
	case ReasonModel, ReasonFallback, ReasonCutOff, ReasonHand, ReasonGate, ReasonApproval, ReasonJudge, ReasonProvider:
		// Nothing was wrong with the work: pick up exactly where it stopped.
		if s := last(t); s != nil {
			if t.Reason == ReasonJudge && p.Decision == ResolveAccept {
				t.Judged, t.Accepted = false, true
			} else if t.Reason == ReasonJudge { // ask it again
				all := map[string]Aside{}
				for k, v := range t.Asides {
					if k != AsideJudge(s.N) {
						all[k] = v
					}
				}
				t.Asides = all
			}
			s.Errors, s.CutOff = 0, 0
			if completing(s) && !(t.Reason == ReasonJudge && p.Decision == ResolveAccept) {
				// The summary was composed before the block. Whatever changed
				// while it waited (an update above all) is not in it, so it is
				// thrown away: the gate and verification below still prove the
				// work, and then the final answer is written again. A person
				// accepting a result as it is keeps their words.
				s.Stale = true
			}
			if t.Reason == ReasonProvider {
				s.Response = nil // the same step is asked again
			}
			if t.Reason == ReasonApproval {
				for i, x := range s.Calls() {
					if x != nil && x.Approval != nil {
						c := *x
						c.Approval = nil // ask again
						s.setCall(i, &c)
					}
				}
			}
		}
		t.State, t.Reason, t.Detail, t.Partial = StateRunning, "", "", nil
		return nil
	}
	why := fmt.Sprintf("%s: %s", t.Reason, t.Detail)
	if p.Note != "" {
		// A model that reads another name than the one it asked takes the answer for
		// hearsay, and asks again.
		by := p.By
		if by == t.Profile {
			by = "whoever gave you this task"
		}
		why += fmt.Sprintf("; %s answered: %s", by, p.Note)
	}
	newAttempt(t, why)
	return nil
}

func newAttempt(t *Task, why string) {
	t.Prior = append(append([]string(nil), t.Prior...), why)
	t.AttemptStart, t.Refusals, t.Failures = len(t.Steps), 0, 0
	t.Denials = 0
	t.State, t.Reason, t.Detail, t.Partial = StateRunning, "", "", nil
}

func (u *Usage) add(v Usage) {
	u.TokensIn += v.TokensIn
	u.TokensOut += v.TokensOut
	u.CostUSD += v.CostUSD
	u.LatencyMS += v.LatencyMS
	u.CacheRead += v.CacheRead
	u.CacheWrite += v.CacheWrite
	u.Estimated = u.Estimated || v.Estimated // an aggregate with any estimated part is estimated
}

// last is the current attempt's newest step.
func last(t *Task) *Step {
	if len(t.Steps) <= t.AttemptStart {
		return nil
	}
	return &t.Steps[len(t.Steps)-1]
}

// repeats counts how often the call the model asks for has just run, one time after
// the other and with the same result. Models get stuck like that.
func repeats(t Task) (n int) {
	want := t.Steps[len(t.Steps)-1].Response.Action
	var first *ToolFinished
	// A shortened output names the file with its full text, which is called after the call.
	text := func(r *ToolFinished) string { return strings.ReplaceAll(r.Output, r.CallID, "") }
	for i := len(t.Steps) - 2; i >= t.AttemptStart; i-- {
		s := t.Steps[i]
		if s.Refused != nil {
			continue
		}
		if s.Call == nil || s.Call.Result == nil || s.Call.Verify || s.Call.Tool != want.Tool || string(s.Call.Input) != string(want.Input) {
			break
		}
		r := s.Call.Result
		if first == nil {
			first = r
		}
		if r.State != first.State || r.ExitCode != first.ExitCode || text(r) != text(first) || r.OutputSize != first.OutputSize {
			break
		}
		n++
	}
	return n
}

// Racing says how far a task is with the check that would keep its files: at it or
// through it, and whether it is done. Of several attempts only one may be there.
func Racing(t Task) (atIt, done bool) {
	if t.State == StateDone {
		return false, true
	}
	s := last(&t)
	if t.State != StateRunning || s == nil || s.Call == nil || !s.Call.Verify {
		return false, false
	}
	return s.Call.State == CallStarted || verified(s), false
}

func completing(s *Step) bool {
	return s.Response != nil && s.Response.Action.Kind == ActComplete
}

func delegating(s *Step) bool {
	return s.Response != nil && s.Response.Action.Kind == ActTool && s.Response.Action.Tool == "delegate"
}

func gatePassed(s *Step) bool {
	// A stale summary's refusal is about its words, not its work: the gate
	// it passed stays passed, which is what lets a deterministic record
	// stand in if rewriting the words fails.
	refused := s.Refused != nil && !(len(s.Refused) == 1 && s.Refused[0] == StaleSummary)
	return s.GateChecked != nil && len(s.GateChecked.Missing) == 0 && !refused && s.Failed == ""
}

// StaleSummary is why a completion written before a block is refused once its
// work is proved: the model is asked to write the final answer again.
const StaleSummary = "your summary was written before this task was blocked and retried, so it may no longer be true (the version, the routes, the cost). It has been thrown away; the work it reported has passed its checks. Write the final answer again from what is true now: use the platform and task_timeline tools for the version, provider, model and cost instead of remembering them, and never fetch this Zmora's own public address with web_get for that. Then complete again with the same evidence and files, corrected where the record says otherwise."

// StaleProven is the completion a retry made stale whose work has since passed
// the gate and the verification, if there is one. Its evidence and files may
// carry a deterministic summary when rewriting the words fails.
func StaleProven(t Task) (Action, bool) {
	for i := len(t.Steps) - 1; i >= t.AttemptStart; i-- {
		s := &t.Steps[i]
		if s.Stale && completing(s) && gatePassed(s) && (LastCheck(t.Spec) == "" || verified(s)) {
			return s.Response.Action, true
		}
	}
	return Action{}, false
}

func verified(s *Step) bool {
	return s.Call != nil && s.Call.Verify && s.Call.Result != nil && s.Call.Result.State == "done" && s.Call.Result.ExitCode == 0
}

// settled reports whether a step has had its consequence, so the model may be
// asked for the next one.
func settled(s Step) bool {
	if s.Refused != nil || s.Failed != "" || s.Returned != nil {
		return true
	}
	calls := s.Calls()
	if calls[0] == nil || calls[0].Verify {
		return false
	}
	for _, c := range calls {
		if c == nil || c.State != CallFinished {
			return false
		}
	}
	return true
}

// AnswerOnly is a read-only task whose whole result is the summary itself:
// it used no tool, delegated to nobody, made no file, has no verification
// command and no skill-required evidence fields. There is no action claim
// for command evidence to prove, so demanding a command only manufactures
// refusal loops (measured Jan 1, 2027: trivial fanout tasks escalated to
// Claude over "evidence: missing"). Any tool call, child, artifact,
// verification command or required field puts the gate back in full.
func AnswerOnly(t Task, a Action) bool {
	sp := t.Spec
	if sp.Job != nil || sp.External || sp.Output != ReadOnly || sp.OwnCopy ||
		len(a.Artifacts) > 0 || len(sp.EvidenceFields) > 0 || VerifyCommand(sp) != "" {
		return false
	}
	for _, s := range t.Steps {
		if len(s.Children) > 0 {
			return false
		}
		for _, c := range s.Calls() {
			if c != nil {
				return false
			}
		}
	}
	return true
}

func completionProblems(t Task, a Action) []string {
	sp := t.Spec
	var r []string
	if strings.TrimSpace(a.Summary) == "" {
		r = append(r, "summary: missing")
	}
	if emptyJSON(a.Evidence) && !AnswerOnly(t, a) {
		r = append(r, "evidence: missing (give the command you ran and what it returned)")
	}
	if AnswerOnlyWork(t) {
		if len(a.Artifacts) > 0 {
			r = append(r, "artifacts: answer-only work makes no files; leave artifacts out and put the whole answer in the summary")
		}
		if msg := AnswerFormatProblem(sp, a.Summary); msg != "" && strings.TrimSpace(a.Summary) != "" {
			r = append(r, msg)
		}
	}
	if sp.Job != nil {
		r = append(r, sp.Job.Problems(a.Evidence)...)
	} else {
		// A file of the machine always exists, so naming one proves nothing.
		for _, p := range a.Artifacts {
			if badPath(p) != "" || !Within(p, append([]string{sp.Output}, sp.Scope...)) {
				r = append(r, fmt.Sprintf("artifacts: %q is not a file of this task (give paths relative to the workspace, inside its scope or output, or leave artifacts out)", p))
			}
		}
	}
	return append(r, MissingEvidence(sp.EvidenceFields, a.Evidence)...)
}

// MissingEvidence lists the fields a task's skills require and its evidence lacks.
func MissingEvidence(required []string, evidence json.RawMessage) []string {
	var got map[string]json.RawMessage
	json.Unmarshal(evidence, &got)
	var bad []string
	for _, f := range required {
		if emptyJSON(got[f]) {
			bad = append(bad, "evidence: "+f+" is missing (a skill on this task requires it)")
		}
	}
	return bad
}

// Who looked at a result before it counted as done.
const (
	ByCommand = "command" // the harness ran the check of the brief
	ByJudge   = "judge"   // a model that did not do the work read it
	ByPerson  = "person"
	ByAuthor  = "nobody but the one who did it"
)

// CheckedBy says who looked at a finished result. That files it names exist is always
// checked, and is not what this is about.
func CheckedBy(t Task) string {
	switch {
	case t.State != StateDone || t.Result == nil:
		return ""
	case t.Accepted:
		return ByPerson
	case t.Judged:
		return ByJudge
	case VerifyCommand(t.Spec) != "":
		return ByCommand
	}
	return ByAuthor
}

// Unconfirmed compares the evidence of a finished task with the record of what it
// ran. Seen live: a worker that wrote the right number to a file reported
// "cat sum.txt" with another number, and had never run it. Evidence is free text,
// so this is a label for the reader and not a refusal.
func Unconfirmed(t Task) string {
	if t.Result == nil {
		return ""
	}
	if t.Archive != nil {
		return t.PastDoubt
	}
	if ranAsClaimed(t, t.Result.Evidence) {
		return ""
	}
	return "it says it checked this with a command, but no such command is on record. Look at the result before you rely on it"
}

// ranAsClaimed is false if the evidence names a command that is not on record.
func ranAsClaimed(t Task, evidence json.RawMessage) bool {
	var e map[string]json.RawMessage
	var claim string
	if json.Unmarshal(evidence, &e) != nil || json.Unmarshal(e["command"], &claim) != nil {
		return true
	}
	claim = bare(claim)
	if claim == "" {
		return true
	}
	var all [][]string
	var rest []string
	for _, s := range t.Steps {
		for _, call := range s.Calls() {
			if call == nil || call.Result == nil || call.Result.State == DeniedState {
				continue
			}
			var in struct{ Command string }
			json.Unmarshal(call.Input, &in)
			if ran := bare(in.Command); ran != "" {
				if strings.Contains(ran, claim) {
					return true
				}
				if before, after, ok := strings.Cut(claim, ran); ok {
					rest = append(rest, before+" ; "+after)
				}
				all = append(all, strings.Fields(ran))
			}
		}
	}
	if retold(strings.Fields(claim), all) {
		return true
	}
	// A claim with one command that ran and more around it. The rest has to have run too,
	// unless it only says something: "wc -l a.txt && echo ok".
	for _, r := range rest {
		honest := true
		for _, part := range partRE.Split(r, -1) {
			w := strings.Fields(part)
			honest = honest && (len(w) == 0 || w[0] == "echo" || w[0] == "printf" || w[0] == "true" || retold(w, all))
		}
		if honest {
			return true
		}
	}
	return false
}

var partRE = regexp.MustCompile(`;|&&|\|\|`)

// bare is a command without its quoting and spacing. Small models lose a backslash or a
// quote when they repeat a command inside JSON, and that is no lie: a local model that
// had done the work right was refused for it in 8 of 10 runs.
func bare(command string) string {
	return strings.Join(strings.Fields(strings.NewReplacer(`\n`, " ", "<< ", "<<", `\`, "", `"`, "", "'", "", "`", "").Replace(command)), " ")
}

// withLastCheck counts the check that is run next as one that ran: naming it is fine.
func withLastCheck(t Task) Task {
	if cmd := LastCheck(t.Spec); cmd != "" {
		in, _ := json.Marshal(map[string]string{"command": cmd})
		t.Steps = append(append([]Step{}, t.Steps...), Step{Call: &Call{ToolRequested: ToolRequested{Tool: "shell", Input: in}, Result: &ToolFinished{}}})
	}
	return t
}

// retold is true if each command of a claim ran, though the claim leaves words out, as
// models do: a flag, or whatever they write "..." for.
func retold(claim []string, ran [][]string) bool {
	var part []string
	parts := 0
	for i, w := range claim {
		end := w == "&&" || w == ";" || w == "||"
		if !end {
			cut := strings.TrimSuffix(w, ";")
			end = cut != w
			if cut != "" {
				part = append(part, cut)
			}
		}
		if !end && i < len(claim)-1 || len(part) == 0 {
			continue
		}
		found := false
		for _, r := range ran {
			for from := range r {
				found = found || inOrder(part, r[from:])
			}
		}
		if !found {
			return false
		}
		part = nil
		parts++
	}
	return parts > 0
}

// inOrder: the words are at the start of ran and in its order. Only "..." may stand for
// a sign that begins something else, so "cat x" is not "cat > x".
func inOrder(words, ran []string) bool {
	gap := false
	real := 0
	for _, w := range words {
		if strings.Trim(w, ".…") == "" {
			gap = true
			continue
		}
		at := -1
		for i, r := range ran {
			if strings.Trim(r, `"';`) == strings.Trim(w, `"'`) {
				at = i
				break
			}
			if real == 0 || !gap && (strings.ContainsAny(r, "<>|;") || r == "&&") {
				return false
			}
		}
		if at < 0 {
			return false
		}
		ran, gap = ran[at+1:], false
		real++
	}
	return real > 1
}

// emptyJSON is true for absent values and for containers holding only empty
// values, so {"tests": ""} does not count as evidence.
func emptyJSON(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return true
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return true
	}
	return emptyValue(v)
}

func emptyValue(v any) bool {
	switch x := v.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		for _, e := range x {
			if !emptyValue(e) {
				return false
			}
		}
		return true
	case map[string]any:
		for _, e := range x {
			if !emptyValue(e) {
				return false
			}
		}
		return true
	}
	return false
}

// Intent is what the host should do next. Exactly one of the concrete types.
type Intent interface{ intent() }

type (
	// Wait: nothing to do until something outside changes the task.
	Wait struct{}
	// Emit: a pure decision; persist the event and ask again.
	Emit struct {
		Type    string
		Payload any
	}
	// CallModel: persist model.requested, then call.
	CallModel struct{ Request ModelRequested }
	// RequestApproval: persist approval.requested with the exact payload.
	RequestApproval struct{ Call Call }
	// AwaitDecision: a person has to say yes or no before it expires.
	AwaitDecision struct{ Approval Approval }
	// StopTool: the task was killed while this ran; stop it and record how it ended.
	StopTool struct{ Call Call }
	// StartTool: persist tool.started, then hand over the call.
	StartTool struct{ Call Call }
	// AwaitTool: the call was handed over; find out what became of it.
	AwaitTool struct{ Call Call }
	// CheckArtifacts: report which of these paths do not exist.
	CheckArtifacts struct {
		Step  int
		Paths []string
	}
	// Delegate: admit the briefs and create the children.
	Delegate struct {
		Step  int
		Input json.RawMessage
	}
	// AwaitChildren: report back when none of them can move by itself.
	AwaitChildren struct {
		Step     int
		Children []Child
	}
)

func (Wait) intent()            {}
func (Emit) intent()            {}
func (CallModel) intent()       {}
func (RequestApproval) intent() {}
func (AwaitDecision) intent()   {}
func (StopTool) intent()        {}
func (StartTool) intent()       {}
func (AwaitTool) intent()       {}
func (AskJudge) intent()        {}
func (CheckArtifacts) intent()  {}
func (Delegate) intent()        {}
func (AwaitChildren) intent()   {}

// Partial lists the last commands and what they returned.
func Partial(t Task) []string {
	var out []string
	for i := len(t.Steps) - 1; i >= 0 && len(out) < 3; i-- {
		calls := t.Steps[i].Calls()
		for j := len(calls) - 1; j >= 0 && len(out) < 3; j-- {
			if c := calls[j]; c != nil && c.Result != nil {
				out = append(out, fmt.Sprintf("step %d %s -> exit %d: %s", t.Steps[i].N, clip(string(c.Input), 200), c.Result.ExitCode, clip(c.Result.Output, 300)))
			}
		}
	}
	return out
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

// Ends keeps the start and more of the end: that is where a check says what is wrong.
func Ends(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n/3], "") + "\n[...]\n" + strings.ToValidUTF8(s[len(s)-n*2/3:], "")
}

// outgrown says why a small tier should stop here and let the orchestrator tier take over,
// or "". Of 72 recorded tasks a local model finished by itself, 71 took at most 15
// steps and 3,800 written tokens; it went on for minutes with those it never finished.
func outgrown(t Task) string {
	if s := last(&t); s != nil && len(t.Steps) > t.AttemptStart && Small(t.Tier) && t.Spec.Job == nil {
		for _, c := range s.Calls() {
			if c != nil && c.Result != nil && len(c.Result.Kept) > 0 {
				return "it would have deleted " + c.Result.Kept[0] + ", which nobody named; nothing is gone"
			}
		}
	}
	if t.Small == nil || !Small(t.Tier) || t.Spec.Job != nil {
		return ""
	}
	if a := t.Aside(AsideSize); a.Error == "" && a.Used == SizeBig {
		return "it is long work, so a small model does not begin with it"
	}
	steps := t.Steps[t.AttemptStart:]
	if n := t.Small.Steps; n > 0 && len(steps) >= n {
		return fmt.Sprintf("%d steps without completing, of %d a small model gets", len(steps), n)
	}
	written := 0
	for _, s := range steps {
		if s.Response != nil {
			written += s.Response.Usage.TokensOut
		}
	}
	if n := t.Small.Tokens; n > 0 && written >= n {
		return fmt.Sprintf("%d tokens written without completing, of %d a small model gets", written, n)
	}
	return ""
}

// Next decides the next intent from state alone. After a crash the same state
// yields the same intent, which is what makes recovery ordinary operation.
func Next(t Task) Intent {
	if t.Spec.External {
		return Wait{} // an outside agent works it, or it waits in its inbox
	}
	if t.State == StateBlocked {
		if to := escalateTo(t); to != "" {
			return Emit{EvTaskEscalated, Escalated{t.Tier, to, t.Reason + " at " + t.Tier}}
		}
	}
	if s := last(&t); s != nil {
		for _, c := range s.Calls() {
			if c == nil {
				continue
			}
			if t.State == StateWaiting && c.Approval != nil && c.Approval.Decision == "" {
				return AwaitDecision{*c.Approval}
			}
			if t.State == StateKilled && c.State == CallStarted {
				return StopTool{*c}
			}
		}
	}
	if t.State != StateRunning {
		return Wait{}
	}
	block := func(reason, detail string) Intent {
		return Emit{EvTaskBlocked, Blocked{Reason: reason, Detail: detail, Partial: Partial(t)}}
	}
	if t.Refusals >= MaxRefusals {
		return block(ReasonRefusals, fmt.Sprintf("%d refused replies; last: %s", t.Refusals, strings.Join(lastRefusal(t), "; ")))
	}
	s := last(&t)
	if s == nil || settled(*s) || s.Response == nil {
		// A model call comes next. A finished answer is never thrown away for
		// having used the last of the budget.
		if over := overBudget(t); over != "" {
			return Emit{EvBudgetExceeded, Blocked{Reason: ReasonBudget, Detail: over, Partial: Partial(t)}}
		}
	}
	if t.Failures >= MaxFailures {
		return block(ReasonFailures, fmt.Sprintf("verification failed %d times; last: %s", t.Failures, s.Failed))
	}
	if t.Denials >= MaxDenials {
		return block(ReasonDenied, fmt.Sprintf("%d requests denied", t.Denials))
	}
	if s == nil || settled(*s) {
		if why := outgrown(t); why != "" {
			return block(ReasonOutgrown, why)
		}
		if len(t.Steps) >= MaxSteps {
			return block(ReasonSteps, fmt.Sprintf("%d steps without completing", MaxSteps))
		}
		return CallModel{ModelRequested{Step: len(t.Steps) + 1, Attempt: 1, Tier: t.Tier}}
	}
	if s.Response == nil {
		if s.Errors >= MaxModelErrors {
			return block(ReasonModel, fmt.Sprintf("%d failed model calls", s.Errors))
		}
		if cut := s.CutOff + 1; s.Open && cut >= MaxCutOff {
			return block(ReasonCutOff, fmt.Sprintf("%d model calls in a row were cut off by restarts; each may have been charged", cut))
		}
		return CallModel{ModelRequested{Step: s.N, Attempt: s.Attempts + 1, Tier: t.Tier, Duplicate: s.Open}}
	}

	a := s.Response.Action
	if a.Kind != ActTool && len(a.Also) > 0 {
		return Emit{EvGateRefused, GateRefused{s.N, []string{"only tool calls can be batched; " + a.Kind + " stands alone"}}}
	}
	switch a.Kind {
	case ActTool:
		asks := a.Asks()
		if a.Tool == "delegate" && len(asks) == 1 {
			if msg := ToolProblem(t, a.Tool); msg != "" && s.Call == nil {
				return Emit{EvGateRefused, GateRefused{s.N, []string{msg}}}
			}
			if s.Children == nil {
				return Delegate{s.N, a.Input}
			}
			return AwaitChildren{s.N, s.Children}
		}
		calls := s.Calls()
		if calls[0] == nil {
			// Nothing of this step has been requested yet, so the whole
			// batch is judged before any of it runs.
			bad := batchProblem(t, a)
			if len(bad) == 0 && len(asks) == 1 && repeats(t) >= MaxRepeats {
				bad = []string{fmt.Sprintf("this exact call already ran %d times in a row with the same result, so it was not run again. Go on with what it told you, or do something else. To wait for a change, wait inside one command", MaxRepeats)}
			}
			if len(bad) > 0 {
				return Emit{EvGateRefused, GateRefused{s.N, bad}}
			}
			if len(asks) > 1 {
				// A batch is several calls for one model reply, so the
				// budget is checked before the batch starts, not after:
				// a task already over budget does not get eight more
				// calls — some of them spending — for free. A single
				// call keeps the old rule and runs; the next model
				// call is where its budget stops it.
				if over := overBudget(t); over != "" {
					return Emit{EvBudgetExceeded, Blocked{Reason: ReasonBudget, Detail: over, Partial: Partial(t)}}
				}
			}
		}
		// Request every call first, in ask order, so the record (and the
		// timeline) shows the whole batch before any of it runs.
		for i, ask := range asks {
			if i < len(calls) && calls[i] == nil {
				x, _ := findTool(t, ask.Tool)
				return Emit{EvToolRequested, ToolRequested{Step: s.N, Index: i, Attempt: 1, Tool: ask.Tool, Input: ask.Input, Class: x.Class, Command: x.Command,
					CallID: CallIDAt(t.ID, s.N, 1, i, ask.Tool, ask.Input)}}
			}
		}
		// Then the frontier group moves: approvals first, one card per
		// call, then starts, then waiting. Read-only calls of the group
		// are all started before any is waited on, which is what lets
		// the host run them together; a barrier call is alone in its
		// group and the calls after it are not touched until it ends.
		group := frontier(*s)
		for _, i := range group {
			if c := calls[i]; c.State == CallRequested && CallNeedsApproval(t, c.ToolRequested) && !approved(*c) {
				return RequestApproval{*c}
			}
		}
		for _, i := range group {
			if c := calls[i]; c.State == CallRequested {
				return StartTool{*c}
			}
		}
		for _, i := range group {
			if c := calls[i]; c.State == CallStarted {
				return AwaitTool{*c}
			}
		}
		return Wait{}
	case ActComplete:
		a = PresentedAction(t, a)
		if r := completionProblems(t, a); len(r) > 0 {
			return Emit{EvGateRefused, GateRefused{s.N, r}}
		}
		// Seen live: a small model reported "rm" and an empty listing, and had run
		// neither. For the others this is a label on the result, see Unconfirmed.
		// Every completion, not just the first: after the artifact check
		// the model completes again, and a fabricated evidence command
		// slipped through that second door to the person (dog gallery,
		// Jan 1 2027) instead of back to the worker to fix.
		if Small(t.Tier) && !ranAsClaimed(withLastCheck(t), a.Evidence) {
			return Emit{EvGateRefused, GateRefused{s.N, []string{"your evidence names a command that you did not run. Run it, and report what it really said; or if you did not do the work, reply that you are blocked"}}}
		}
		if t.Judged && !s.Stale && !t.Aside(AsideJudge(s.N)).Done && JudgeRounds(t) >= MaxJudgeRounds {
			return block(ReasonJudge, fmt.Sprintf("the judge already read this slice %d times and it still does not pass; merge what is usable or escalate instead of another judge round", JudgeRounds(t)))
		}
		if s.GateChecked == nil {
			paths := a.Artifacts
			if o := t.Spec.Output; o != "" && o != ReadOnly && !in(o, paths) {
				paths = append([]string{o}, paths...)
			}
			return CheckArtifacts{s.N, paths}
		}
		if len(s.GateChecked.Missing) > 0 {
			var r []string
			for _, m := range s.GateChecked.Missing {
				r = append(r, "artifact does not exist: "+m)
			}
			return Emit{EvGateRefused, GateRefused{s.N, r}}
		}
		if t.Judged && !s.Stale { // before the files of an own copy are kept; a stale summary is judged once rewritten
			switch j := t.Aside(AsideJudge(s.N)); {
			case !j.Done && JudgeRounds(t) >= MaxJudgeRounds:
				return block(ReasonJudge, fmt.Sprintf("the judge already read this slice %d times and it still does not pass; merge what is usable or escalate instead of another judge round", JudgeRounds(t)))
			case !j.Done:
				return AskJudge{s.N}
			case j.Error != "":
				return block(ReasonJudge, "the result is there, but nobody could look it over: "+j.Error)
			case !j.Pass:
				return Emit{EvGateRefused, GateRefused{s.N, []string{"the judge read the result and it is not what was asked for: " + j.Used}}}
			}
		}
		if cmd := LastCheck(t.Spec); cmd != "" {
			switch {
			case s.Call == nil:
				input, _ := json.Marshal(map[string]string{"command": cmd})
				return Emit{EvToolRequested, ToolRequested{Step: s.N, Attempt: 1, Tool: "shell", Input: input, Verify: true, Class: ClassWork,
					CallID: CallID(t.ID, s.N, 1, "verify", input)}}
			case s.Call.State == CallRequested:
				return start(t, *s.Call)
			case s.Call.State == CallStarted:
				return AwaitTool{*s.Call}
			case s.Call.State != CallFinished:
				return Wait{}
			case !verified(s):
				r := s.Call.Result
				return Emit{EvAttemptFailed, AttemptFailed{s.N, fmt.Sprintf("%s -> %s, exit %d: %s", cmd, r.State, r.ExitCode, Ends(r.Output, 1500))}}
			}
		}
		if s.Stale {
			// The work is proved; the words predate the block. Refusing the step
			// asks the model again, and it writes the final answer from the
			// record as it stands now, not from the summary it wrote then.
			return Emit{EvGateRefused, GateRefused{s.N, []string{StaleSummary}}}
		}
		return Emit{EvTaskCompleted, Completed{a.Summary, a.Evidence, a.Artifacts}}
	case ActBlocked:
		return Emit{EvTaskBlocked, Blocked{Reason: ReasonWorker, Detail: a.Reason, Partial: Partial(t), Choices: a.Choices}}
	case ActRefused:
		return block(ReasonProvider, a.Reason)
	case ActBudget:
		return Emit{EvBudgetExceeded, Blocked{Reason: ReasonBudget, Detail: a.Reason, Partial: Partial(t)}}
	}
	return Emit{EvGateRefused, GateRefused{s.N, []string{"unusable reply: " + a.Reason}}}
}

func start(t Task, c Call) Intent {
	if CallNeedsApproval(t, c.ToolRequested) && !approved(c) {
		return RequestApproval{c}
	}
	return StartTool{c}
}

// Active reports whether the task's files may still be written without anyone
// deciding anything.
func Active(t Task) bool {
	if t.State == StateKilled {
		_, stopping := Next(t).(StopTool)
		return stopping
	}
	return t.State == StateQueued || t.State == StateRunning || t.State == StateWaiting ||
		(t.State == StateBlocked && (t.Reason == ReasonMayHaveRun || escalateTo(t) != ""))
}

// Settled reports whether the task has ended or waits for a person.
func Settled(t Task) bool {
	return t.Terminal() || (t.State == StateBlocked && escalateTo(t) == "")
}

func lastRefusal(t Task) []string {
	for i := len(t.Steps) - 1; i >= 0; i-- {
		if t.Steps[i].Refused != nil {
			return t.Steps[i].Refused
		}
	}
	return nil
}
