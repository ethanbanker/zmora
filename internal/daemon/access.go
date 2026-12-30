package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/sso"
	"zmora/internal/webauthn"
)

// Who can get in: the site's address, the services that say who somebody is, invites,
// and for each person their own passkeys. Owners see /access, everybody has /me.

// machine is who did what the command line asked for.
const machine = "this machine"

// SetSite sets the address people open this at, and whether anybody on the internet
// may reach the sign-in page there. It does not lock the last owner out.
func (e *Engine) SetSite(by, address string, open bool) error {
	a, err := model.SiteAddress(address)
	if err != nil {
		return err
	}
	set := e.cfg.Settings
	if why := e.mayOpen(model.Site{Address: a}); open && why != "" {
		return errors.New(why)
	}
	was := set.Config().Public()
	if err := set.SetSite(a, open); err != nil {
		return err
	}
	what := "set the site address to " + a
	switch {
	case a == "":
		what = "removed the site address"
	case open && !was.Open:
		what = "opened " + a + " to the internet"
	case !open && was.Open:
		what = "closed " + a + " to the internet"
	}
	e.leadsSeen() // a new address: look where it leads before anybody is sent there
	return e.noteAccount(core.AccountChanged{What: what, By: by})
}

// SetSiteAgents says if a key can be used at the site's address from the internet.
func (e *Engine) SetSiteAgents(by string, on bool) error {
	if err := e.cfg.Settings.SetSiteAgents(on); err != nil {
		return err
	}
	what := "let agents and programs in only from the own network"
	if on {
		what = "let agents and programs with a key in from the internet"
	}
	return e.noteAccount(core.AccountChanged{What: what, By: by})
}

// mayOpen says what is still missing before a site can be open, or nothing.
func (e *Engine) mayOpen(x model.Site) string {
	if x.Address == "" {
		return "it needs an address first"
	}
	people := e.cfg.Settings.Config().People
	if len(people) == 0 {
		return ""
	}
	a, err := e.access.read()
	if err != nil {
		return err.Error()
	}
	// A link that makes an owner's passkey does as well: it works once the site is open,
	// and the command line can always make another.
	who := ""
	for _, p := range people {
		if !p.Owner {
			continue
		}
		who = cmp.Or(who, p.Name)
		if len(a.of(p.Name).at(x.Host())) > 0 || slices.ContainsFunc(a.Invites, func(i Invite) bool { return i.For == p.Name && i.state(time.Now()) == "open" }) {
			return ""
		}
	}
	return "an owner needs a passkey for " + x.Host() + " first, or a link to make one, or nobody could get in any more. Save the address without opening it, make the link (zmora invite --for " + who + ", or on this page), then open the site"
}

// InviteAsk is what an invite should be. For makes a link that gives somebody who is
// here a new passkey instead.
type InviteAsk struct {
	Owner            bool
	Claim            bool // for whoever runs this and has no passkey yet
	For, Kind, Email string
	Days             int
}

// InviteMade has the link, which is shown once; only its hash is kept.
type InviteMade struct{ ID, Link, Ends string }

