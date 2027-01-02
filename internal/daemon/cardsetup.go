package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Connecting an account from a chat. The task asks with connect_account; its person gets
// a card in the chat with the same form as under Accounts. The key goes from that form to
// where keys are kept, as it does there: not into the log, the task or a model. The call
// waits until the account is there, and its tools join the task. The one exception is a
// public API that needs no key and only reads, asked for by a trusted owner's task: no
// key, no spend, no sending, so no card (core.ConnectCardWhy) — but an unauthenticated
// read must answer first, and the install is noted where the person can see and undo it.

// connectTool waits for the person to connect what the task asked for.
func (e *Engine) connectTool(ctx context.Context, t core.Task, c core.Call) (string, error) {
	if !e.keyStaysHere(t) {
		return "", errors.New("this task runs on another machine, and a key is not given to one")
	}
	var in struct {
		Service, Address, API, Header, Name, About, Test, Why string
		Send                                                  any
	}
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return "", err
	}
	send := core.ConnectSend(in.Send)
	// A messaging channel is not an account: its card pairs the person's
	// own bot, and the task gets no tools from it. See channel.go.
	if in.Address == "" && in.API == "" {
		if _, isChannel := model.ChannelKindOf(in.Service); isChannel {
			return e.channelCardTool(ctx, t, c, in.Service, in.Why)
		}
	}
	f := AccountForm{Kind: in.Service, Send: send}
	name := in.Service
	if in.Address != "" {
		u, err := url.Parse(in.Address)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" {
			return "", errors.New("address is the address of an MCP server")
		}
		f = AccountForm{Base: u.String(), Speaks: model.SpeaksMCP, Name: connectorName(u.Hostname()), Local: u.Scheme == "http"}
		name = u.Host
	} else if in.API != "" {
		// A key for any web API: kept with the others, sent there only, by Zmora.
		u, err := url.Parse(in.API)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
			return "", errors.New("api is the address of a web API, such as https://api.example.com/v1")
		}
		u.RawQuery, u.Fragment = "", ""
		f = AccountForm{Base: strings.TrimSuffix(u.String(), "/"), Header: in.Header, Name: cmp.Or(strings.TrimSpace(in.Name), connectorName(u.Hostname())), About: strings.TrimSpace(in.About), Test: strings.TrimSpace(in.Test), Local: u.Scheme == "http", Send: send}
		name = u.Host
	} else {
		k, ok := model.ConnectKindOf(in.Service)
		if !ok {
			var known []string
			for _, k := range model.ConnectKinds {
				known = append(known, k.ID)
			}
			return "", fmt.Errorf("%s is not a service known here: one of %s, or the address of an MCP server", in.Service, strings.Join(known, ", "))
		}
		name = k.Name
	}
	mine := func() (model.Connection, bool) {
		for _, x := range e.cfg.Settings.Connections(t.Profile) {
			sameBase := strings.TrimSuffix(x.Base, "/") == strings.TrimSuffix(f.Base, "/")
			if f.Speaks != "" && x.Speaks == f.Speaks && sameBase || f.Speaks == "" && x.Kind == f.Kind && (f.Kind != "" || x.Speaks == "" && sameBase) {
				return x, true
			}
		}
		return model.Connection{}, false
	}
	// ready is stricter than "there": what is there must cover what was asked.
	ready := func() bool {
		x, ok := mine()
		if !ok || x.Speaks == model.SpeaksMCP && !x.Chosen {
			return false
		}
		if in.API != "" && (send && !x.Send || x.Open && in.Header != "") {
			return false
		}
		if send && x.PIM() && !x.Send {
			return false
		}
		return true
	}
	installedOpen := false
	probeEvidence := ""
	if !ready() {
		ask := core.ConnectAsk{Service: in.Service, Address: in.Address, API: in.API, Header: in.Header, Test: f.Test, Send: send}
		probe := ""
		if core.ConnectCardWhy(ask, e.trustedNow(t)) == "" {
			var err error
			if installedOpen, probe, probeEvidence, err = e.installOpen(ctx, t.Profile, "the agent in task "+t.ID, f); err != nil {
				return "", err
			}
		}
		if !ready() {
			why := strings.TrimSpace(in.Why)
			if why == "" {
				why = "It needs " + name + " for what you asked."
			}
			if probe != "" {
				why += " (Connecting it without a key was tried first: " + probe + ".)"
			}
			outcome := e.cardUntil(ctx, t, c, Card{Kind: CardConnect, Title: "Connect " + name, Text: core.Ends(why, 300),
				Account: &f, Site: name}, ready)
			if outcome == cardSkipped {
				return "", errors.New("your person chose not to connect " + name + " now. Go on without it, or ask them first before you ask again")
			}
			if outcome == cardTimedOut && !ready() {
				return "", errors.New("the card to connect " + name + " sat unanswered until its time ran out, so nothing was connected. Go on without it, or tell your person it is waiting in the chat before you ask again")
			}
			if !ready() {
				return "", errors.New("the task was stopped before " + name + " was connected")
			}
		}
	}
	x, _ := mine()
	// A connector the agent built is only as good as the paths it remembered.
	// When a later task reads the documentation again and finds better ones,
	// updating what is remembered is repair, not a new connection: no card,
	// no key touched, and the change is noted where the person can see it.
	updated := ""
	if in.API != "" && x.Speaks == "" && f.About != "" && f.About != x.About {
		was := x
		x.About = f.About
		if err := e.cfg.Settings.Connect(t.Profile, x, ""); err != nil {
			x = was
		} else {
			updated = " What is remembered about its paths was updated from the documentation you read."
			e.noteChange(t.Profile, "the agent in task %s updated what is remembered about %s's paths", t.ID, x.Name)
		}
	}
	var own []core.Tool
	if x.PIM() {
		own = core.PIMTools(x.Speaks, x.Send)
	} else if x.Speaks == model.SpeaksMCP {
		for _, o := range x.Tools {
			if o.Use != "" {
				own = append(own, core.ConnectorTool(x.ID, x.Name, x.Base, o.ServiceTool, o.Use != model.UseAuto))
			}
		}
	} else {
		own = core.AccountTools(x.ID, x.Name, x.Base, x.About, x.Send)
	}
	var names []string
	for _, tool := range own {
		if _, there := findOwn(t, tool.Name); !there || x.PIM() {
			names = append(names, tool.Name)
		}
	}
	e.cardMu.Lock()
	e.added[c.CallID] = own
	e.cardMu.Unlock()
	if len(names) == 0 {
		return x.Name + " is connected; it has no tools for you beyond those you have, or its person switched them all off", nil
	}
	if x.Open {
		how := "was already connected"
		if installedOpen {
			how = "is connected now, with no card"
		}
		if probeEvidence != "" {
			probeEvidence = " " + probeEvidence
		}
		return fmt.Sprintf("%s %s, without a key; it only reads.%s Your new tools: %s. %s can remove it under Accounts, or you can with connector_remove.%s",
			x.Name, how, probeEvidence, strings.Join(names, ", "), t.Profile, updated), nil
	}
	return x.Name + " is connected. Your tools: " + strings.Join(names, ", ") + ". Reading needs no yes; every change does." + updated, nil
}

