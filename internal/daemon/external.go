package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// External agent seats: an agent that lives elsewhere (Duet, a cloud
// agent) with an account here. Work handed to it — "@duet …" in chat,
// an "agent_name" delegate brief, an API brief naming it — does not
// run on a model here. It waits in the seat's inbox until the agent
// itself claims it with its key, reports progress, and completes or
// fails it. The report lands where the work was asked for: the chat
// turn, the parent's child results, the timeline and the room.
//
// The protocol, with the seat's key (Authorization: Bearer zk_…):
//
//	GET  /api/v1/inbox                 work waiting, and work claimed
//	POST /api/v1/inbox/{id}/claim      take it, under a lease
//	POST /api/v1/inbox/{id}/progress   {"note": "…"}; renews the lease
//	POST /api/v1/inbox/{id}/report     {"state": "done"|"failed"|"give_back"|"needs_person", …}
//	POST /api/v1/heartbeat             presence; also renews its leases
//
// needs_person is a question only the person can answer: the task
// stops as needs_person (the person is told, in chat and by notice,
// with choices as buttons when given), the claim and lease pause
// while it waits, and the answer puts the work back in the inbox —
// claim it again and the inbox item carries the question and answer.
//
// MCP tools say the same: inbox, claim_task, report_task, heartbeat.
// A lease that runs out puts the task back in the inbox, visibly.

const (
	claimLease   = 15 * time.Minute // renewed by progress and heartbeat
	seatSeenFor  = 2 * time.Minute  // polling/heartbeat this recently is online
	inboxWaitMax = 50               // seconds, like task long-poll
)

// seatOnline: the agent was seen polling or heartbeating recently, or
// used its key in the last couple of minutes.
func (e *Engine) seatOnline(k APIKey) bool {
	at := e.seatSeenAt(k)
	return !at.IsZero() && time.Since(at) < seatSeenFor
}

func atTime(s string) time.Time { return at(s) }

// touchSeat records presence for a seat key.
func (e *Engine) touchSeat(id string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.seenAgent == nil {
		e.seenAgent = map[string]time.Time{}
	}
	e.seenAgent[id] = time.Now()
}

// InboxItem is one piece of work in an external seat's inbox.
type InboxItem struct {
	ID        string   `json:"id"`
	Goal      string   `json:"goal"`
	Brief     string   `json:"brief"`
	From      string   `json:"from,omitempty"` // who handed it over
	State     string   `json:"state"`          // waiting | claimed | needs_person
	ClaimedBy string   `json:"claimed_by,omitempty"`
	LeaseTo   string   `json:"lease_until,omitempty"`
	CreatedAt string   `json:"created_at"`
	BudgetUSD float64  `json:"budget_usd,omitempty"`
	Scope     []string `json:"scope,omitempty"`
	Output    string   `json:"output,omitempty"`
	Dropped   []string `json:"dropped,omitempty"`
	Progress  []string `json:"progress,omitempty"`
	// Question is open while state is needs_person: what the agent
	// asked its person, still unanswered.
	Question string `json:"question,omitempty"`
	// Answers are the questions the person has answered so far,
	// each "You asked: …\n<who> answered: …", oldest first.
	Answers []string `json:"answers,omitempty"`
}

func inboxItem(t core.Task) InboxItem {
	it := InboxItem{ID: t.ID, Goal: t.Spec.Goal, Brief: t.Spec.Brief, State: "waiting",
		CreatedAt: t.CreatedAt, BudgetUSD: t.Spec.Budget.MaxCostUSD, Scope: t.Spec.Scope,
		Output: t.Spec.Output, Dropped: t.Spec.Dropped}
	if t.Spec.Agent != nil {
		it.From = t.Spec.Agent.From
	}
	if t.Claim != nil {
		it.State, it.ClaimedBy, it.LeaseTo = "claimed", t.Claim.Name, t.Claim.Until
	}
	if t.State == core.StateBlocked && t.Reason == core.ReasonPerson {
		it.State, it.Question = "needs_person", core.Asked(t)
	}
	it.Answers = t.Prior
	for _, p := range t.ProgressNotes {
		it.Progress = append(it.Progress, p.Note)
	}
	return it
}

// inboxOf lists a seat's waiting and claimed external tasks, oldest first.
func (e *Engine) inboxOf(k APIKey) []InboxItem {
	var out []InboxItem
	for _, t := range e.Tasks() {
		if t.Spec.External && t.Spec.Agent != nil && t.Spec.Agent.ID == k.ID && !t.Terminal() {
			out = append(out, inboxItem(t))
		}
	}
	return out
}

var errNoInbox = errors.New("there is no such work in your inbox")

