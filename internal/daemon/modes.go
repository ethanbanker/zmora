package daemon

import (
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
	if json.Unmarshal(ev.Payload, &c) != nil || c.Mode == nil || !core.IsMode(c.Mode.Mode) {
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
	what := map[string]string{core.ModeAsk: "asks again for what needs a yes", core.ModeApproveAll: "approve all: Zmora says yes itself to files, reading the web, its own upkeep and root commands; sending, deleting and spending still ask",
		core.ModeYolo: "YOLO: Zmora says yes to everything, sending, deleting and spending too, until " + m.Until}[mode]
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
	if mode == core.ModeAsk || !core.ModeSays(mode, a) {
		return false, nil
	}
	why := map[string]string{core.ModeApproveAll: "approve all is on", core.ModeYolo: "YOLO is on"}[mode]
	return true, emit(core.EvApprovalDecided, core.Decided{CallID: a.CallID, Decision: core.Approve, By: set.By, Shown: a.Hash, Hash: a.Hash,
		Reason: why + " (set by " + set.By + ")", Mode: mode})
}