// proveOpen is the unauthenticated-read proof a no-key connection needs,
// however it was asked for: by a trusted task card-free, or by hand on the
// Accounts page. Tests stand in for the public internet through probeOpen.
func (e *Engine) proveOpen(ctx context.Context, person string, c model.Connection, test string) (int, error) {
	if e.probeOpen != nil {
		return e.probeOpen(ctx, person, c, test)
	}
	return e.tryAccount(ctx, person, c, "", test)
}

// installOpen connects a public API that needs no key, card-free. The caller
// has classified it (core.ConnectCardWhy) or the person said yes on a card;
// here an unauthenticated read of the test path must answer, or nothing is
// installed and the reason goes on the card instead — fail closed.
func (e *Engine) installOpen(ctx context.Context, person, by string, f AccountForm) (installed bool, probe, evidence string, err error) {
	c := model.Connection{ID: strings.ReplaceAll(slug(f.Name), "-", ""), Name: f.Name, Base: f.Base,
		Header: "Authorization", About: f.About, Added: stamp(time.Now()), Open: true}
	for _, x := range e.cfg.Settings.Connections(person) {
		if x.ID == c.ID && strings.TrimSuffix(x.Base, "/") != strings.TrimSuffix(c.Base, "/") {
			return false, "the name " + f.Name + " is taken by another account", "", nil
		}
	}
	status, err := e.proveOpen(ctx, person, c, f.Test)
	if err != nil {
		return false, err.Error(), "", nil
	}
	evidence = fmt.Sprintf("Probe: GET %s%s answered %d with no key.", c.Base, f.Test, status)
	if err := e.cfg.Settings.Connect(person, c, ""); err != nil {
		return false, err.Error(), "", nil
	}
	if err := e.noteChange(person, "%s connected %s (%s) without a key, to read only; a read of %s answered %d with no key. Remove it under Accounts, or with connector_remove",
		by, c.Name, c.Base, f.Test, status); err != nil {
		return true, "", evidence, err
	}
	return true, "", evidence, nil
}

