package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// What a person does to running work: decide approvals, kill a task, stop and
// resume everything. And the other direction: telling a person something.

var errHalted = errors.New("the emergency stop is on")

// rejected is an event the core did not accept. After a kill that is normal: it
// is the late result of something that was already under way.
type rejected struct{ error }

type pause struct{ from, to time.Time }

// NoticeItem is a notice and what became of it.
type NoticeItem struct {
	Seq int64  `json:"seq"`
	TS  string `json:"ts"`
	core.Notice
	Done  bool   `json:"done"`
	Error string `json:"error,omitempty"`
	// Through are the ways that have it while another is still tried.
	Through map[string]bool `json:"-"`
}

const (
	keepNotices = 200
	slowPlace   = 3 * time.Second
)

func at(ts string) time.Time {
	t, _ := time.Parse(time.RFC3339, ts)
	return t
}

// observe folds what the engine keeps besides tasks. It runs for every event,
// at start-up from the log and then as they are committed.
func (e *Engine) observe(ev core.Event, t core.Task) {
	e.seq.Store(ev.Seq)
	e.fold(ev)
	e.observeJobs(ev, t)
	e.observeGrants(ev)
	e.observeModes(ev)
	e.observeChats(ev)
	e.observeRefusal(ev)
	switch ev.Type {
	case core.EvSystemHalted:
		var h core.Halted
		json.Unmarshal(ev.Payload, &h)
		h.At = ev.TS
		e.halted = &h
		e.pauses = append(e.pauses, pause{from: at(ev.TS)})
	case core.EvSystemResumed:
		e.halted = nil
		if n := len(e.pauses); n > 0 {
			e.pauses[n-1].to = at(ev.TS)
		}
	case core.EvNoticeSent:
		var p core.NoticeSent
		json.Unmarshal(ev.Payload, &p)
		for i := range e.notices {
			switch {
			case e.notices[i].Seq != p.Notice:
			case p.Way != "":
				if e.notices[i].Through == nil {
					e.notices[i].Through = map[string]bool{}
				}
				e.notices[i].Through[p.Way] = true
			default:
				e.notices[i].Done, e.notices[i].Error = true, p.Error
			}
		}
	case core.EvWork, core.EvCredit:
		e.shared.observe(ev)
	default:
		e.observeProviders(ev)
	}
	n, ok := core.NoticeFor(ev, t)
	if !ok {
		n, ok = e.endNotice(ev, t)
	}
	if ok {
		e.notices = append(e.notices, NoticeItem{Seq: ev.Seq, TS: ev.TS, Notice: n})
		for len(e.notices) > keepNotices && e.notices[0].Done {
			e.notices = e.notices[1:]
		}
		select {
		case e.tell <- struct{}{}:
		default:
		}
	}
}

// Halted returns the emergency stop in force, if any.
func (e *Engine) Halted() *core.Halted {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.halted
}

// Notices returns recent notices, newest first.
func (e *Engine) Notices() []NoticeItem {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]NoticeItem, 0, len(e.notices))
	for i := len(e.notices) - 1; i >= 0; i-- {
		out = append(out, e.notices[i])
	}
	return out
}

// Halt is the emergency stop. Once the event is in the log nothing new can start,
// also not after a restart. A command that slips past the request to the hand is
// stopped by the poll that is watching it. Model replies on their way are kept.
func (e *Engine) Halt(ctx context.Context, by, reason string) (stopped int, err error) {
	if by == "" {
		return 0, errors.New("a name is required")
	}
	e.control.Lock()
	defer e.control.Unlock()
	if e.Halted() == nil {
		if err := e.commit(core.EvSystemHalted, "system", "", core.Halted{By: by, Reason: reason}); err != nil {
			return 0, err
		}
	}
	e.wake()
	stopped, missed := e.stopAllHands(ctx)
	if len(missed) > 0 {
		return stopped, errUnstopped(missed)
	}
	return stopped, nil
}

func (e *Engine) Resume(by string) error {
	if by == "" {
		return errors.New("a name is required")
	}
	e.control.Lock()
	defer e.control.Unlock()
	if e.Halted() == nil {
		return errors.New("the emergency stop is not on")
	}
	if err := e.commit(core.EvSystemResumed, "system", "", core.Halted{By: by}); err != nil {
		return err
	}
	e.wake()
	return nil
}

