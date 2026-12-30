package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"zmora/internal/core"
)

// Approve all and YOLO (core/mode.go). A change is a settings event with the mode in
// it, so that an older Zmora, after a rollback, still reads the log: it only sees that
// settings changed. Each yes either gives is an approval event that names it.

const yoloLasts = 12 * time.Hour // unless turned off before

type modeChange struct {
	What string        `json:"what"`
	Mode *core.ModeSet `json:"mode,omitempty"`
	// Ended is the Until of a YOLO whose end this event notes (expireModes).
	// The mode set itself stays, so surfaces can still say when YOLO ended;
	// this only keeps the note to once, across restarts too. An older Zmora
	// ignores the field and reads What.
	Ended string `json:"ended,omitempty"`
}

// samePath is the path of a page of this site that a form was on, or "".
func samePath(ref string) string {
	u, err := url.Parse(ref)
	if err != nil || !strings.HasPrefix(u.Path, "/") || strings.HasPrefix(u.Path, "//") {
		return ""
	}
	if u.RawQuery != "" {
		return u.Path + "?" + u.RawQuery
	}
	return u.Path
}

// observeModes folds mode changes. Needs mu.
func (e *Engine) observeModes(ev core.Event) {
	if ev.Type != core.EvSettings {
		return
	}
	var c modeChange
	if json.Unmarshal(ev.Payload, &c) != nil {
		return
	}
	if c.Ended != "" {
		if e.yoloNoted == nil {
			e.yoloNoted = map[string]string{}
		}
		e.yoloNoted[ev.Profile] = c.Ended
	}
	if c.Mode == nil || !core.IsMode(c.Mode.Mode) {
		return
	}
	m := *c.Mode
	m.At = ev.TS
	if e.modes == nil {
		e.modes = map[string]core.ModeSet{}
	}
	e.modes[m.Person] = m
}

// ModeOf is a person's mode as set, and the one in force now.
func (e *Engine) ModeOf(person string) (core.ModeSet, string) {
	e.mu.Lock()
	m := e.modes[person]
	e.mu.Unlock()
	m.Person = person
	return m, m.InForce(time.Now().UTC().Format(time.RFC3339))
}

// yoloEnded is the YOLO that was set for person and has run out, if that is
// where things stand: set to YOLO, past its Until, so ask is in force. It is
// what used to be silent — approvals quietly went back to ask and nothing
// said YOLO had ended (Dec 29 QA).
func yoloEnded(set core.ModeSet, inForce string) bool {
	return set.Mode == core.ModeYolo && inForce == core.ModeAsk && set.Until != ""
}

// approvalsLine is how approvals stand for person, in one line, with YOLO's
// end named while it runs and after it has run out. Every surface that says
// the approvals mode (host_status, platform, /approve) uses this, so none of
// them can report a bare "ask" over a YOLO that silently expired.
func (e *Engine) approvalsLine(person string) string {
	set, mode := e.ModeOf(person)
	switch {
	case mode == core.ModeYolo:
		return "approvals: yolo is on for " + person + " until " + set.Until +
			" (set by " + set.By + "); it ends by itself then and approvals ask again"
	case mode == core.ModeApproveAll:
		return "approvals: approve_all is on for " + person + " (set by " + set.By + ")"
	case yoloEnded(set, mode):
		return "approvals: ask, except what " + person + " always allowed" +
			" (YOLO ended at " + set.Until + "; /yolo on turns it on again)"
	default:
		return "approvals: ask, except what " + person + " always allowed"
	}
}

// approvalsDetail is the approvals state as structured data for platform and
// MCP answers: the mode in force, and for YOLO when it ends or ended.
func (e *Engine) approvalsDetail(person string) map[string]any {
	set, mode := e.ModeOf(person)
	out := map[string]any{"mode": cmp.Or(mode, "ask"), "detail": e.approvalsLine(person)}
	if set.Mode == core.ModeYolo && set.Until != "" {
		if mode == core.ModeYolo {
			out["yolo_until"] = set.Until
		} else {
			out["yolo_ended_at"] = set.Until
		}
		out["set_by"] = set.By
	}
	return out
}