func findOwn(t core.Task, name string) (core.Tool, bool) {
	i := slices.IndexFunc(t.Tools, func(x core.Tool) bool { return x.Name == name })
	if i < 0 {
		return core.Tool{}, false
	}
	return t.Tools[i], true
}

// onCards is how long the cards of a task are open now. The time on them is waiting.
func (e *Engine) onCards(task string) time.Duration {
	e.cardMu.Lock()
	defer e.cardMu.Unlock()
	var d time.Duration
	for _, x := range e.cards {
		if x.Task == task {
			d += time.Since(x.Shown)
		}
	}
	return d
}

// ---- the web side ----------------------------------------------------------------------

// CardView is a card as the chat shows it.
type CardView struct {
	Card
	Chat    string
	Service model.ConnectKind // of a connect card for a known service
	Channel model.ChannelKind // of a channel card
	At      string            // when it was shown
	Known   bool
	Conn    *model.Connection // a connector that is there, whose tools are to be chosen
	Owner   bool
}

func (s *web) cardViews(person string, tasks []core.Task) (out []CardView) {
	me, _ := s.e.cfg.Settings.Config().Person(person)
	for _, t := range tasks {
		for _, x := range s.e.Cards(t.ID) {
			v := CardView{Card: x, Chat: s.chatOf(t), Owner: me.Owner, At: stamp(x.Shown)}
			if x.Kind == CardChannel {
				v.Channel, _ = model.ChannelKindOf(x.Channel)
			}
			if x.Account != nil {
				v.Service, v.Known = model.ConnectKindOf(x.Account.Kind)
				for _, c := range s.e.cfg.Settings.Connections(t.Profile) {
					if x.Account.Speaks != "" && c.Speaks == x.Account.Speaks && strings.TrimSuffix(c.Base, "/") == strings.TrimSuffix(x.Account.Base, "/") {
						c := c
						v.Conn = &c
					}
				}
			}
			out = append(out, v)
		}
	}
	return out
}

