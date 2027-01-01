package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// Accounts a person connected, such as GitHub. A task sees tools and answers, never a key:
// the key is put on the request here, right before the call, and taken out of the answer.

// accountTools adds a tool or two for each account of the person. Only on this machine:
// a key is not given to another one.
func (e *Engine) accountTools(t core.Task, tools []core.Tool) []core.Tool {
	if !has(t.Spec.Capabilities, core.CapAccounts) || !e.keyStaysHere(t) {
		return tools
	}
	taken := map[string]bool{}
	for _, x := range append(slices.Clone(core.Builtins), tools...) {
		taken[x.Name] = true
	}
	tools = slices.Clone(tools)
	for _, c := range e.cfg.Settings.Connections(t.Profile) {
		var own []core.Tool
		if c.PIM() {
			own = core.PIMTools(c.Speaks, c.Send)
		} else {
			own = core.AccountTools(c.ID, c.Name, c.Base, c.About, c.Send)
		}
		if c.Speaks == model.SpeaksMCP {
			own = nil
			for _, o := range c.Tools {
				if o.Use != "" {
					own = append(own, core.ConnectorTool(c.ID, c.Name, c.Base, o.ServiceTool, o.Use != model.UseAuto))
				}
			}
		}
		for _, x := range own {
			if !taken[x.Name] {
				taken[x.Name] = true // two mail accounts share email_search
				tools = append(tools, x)
			}
		}
	}
	return tools
}

func (e *Engine) keyStaysHere(t core.Task) bool {
	at, err := e.handByID(t.Spec.Hand)
	return err == nil && t.Spec.Hand == "" && at.Client.Local()
}

// asks is what needs a yes in a task besides what always does. What can reach something
// private asks before it opens an address of its own making, whatever the rules say: the
// address could carry it out. So does what reads an attached file, which may name one.
func (e *Engine) asks(t core.Task) []string {
	if t.Spec.IsTrusted() {
		if core.MadeUpCard(t) {
			// A helper or small tier cards a made-up address even
			// trusted (core.CallNeedsApproval); record it in Ask so
			// the dispatch says so. No work/web card either way.
			return []string{core.AskMadeUp}
		}
		return nil // no made-up-address card, no work/web card: see core.CallNeedsApproval
	}
	ask := e.cfg.Settings.Config().RulesFor(t.Profile).Ask()
	if !has(ask, core.AskMadeUp) && (t.Spec.Outside() || e.nearAccounts(t)) {
		ask = append(slices.Clone(ask), core.AskMadeUp)
	}
	return ask
}

// nearAccounts: this task, or one whose words reached it, may use accounts, or had a
// browser that its person may have signed in with.
func (e *Engine) nearAccounts(t core.Task) bool {
	seen := map[string]bool{}
	for next := []core.Task{t}; len(next) > 0; next = next[1:] {
		x := next[0]
		if has(x.Spec.Capabilities, core.CapAccounts) || usesBrowser(x) && (x.ID != t.ID || has(x.Ask, core.AskMadeUp)) {
			return true
		}
		for _, id := range []string{x.Spec.ParentID, x.Spec.Follows} {
			if id != "" && !seen[id] {
				seen[id] = true
				if up, ok := e.Task(id); ok {
					next = append(next, up)
				}
			}
		}
	}
	return false
}

// withKey puts the key on a call that uses an account, if everything is still as it was
// when the call was made. Otherwise the hand says that nothing was run.
func (e *Engine) withKey(ctx context.Context, t core.Task, c core.Call, req *hand.Request) {
	id, base, ok := core.AccountOf(c.Command)
	if !ok || !e.keyStaysHere(t) {
		return
	}
	x, key, extra, ok := e.cfg.Settings.ConnectionKey(t.Profile, id)
	may := x.Send || c.Class == core.ClassExternalRead
	if tool, is := core.ServiceToolOf(c.Command); is || x.Speaks == model.SpeaksMCP {
		may = is && slices.ContainsFunc(x.Tools, func(o model.Offered) bool {
			return o.Name == tool && (o.Use == model.UseAuto || o.Use == model.UseAsks && c.Class != core.ClassExternalRead)
		})
	}
	if ok && x.Base == base && may && x.Signed {
		key = e.freshKey(ctx, t.Profile, x, key)
		ok = key != ""
	}
	if ok && x.Base == base && may {
		req.Account = &hand.Account{Secret: key, Header: x.Header, Prefix: x.Prefix, Extra: extra, Local: x.Local, Open: x.Open}
	}
}