func (e *Engine) MakeInvite(by string, x InviteAsk) (out InviteMade, err error) {
	cfg := e.cfg.Settings.Config()
	site := cfg.Public()
	x.Email, x.Days = strings.TrimSpace(x.Email), max(0, x.Days)
	lasts := time.Duration(x.Days) * 24 * time.Hour
	if x.Days == 0 {
		lasts = inviteLasts
	}
	kinds := []string{}
	for _, c := range e.cfg.Settings.SSO() {
		kinds = append(kinds, c.Kind)
	}
	if x.Claim && site.Address != "" {
		if err := e.claim(&x); err != nil {
			return out, err
		}
		if x.Days == 0 {
			lasts = claimLasts
		}
	}
	_, there := cfg.Person(x.For)
	x.Owner = x.Owner || len(cfg.People) == 0 // the first one here runs it
	switch {
	case site.Address == "":
		return out, errors.New("set the address of this site first; an invite is a link to it")
	case x.For != "" && !there:
		return out, errors.New("there is nobody by that name")
	case x.For != "" && (x.Owner || x.Kind != "" || x.Email != ""):
		return out, errors.New("a link for somebody who is here only gives them a new passkey")
	case x.Kind != "" && !slices.Contains(kinds, x.Kind):
		return out, errors.New("that service is not set up here")
	case x.Email != "" && len(kinds) == 0:
		return out, errors.New("only a service such as Apple can confirm an e-mail address, and none is set up here")
	}
	var secret string
	var i Invite
	err = e.access.update(func(a *accounts) (err error) {
		if x.Claim { // of links to the same account only the newest works
			for _, old := range a.Invites {
				if old.By == by && old.For == x.For && old.Owner == x.Owner && old.state(time.Now()) == "open" {
					if _, err := a.revoke(old.ID, time.Now()); err != nil {
						return err
					}
				}
			}
		}
		secret, i, err = a.newInvite(Invite{By: by, Owner: x.Owner, For: x.For, Kind: x.Kind, Email: x.Email}, lasts, time.Now())
		return err
	})
	if err != nil {
		return out, err
	}
	note := core.AccountChanged{What: "made an invite" + i.about(), By: by}
	if x.For != "" {
		note = core.AccountChanged{What: "a link was made that gives " + x.For + " a new passkey", By: by, Person: x.For, Alert: true}
	}
	return InviteMade{i.ID, site.Address + "/join#" + secret, i.Ends}, e.noteAccount(note)
}

const claimLasts = 24 * time.Hour

// claim says whose account the link of an owner is for: a new one if nobody is here,
// else the one that is there without a passkey. Once an owner has one, it is refused.
func (e *Engine) claim(x *InviteAsk) error {
	cfg := e.cfg.Settings.Config()
	if x.Owner || x.Kind != "" || x.Email != "" {
		return errors.New("a link for the owner takes no other limits")
	}
	a, err := e.access.read()
	if err != nil {
		return err
	}
	who := ""
	for _, p := range cfg.People {
		if !p.Owner {
			continue
		}
		if len(a.of(p.Name).at(cfg.Public().Host())) > 0 {
			return errors.New(p.Name + " is the owner here and has a passkey. If it is lost, " + name.Command + " invite --for " + p.Name + " makes a link for a new one")
		}
		who = cmp.Or(who, p.Name)
	}
	x.For = cmp.Or(x.For, who)
	if p, _ := cfg.Person(x.For); x.For != "" && !p.Owner {
		return errors.New(x.For + " is not an owner here")
	}
	return nil
}

// unclaimed is true while nobody could get in, because nobody has a passkey.
func (s *web) unclaimed() bool {
	a, err := s.e.access.read()
	if err != nil {
		return false
	}
	for _, x := range a.Accounts {
		if len(x.at(s.here().RP)) > 0 {
			return false
		}
	}
	return true
}

func (e *Engine) TakeBack(by, id string) error {
	var i Invite
	err := e.access.update(func(a *accounts) (err error) { i, err = a.revoke(id, time.Now()); return err })
	if err != nil {
		return err
	}
	return e.noteAccount(core.AccountChanged{What: "took back an invite" + i.about(), By: by})
}

// about says in words what an invite is for.
func (i Invite) about() string {
	s := ""
	if i.For != "" {
		return " that gives " + i.For + " a new passkey"
	}
	if i.Owner {
		s = " as an owner"
	}
	if i.Email != "" {
		s += " for " + i.Email
	}
	if i.Kind != "" {
		s += " with " + sso.Name(i.Kind)
	}
	return s
}

// InviteItem is an invite as an owner sees it, without its link.
type InviteItem struct{ ID, By, For, About, Made, Ends, State, UsedBy string }

func (e *Engine) Invites() (out []InviteItem, err error) {
	a, err := e.access.read()
	for _, i := range slices.Backward(a.Invites) {
		out = append(out, InviteItem{i.ID, i.By, i.For, strings.TrimSpace(i.about()), i.Made, i.Ends, i.state(time.Now()), i.UsedBy})
	}
	return out, err
}