func (s *web) cardRoutes() {
	back := func(r *http.Request) string {
		t, ok := s.e.Task(r.PathValue("task"))
		if !ok {
			return "/"
		}
		return "/c/" + s.chatOf(t) + "#end"
	}
	open := func(r *http.Request) (*Card, core.Task, error) {
		t, ok := s.e.Task(r.PathValue("task"))
		me := viewer(r)
		if !ok || t.Profile != me.Name {
			return nil, t, errors.New("this card is not yours")
		}
		s.e.cardMu.Lock()
		defer s.e.cardMu.Unlock()
		x := s.e.cards[r.PathValue("call")]
		if x == nil || x.Task != t.ID {
			return nil, t, errors.New("this card is not open any more")
		}
		return x, t, nil
	}
	problem := func(call string, err error) {
		s.e.cardMu.Lock()
		if x := s.e.cards[call]; x != nil {
			x.Problem = uiUpper(strings.TrimSuffix(err.Error(), ".")) + "."
			s.e.cardTick.Add(1)
		}
		s.e.cardMu.Unlock()
	}
	// A web or move card: its yes, with the name to put Zmora on the web at. Each step
	// after it shows on the chat as it goes; Cloudflare's sign-in is a card of its own.
	s.mux.HandleFunc("POST /cards/{task}/{call}/web", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		x, _, err := open(r)
		if err != nil {
			s.message(w, r, 409, "Not done", uiUpper(err.Error())+".")
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, "/sure?to="+url.QueryEscape(strings.TrimSuffix(back(r), "#end")), http.StatusSeeOther)
			return
		}
		name := strings.ToLower(strings.TrimSpace(r.PostForm.Get("name")))
		if x.Kind == CardMove {
			name = x.Field
		}
		name = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(name, "https://"), "http://"), "/")
		if !core.HostName(name) {
			problem(x.Call, errors.New("a web name looks like zmora.example.com, under a domain of yours at Cloudflare"))
		} else if err := s.e.answerCard(viewer(r).Name, r.PathValue("task"), r.PathValue("call"), "web "+name); err != nil {
			problem(x.Call, err)
		}
		http.Redirect(w, r, back(r), http.StatusSeeOther)
	})
	s.post("/cards/{task}/{call}/skip", func(r *http.Request) (string, error) {
		return back(r), s.e.answerCard(viewer(r).Name, r.PathValue("task"), r.PathValue("call"), "skip")
	})
	s.mux.HandleFunc("POST /cards/{task}/{call}/plugin", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		x, _, err := open(r)
		if err != nil {
			s.message(w, r, 409, "Not done", uiUpper(err.Error())+".")
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, "/sure?to="+url.QueryEscape(strings.TrimSuffix(back(r), "#end")), http.StatusSeeOther)
			return
		}
		if err := s.e.installPendingPlugin(viewer(r).Name, r.PathValue("task"), r.PathValue("call")); err != nil {
			problem(x.Call, err)
		}
		http.Redirect(w, r, back(r), http.StatusSeeOther)
	})
	// What is posted here is what the Accounts page takes, and it is done the same way.
	s.mux.HandleFunc("POST /cards/{task}/{call}/connect", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		x, _, err := open(r)
		if err != nil {
			s.message(w, r, 409, "Not done", uiUpper(err.Error())+".")
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, "/sure?to="+url.QueryEscape(strings.TrimSuffix(back(r), "#end")), http.StatusSeeOther)
			return
		}
		a := *x.Account
		if a.Kind != "" {
			r.PostForm.Set("kind", a.Kind)
		} else {
			r.PostForm.Set("base", a.Base)
			r.PostForm.Set("speaks", a.Speaks)
			r.PostForm.Set("header", a.Header)
			r.PostForm.Del("prefix")
			if a.Local {
				r.PostForm.Set("local", "1") // only an owner may; connection says so
			}
			r.PostForm.Set("name", cmp.Or(r.PostForm.Get("name"), a.Name))
			r.PostForm.Set("about", a.About)
			r.PostForm.Set("test", a.Test)
		}
		if a.Kind == "" && a.Speaks == "" && !a.Send && a.Header == "" && a.Test != "" && strings.TrimSpace(r.PostForm.Get("key")) == "" {
			a.Name = cmp.Or(r.PostForm.Get("name"), a.Name)
			if _, probe, _, err := s.e.installOpen(r.Context(), viewer(r).Name, viewer(r).Name+" on a card in a chat", a); err != nil {
				problem(x.Call, err)
			} else if probe != "" {
				problem(x.Call, errors.New(probe))
			}
			http.Redirect(w, r, back(r), http.StatusSeeOther)
			return
		}
		if done, err := s.upgradeOnCard(r, viewer(r), a); done {
			if err != nil {
				problem(x.Call, err)
			}
			http.Redirect(w, r, back(r), http.StatusSeeOther)
			return
		}
		p, err := s.addAccount(r, viewer(r))
		if err == nil && p.Go != nil {
			p.Go.visit.back = back(r)
			if err = s.goSignIn(w, r, p.Go); err == nil {
				return
			}
		}
		if err != nil {
			problem(x.Call, err)
		}
		http.Redirect(w, r, back(r), http.StatusSeeOther)
	})
	// A channel card: the credential is tried and kept with the keys, then
	// the card shows the pairing code and waits for the conversation.
	s.mux.HandleFunc("POST /cards/{task}/{call}/channel", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		x, _, err := open(r)
		if err != nil {
			s.message(w, r, 409, "Not done", uiUpper(err.Error())+".")
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, "/sure?to="+url.QueryEscape(strings.TrimSuffix(back(r), "#end")), http.StatusSeeOther)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		code, err := s.e.saveChannel(ctx, viewer(r).Name, x.Channel, strings.TrimSpace(r.PostForm.Get("token")))
		if err != nil {
			problem(x.Call, err)
		} else {
			s.e.cardMu.Lock()
			if card := s.e.cards[x.Call]; card != nil {
				card.Field, card.Problem = code, ""
				s.e.cardTick.Add(1)
			}
			s.e.cardMu.Unlock()
		}
		http.Redirect(w, r, back(r), http.StatusSeeOther)
	})
	s.mux.HandleFunc("POST /cards/{task}/{call}/tools", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		x, _, err := open(r)
		if err == nil && s.sure(r) != nil {
			http.Redirect(w, r, "/sure?to="+url.QueryEscape(strings.TrimSuffix(back(r), "#end")), http.StatusSeeOther)
			return
		}
		if err == nil {
			err = s.chooseTools(r, viewer(r), r.PostForm.Get("id"))
			if err != nil {
				problem(x.Call, err)
			}
		}
		if err != nil && x == nil {
			s.message(w, r, 409, "Not done", uiUpper(err.Error())+".")
			return
		}
		http.Redirect(w, r, back(r), http.StatusSeeOther)
	})
}