// inboxTask finds one inbox task of this seat, or errNoInbox. Another
// seat's work is not visible, claimed or not.
func (e *Engine) inboxTask(k APIKey, id string) (core.Task, error) {
	t, ok := e.Task(id)
	if !ok || !t.Spec.External || t.Spec.Agent == nil || t.Spec.Agent.ID != k.ID {
		return core.Task{}, errNoInbox
	}
	return t, nil
}

func leaseUntil() string { return time.Now().Add(claimLease).UTC().Format(time.RFC3339) }

// ClaimInbox takes a waiting task under a lease. Claiming again is a
// renewal. The seat must still be external and unexpired: a seat
// switched back to internal, or ended, claims nothing new.
func (e *Engine) ClaimInbox(k APIKey, id string) (InboxItem, error) {
	if k.Agent == nil || !k.Agent.External {
		return InboxItem{}, errors.New("this seat is not an external agent; work handed to it runs here")
	}
	if k.Agent.over(time.Now()) {
		return InboxItem{}, errors.New("this account has ended; ask for it to be renewed")
	}
	e.touchSeat(k.ID)
	t, err := e.inboxTask(k, id)
	if err != nil {
		return InboxItem{}, err
	}
	if t.Terminal() {
		return InboxItem{}, errors.New("that work has already ended")
	}
	if err := e.commit(core.EvTaskClaimed, t.Profile, t.ID,
		core.Claim{By: k.ID, Name: k.Name, Until: leaseUntil()}); err != nil {
		return InboxItem{}, err
	}
	e.wake()
	t, _ = e.Task(id)
	return inboxItem(t), nil
}

// ProgressInbox records a word from the agent and renews its lease.
func (e *Engine) ProgressInbox(k APIKey, id, note string) (InboxItem, error) {
	if note = strings.TrimSpace(note); note == "" {
		return InboxItem{}, errors.New("say how it goes")
	}
	e.touchSeat(k.ID)
	t, err := e.inboxTask(k, id)
	if err != nil {
		return InboxItem{}, err
	}
	if t.Claim == nil || t.Claim.By != k.ID {
		return InboxItem{}, errors.New("claim it first")
	}
	if t.State == core.StateBlocked && t.Reason == core.ReasonPerson {
		return InboxItem{}, errors.New("your question is waiting for your person; the answer puts this back in your inbox to claim again")
	}
	if err := e.commit(core.EvTaskProgress, t.Profile, t.ID,
		core.Progress{By: k.ID, Name: k.Name, Note: core.Ends(note, 4000)}); err != nil {
		return InboxItem{}, err
	}
	// Progress renews the lease, so long work is not requeued under it.
	if err := e.commit(core.EvTaskClaimed, t.Profile, t.ID,
		core.Claim{By: k.ID, Name: k.Name, Until: leaseUntil()}); err != nil {
		return InboxItem{}, err
	}
	t, _ = e.Task(id)
	return inboxItem(t), nil
}