// AccessNote is one line of the record: who got in or was let in, and from where.
type AccessNote struct{ At, Who, What, Device, From string }

// accessLog is the record, newest first. person "" is everybody.
func (e *Engine) accessLog(person string, most int) (out []AccessNote, err error) {
	changed, err := e.store.OfType(core.EvAccount)
	entered, err2 := e.store.OfType(core.EvSignedIn)
	if err = errors.Join(err, err2); err != nil {
		return nil, err
	}
	all := append(changed, entered...)
	slices.SortFunc(all, func(a, b core.Event) int { return int(b.Seq - a.Seq) })
	for _, ev := range all {
		n := AccessNote{At: ev.TS, Who: ev.Profile}
		if ev.Type == core.EvSignedIn {
			var x signedIn
			json.Unmarshal(ev.Payload, &x)
			how := map[string]string{byPasskey: "a passkey", "code": "a code", "token": "a token"}[x.How]
			n.What, n.Device, n.From = "signed in", x.Device, x.From
			if how != "" {
				n.What += " with " + how
			} else if x.How != "" {
				n.What += ", " + x.How
			}
		} else {
			var x core.AccountChanged
			json.Unmarshal(ev.Payload, &x)
			n.What, n.Device, n.From = x.What, x.Device, x.From
			if x.By != "" {
				n.Who = x.By
			}
			if person != "" && x.Person != person {
				continue
			}
		}
		if person != "" && ev.Profile != person {
			continue
		}
		if out = append(out, n); len(out) == most {
			break
		}
	}
	return out, nil
}

// ServiceItem is a service on the access page: how it is set up, and what to tell it.
type ServiceItem struct {
	Kind, Name, ID, Team, KeyID string
	On                          bool
	Host, Back                  string
}

type AccessPage struct {
	Shell
	Address, Host string
	Open, Here    bool
	NotYet        string // why it cannot be opened
	Services      []ServiceItem
	Ready         []DoorService // services an invite can ask for
	Invites, Past []InviteItem
	People        []string
	New           *InviteMade
	NewFor        string
	Log           []AccessNote
}

func (s *web) access(r *http.Request, sc scope) AccessPage {
	cfg := s.e.cfg.Settings.Config()
	site := cfg.Public()
	p := AccessPage{Shell: s.shell(sc, "Sign-in and invites"), Address: site.Address, Host: site.Host(), Open: site.Open, Here: s.atSite(r), Ready: s.services("", "")}
	p.NotYet = s.e.mayOpen(site)
	for _, k := range sso.Kinds {
		it := ServiceItem{Kind: k, Name: sso.Name(k), Host: site.Host(), Back: model.SSOBack(site.Address, k)}
		for _, x := range site.Services {
			if x.Kind == k {
				it.On, it.ID, it.Team, it.KeyID = true, x.ID, x.Team, x.KeyID
			}
		}
		p.Services = append(p.Services, it)
	}
	all, err := s.e.Invites()
	for _, i := range all {
		if i.State == "open" {
			p.Invites = append(p.Invites, i)
		} else if len(p.Past) < 20 {
			p.Past = append(p.Past, i)
		}
	}
	for _, x := range cfg.People {
		p.People = append(p.People, x.Name)
	}
	var err2 error
	p.Log, err2 = s.e.accessLog("", 60)
	if err = errors.Join(err, err2); err != nil {
		p.Error = err.Error()
	}
	return p
}

type PasskeyItem struct {
	ID, Name, Made, Used, Host string
	Synced, Works              bool // Works: under the address of today
}

type MePage struct {
	Shell
	Address    string
	Here, Open bool
	Passkeys   []PasskeyItem
	Linked     []Linked
	Services   []DoorService // that could still be linked
	Codes      int
	Reset      string // waiting or ready: somebody asked to replace the passkeys
	ResetAt    string
	Log        []AccessNote
}