// keyShapes are keys that say themselves what they are, so that none is refused by guess.
var keyShapes = regexp.MustCompile(`\b(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}|glpat-[A-Za-z0-9_-]{18,}|sk-(ant|proj|or)-[A-Za-z0-9_-]{24,}|sk_live_[A-Za-z0-9]{20,}|xox[abprs]-[A-Za-z0-9-]{20,}|AKIA[A-Z0-9]{16}|AIza[A-Za-z0-9_-]{35}|ntn_[A-Za-z0-9]{40,}|zk_[A-Za-z0-9_-]{40,}|za_[A-Za-z0-9_-]{40,})|-----BEGIN [A-Z ]*PRIVATE KEY-----`)

var errKeyInText = errors.New("there is a key or password in what you wrote, so it was not sent or kept. A chat is stored, and models read it. Add the key under Settings, Accounts: there no model sees it. Then say it again without the key")

func noKeys(texts ...string) error {
	if slices.ContainsFunc(texts, keyShapes.MatchString) {
		return errKeyInText
	}
	return nil
}

// signInOf reads what renews the key of an account.
func (e *Engine) signInOf(person, id string) (in *hand.SignIn, raw string) {
	raw = e.cfg.Settings.SignIn(person, id)
	if raw == "" || json.Unmarshal([]byte(raw), &in) != nil {
		return nil, raw
	}
	return in, raw
}

// freshKey is the key of an account its person signed in to, renewed first if it is about
// to end. "" means that only they can go on. A service may take what renews it only once,
// so that happens one after another, and the next in line looks again.
func (e *Engine) freshKey(ctx context.Context, person string, c model.Connection, key string) string {
	if in, _ := e.signInOf(person, c.ID); in == nil || !in.Old(time.Now()) {
		return key
	}
	e.renewing.Lock()
	defer e.renewing.Unlock()
	now, key, _, _ := e.cfg.Settings.ConnectionKey(person, c.ID)
	in, was := e.signInOf(person, c.ID)
	if now.Base != c.Base || in == nil || !in.Old(time.Now()) {
		return key
	}
	// Not cut short with the task: the service may have changed it already.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	token, err := in.Again(ctx)
	if errors.Is(err, hand.ErrLapsed) {
		if e.cfg.Settings.Renew(person, c.ID, c.Base, was, "", "") == nil {
			e.noteChange(person, "the sign-in to %s has ended; they have to sign in again", c.Name)
		}
		return ""
	}
	if err != nil {
		return key // it may still do, and if not the service says so
	}
	raw, _ := json.Marshal(in)
	if err := e.cfg.Settings.Renew(person, c.ID, c.Base, was, token, string(raw)); err != nil {
		e.noteChange(person, "the sign-in to %s was renewed and could not be kept: %v", c.Name, err)
	}
	return token
}

// keyRefused: the service ended a key before its time, so it is renewed before the next call.
func (e *Engine) keyRefused(person, id, base string) {
	x, key, _, ok := e.cfg.Settings.ConnectionKey(person, id)
	if in, was := e.signInOf(person, id); ok && x.Signed && x.Base == base && in != nil {
		in.Until = time.Now()
		raw, _ := json.Marshal(in)
		e.cfg.Settings.Renew(person, id, base, was, key, string(raw))
	}
}

func (s *web) accountNames(person string) (out []string) {
	for _, c := range s.e.cfg.Settings.Connections(person) {
		out = append(out, c.Name)
	}
	return out
}

// The page.

