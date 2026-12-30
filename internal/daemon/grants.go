package daemon

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"zmora/internal/core"
)

// Always-allows. A person gives one on an approval card, for that tool at that site
// or for that action, in their own tasks — including tasks an agent working for
// them started, the same as approve all and YOLO (modeSays); core.Grant.Covers
// says the same. Each one, each use and each taking back is an event in the log,
// so that who allowed what, when, and what it let through can be shown at any
// time. core.Grantable decides what can never have one.

// observeGrants folds always-allow events. Needs mu.
func (e *Engine) observeGrants(ev core.Event) {
	switch ev.Type {
	case core.EvGrantMade:
		var g core.Grant
		if json.Unmarshal(ev.Payload, &g) == nil && g.ID != "" {
			g.Made = ev.TS
			e.grants[g.ID] = &g
		}
	case core.EvGrantRevoked:
		var r core.GrantRevoked
		json.Unmarshal(ev.Payload, &r)
		if g := e.grants[r.Grant]; g != nil && g.Revoked == "" {
			g.Revoked, g.RevokedBy = ev.TS, r.By
		}
	case core.EvGrantUsed:
		var u core.GrantUse
		json.Unmarshal(ev.Payload, &u)
		if g := e.grants[u.Grant]; g != nil {
			g.Uses++
			g.LastUsed = ev.TS
		}
	}
}

// grantFor is the always-allow that says yes to this approval, if one does:
// the task person's own, still standing, same scope. An agent-started task
// counts as its person's, as it does for approve all and YOLO; without that,
// what a person always allowed silently did not cover the work their agent
// seat started for them (Dec 29 QA). core.Apply still refuses a grant yes to
// anything ScopeOf will not cover, so spending, deleting and sending out
// keep asking whoever started the task.
func (e *Engine) grantFor(t core.Task, a core.Approval) (core.Grant, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, g := range e.grants {
		if g.Covers(t, a) {
			return *g, true
		}
	}
	return core.Grant{}, false
}

// Grants lists one person's always-allows, or everyone's for "", newest first.
// Taken-back ones stay on the list so that what they did can still be seen.
func (e *Engine) Grants(person string) []core.Grant {
	e.mu.Lock()
	var out []core.Grant
	for _, g := range e.grants {
		if person == "" || g.Person == person {
			out = append(out, *g)
		}
	}
	e.mu.Unlock()
	slices.SortFunc(out, func(a, b core.Grant) int { return strings.Compare(b.Made, a.Made) })
	return out
}

// Grant is one always-allow.
func (e *Engine) Grant(id string) (core.Grant, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if g := e.grants[id]; g != nil {
		return *g, true
	}
	return core.Grant{}, false
}

// GrantUse is one call an always-allow said yes to, with when.
type GrantUse struct {
	core.GrantUse
	TS string
}

// GrantUses lists every call the always-allow said yes to, newest first.
func (e *Engine) GrantUses(id string) ([]GrantUse, error) {
	evs, err := e.store.OfType(core.EvGrantUsed)
	var out []GrantUse
	for _, ev := range evs {
		var u core.GrantUse
		if json.Unmarshal(ev.Payload, &u) == nil && u.Grant == id {
			out = append(out, GrantUse{u, ev.TS})
		}
	}
	slices.Reverse(out)
	return out, err
}

// GrantRow is an always-allow as the Rules page shows it, with its latest uses.
type GrantRow struct {
	core.Grant
	Words string
	Risk  string
	Log   []GrantUse // its latest uses
	More  int        // uses not shown
}

func (e *Engine) grantRows(person string) []GrantRow {
	var out []GrantRow
	for _, g := range e.Grants(person) {
		r := GrantRow{Grant: g, Words: strings.TrimPrefix(uiAlways(g.Scope), "Always allow "), Risk: uiClassOf(g.Class).Word}
		uses, _ := e.GrantUses(g.ID)
		if len(uses) > 10 {
			r.More, uses = len(uses)-10, uses[:10]
		}
		r.Log = uses
		out = append(out, r)
	}
	slices.SortStableFunc(out, func(a, b GrantRow) int {
		return map[bool]int{true: 1, false: 0}[a.Revoked != ""] - map[bool]int{true: 1, false: 0}[b.Revoked != ""]
	})
	return out
}

