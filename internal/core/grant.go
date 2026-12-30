package core

import (
	"encoding/json"
	"strings"
)

// An always-allow is a yes a person gives once for what comes again: the same tool, of
// the same risk, at the same site or for the same action, in their own tasks. It is
// never for everything. Spending, deleting and anything that goes out to others are
// asked every time, and Apply refuses a decision that claims otherwise, whatever the
// daemon or a form says.

const (
	EvGrantMade    = "grant.made"
	EvGrantRevoked = "grant.revoked"
	EvGrantUsed    = "grant.used" // one for every call it said yes to
)

// Grantable says whether calls of this risk can be always allowed.
func Grantable(class string) bool {
	switch class {
	case ClassWork, ClassExternalRead, ClassHost:
		return true
	}
	return false
}

// Scope is what an always-allow covers. Every part has to match.
type Scope struct {
	Tool   string `json:"tool"`
	Class  string `json:"class"`
	Site   string `json:"site,omitempty"`   // the host, for what reaches a web site or an account
	Action string `json:"action,omitempty"` // for a tool that does several things, which one
}

// ScopeOf is the scope of a call that waits for a yes, and whether it can have an
// always-allow at all. A web call without an address cannot: nobody could say where.
func ScopeOf(a Approval) (Scope, bool) {
	s := Scope{Tool: a.Tool, Class: a.Class}
	var got struct {
		URL    string `json:"url"`
		Action string `json:"action"`
	}
	json.Unmarshal(a.Input, &got)
	switch {
	case a.Tool == "web_get" || a.Tool == Browse:
		if s.Site = SiteOf(got.URL); s.Site == "" {
			return s, false
		}
	case a.Tool == HostUpkeep:
		if s.Action = got.Action; !IsUpkeep(got.Action) {
			return s, false
		}
	case a.Tool == HostWeb:
		// Putting Zmora itself on the web at a name its owner chose is upkeep of
		// this machine, not sending to others: each step can be always allowed,
		// and approve all covers it. Signing in to Cloudflare cannot: that is
		// the person's own sign-in, on a card, every time.
		if s.Action = got.Action; !in(got.Action, WebActions) || got.Action == "cloudflare_sign_in" {
			return s, false
		}
		return s, len(a.Files) == 0
	default:
		if _, base, ok := AccountOf(a.Command); ok {
			s.Site = SiteOf(base)
			if tool, ok := ServiceToolOf(a.Command); ok {
				s.Action = tool
			}
		}
	}
	if a.Class == ClassHost && a.Tool != HostUpkeep {
		return s, false // a root command included: approve all may lift its card, an always-allow may not
	}
	if ApprovalCardReason(a) != "" {
		// A broad shell shape asks every time. In particular a standing
		// "always allow shell" from when every command carded must not
		// wave rm * through now that only the broad shapes card.
		return s, false
	}
	return s, Grantable(a.Class) && len(a.Files) == 0
}

// SiteOf is the host of an address, in small letters, with its port if it has one.
// Anything that is not a plain http(s) address gives "".
func SiteOf(addr string) string {
	rest, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(addr)), "https://")
	if !ok {
		if rest, ok = strings.CutPrefix(strings.ToLower(strings.TrimSpace(addr)), "http://"); !ok {
			return ""
		}
	}
	if i := strings.IndexAny(rest, "/?#"); i >= 0 {
		rest = rest[:i]
	}
	if strings.ContainsAny(rest, "@\\ \t") || rest == "" || strings.HasPrefix(rest, ":") {
		return "" // a name and password in the address could make it look like another site
	}
	return strings.TrimSuffix(rest, ".")
}

// Grant is one always-allow, as the log keeps it.
type Grant struct {
	ID     string `json:"id"`
	Person string `json:"person"` // whose tasks it is for
	By     string `json:"by"`     // who allowed it
	Scope
	Made   string `json:"made"`
	Task   string `json:"task,omitempty"` // the task where it was given
	CallID string `json:"call_id,omitempty"`
	// What has happened to it since; folded from later events.
	Revoked   string `json:"revoked,omitempty"`
	RevokedBy string `json:"revoked_by,omitempty"`
	Uses      int    `json:"uses,omitempty"`
	LastUsed  string `json:"last_used,omitempty"`
}

// GrantUse is one call an always-allow said yes to.
type GrantUse struct {
	Grant  string `json:"grant"`
	Task   string `json:"task"`
	CallID string `json:"call_id"`
	Hash   string `json:"hash"`
}

// GrantRevoked is a person taking one back.
type GrantRevoked struct {
	Grant string `json:"grant"`
	By    string `json:"by"`
}

// Covers says whether this always-allow says yes to the call: only its own person's
// tasks — including ones an agent working for that person started, as approve all
// and YOLO already counted them — only while it stands, and only the same scope.
// ScopeOf still refuses spending, deleting and sending out, so those keep asking
// whoever started the task, and Apply refuses a grant yes to them regardless.
func (g Grant) Covers(t Task, a Approval) bool {
	s, ok := ScopeOf(a)
	return ok && g.Revoked == "" && g.Person == t.Profile && g.Scope == s
}