type AccountsPage struct {
	Shell
	Items    []AccountItem
	Plugins  []core.Plugin
	Kinds    []model.ConnectKind
	Starters []model.Starter // catalogue entries not connected yet
	Problem  string
	Form     AccountForm
	Sure     bool   // they just showed it is them
	Tested   string // what a test just said, and of which account
	TestOK   bool
	Go       *SignInGo
}

type AccountItem struct {
	model.Connection
	Host string
	Get  string
	Last string // when a task last used it
	// Of a connector: how many of its tools run by themselves, ask, and are off.
	Auto, Asks, Off int
	Suggest         map[string]string // what the form says before anybody chose
	Open            bool              // it was connected without a key or a sign-in
}

// suggest fills in the form for a connector nobody looked at yet: what says of itself that
// it only reads is put under "by itself", and its person says yes to that or changes it.
func suggest(c model.Connection) map[string]string {
	out := map[string]string{}
	for _, o := range c.Tools {
		if out[o.Name] = o.Use; !c.Chosen && len(out) <= model.MostServiceUse {
			out[o.Name] = map[bool]string{true: model.UseAuto, false: model.UseAsks}[o.Reads]
		}
	}
	return out
}

type AccountForm struct {
	Kind, Name, Base, Header, Prefix, About, Test, Speaks string
	// Of a mail/calendar/contacts account: the sign-in name and, for
	// mail, the sending server. The app password is the key field.
	User, SendBase string
	Send, Local    bool
	// Open: a public API that needs no key and only reads, added by hand
	// on the Accounts page. Same shape the card-free install makes:
	// https, read-only, proved by an unauthenticated read before saving.
	Open bool
}

func (s *web) accounts(sc scope) AccountsPage {
	p := AccountsPage{Shell: s.shell(sc, "Accounts")}
	for _, k := range model.ConnectKinds {
		if !k.Local || sc.me.Owner {
			p.Kinds = append(p.Kinds, k)
		}
	}
	last := map[string]string{}
	for _, t := range s.e.Tasks() {
		if t.Profile == sc.me.Name && has(t.Spec.Capabilities, core.CapAccounts) {
			for _, st := range t.Steps {
				for _, call := range st.Calls() {
					if call != nil && call.Result != nil {
						if id, _, ok := core.AccountOf(call.Command); ok {
							last[id] = max(last[id], t.UpdatedAt)
						}
					}
				}
			}
		}
	}
	for _, c := range s.e.cfg.Settings.Connections(sc.me.Name) {
		k, _ := model.ConnectKindOf(c.Kind)
		it := AccountItem{Connection: c, Get: k.Get, Last: last[c.ID], Open: c.Open}
		if c.PIM() {
			it.Host = c.Base
			if c.SendBase != "" {
				it.Host += " and " + c.SendBase
			}
		} else if u, err := hand.AccountBase(c.Base, c.Local); err == nil {
			it.Host = u.Host
		}
		if c.Speaks == model.SpeaksMCP {
			it.Suggest = suggest(c)
			_, key, _, _ := s.e.cfg.Settings.ConnectionKey(sc.me.Name, c.ID)
			it.Open = key == "" && !c.Signed
			for _, o := range c.Tools {
				switch o.Use {
				case model.UseAuto:
					it.Auto++
				case model.UseAsks:
					it.Asks++
				default:
					it.Off++
				}
			}
		}
		p.Items = append(p.Items, it)
	}
	p.Plugins = s.e.cfg.Settings.Plugins(sc.me.Name)
	for _, st := range model.Starters {
		if !slices.ContainsFunc(p.Items, func(it AccountItem) bool { return it.Base == st.Base }) {
			p.Starters = append(p.Starters, st)
		}
	}
	return p
}