// Report is how an external agent ends, gives back, or asks its
// person about claimed work.
type Report struct {
	State     string          `json:"state"` // done | failed | give_back | needs_person
	Summary   string          `json:"summary,omitempty"`
	Evidence  json.RawMessage `json:"evidence,omitempty"`
	Artifacts []string        `json:"artifacts,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	// Question is what needs_person asks; note and summary are
	// accepted in its place, as other agents' words for it.
	Question string       `json:"question,omitempty"`
	Note     string       `json:"note,omitempty"`
	Choices  core.Choices `json:"choices,omitempty"` // ready answers, shown as buttons
}

// ReportInbox completes, fails or returns claimed work. Done carries
// the summary the chat/parent reads; evidence and artifacts ride
// along as with any completion.
func (e *Engine) ReportInbox(k APIKey, id string, r Report) (core.Task, error) {
	e.touchSeat(k.ID)
	t, err := e.inboxTask(k, id)
	if err != nil {
		return core.Task{}, err
	}
	if t.Terminal() {
		return t, errors.New("that work has already ended")
	}
	if t.Claim == nil || t.Claim.By != k.ID {
		return core.Task{}, errors.New("claim it first")
	}
	if t.State == core.StateBlocked && t.Reason == core.ReasonPerson &&
		r.State != "failed" && r.State != "give_back" {
		return core.Task{}, errors.New("your question is waiting for your person; the answer puts this back in your inbox to claim again")
	}
	switch r.State {
	case "done":
		if strings.TrimSpace(r.Summary) == "" {
			return core.Task{}, errors.New("summary: say what came of it")
		}
		ev := r.Evidence
		if len(ev) == 0 {
			ev = json.RawMessage(fmt.Sprintf(`{"reported_by":%q,"external":true}`, k.Name))
		}
		err = e.commit(core.EvTaskCompleted, t.Profile, t.ID,
			core.Completed{Summary: core.Ends(r.Summary, 20000), Evidence: ev, Artifacts: r.Artifacts})
	case "failed":
		why := strings.TrimSpace(r.Reason)
		if why == "" {
			why = strings.TrimSpace(r.Summary)
		}
		if why == "" {
			return core.Task{}, errors.New("reason: say why it failed")
		}
		err = e.commit(core.EvTaskFailed, t.Profile, t.ID,
			core.Failed{Reason: "@" + k.Name + " reported failure: " + core.Ends(why, 4000)})
	case "give_back":
		err = e.commit(core.EvTaskReleased, t.Profile, t.ID,
			core.Released{By: k.ID, Name: k.Name, Why: "given back by @" + k.Name})
	case "needs_person":
		q := strings.TrimSpace(r.Question)
		if q == "" {
			q = strings.TrimSpace(r.Note)
		}
		if q == "" {
			q = strings.TrimSpace(r.Summary)
		}
		if q == "" {
			return core.Task{}, errors.New("question: say what you need from your person")
		}
		if err := noKeys(q); err != nil {
			return core.Task{}, err
		}
		err = e.commit(core.EvTaskBlocked, t.Profile, t.ID,
			core.Blocked{Reason: core.ReasonPerson, Detail: core.Ends(q, 4000), Choices: r.Choices})
	default:
		return core.Task{}, errors.New(`state: "done", "failed", "give_back" or "needs_person"`)
	}
	if err != nil {
		return core.Task{}, err
	}
	e.wake()
	t, _ = e.Task(id)
	return t, nil
}

// HeartbeatInbox records presence and renews every lease the seat
// holds, so an agent that polls is never requeued under itself.
func (e *Engine) HeartbeatInbox(k APIKey) []InboxItem {
	e.touchSeat(k.ID)
	for _, t := range e.Tasks() {
		if t.Spec.External && t.Claim != nil && t.Claim.By == k.ID && !t.Terminal() {
			_ = e.commit(core.EvTaskClaimed, t.Profile, t.ID,
				core.Claim{By: k.ID, Name: k.Name, Until: leaseUntil()})
		}
	}
	return e.inboxOf(k)
}

// watchClaims requeues external work whose lease ran out: the agent
// went quiet, so the task waits in the inbox again, visibly, instead
// of hanging claimed forever. Work stopped on a question for its
// person is exempt: that wait is the person's, and expiring the
// lease would drop the question back into the inbox unanswered.
func (e *Engine) watchClaims(ctx context.Context) error {
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
		now := time.Now().UTC().Format(time.RFC3339)
		for _, t := range e.Tasks() {
			if t.Spec.External && t.Claim != nil && !t.Terminal() && t.State != core.StateBlocked && t.Claim.Until <= now {
				name := t.Claim.Name
				_ = e.commit(core.EvTaskReleased, t.Profile, t.ID, core.Released{
					By: "harness", Name: name,
					Why: "waiting for @" + name + " to claim it again; its lease ran out"})
				e.wake()
			}
		}
	}
}

// waitingForAgent says, in words, what an external task waits for.
func waitingForAgent(t core.Task) string {
	name := "the agent"
	if t.Spec.Agent != nil && t.Spec.Agent.Name != "" {
		name = "@" + t.Spec.Agent.Name
	}
	if t.State == core.StateBlocked && t.Reason == core.ReasonPerson {
		return name + " asked: " + core.Asked(t)
	}
	if t.Claim != nil {
		return name + " claimed it and is working elsewhere"
	}
	return "waiting for " + name + " to claim it"
}

// pingExternal posts a small signed-by-nothing JSON ping to the seat's
// webhook: the task id and where to claim it, never the brief. The
// agent then polls its inbox with its key, which is the real channel.
func (e *Engine) pingExternal(t core.Task) {
	if e.agentsAll == nil || t.Spec.Agent == nil {
		return
	}
	var seat *APIKey
	for _, k := range e.agentsAll() {
		if k.ID == t.Spec.Agent.ID && k.Agent != nil {
			kk := k
			seat = &kk
			break
		}
	}
	if seat == nil || seat.Agent.Webhook == "" {
		return
	}
	u, err := model.HookAddress(seat.Agent.Webhook)
	if err != nil {
		return
	}
	body, _ := json.Marshal(map[string]any{
		"event": "inbox.task", "task_id": t.ID, "agent": seat.Name,
		"goal": title(t.Spec.Goal), "inbox": "/api/v1/inbox",
	})
	ctx, cancel := context.WithTimeout(context.Background(), hookTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(hookEvent, "inbox.task")
	resp, err := hookClient(u.Scheme).Do(req)
	if err == nil {
		resp.Body.Close()
	}
}