func (s *web) me(r *http.Request, sc scope) MePage {
	site := s.site()
	p := MePage{Shell: s.shell(sc, "Your account"), Address: site.Address, Here: s.atSite(r), Open: site.Open}
	a, err := s.e.access.read()
	if err == nil {
		p.Log, err = s.e.accessLog(sc.me.Name, 15)
	}
	if err != nil {
		p.Error = err.Error()
		return p
	}
	x := a.of(sc.me.Name)
	for _, k := range x.Passkeys {
		p.Passkeys = append(p.Passkeys, PasskeyItem{webauthn.B64.EncodeToString(k.ID), k.Name, k.Made, k.Used, k.RP, k.Synced, k.RP == site.Host()})
	}
	p.Linked, p.Codes = x.Linked, len(x.Codes)
	for _, c := range s.services("link", "") {
		if !slices.ContainsFunc(x.Linked, func(l Linked) bool { return l.Kind == c.Kind }) {
			p.Services = append(p.Services, c)
		}
	}
	if st := x.Reset.state(time.Now()); st != "gone" {
		p.Reset, p.ResetAt = st, stamp(at(x.Reset.At).Add(resetWait))
	}
	return p
}

// renew ends every session of a person and goes on with a new one here.
func (s *web) renew(w http.ResponseWriter, r *http.Request, p model.Person) error {
	t := ticket{name: p.Name, id: sessionID()}
	if session(r).strong() {
		t.id = strongID + t.id
	}
	err := s.ended.end(ticket{name: p.Name}, true)
	t.issued = time.Now().UnixNano()
	s.setSession(w, r, t, p)
	return err
}