// connection makes an account of what was filled in.
func (f AccountForm) connection(owner bool) (c model.Connection, test string, err error) {
	c = model.Connection{Kind: f.Kind, Name: f.Name, Send: f.Send && f.Speaks == "" && !f.Open, About: f.About, Added: stamp(time.Now()), Speaks: f.Speaks, Open: f.Open}
	if f.Open && (f.Kind != "" || f.Speaks != "") {
		return c, "", errors.New("one that needs no key is added under Something else with an API, not as a known service or a connector")
	}
	if f.Open && f.Local {
		return c, "", errors.New("one that needs no key is a public https API; something on your own network is connected with its key")
	}
	if k, ok := model.ConnectKindOf(f.Kind); ok {
		c.Base, c.Header, c.Prefix, c.Local, test = k.Base, k.Header, k.Prefix, k.Local, k.Test
		c.Name, c.About = cmp.Or(f.Name, k.Name), cmp.Or(f.About, k.About)
		if k.Local {
			c.Base = f.Base
		}
		if k.Speaks != "" {
			c.Speaks, c.User = k.Speaks, strings.TrimSpace(f.User)
			c.Send, c.Header, c.Prefix = f.Send, "", ""
			c.SendBase = cmp.Or(strings.TrimSpace(f.SendBase), k.SendBase)
			c.Local = f.Local
			if k.Custom {
				c.Base = strings.TrimSpace(f.Base)
			}
			if c.Local && !owner {
				return c, "", errors.New("only an owner can connect something on the local network")
			}
			// A server named without its scheme, as people write it.
			if c.Base != "" && !strings.Contains(c.Base, "://") {
				c.Base = map[string]string{model.SpeaksMail: "imaps://", model.SpeaksCalDAV: "https://", model.SpeaksCardDAV: "https://"}[c.Speaks] + c.Base
			}
			if c.SendBase != "" && !strings.Contains(c.SendBase, "://") {
				c.SendBase = "smtps://" + c.SendBase
			}
			c.Base = strings.TrimSuffix(c.Base, "/")
			c.ID = strings.ReplaceAll(slug(c.Name), "-", "")
			return c, "", nil
		}
	} else if f.Kind != "" {
		return c, "", errors.New("that service is not known here")
	} else {
		c.Base, c.Header, c.Prefix, c.Local, test = f.Base, cmp.Or(f.Header, "Authorization"), f.Prefix, f.Local, f.Test
		if f.Open {
			c.Header, c.Prefix = "Authorization", "" // no key is sent, so no header shape to choose
		} else if f.Header == "" && f.Prefix == "" {
			c.Prefix = "Bearer "
		}
	}
	if c.Local && !owner {
		return c, "", errors.New("only an owner can connect something on the local network")
	}
	if c.Base != "" && !strings.Contains(c.Base, "://") { // as people write it
		c.Base = map[bool]string{true: "http://", false: "https://"}[c.Local] + c.Base
	}
	if _, err := hand.AccountBase(c.Base, c.Local); err != nil {
		return c, "", err
	}
	if c.Speaks == "" { // for a connector it is a whole address
		c.Base = strings.TrimSuffix(c.Base, "/")
	}
	c.ID = strings.ReplaceAll(slug(c.Name), "-", "")
	return c, test, nil
}

func postedAccount(r *http.Request) AccountForm {
	get := func(k string) string { return strings.TrimSpace(r.PostForm.Get(k)) }
	f := AccountForm{Kind: get("kind"), Name: get("name"), Base: get("base"), Header: get("header"), Prefix: get("prefix"), About: get("about"), Test: get("test"), Speaks: get("speaks"),
		User: get("user"), SendBase: get("sendbase"),
		Send: get("send") != "", Local: get("local") != "", Open: get("open") != ""}
	if f.Prefix != "" {
		f.Prefix += " "
	}
	return f
}

func (e *Engine) tryAccount(ctx context.Context, person string, c model.Connection, key, test string) (int, error) {
	k, _ := model.ConnectKindOf(c.Kind)
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return hand.TryAccount(ctx, hand.Account{Secret: key, Header: c.Header, Prefix: c.Prefix, Extra: k.Extra, Local: c.Local, Open: c.Open}, c.Base, test)
}

// lookAt asks a connector what it offers. All of it is off.
func (e *Engine) lookAt(ctx context.Context, c model.Connection, key string) (out []model.Offered, left int, err error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	_, tools, left, err := hand.ListConnector(ctx, hand.Account{Secret: key, Header: c.Header, Prefix: c.Prefix, Local: c.Local}, c.ID, c.Base)
	for _, t := range tools {
		out = append(out, model.Offered{ServiceTool: t})
	}
	return out, left, err
}