// connectorName is what a connector is called until its person says otherwise: the name
// of its site, as in notion for mcp.notion.com.
func connectorName(host string) string {
	l := strings.Split(host, ".")
	n := l[0]
	if len(l) >= 2 {
		n = l[len(l)-2]
	}
	if n == "" || n[0] < 'a' || n[0] > 'z' {
		return "Connector"
	}
	return n
}

// upgradeOnCard is a connect card for an API already connected, but not as
// asked: without a key where a key is now wanted, or read-only where sending
// is wanted. The card is the person's yes to the change.
func (s *web) upgradeOnCard(r *http.Request, me model.Person, a AccountForm) (bool, error) {
	if a.Kind != "" {
		// A mail or calendar account connected to read only, now asked
		// to change things: the card is its person's yes to that, and
		// nothing else changes. A new app password on the card is
		// proved by signing in before it replaces the old one.
		k, ok := model.ConnectKindOf(a.Kind)
		if !ok || k.Speaks == "" {
			return false, nil
		}
		set := s.e.cfg.Settings
		for _, x := range set.Connections(me.Name) {
			if x.Kind != a.Kind || !x.PIM() {
				continue
			}
			send := r.PostForm.Get("send") != ""
			key := strings.TrimSpace(r.PostForm.Get("key"))
			if x.Send == send && key == "" {
				return true, errors.New(x.Name + " is already connected as asked. Choose Not now, or change it under Accounts")
			}
			was := x
			x.Send = send
			if user := strings.TrimSpace(r.PostForm.Get("user")); user != "" {
				x.User = user
			}
			if key != "" {
				var err error
				if key, err = model.AppPassword(key); err != nil {
					return true, err
				}
				if err := s.e.probePIM(r.Context(), x, key); err != nil {
					return true, err
				}
			} else if x.User != was.User {
				return true, errors.New("a new sign-in name needs the app password again, so it can be tried")
			}
			if err := set.Connect(me.Name, x, key); err != nil {
				return true, err
			}
			what := "let " + x.Name + " ask to change things there"
			if !send {
				what = "made " + x.Name + " read only"
			}
			if key != "" {
				what += ", with a new app password"
			}
			return true, s.e.noteChange(me.Name, "%s on a card in a chat", what)
		}
		return false, nil
	}
	if a.Speaks != "" {
		return false, nil
	}
	set := s.e.cfg.Settings
	for _, x := range set.Connections(me.Name) {
		if x.Speaks != "" || x.Kind != "" || strings.TrimSuffix(x.Base, "/") != strings.TrimSuffix(a.Base, "/") {
			continue
		}
		key := strings.TrimSpace(r.PostForm.Get("key"))
		send := r.PostForm.Get("send") != ""
		if key == "" && x.Open && !send {
			return true, errors.New(x.Name + " is already connected without a key and only reads. Add a key, or tick that it may change things, or choose Not now")
		}
		if key == "" && !x.Open && send == x.Send {
			return true, errors.New(x.Name + " is already connected as asked. Choose Not now, or change it under Accounts")
		}
		was := x
		x.Send, x.About = send, cmp.Or(a.About, x.About)
		if key != "" || send {
			x.Open = false
		}
		if a.Header != "" {
			x.Header, x.Prefix = a.Header, ""
		} else if x.Header == "" || x.Open != was.Open && key != "" {
			x.Header, x.Prefix = "Authorization", "Bearer "
		}
		if key != "" {
			if err := model.CheckKey(key); err != nil {
				return true, err
			}
			if a.Test != "" {
				if _, err := s.e.tryAccount(r.Context(), me.Name, x, key, a.Test); err != nil {
					return true, err
				}
			}
		} else if !x.Open && was.Open && send {
			return true, errors.New(x.Name + " needs a key before it may change things there")
		}
		if err := set.Connect(me.Name, x, key); err != nil {
			return true, err
		}
		what := "connected"
		if was.Open && key != "" {
			what = "gave " + x.Name + " a key, so it is no longer without one"
		} else if send && !was.Send {
			what = "let " + x.Name + " ask to change things there"
		}
		return true, s.e.noteChange(me.Name, "%s on a card in a chat", what)
	}
	return false, nil
}