func (s *web) accessRoutes() {
	set := s.e.cfg.Settings
	s.mux.HandleFunc("GET /access", func(w http.ResponseWriter, r *http.Request) {
		if err := owner(r); err != nil {
			s.message(w, r, 403, "Not for you", err.Error())
			return
		}
		put(w, 200, s.access(r, s.scope(r)))
	})
	s.get("/me", func(r *http.Request, sc scope) any { return s.me(r, sc) })

	owned := func(path string, do func(r *http.Request) (string, error)) {
		s.sured("/access/"+path, "/access", func(r *http.Request) (string, error) {
			if err := owner(r); err != nil {
				return "", err
			}
			return do(r)
		})
	}
	owned("site", func(r *http.Request) (string, error) {
		here, open := s.atSite(r), r.PostForm.Get("open") == "1"
		if err := s.e.SetSite(viewer(r).Name, r.PostForm.Get("address"), open); err != nil {
			return "", err
		}
		if a := s.site().Address; a != "" && (here || open) {
			return a + "/access", nil
		}
		return "/access", nil
	})
	owned("services/{kind}", func(r *http.Request) (string, error) {
		f, kind := func(n string) string { return strings.TrimSpace(r.PostForm.Get(n)) }, r.PathValue("kind")
		if s.site().Address == "" {
			return "", errors.New("set the address first; the service has to know it")
		}
		if err := set.SetSSO(model.Service{Kind: kind, ID: f("id"), Team: f("team"), KeyID: f("key_id")}, r.PostForm.Get("secret")); err != nil {
			return "", err
		}
		return "/access#services", s.noteAccount(r, viewer(r).Name, "", "set up signing in with "+sso.Name(kind), false)
	})
	owned("services/{kind}/remove", func(r *http.Request) (string, error) {
		kind := r.PathValue("kind")
		if !slices.Contains(sso.Kinds, kind) {
			return "", errors.New("there is no such service")
		}
		if err := set.DropSSO(kind); err != nil {
			return "", err
		}
		return "/access#services", s.noteAccount(r, viewer(r).Name, "", "removed signing in with "+sso.Name(kind), false)
	})
	owned("site-agents", func(r *http.Request) (string, error) {
		on := r.PostForm.Get("on") == "1"
		if err := s.e.SetSiteAgents(viewer(r).Name, on); err != nil {
			return "", err
		}
		return "/people#agents", nil
	})
	owned("invites/{id}/revoke", func(r *http.Request) (string, error) {
		return "/access#invites", s.e.TakeBack(viewer(r).Name, r.PathValue("id"))
	})
	s.mux.HandleFunc("POST /access/invites", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		if err := owner(r); err != nil {
			s.message(w, r, 403, "Not done", err.Error())
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, sureBack(r, "/access"), http.StatusSeeOther)
			return
		}
		f := r.PostForm
		days, err := strconv.Atoi(f.Get("days"))
		if err != nil || days < 1 {
			s.message(w, r, 409, "Not done", "Say for how many days it works, from 1 to 30.")
			return
		}
		x := InviteAsk{Owner: f.Get("owner") == "true", For: f.Get("for"), Kind: f.Get("kind"), Email: f.Get("email"), Days: days}
		made, err := s.e.MakeInvite(viewer(r).Name, x)
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		p := s.access(r, s.scope(r))
		p.New, p.NewFor = &made, x.For
		put(w, 200, p)
	})

	// One's own.
	s.mux.HandleFunc("POST /me/passkeys/{id}/remove", func(w http.ResponseWriter, r *http.Request) {
		me := viewer(r)
		if s.sure(r) != nil {
			http.Redirect(w, r, sureBack(r, "/me"), http.StatusSeeOther)
			return
		}
		id, _ := webauthn.B64.DecodeString(r.PathValue("id"))
		name := ""
		err := s.e.access.update(func(a *accounts) error {
			if _, k := a.passkey(id); k != nil {
				name = k.Name
			}
			return a.dropPasskey(me.Name, id)
		})
		if err == nil {
			err = s.noteAccount(r, me.Name, me.Name, fmt.Sprintf("removed the passkey %q of %s and signed out everywhere else", name, me.Name), true)
		}
		if err == nil { // the device it was on may be in other hands
			err = s.renew(w, r, me)
		}
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		http.Redirect(w, r, "/me", http.StatusSeeOther)
	})
	s.mux.HandleFunc("POST /me/codes", func(w http.ResponseWriter, r *http.Request) {
		me := viewer(r)
		if !s.atSite(r) {
			s.message(w, r, 409, "Not done", "Recovery codes replace a passkey. Open the page at its own address to make them.")
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, sureBack(r, "/me"), http.StatusSeeOther)
			return
		}
		var codes []string
		key, err := s.begin(w, r, door{why: "seen", person: me.Name})
		if err == nil {
			err = s.e.access.update(func(a *accounts) error { codes = a.newCodes(me.Name); return nil })
		}
		if err == nil {
			err = s.noteAccount(r, me.Name, me.Name, "made new recovery codes for "+me.Name+"; the old ones ended", true)
		}
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		d, _ := s.doors.get(key)
		d.codes = codes
		s.doors.put(key, d)
		http.Redirect(w, r, "/codes", http.StatusSeeOther)
	})
	s.sured("/me/linked/{kind}/remove", "/me", func(r *http.Request) (string, error) {
		me, kind := viewer(r).Name, r.PathValue("kind")
		found := false
		err := s.e.access.update(func(a *accounts) error {
			x := a.of(me)
			n := len(x.Linked)
			x.Linked = slices.DeleteFunc(x.Linked, func(l Linked) bool { return l.Kind == kind })
			found = len(x.Linked) < n
			return nil
		})
		if err != nil || !found {
			return "/me", err
		}
		return "/me", s.noteAccount(r, me, me, "unlinked "+sso.Name(kind)+" from the account of "+me, true)
	})
	s.post("/me/reset/stop", func(r *http.Request) (string, error) {
		me := viewer(r).Name
		if err := s.e.access.update(func(a *accounts) error { a.of(me).Reset = nil; return nil }); err != nil {
			return "", err
		}
		return "/me", s.noteAccount(r, me, me, "stopped the request to replace the passkeys of "+me, false)
	})
}

// joinSecret takes the secret out of what somebody pasted: the link or its end.
func joinSecret(s string) string {
	s = strings.TrimSpace(s)
	if u, err := url.Parse(s); err == nil && u.Fragment != "" {
		return u.Fragment
	}
	return strings.TrimPrefix(s, "#")
}