// Kill ends a task and everything it was waiting for. Board tasks it created are
// their own and stay.
func (e *Engine) Kill(id string, k core.Killed) error {
	if k.By == "" {
		return errors.New("a name is required")
	}
	// No child can appear while this holds admission.
	e.admission.Lock()
	defer e.admission.Unlock()
	t, ok := e.Task(id)
	if !ok {
		return errors.New("unknown task")
	}
	if err := e.commit(core.EvTaskKilled, t.Profile, id, k); err != nil {
		return err
	}
	kill := []string{id}
	all := e.Tasks()
	for i := 0; i < len(kill); i++ {
		for _, c := range all {
			if c.Spec.ParentID != kill[i] || c.Spec.Lifetime == core.Board || c.Terminal() {
				continue
			}
			kill = append(kill, c.ID)
			err := e.commit(core.EvTaskKilled, c.Profile, c.ID, core.Killed{By: k.By, Reason: "the task that asked for it was killed"})
			var late rejected // it finished just now
			if err != nil && !errors.As(err, &late) {
				return err
			}
		}
	}
	e.mu.Lock()
	for _, id := range kill {
		if cancel := e.calling[id]; cancel != nil {
			cancel()
		}
	}
	e.mu.Unlock()
	e.wake()
	return nil
}

// Decision is a person's answer to an approval. Shown is the hash of what they
// were looking at.
type Decision struct {
	CallID   string          `json:"call_id"`
	Decision string          `json:"decision"`
	Shown    string          `json:"shown"`
	By       string          `json:"by"`
	Reason   string          `json:"reason,omitempty"`
	Input    json.RawMessage `json:"input,omitempty"` // replaces the original
	// Always: and from now on, say yes to the same tool at the same site or for the
	// same action in this person's tasks. Refused for what always asks.
	Always bool `json:"always,omitempty"`
}

func (e *Engine) Decide(id string, d Decision) error {
	t, ok := e.Task(id)
	if !ok {
		return errors.New("unknown task")
	}
	in, ok := core.Next(t).(core.AwaitDecision)
	if !ok || in.Approval.CallID != d.CallID {
		return errors.New("this approval is no longer open")
	}
	a := in.Approval
	// Once there are people, a decision is somebody's: an unknown name would
	// get past the rules for who may decide what.
	cfg := e.cfg.Settings.Config()
	who, known := cfg.Person(d.By)
	if !known && len(cfg.People) > 0 {
		return fmt.Errorf("there is nobody called %q here; sign the decision with the name of a person, such as with --by NAME", d.By)
	}
	if d.Decision == core.Approve {
		if known && !who.Owner && (a.Class == core.ClassDestructive || a.Class == core.ClassSpend) {
			return errors.New("only an owner can approve something that deletes or spends; you can deny it")
		}
		if known && !who.Owner && a.Class == core.ClassHost {
			return errors.New("only an owner can approve changes to this machine; you can deny it")
		}
		if e.Halted() != nil {
			return errors.New("the emergency stop is on; resume first")
		}
		if !time.Now().Before(at(a.ExpiresAt)) {
			return errors.New("this approval has expired")
		}
	}
	p := core.Decided{CallID: d.CallID, Decision: d.Decision, By: d.By, Reason: d.Reason, Shown: d.Shown,
		Hash: a.Hash, WaitedMS: time.Since(at(a.RequestedAt)).Milliseconds()}
	if len(d.Input) > 0 && d.Decision == core.Approve {
		var b bytes.Buffer
		if err := json.Compact(&b, d.Input); err != nil {
			return fmt.Errorf("the edited input is not valid JSON: %w", err)
		}
		if h := core.ApprovalHash(a.Tool, a.Class, a.Command, b.Bytes(), a.Files...); h != a.Hash {
			p.Input, p.Hash = b.Bytes(), h
		}
	}
	if d.Always {
		if d.Decision != core.Approve || len(p.Input) > 0 {
			return errors.New("only a yes to it as it is can be always allowed")
		}
		if why := e.mayGrant(t, a, d.By); why != "" {
			return errors.New(why) // and nothing was decided, so they can say yes once instead
		}
	}
	if err := e.commit(core.EvApprovalDecided, t.Profile, id, p); err != nil {
		return err
	}
	if d.Always {
		if _, err := e.makeGrant(t, a, d.By); err != nil {
			return fmt.Errorf("it was allowed this once, but it could not be kept for later: %w", err)
		}
	}
	e.wake()
	return nil
}