// expireModes puts YOLO's end in the record when its time runs out, so the
// expiry is an event a person and an agent can see, never a silent fall back
// to ask. The note is kept to once per YOLO (yoloNoted, folded from the log,
// so a restart that slept through the expiry notes it then, once). A YOLO
// turned on again in the meantime (a later Until) is left alone.
func (e *Engine) expireModes(now time.Time) error {
	e.mu.Lock()
	var ended []core.ModeSet
	for _, m := range e.modes {
		if m.Mode == core.ModeYolo && m.Until != "" && e.yoloNoted[m.Person] != m.Until &&
			m.InForce(now.UTC().Format(time.RFC3339)) == core.ModeAsk {
			ended = append(ended, m)
		}
	}
	e.mu.Unlock()
	for _, m := range ended {
		// Still the same ended YOLO, still unnoted? A fresh one set since
		// must not be noted as ended.
		e.mu.Lock()
		cur, noted := e.modes[m.Person], e.yoloNoted[m.Person]
		e.mu.Unlock()
		if cur.Mode != core.ModeYolo || cur.Until != m.Until || noted == m.Until {
			continue
		}
		what := fmt.Sprintf("%s: YOLO ended at %s; approvals ask again, except what %s always allowed. /yolo on turns it on again",
			m.Person, m.Until, m.Person)
		if err := e.commit(core.EvSettings, m.Person, "", modeChange{What: what, Ended: m.Until}); err != nil {
			return err
		}
		e.wake()
	}
	return nil
}

// watchModes notes YOLO expiries as they happen while Zmora runs.
func (e *Engine) watchModes(ctx context.Context) error {
	for {
		if err := e.expireModes(time.Now()); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(30 * time.Second):
		}
	}
}

// SetMode changes how person is asked. by must be person or an owner; only an owner
// turns on YOLO, and only for a while.
func (e *Engine) SetMode(person, by, mode string) (core.ModeSet, error) {
	if !core.IsMode(mode) {
		return core.ModeSet{}, errors.New("approvals are ask, approve all or yolo")
	}
	cfg := e.cfg.Settings.Config()
	who, known := cfg.Person(by)
	if _, ok := cfg.Person(person); len(cfg.People) > 0 && !ok {
		return core.ModeSet{}, errors.New("there is nobody called " + person + " here")
	}
	switch {
	case len(cfg.People) > 0 && !known:
		return core.ModeSet{}, errors.New("there is nobody called " + by + " here")
	case len(cfg.People) > 0 && by != person && !who.Owner:
		return core.ModeSet{}, errors.New("only " + person + " or an owner can change how " + person + " is asked")
	case mode == core.ModeYolo && len(cfg.People) > 0 && !who.Owner:
		return core.ModeSet{}, errors.New("only an owner can turn on YOLO")
	}
	m := core.ModeSet{Person: person, Mode: mode, By: by}
	if mode == core.ModeYolo {
		m.Until = time.Now().Add(yoloLasts).UTC().Format(time.RFC3339)
	}
	what := map[string]string{core.ModeAsk: "asks again for what needs a yes", core.ModeApproveAll: "approve all: Zmora says yes itself to files, reading the web, its own upkeep, root commands and broad shell commands (root and broad shell still ask in a local/light helper); sending, deleting and spending through a dedicated tool still ask",
		core.ModeYolo: "YOLO: Zmora says yes to everything, sending, deleting and spending too (root and broad shell still ask in a local/light helper), until " + m.Until}[mode]
	if err := e.commit(core.EvSettings, by, "", modeChange{What: fmt.Sprintf("%s: %s", person, what), Mode: &m}); err != nil {
		return m, err
	}
	return m, e.sayYesToWaiting(person)
}

// sayYesToWaiting gives the yes a new mode covers to the questions already open in
// person's tasks: without it a task that asked before approve all was turned on
// would wait on, which is just what turning it on was for.
func (e *Engine) sayYesToWaiting(person string) error {
	if e.Halted() != nil {
		return nil
	}
	n := 0
	for _, t := range e.Tasks() {
		in, ok := core.Next(t).(core.AwaitDecision)
		if t.Profile != person || !ok || !time.Now().Before(at(in.Approval.ExpiresAt)) {
			continue
		}
		said, err := e.modeSays(t, in.Approval, func(typ string, p any) error { return e.commit(typ, t.Profile, t.ID, p) })
		if err != nil {
			return err
		}
		if said {
			n++
		}
	}
	if n > 0 {
		e.wake()
	}
	return nil
}

// modeSays says yes to an approval if the mode of the task's person covers it. An
// agent's tasks count as its person's.
func (e *Engine) modeSays(t core.Task, a core.Approval, emit func(string, any) error) (bool, error) {
	set, mode := e.ModeOf(t.Profile)
	if mode == core.ModeAsk || !core.ModeSaysForTask(mode, t, a) {
		return false, nil
	}
	why := map[string]string{core.ModeApproveAll: "approve all is on", core.ModeYolo: "YOLO is on"}[mode]
	return true, emit(core.EvApprovalDecided, core.Decided{CallID: a.CallID, Decision: core.Approve, By: set.By, Shown: a.Hash, Hash: a.Hash,
		Reason: why + " (set by " + set.By + ")", Mode: mode})
}