// sameTool compares what somebody agreed to with what is offered now. The settings file
// lays JSON out in its own way.
func sameTool(a, b core.ServiceTool) bool {
	var x, y bytes.Buffer
	return a.Name == b.Name && a.About == b.About && a.Reads == b.Reads &&
		json.Compact(&x, a.Input) == nil && json.Compact(&y, b.Input) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}

func leftOut(n int) string {
	if n == 0 {
		return ""
	}
	return ". " + count(n, "tool") + " more cannot be used here: the name or what it takes does not fit"
}

func (s *web) accountRoutes() {
	s.get("/accounts", func(r *http.Request, sc scope) any {
		p := s.accounts(sc)
		p.Sure = s.sure(r) == nil
		return p
	})
	answer := func(path string, do func(r *http.Request, me model.Person) (AccountsPage, error)) {
		s.mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			if !form(w, r) {
				return
			}
			me := viewer(r)
			if me.Name == "" {
				s.message(w, r, 409, "Not done", "Finish setting up first.")
				return
			}
			if s.sure(r) != nil {
				http.Redirect(w, r, sureBack(r, "/accounts"), http.StatusSeeOther)
				return
			}
			p, err := do(r, me)
			if err == nil && p.Go != nil {
				err = s.goSignIn(w, r, p.Go)
			}
			if err == nil && p.Tested == "" && p.Go == nil {
				http.Redirect(w, r, "/accounts", http.StatusSeeOther)
				return
			}
			q := s.accounts(s.scope(r))
			q.Form, q.Tested, q.TestOK, q.Sure, q.Go = p.Form, p.Tested, p.TestOK, true, p.Go
			code := 200
			if err != nil {
				q.Problem, q.Go, code = err.Error(), nil, 409
			}
			put(w, code, q)
		})
	}
	answer("/accounts", s.addAccount)
	s.answerRest(answer)
}

// addAccount connects what the form says: from the Accounts page, or from a card in a chat.
func (s *web) addAccount(r *http.Request, me model.Person) (p AccountsPage, err error) {
	set := s.e.cfg.Settings
	{
		p.Form = postedAccount(r)
		c, test, err := p.Form.connection(me.Owner)
		if err != nil {
			return p, err
		}
		if slices.ContainsFunc(set.Connections(me.Name), func(x model.Connection) bool { return x.ID == c.ID }) {
			return p, errors.New("there is an account called " + c.Name + " already. Remove it first, or give this one another name")
		}
		key := strings.TrimSpace(r.PostForm.Get("key"))
		status := 0
		if c.Open && key != "" {
			return p, errors.New("it needs no key, so leave the key empty; or untick that and connect it with the key")
		}
		if c.Open && test == "" {
			return p, errors.New("give an address that only reads, so Zmora can prove it answers with no key before connecting it")
		}
		if c.PIM() {
			if key, err = model.AppPassword(key); err != nil {
				return p, err
			}
			// Sign in once before anything is saved: a wrong app
			// password is refused here, not by a task later.
			if err := s.e.probePIM(r.Context(), c, key); err != nil {
				return p, err
			}
			if err := set.Connect(me.Name, c, key); err != nil {
				return p, err
			}
			what := "connected " + c.Name + " (" + c.Base + ") for " + c.User + ", to read"
			if c.Send {
				what += " and, after a yes, to change things"
			}
			p = AccountsPage{Tested: c.Name + " signed in and is connected", TestOK: true}
			return p, s.e.noteChange(me.Name, "%s", what)
		}
		if err := model.CheckKey(key); err != nil && !c.Open && (key != "" || c.Speaks == "") {
			return p, err
		}
		if c.Speaks != "" {
			tools, left, err := s.e.lookAt(r.Context(), c, key)
			if errors.Is(err, hand.ErrWho) {
				p.Go, err = s.askSignIn(r, me.Name, c, false)
			}
			if err != nil || p.Go != nil {
				return p, err
			}
			c.Tools = tools
			if err := set.Connect(me.Name, c, key); err != nil {
				return p, err
			}
			p = AccountsPage{Tested: fmt.Sprintf("%s offers %s. Say below what your tasks may use", c.Name, count(len(tools), "tool")) + leftOut(left), TestOK: true}
			return p, s.e.noteChange(me.Name, "connected %s (%s), a connector with %s, none switched on", c.Name, c.Base, count(len(tools), "tool"))
		}
		if c.Open {
			if status, err = s.e.proveOpen(r.Context(), me.Name, c, test); err != nil {
				return p, err
			}
		} else if test != "" {
			if status, err = s.e.tryAccount(r.Context(), me.Name, c, key, test); err != nil {
				return p, err
			}
		}
		if err := set.Connect(me.Name, c, key); err != nil {
			return p, err
		}
		what := "connected " + c.Name + " (" + c.Base + "), to read"
		if c.Open {
			what += fmt.Sprintf(" without a key; a read of %s answered %d with no key, and it only reads", test, status)
		} else if test != "" {
			what += fmt.Sprintf("; a read of %s answered %d with the key", test, status)
		}
		if c.Send {
			what += " and, after a yes, to change things"
		}
		if test != "" {
			p = AccountsPage{Tested: fmt.Sprintf("Probe: GET %s%s answered %d. %s is connected.", c.Base, test, status, c.Name), TestOK: true}
		}
		return p, s.e.noteChange(me.Name, "%s", what)
	}
}