// window is how long an approval stays open. Nobody waits for a task a person
// created or put on the board; a parent does wait for the others.
func (e *Engine) window(t core.Task) time.Duration {
	if e.cfg.ApprovalWait > 0 {
		return e.cfg.ApprovalWait
	}
	c := e.cfg.Settings.Config().RulesFor(t.Profile)
	if t.Spec.ParentID != "" && t.Spec.Lifetime == core.Ephemeral {
		return time.Duration(cmp.Or(c.ApprovalWaitS, model.DefaultWaitS)) * time.Second
	}
	return time.Duration(cmp.Or(c.BoardApprovalWaitS, model.DefaultBoardWaitS)) * time.Second
}

func (e *Engine) requestApproval(ctx context.Context, t core.Task, c core.Call, emit func(string, any) error) error {
	var files []core.File
	if c.Tool == "network_shell" {
		var err error
		if files, err = e.named(ctx, t, c); ctx.Err() != nil || errors.Is(err, errStopped) {
			return nil // looked at again after the stop
		} else if err != nil {
			return emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonGate, Detail: "the files this command names could not be read, so nobody was asked: " + err.Error()})
		}
	}
	t0 := time.Now().UTC()
	a := core.Approval{
		CallID: c.CallID, Tool: c.Tool, Class: c.Class, Command: c.Command, Input: c.Input,
		Why:  core.CallCardReason(c.Tool, c.Input),
		Hash: core.ApprovalHash(c.Tool, c.Class, c.Command, c.Input, files...), Files: files,
		RequestedAt: t0.Format(time.RFC3339Nano), ExpiresAt: t0.Add(e.window(t)).Format(time.RFC3339Nano)}
	if err := emit(core.EvApprovalRequested, a); err != nil {
		return err
	}
	said, err := e.allowAlways(t, a, emit)
	if err != nil || said {
		return err
	}
	if e.ownWebGet(c) != nil {
		// Zmora's own address is answered by the harness itself and never
		// fetched (ownurl.go), so nobody is asked to approve a fetch that
		// does not happen. The yes and its reason are in the record.
		return emit(core.EvApprovalDecided, core.Decided{CallID: a.CallID, Decision: core.Approve,
			By: "zmora", Shown: a.Hash, Hash: a.Hash,
			Reason: "Zmora's own address: answered by the harness, not fetched"})
	}
	return nil
}

// expire ends the wait for a decision when its time is up or nobody needs it.
func (e *Engine) expire(t core.Task, a core.Approval, emit func(string, any) error) error {
	b := core.Blocked{Reason: core.ReasonApproval, Detail: fmt.Sprintf("nobody answered within %s; nothing was run", e.window(t)), Partial: core.Partial(t)}
	if e.orphaned(t) {
		b.Reason, b.Detail = core.ReasonParentEnded, "the task that asked for this has stopped; nothing was run"
	}
	return emit(core.EvTaskBlocked, b)
}