// connectorListTool lists a person's connected accounts for a trusted
// task: name, id, address and what it may do — never a key. Until now
// the only list was the Accounts page, so an agent that connected
// something could not see what else was there, or clean up after itself.
func (e *Engine) connectorListTool(t core.Task) (string, error) {
	if !e.trustedNow(t) {
		return "", errors.New("connector_list: only an owner's task or a full-access seat can list connected accounts")
	}
	conns := e.cfg.Settings.Connections(t.Profile)
	if len(conns) == 0 {
		return "no accounts or connectors are connected for " + t.Profile + ".\n" + catalogueWords(), nil
	}
	var lines []string
	for _, c := range conns {
		how := "with a key, reads"
		switch {
		case c.Open:
			how = "without a key, reads only"
		case c.Speaks == model.SpeaksMCP:
			how = fmt.Sprintf("connector, %d tools offered, chosen: %v", len(c.Tools), c.Chosen)
		case c.PIM():
			how = pimServiceName(c.Speaks) + " for " + c.User + ", reads"
			if c.Send {
				how += " and may ask to change things"
			}
		case c.Send:
			how = "with a key, reads and may ask to change things"
		}
		if c.Signed {
			how += ", signed in"
			if c.Ended {
				how += " (sign-in ended)"
			}
		}
		lines = append(lines, fmt.Sprintf("- %s (id %s) %s — %s", c.Name, c.ID, c.Base, how))
	}
	return strings.Join(lines, "\n"), nil
}