// mayGrant says why by cannot always allow what t waits for, or "".
func (e *Engine) mayGrant(t core.Task, a core.Approval, by string) string {
	if _, ok := core.ScopeOf(a); !ok {
		return "this always asks: " + uiClassOf(a.Class).Word + " cannot be always allowed"
	}
	// An agent-started task can be always allowed from its card too: the
	// grant is the person's, for their tasks whoever started them (grantFor).
	cfg := e.cfg.Settings.Config()
	who, known := cfg.Person(by)
	switch {
	case !known && len(cfg.People) > 0:
		return "there is nobody called " + by + " here"
	case known && by != t.Profile && !who.Owner:
		return "only " + t.Profile + " or an owner can always allow things in these tasks"
	case known && a.Class == core.ClassHost && !who.Owner:
		return "only an owner can always allow changes to this machine"
	}
	return ""
}

// makeGrant keeps an always-allow for what t waits for, given by by.
func (e *Engine) makeGrant(t core.Task, a core.Approval, by string) (core.Grant, error) {
	if why := e.mayGrant(t, a, by); why != "" {
		return core.Grant{}, errors.New(why)
	}
	s, _ := core.ScopeOf(a)
	for _, g := range e.Grants(t.Profile) {
		if g.Revoked == "" && g.Scope == s {
			return g, nil // there is one already
		}
	}
	g := core.Grant{ID: newID("g_"), Person: t.Profile, By: by, Scope: s, Task: t.ID, CallID: a.CallID}
	return g, e.commit(core.EvGrantMade, t.Profile, "", g)
}

// RevokeGrant takes an always-allow back. From then on its calls are asked again.
func (e *Engine) RevokeGrant(id, by string) error {
	g, ok := e.Grant(id)
	if !ok {
		return errors.New("there is no such always-allow")
	}
	cfg := e.cfg.Settings.Config()
	who, known := cfg.Person(by)
	if len(cfg.People) > 0 && (!known || by != g.Person && !who.Owner) {
		return errors.New("only " + g.Person + " or an owner can take this back")
	}
	if g.Revoked != "" {
		return nil
	}
	return e.commit(core.EvGrantRevoked, g.Person, "", core.GrantRevoked{Grant: id, By: by})
}

// allowAlways says yes to an approval the task just asked for, if an always-allow
// covers it. The yes is logged like a person's, with the always-allow named, and the
// use is logged by itself as well.
func (e *Engine) allowAlways(t core.Task, a core.Approval, emit func(string, any) error) (bool, error) {
	if e.Halted() != nil {
		return false, nil
	}
	g, ok := e.grantFor(t, a)
	if !ok {
		return e.modeSays(t, a, emit)
	}
	err := emit(core.EvApprovalDecided, core.Decided{CallID: a.CallID, Decision: core.Approve, By: g.By, Shown: a.Hash, Hash: a.Hash,
		Reason: "always allowed (" + g.ID + ")", Grant: g.ID})
	if err != nil {
		return true, err
	}
	return true, e.commit(core.EvGrantUsed, t.Profile, "", core.GrantUse{Grant: g.ID, Task: t.ID, CallID: a.CallID, Hash: a.Hash})
}

// grantView is one always-allow as observability and the platform tool
// show it. The Rules page was the only place these stood; an agent
// deciding whether a call will ask, or auditing what a person allowed,
// had no way to see them.
type grantView struct {
	ID        string `json:"id"`
	Person    string `json:"person"`
	By        string `json:"by"`
	Tool      string `json:"tool"`
	Class     string `json:"class"`
	Site      string `json:"site,omitempty"`
	Action    string `json:"action,omitempty"`
	Words     string `json:"words"`
	Made      string `json:"made"`
	Task      string `json:"task,omitempty"`
	Uses      int    `json:"uses"`
	LastUsed  string `json:"last_used,omitempty"`
	Revoked   string `json:"revoked,omitempty"`
	RevokedBy string `json:"revoked_by,omitempty"`
}

// grantViews lists always-allows, one person's or everyone's for "",
// standing ones first, newest first within each.
func (e *Engine) grantViews(person string) []grantView {
	var out []grantView
	for _, g := range e.Grants(person) {
		out = append(out, grantView{ID: g.ID, Person: g.Person, By: g.By, Tool: g.Tool,
			Class: g.Class, Site: g.Site, Action: g.Action, Words: uiAlways(g.Scope),
			Made: g.Made, Task: g.Task, Uses: g.Uses, LastUsed: g.LastUsed,
			Revoked: g.Revoked, RevokedBy: g.RevokedBy})
	}
	slices.SortStableFunc(out, func(a, b grantView) int {
		return map[bool]int{true: 1, false: 0}[a.Revoked != ""] - map[bool]int{true: 1, false: 0}[b.Revoked != ""]
	})
	return out
}