func (s *web) answerRest(answer func(string, func(*http.Request, model.Person) (AccountsPage, error))) {
	set := s.e.cfg.Settings
	find := func(r *http.Request, me model.Person) (model.Connection, string, error) {
		c, key, _, ok := set.ConnectionKey(me.Name, r.PathValue("id"))
		if !ok {
			return c, "", errors.New("there is no such account")
		}
		return c, key, nil
	}
	answer("/accounts/{id}/test", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		c, key, err := find(r, me)
		if err != nil {
			return p, err
		}
		if c.PIM() {
			if err := s.e.probePIM(r.Context(), c, key); err != nil {
				p.Tested = err.Error()
			} else {
				p.Tested, p.TestOK = c.Name+" still signs in as "+c.User, true
			}
			return p, nil
		}
		k, ok := model.ConnectKindOf(c.Kind)
		if !ok {
			return p, errors.New("it is not known which page of " + c.Name + " shows whether a key works")
		}
		if status, err := s.e.tryAccount(r.Context(), me.Name, c, key, k.Test); err != nil {
			p.Tested = err.Error()
		} else {
			p.Tested, p.TestOK = fmt.Sprintf("%s takes the key (GET %s%s answered %d)", c.Name, c.Base, k.Test, status), true
		}
		return p, nil
	})
	answer("/accounts/{id}/signin", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		c, _, err := find(r, me)
		if err == nil && c.Speaks != model.SpeaksMCP {
			err = errors.New(c.Name + " takes a key, not a sign-in")
		}
		if err == nil {
			p.Go, err = s.askSignIn(r, me.Name, c, true)
		}
		return p, err
	})
	answer("/accounts/{id}/tools", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		return p, s.chooseTools(r, me, r.PathValue("id"))
	})
	s.answerMore(answer, find)
}

// chooseTools keeps what the person chose that tasks may use of a connector.
func (s *web) chooseTools(r *http.Request, me model.Person, id string) error {
	set := s.e.cfg.Settings
	{
		auto, asks := []string{}, 0
		var err error
		name := id
		err = set.ChooseTools(me.Name, id, func(c *model.Connection) error {
			auto, asks, name = nil, 0, c.Name
			for i := range c.Tools {
				o := &c.Tools[i]
				if o.Use = r.PostForm.Get("use:" + o.Name); o.Use == model.UseAuto {
					auto = append(auto, o.Name)
				} else if o.Use != "" {
					asks++
				}
			}
			c.Chosen = true
			return nil
		})
		if err != nil {
			return err
		}
		by := "none"
		if len(auto) > 0 {
			by = short(strings.Join(auto, ", "), 400)
		}
		return s.e.noteChange(me.Name, "chose what tasks may use of %s: without a yes %s, and %d after a yes", name, by, asks)
	}
}