// deadline is when a task's time budget ends. Time spent waiting for a person,
// its own or a child's, and time under the emergency stop do not count.
func (e *Engine) deadline(t core.Task) time.Time {
	start, err := time.Parse(time.RFC3339, t.StartedAt)
	if err != nil || t.Spec.Budget.MaxWallSeconds <= 0 {
		return time.Now().Add(24 * time.Hour)
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	d := start.Add(time.Duration(t.Spec.Budget.MaxWallSeconds)*time.Second + e.waited(t))
	for _, p := range e.pauses {
		if p.to.IsZero() {
			p.to = time.Now()
		}
		if p.from.Before(start) {
			p.from = start
		}
		if p.to.After(p.from) {
			d = d.Add(p.to.Sub(p.from))
		}
	}
	return d
}

// waited is time spent on approvals or on a provider to come back. Needs mu.
func (e *Engine) waited(t core.Task) time.Duration {
	d := time.Duration(t.WaitedMS) * time.Millisecond
	if t.Held != "" && t.State == core.StateRunning {
		d += time.Since(at(t.HeldSince))
	}
	if in, ok := core.Next(t).(core.AwaitDecision); ok {
		d += time.Since(at(in.Approval.RequestedAt))
	}
	d += e.onCards(t.ID)
	for _, s := range t.Steps {
		var longest time.Duration
		for _, c := range s.Children {
			if c.ID != "" && !c.Board {
				longest = max(longest, e.waited(e.tasks[c.ID]))
			}
		}
		d += longest
	}
	return d
}

// stopReason says why a running command has to end now.
func (e *Engine) stopReason(id string, verify bool, began time.Time) string {
	t, _ := e.Task(id)
	switch {
	case e.Halted() != nil:
		return hand.StopEmergency
	case t.State == core.StateKilled:
		return hand.StopKilled
	case time.Now().After(e.deadline(t)) && !(verify && time.Since(began) < time.Minute):
		return fmt.Sprintf("the task ran for more than %d s", t.Spec.Budget.MaxWallSeconds)
	}
	return ""
}

// notify sends each notice once to every place set up for it: the configured
// command, with the notice as JSON on stdin, the person's Discord channel and
// their webhook. A place that has it while another is tried again is put in the
// log, so a restart does not send it there twice. A crash between sending and
// writing that down does; none is dropped silently. Tries are 15 s, 30 s, 1 and
// 2 minutes apart, then it gives up. A place that does not answer holds up the
// others once each time round, not once for every notice.
func (e *Engine) notify(ctx context.Context) error {
	retry := time.NewTicker(15 * time.Second)
	defer retry.Stop()
	tries := map[int64]int{}
	next := map[int64]time.Time{} // when a notice that failed is tried again
	for ctx.Err() == nil {
		e.mu.Lock()
		pending := []NoticeItem{}
		for _, n := range e.notices {
			if !n.Done && !time.Now().Before(next[n.Seq]) {
				n.Through = maps.Clone(n.Through)
				pending = append(pending, n)
			}
		}
		e.mu.Unlock()
		slow := map[string]error{} // places that kept us waiting this time round, by person
		round := time.Now()
		for seq, through := range e.tellHeld(ctx, pending, round) {
			for i := range pending {
				if pending[i].Seq != seq {
					continue
				}
				for name := range through {
					if !pending[i].Through[name] {
						if err := e.commit(core.EvNoticeSent, "system", "", core.NoticeSent{Notice: seq, Way: name}); err != nil {
							return err
						}
					}
				}
				pending[i].Through = through
			}
		}
		for _, n := range pending {
			sent := core.NoticeSent{Notice: n.Seq}
			ways := e.ways(n)
			if len(ways) == 0 {
				sent.Error = "nowhere to send notices is set up"
			}
			var failed []error
			var now []string
			var later time.Time // when the quiet hours of the person end
			person, _ := e.cfg.Settings.Config().Person(n.Profile)
			settled := e.settled(n)
			for name, w := range ways {
				if n.Through[name] || w.mine && settled {
					continue
				}
				if w.mine {
					if until := e.quietUntil(person, n, round); !until.IsZero() {
						later = until
						continue
					}
				}
				place := name + " " + n.Profile
				if err := slow[place]; err != nil {
					failed = append(failed, err)
					continue
				}
				began := time.Now()
				if err := w.send(ctx); ctx.Err() != nil {
					return nil
				} else if err != nil {
					if time.Since(began) > slowPlace {
						slow[place] = err
					}
					failed = append(failed, err)
					continue
				}
				now = append(now, name)
			}
			if err := errors.Join(failed...); err != nil || !later.IsZero() {
				if err != nil {
					tries[n.Seq]++
				}
				if tries[n.Seq] < 5 || !later.IsZero() {
					if next[n.Seq] = time.Now().Add(15 * time.Second << min(tries[n.Seq]-1, 3)); err == nil {
						next[n.Seq] = later
					}
					for _, way := range now {
						if err := e.commit(core.EvNoticeSent, "system", "", core.NoticeSent{Notice: n.Seq, Way: way}); err != nil {
							return err
						}
					}
					continue
				}
				sent.Error = "gave up: " + err.Error()
			}
			if err := e.commit(core.EvNoticeSent, "system", "", sent); err != nil {
				return err
			}
			delete(tries, n.Seq)
			delete(next, n.Seq)
		}
		select {
		case <-e.tell:
		case <-retry.C:
		case <-ctx.Done():
		}
	}
	return nil
}

func runNotify(ctx context.Context, command []string, n NoticeItem) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, command[0], command[1:]...)
	c.Stdin = bytes.NewReader(b)
	c.WaitDelay = time.Second
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out[:min(len(out), 300)])))
	}
	return nil
}