// connectorRemoveTool removes one connected account and its key from a
// trusted task, audited — the cleanup path for a connector the agent
// itself installed (a QA no-key API, say) without sending its person to
// Accounts. By id, or by name when exactly one matches.
func (e *Engine) connectorRemoveTool(ctx context.Context, t core.Task, id, name, why string) (string, error) {
	if !e.trustedNow(t) {
		return "", errors.New("connector_remove: only an owner's task or a full-access seat can remove a connected account")
	}
	id, name, why = strings.TrimSpace(id), strings.TrimSpace(name), strings.TrimSpace(why)
	if why == "" || (id == "") == (name == "") {
		return "", errors.New("connector_remove needs exactly one of id or name (from connector_list), and why it goes")
	}
	var found []model.Connection
	for _, c := range e.cfg.Settings.Connections(t.Profile) {
		if id != "" && c.ID == id || name != "" && strings.EqualFold(c.Name, name) {
			found = append(found, c)
		}
	}
	if len(found) == 0 {
		return "", fmt.Errorf("there is no connected account %q here; connector_list shows what there is", cmp.Or(id, name))
	}
	if len(found) > 1 {
		var ids []string
		for _, c := range found {
			ids = append(ids, c.ID)
		}
		return "", fmt.Errorf("%q matches %d accounts (%s); give the id", name, len(found), strings.Join(ids, ", "))
	}
	c := found[0]
	_, key, _, _ := e.cfg.Settings.ConnectionKey(t.Profile, c.ID)
	in, _ := e.signInOf(t.Profile, c.ID)
	if err := e.cfg.Settings.Disconnect(t.Profile, c.ID); err != nil {
		return "", err
	}
	if in != nil { // gone here already; whether the service answers is up to it
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 8*time.Second)
		defer cancel()
		in.End(ctx, key)
	}
	if err := e.noteChange(t.Profile, "the agent in task %s removed the connected account %s (id %s, %s) and its key: %s",
		t.ID, c.Name, c.ID, c.Base, short(why, 200)); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s (id %s) is removed, with its key. Its tools stop at once.", c.Name, c.ID), nil
}

// catalogueWords is the starter catalogue as an agent reads it: what can
// be connected, and how, so a task that needs a service connects it (or
// asks early) instead of improvising through a web page. Measured Dec 30:
// a task without the connect capability spent 420k tokens in a web UI
// rather than asking. Nothing here is connected until connect_account.
func catalogueWords() string {
	var b strings.Builder
	b.WriteString("Starter catalogue (nothing connected yet). Known services, with a key or sign-in card: ")
	var kinds []string
	for _, k := range model.ConnectKinds {
		kinds = append(kinds, k.ID)
	}
	b.WriteString(strings.Join(kinds, ", ") + " — connect_account service=ID.\n")
	b.WriteString("Public APIs that need no key and only read (a trusted owner's task connects one at once, no card; give api, name, about and test exactly as here):\n")
	for _, st := range model.Starters {
		fmt.Fprintf(&b, "- %s: api=%s name=%q test=%q about=%q\n", st.ID, st.Base, st.Name, st.Test, st.About)
	}
	b.WriteString("Any other service: connect_account with its MCP address, or its API address plus a harmless read path as test. If this task may not ask for an account, use blocked at once naming the service it needs; do not improvise through a sign-in page or scrape a web UI instead.")
	return b.String()
}