func (s *web) answerMore(answer func(string, func(*http.Request, model.Person) (AccountsPage, error)), find func(*http.Request, model.Person) (model.Connection, string, error)) {
	set := s.e.cfg.Settings
	answer("/accounts/{id}/look", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		c, key, err := find(r, me)
		if err != nil {
			return p, err
		}
		var tools []model.Offered
		var left int
		for again := c.Signed; ; again = false {
			if c.Signed {
				if key = s.e.freshKey(r.Context(), me.Name, c, key); key == "" {
					return p, errors.New("the sign-in to " + c.Name + " has ended. Sign in again to go on")
				}
			}
			if tools, left, err = s.e.lookAt(r.Context(), c, key); err == nil {
				break
			}
			if !again || !hand.NotTaken(err.Error()) {
				return p, err
			}
			s.e.keyRefused(me.Name, c.ID, c.Base) // it ended before its time: once more with a new one
		}
		fresh := 0
		if err := set.ChooseTools(me.Name, c.ID, func(c *model.Connection) error {
			fresh = 0
			for i, o := range tools {
				if at := slices.IndexFunc(c.Tools, func(was model.Offered) bool { return sameTool(was.ServiceTool, o.ServiceTool) }); at >= 0 {
					tools[i].Use = c.Tools[at].Use
				} else {
					fresh++
				}
			}
			c.Tools = tools
			return nil
		}); err != nil {
			return p, err
		}
		p.TestOK, p.Tested = true, c.Name+" still offers the same"
		if fresh > 0 {
			p.Tested = fmt.Sprintf("%s offers %s, new or changed. They are off until you switch them on", c.Name, count(fresh, "tool"))
		}
		p.Tested += leftOut(left)
		return p, nil
	})
	answer("/accounts/{id}/send", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		c, _, err := find(r, me)
		if err != nil {
			return p, err
		}
		c.Send = r.PostForm.Get("send") != ""
		if err := set.Connect(me.Name, c, ""); err != nil {
			return p, err
		}
		what := "%s may only read now"
		if c.Send {
			what = "%s may be changed now, each time after a yes"
		}
		return p, s.e.noteChange(me.Name, what, c.Name)
	})
	answer("/plugins/{name}/on", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		name, version := r.PathValue("name"), r.PostForm.Get("version")
		if err := set.SetPluginEnabled(me.Name, name, version, true); err != nil {
			return p, err
		}
		return p, s.e.noteChange(me.Name, "switched plugin %s %s on", name, version)
	})
	answer("/plugins/{name}/off", func(r *http.Request, me model.Person) (p AccountsPage, err error) {
		name, version := r.PathValue("name"), r.PostForm.Get("version")
		if err := set.SetPluginEnabled(me.Name, name, version, false); err != nil {
			return p, err
		}
		return p, s.e.noteChange(me.Name, "switched plugin %s %s off; its tools refuse from now on", name, version)
	})
	s.post("/plugins/{name}/remove", func(r *http.Request) (string, error) {
		me, name := viewer(r).Name, r.PathValue("name")
		if err := set.RemovePlugin(me, name); err != nil {
			return "", err
		}
		return "/accounts", s.e.noteChange(me, "removed plugin %s, every version", name)
	})
	s.post("/accounts/{id}/remove", func(r *http.Request) (string, error) { // taking a key away never waits for a passkey
		me, id := viewer(r).Name, r.PathValue("id")
		_, key, _, _ := set.ConnectionKey(me, id)
		in, _ := s.e.signInOf(me, id)
		if err := set.Disconnect(me, id); err != nil {
			return "", err
		}
		if in != nil { // here it is gone already; whether the service answers is up to it
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 8*time.Second)
			defer cancel()
			in.End(ctx, key)
		}
		return "/accounts", s.e.noteChange(me, "removed the account %s and its key", id)
	})
}
