package daemon

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"zmora/internal/core"
	"zmora/internal/model"
)

// change saves settings and puts who changed what in the log.
func (s *web) change(r *http.Request, keys map[string]string, do func(*model.Config) error, what string, args ...any) error {
	return s.e.saveSettings(viewer(r).Name, keys, do, what, args...)
}

// slug makes a name usable as an id.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteByte('-')
		}
	}
	return strings.Trim(b.String()[:min(b.Len(), 32)], "-")
}

func newToken() string {
	b := make([]byte, 20)
	rand.Read(b)
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

// NewToken replaces how somebody signs in.
func (e *Engine) NewToken(by, name string) (string, error) {
	if err := e.closedOnly(); err != nil {
		return "", err
	}
	token := newToken()
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		for i := range c.People {
			if c.People[i].Name == name {
				c.People[i].TokenHash = tokenHash(token)
				return nil
			}
		}
		return fmt.Errorf("there is nobody called %s", name)
	}, nil)
	if err != nil {
		return "", err
	}
	return token, e.noteChange(by, "gave %s a new sign-in token", name)
}

// back is where a form returns to: the first run goes on with its next step.
func (s *web) back(r *http.Request, to string) string {
	me := viewer(r).Name
	if r.PostForm.Get("from") == "setup" || !s.ready(s.e.cfg.Settings.Config(), me) {
		return "/setup"
	}
	return to
}

// check tests a provider with a request that costs nothing.
func (s *web) check(ctx context.Context, id string) *TestResult { return s.e.testProvider(ctx, id) }

// mine finds a provider this person may change.
func (s *web) mine(r *http.Request) (model.Provider, error) {
	return s.e.ownProvider(viewer(r), r.PathValue("id"))
}

func (s *web) providerPage(r *http.Request, k model.Kind, p model.Provider) ProviderPage {
	pg := ProviderPage{Shell: s.shell(s.scope(r), cmp.Or(p.Name, "Add a provider")), Kind: kindOf(k), Fields: s.providerFields(k, p)}
	if p.ID != "" {
		pg.Item = s.item(s.e.cfg.Settings.Config(), p, viewer(r), s.speeds())
		if p.Kind == claudeCode && pg.Item.Mine {
			// Signing in again lives on the provider it renews, not
			// only behind "add a provider": the expiry notice lands
			// here, and the card is the whole fix (link, code, done).
			// It moves this provider to a folder of its own and keeps
			// its id and chains; the old folder is left as it was.
			pg.SignIn = &SubSignIn{Again: true, Shared: p.SharedSignIn()}
			if !s.canSignIn() {
				pg.SignIn.Missing = "Claude Code is not installed on this machine. Run the installer again to add it."
			}
		}
	}
	return pg
}

func (s *web) settingsRoutes() {
	set := s.e.cfg.Settings
	s.get("/providers", func(r *http.Request, sc scope) any { return s.providers(r.Context(), sc) })
	s.rulesRoutes()
	s.hostRoutes()
	s.get("/people", func(r *http.Request, sc scope) any { return s.people(sc) })
	s.get("/setup", func(r *http.Request, sc scope) any { return s.setup(r.Context(), sc, r.URL.Query().Get("step")) })
	s.quickRoute()
	s.modelRoutes()
	s.post("/setup/skip", func(r *http.Request) (string, error) {
		me := viewer(r).Name
		return "/", s.change(r, nil, func(c *model.Config) error { c.SetUp[me] = true; return nil }, "left the first-run page")
	})

	s.mux.HandleFunc("GET /providers/new", func(w http.ResponseWriter, r *http.Request) {
		k, ok := model.KindOf(r.URL.Query().Get("kind"))
		if !ok || (k.Local && !viewer(r).Owner) {
			http.Redirect(w, r, "/providers", http.StatusSeeOther)
			return
		}
		pg := s.providerPage(r, k, model.Provider{})
		if k.ID == claudeCode {
			pg.SignIn = &SubSignIn{From: r.URL.Query().Get("from")}
			if !s.canSignIn() {
				pg.SignIn.Missing = "Claude Code is not installed on this machine. Run the installer again to add it."
			}
		}
		put(w, 200, pg)
	})
	// A subscription sign-in: the link to open, then the code it shows.
	subPage := func(w http.ResponseWriter, r *http.Request, code int, si SubSignIn) {
		k, _ := model.KindOf(claudeCode)
		pg := s.providerPage(r, k, model.Provider{})
		pg.SignIn = &si
		put(w, code, pg)
	}
	s.mux.HandleFunc("POST /providers/signin", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		from := r.PostForm.Get("from")
		id, link, err := s.beginSignIn(viewer(r).Name)
		if err != nil {
			subPage(w, r, 409, SubSignIn{Error: sentence(err.Error()), From: from})
			return
		}
		subPage(w, r, 200, SubSignIn{ID: id, URL: link, From: from})
	})
	s.mux.HandleFunc("POST /providers/signin/{id}/code", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		from := r.PostForm.Get("from")
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
		defer cancel()
		p, err := s.endSignIn(ctx, viewer(r).Name, r.PathValue("id"), r.PostForm.Get("code"))
		if err != nil {
			subPage(w, r, 409, SubSignIn{Error: sentence(err.Error()) + " Start again.", From: from})
			return
		}
		res := s.check(ctx, p.ID)
		k, _ := model.KindOf(p.Kind)
		p, _ = set.Config().Provider(p.ID)
		pg := s.providerPage(r, k, p)
		pg.Test = res
		put(w, 200, pg)
	})
	s.mux.HandleFunc("GET /providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.mine(r)
		if err != nil {
			s.message(w, r, 404, "Not found", err.Error())
			return
		}
		k, _ := model.KindOf(p.Kind)
		put(w, 200, s.providerPage(r, k, p))
	})
	s.mux.HandleFunc("POST /providers", func(w http.ResponseWriter, r *http.Request) {
		if form(w, r) {
			s.saveProvider(w, r, model.Provider{Kind: r.PostForm.Get("kind"), Owner: viewer(r).Name})
		}
	})
	s.mux.HandleFunc("POST /providers/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.mine(r)
		if err != nil {
			s.message(w, r, 404, "Not found", err.Error())
		} else if form(w, r) {
			s.saveProvider(w, r, p)
		}
	})
	s.mux.HandleFunc("POST /providers/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		p, err := s.mine(r)
		if err != nil {
			s.message(w, r, 404, "Not found", err.Error())
			return
		}
		res := s.check(r.Context(), p.ID)
		k, _ := model.KindOf(p.Kind)
		p, _ = set.Config().Provider(p.ID)
		pg := s.providerPage(r, k, p)
		pg.Test = res
		put(w, 200, pg)
	})
	s.post("/providers/adopt", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		for _, f := range s.finds(r.Context(), set.Config()) {
			if f.ID != r.PostForm.Get("id") {
				continue
			}
			p := model.Provider{Name: "Claude, " + f.Account, Kind: f.Kind, Owner: viewer(r).Name, LoginDir: f.ID, Account: f.Account, Slots: core.DefaultExecutionConcurrency}
			if len(p.Name) > 60 {
				p.Name = "Claude subscription"
			}
			if err := s.add(r, &p, nil); err != nil {
				return "", err
			}
			s.check(r.Context(), p.ID)
			return s.back(r, "/providers"), nil
		}
		return "", errors.New("this sign-in is not there any more, or is in use already")
	})
	edit := func(path string, do func(r *http.Request, p *model.Provider) (string, error)) {
		s.post("/providers/{id}/"+path, func(r *http.Request) (string, error) {
			old, err := s.mine(r)
			if err != nil {
				return "", err
			}
			what := ""
			err = set.Update(func(c *model.Config) error {
				i := slices.IndexFunc(c.Providers, func(p model.Provider) bool { return p.ID == old.ID })
				if i < 0 {
					return errors.New("this provider was just removed")
				}
				var err error
				what, err = do(r, &c.Providers[i])
				if !c.Providers[i].Shared {
					dropSteps(c, old.ID, func(person string) bool { return person != old.Owner })
				}
				return err
			}, nil)
			if err == nil {
				err = s.e.noteChange(viewer(r).Name, "%s %s", what, old.Name)
			}
			return "/providers/" + old.ID, err
		})
	}
	edit("enabled", func(r *http.Request, p *model.Provider) (string, error) {
		if p.Off = r.PostForm.Get("enabled") != "true"; p.Off {
			return "turned off", nil
		}
		return "turned on", nil
	})
	edit("shared", func(r *http.Request, p *model.Provider) (string, error) {
		if p.Shared = r.PostForm.Get("shared") == "true"; p.Shared {
			return "shared", nil
		}
		return "stopped sharing", nil
	})
	s.post("/providers/{id}/remove", func(r *http.Request) (string, error) {
		return "/providers", s.e.removeProvider(viewer(r), r.PathValue("id"))
	})

	s.mux.HandleFunc("POST /chains/{tier}", s.saveChain)
	s.tryRoutes()
	s.post("/budget", func(r *http.Request) (string, error) {
		err := s.e.setBudget(viewer(r), r.PostForm.Get("daily_usd"))
		return s.back(r, "/providers"), err
	})

	s.mux.HandleFunc("POST /people", s.addPerson)
	// A new token also ends every session of the old one.
	s.mux.HandleFunc("POST /people/{name}/token", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("name")
		if err := owner(r); err != nil && name != viewer(r).Name {
			s.message(w, r, 403, "Not done", err.Error())
			return
		}
		token, err := s.e.NewToken(viewer(r).Name, name)
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		if p, ok := set.Config().Person(name); ok && name == viewer(r).Name {
			s.signIn(w, r, p)
		}
		pg := s.people(s.scope(r))
		pg.NewName, pg.NewToken = name, token
		put(w, 200, pg)
	})
	s.mux.HandleFunc("POST /keys", s.addKey)
	s.agentPages()
	s.workPages()
	s.accountRoutes()
	s.cardRoutes()
	s.projectRoutes()
	s.post("/keys/{id}/remove", func(r *http.Request) (string, error) {
		me := viewer(r)
		gone, err := s.keys.remove(func(k APIKey) bool { return k.ID == r.PathValue("id") && k.Agent == nil && keyOwner(me, k) })
		if err == nil && len(gone) == 0 {
			err = errors.New("there is no such key")
		}
		if err != nil {
			return "", err
		}
		return "/people#keys", s.e.noteChange(me.Name, "removed the key %s of %s", gone[0].Name, gone[0].Person)
	})
	s.post("/record", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		days, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("days")))
		if err != nil || days < model.MinKeepDays {
			return "", fmt.Errorf("give a number of days, at least %d", model.MinKeepDays)
		}
		return "/health", s.change(r, nil, func(c *model.Config) error { c.KeepDays = days; return nil }, "keeps steps for %d days", days)
	})
	s.post("/backups", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		keep, err := strconv.Atoi(strings.TrimSpace(r.PostForm.Get("keep")))
		if err != nil || keep < 0 {
			return "", errors.New("give a number of backups to keep; 0 makes none")
		}
		if keep == 0 {
			keep = -1
		}
		dir := strings.TrimSpace(r.PostForm.Get("dir"))
		if dir == BackupsDir(s.e.cfg.DataDir) {
			dir = ""
		}
		if keep > 0 && (dir == "" || filepath.IsAbs(dir)) {
			if err := s.e.outOfReach(r.Context(), cmp.Or(dir, BackupsDir(s.e.cfg.DataDir))); err != nil {
				return "", err
			}
		}
		return "/health", s.change(r, nil, func(c *model.Config) error { c.BackupKeep, c.BackupDir = keep, dir; return nil }, "keeps %d backups", max(0, keep))
	})
	s.post("/backups/now", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		_, err := s.e.BackUp("")
		return "/health", err
	})
	s.sured("/people/{name}/remove", "/people", func(r *http.Request) (string, error) {
		name := r.PathValue("name")
		if err := owner(r); err != nil {
			return "", err
		}
		if name == viewer(r).Name {
			return "", errors.New("you cannot remove yourself")
		}
		if _, ok := set.Config().Person(name); !ok {
			return "", errors.New("there is nobody by that name")
		}
		if err := s.e.access.update(func(a *accounts) error { a.forget(name, time.Now()); return nil }); err != nil {
			return "", err
		}
		// First, so that somebody added later by the same name does not get them.
		if _, err := s.keys.remove(func(k APIKey) bool { return k.Person == name }); err != nil {
			return "", err
		}
		err := s.change(r, nil, func(c *model.Config) error {
			for _, p := range c.Providers {
				if p.Owner == name {
					dropSteps(c, p.ID, nil)
				}
			}
			c.Providers = slices.DeleteFunc(c.Providers, func(p model.Provider) bool { return p.Owner == name })
			c.People = slices.DeleteFunc(c.People, func(p model.Person) bool { return p.Name == name })
			delete(c.Chains, name)
			delete(c.DailyUSD, name)
			delete(c.SetUp, name)
			return nil
		}, "removed the person %s", name)
		if err != nil {
			return "", err
		}
		for _, x := range s.e.Schedules(name) {
			if err := s.e.RemoveSchedule(name, x.ID); err != nil {
				return "", err
			}
		}
		for _, t := range s.e.Tasks() {
			if t.Profile == name && !t.Terminal() && t.Spec.ParentID == "" {
				if err := s.e.Kill(t.ID, core.Killed{By: viewer(r).Name, Reason: "this person was removed"}); err != nil {
					return "", err
				}
			}
		}
		return "/people", nil
	})
}

// dropSteps takes a provider out of the chains of those people, or of everyone.
func dropSteps(c *model.Config, id string, whose func(person string) bool) {
	for person, chains := range c.Chains {
		if whose != nil && !whose(person) {
			continue
		}
		for tier, ch := range chains {
			ch.Steps = slices.DeleteFunc(ch.Steps, func(x model.Step) bool { return x.Provider == id })
			chains[tier] = ch
		}
	}
}

// add gives p an id of its own and saves it.
func (s *web) add(r *http.Request, p *model.Provider, keys map[string]string) error {
	return s.e.addProvider(viewer(r).Name, p, keys)
}

func (s *web) saveProvider(w http.ResponseWriter, r *http.Request, p model.Provider) {
	adding := p.ID == ""
	p, problems, err := s.e.saveProvider(viewer(r), p, r.PostForm)
	if errors.Is(err, errKind) {
		s.message(w, r, 409, "Not done", err.Error())
		return
	}
	k, _ := model.KindOf(p.Kind)
	if err != nil || len(problems) > 0 {
		if adding {
			p.ID = ""
		}
		pg := s.providerPage(r, k, p)
		for i, f := range pg.Fields {
			pg.Fields[i].Problem = problems[f.Name]
			if v := r.PostForm["field:"+f.Name]; len(v) > 0 && f.Type != "secret" {
				pg.Fields[i].Value = v[0]
			}
		}
		if err != nil {
			pg.Error = err.Error()
		}
		put(w, 409, pg)
		return
	}
	res := s.check(r.Context(), p.ID)
	if !res.OK || !adding {
		p, _ = s.e.cfg.Settings.Config().Provider(p.ID)
		pg := s.providerPage(r, k, p)
		pg.Test = res
		put(w, 200, pg)
		return
	}
	http.Redirect(w, r, s.back(r, "/providers"), http.StatusSeeOther)
}

// saveChain saves a tier's order. With "op" it only shows the changed form, for
// browsers without scripts.
func (s *web) saveChain(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	me, tier, f := viewer(r), core.NormalizeTier(r.PathValue("tier")), r.PostForm
	if _, ok := work(tier); !ok {
		s.message(w, r, 404, "Not found", "There is no such tier.")
		return
	}
	steps := postedSteps(f)
	field := func(name string) string { return strings.TrimSpace(f.Get(name)) }
	how := cmp.Or(f.Get("on_fallback"), model.Tell)
	op, arg, _ := strings.Cut(f.Get("op"), ":")
	n, _ := strconv.Atoi(arg)
	in := func(i int) bool { return i >= 0 && i < len(steps) }
	wrong := ""
	switch {
	case op == "add":
		steps = append(steps, ChainStep{})
	case op == "remove" && in(n):
		steps = slices.Delete(steps, n, n+1)
	case op == "up" && in(n) && in(n-1):
		steps[n], steps[n-1] = steps[n-1], steps[n]
	case op == "down" && in(n) && in(n+1):
		steps[n], steps[n+1] = steps[n+1], steps[n]
	case op == "":
		var err error
		if steps, err = s.e.saveChain(me, tier, f); err == nil {
			to := "/providers#chain-" + tier
			if f.Get("from") == "setup" {
				to = "/setup?step=models"
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
		if _, onlySteps := err.(badSteps); !onlySteps {
			wrong = err.Error()
		}
	}
	// Shown again as it was posted, nothing saved.
	cfg := s.e.cfg.Settings.Config()
	items := s.items(cfg, me)
	for i := range steps {
		steps[i] = describe(steps[i], items, tier)
	}
	again := func(cs []Chain) []Chain {
		for i := range cs {
			if cs[i].Tier == tier {
				cs[i].Steps, cs[i].OnFallback, cs[i].Using, cs[i].Editing, cs[i].Problem, cs[i].DailyUSD = steps, how, -1, true, wrong, field("daily_usd")
				if x := cs[i].Role; x != nil {
					x.HistoryKB, x.On = field("history_kb"), field("switch") != model.Off
					if x.Judge {
						x.Switch = field("switch")
						if x.Switch == "default" {
							x.Switch = ""
						}
					}
					if len(steps) > 0 {
						x.Follows = ""
					}
				}
			}
		}
		return cs
	}
	code := 200
	if op == "" {
		code = 409
	}
	if f.Get("from") == "setup" {
		p := s.setup(r.Context(), s.scope(r), "models")
		p.Chains = again(p.Chains)
		put(w, code, p)
		return
	}
	p := s.providers(r.Context(), s.scope(r))
	p.Chains = again(p.Chains)
	put(w, code, p)
}

// parseChain reads what a form says about a chain besides its steps.
func parseChain(field func(string) string, role model.Role) (ch model.Chain, err error) {
	if v := field("daily_usd"); v != "" {
		if ch.DailyUSD, err = strconv.ParseFloat(v, 64); err != nil || !(ch.DailyUSD > 0) || ch.DailyUSD > 100000 {
			return ch, errors.New("the daily limit is an amount in dollars, such as 0.50. Leave it empty for none")
		}
	}
	if role.ID == "" {
		return ch, nil
	}
	// Only a choice that differs from how it comes is written down.
	// The judge has three states — default (local/light only), on
	// (every tier), off — so both explicit choices are written down.
	switch on := field("switch"); {
	case role.ID == core.RoleJudge && (on == model.On || on == model.Off):
		ch.Switch = on
	case on == model.On && role.Extra:
		ch.Switch = model.On
	case on == model.Off && !role.Extra:
		ch.Switch = model.Off
	}
	if v := field("history_kb"); v != "" && role.ID == core.RoleSummary {
		if ch.HistoryKB, err = strconv.Atoi(v); err != nil || ch.HistoryKB < model.MinHistoryKB || ch.HistoryKB > model.MaxHistoryKB {
			return ch, fmt.Errorf("the length of a history is %d to %d thousand characters", model.MinHistoryKB, model.MaxHistoryKB)
		}
	}
	return ch, nil
}

// tryRoutes: trying out a model for a kind of work, and using it anyway.
func (s *web) tryRoutes() {
	step := func(path string, do func(person, tier string, i int) error) {
		s.post("/chains/{tier}/"+path, func(r *http.Request) (string, error) {
			tier := core.NormalizeTier(r.PathValue("tier"))
			if _, ok := model.RoleOf(tier); !ok && !slices.Contains(model.Tiers, tier) {
				return "", errNoTier
			}
			i, err := strconv.Atoi(r.PostForm.Get("step"))
			if err == nil {
				err = do(viewer(r).Name, tier, i)
			}
			to := "/providers#chain-" + tier
			if r.PostForm.Get("from") == "setup" {
				to = "/setup?step=models#chain-" + tier
			}
			return to, err
		})
	}
	step("try", s.e.Try)
	step("accept", s.e.Accept)
}

func postedSteps(f url.Values) (out []ChainStep) {
	for i := range min(len(f["provider"]), 20) {
		at := func(name string) string {
			if v := f[name]; i < len(v) {
				return strings.TrimSpace(v[i])
			}
			return ""
		}
		out = append(out, ChainStep{Provider: at("provider"), Model: cmp.Or(at("typed"), at("model")), DisplayName: at("display_name"), MaxTokens: at("max_tokens"), Temperature: at("temperature"), Effort: at("effort"), Context: at("context"), PriceIn: at("price_in"), PriceOut: at("price_out")})
	}
	return out
}

func parseStep(x ChainStep) (st model.Step, problem string) {
	st.Provider, st.Model, st.DisplayName = x.Provider, x.Model, strings.TrimSpace(x.DisplayName)
	if len(st.DisplayName) > 80 {
		return st, "A display name is at most 80 characters."
	}
	if st.Provider == "" || st.Model == "" {
		return st, "Choose a provider and a model, or remove this step."
	}
	if x.MaxTokens != "" {
		n, err := strconv.Atoi(x.MaxTokens)
		if err != nil || n < model.MinTokens {
			return st, fmt.Sprintf("The longest answer is a whole number of tokens, at least %d. Thinking counts too.", model.MinTokens)
		}
		st.MaxTokens = n
	}
	if x.Context != "" {
		n, err := strconv.Atoi(x.Context)
		if err != nil || n < 8000 {
			return st, "What it can take in is a whole number of tokens, at least 8000."
		}
		st.Context = n
	}
	if st.Effort = x.Effort; x.Effort != "" && !slices.Contains(model.Efforts, x.Effort) {
		return st, "Choose how hard it thinks from the list."
	}
	for _, v := range []struct {
		text, name string
		to         **float64
	}{{x.Temperature, "The temperature", &st.Temperature}, {x.PriceIn, "The price", &st.PriceIn}, {x.PriceOut, "The price", &st.PriceOut}} {
		if v.text == "" {
			continue
		}
		n, err := strconv.ParseFloat(v.text, 64)
		if err != nil || !(n >= 0) {
			return st, v.name + " has to be a number, such as 0.5."
		}
		*v.to = &n
	}
	return st, ""
}

// addKey makes a key for the person signed in and shows it, this once.
func (s *web) addKey(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	me := viewer(r).Name
	if me == "" {
		s.message(w, r, 409, "Not done", "Finish setting up first.")
		return
	}
	if s.sure(r) != nil { // a key is a way in as well
		http.Redirect(w, r, sureBack(r, "/people#keys"), http.StatusSeeOther)
		return
	}
	key, x, err := s.keys.add(me, r.PostForm.Get("name"))
	if err != nil {
		pg := s.people(s.scope(r))
		pg.KeyProblem = err.Error()
		put(w, 409, pg)
		return
	}
	err = s.e.noteChange(me, "made a key for programs called %s", x.Name)
	pg := s.people(s.scope(r))
	pg.NewKeyName, pg.NewKey = x.Name, key
	if err != nil {
		pg.Error = err.Error()
	}
	put(w, 200, pg)
}

func (s *web) addPerson(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	set := s.e.cfg.Settings
	name, first := slug(r.PostForm.Get("name")), viewer(r).Name == ""
	if name == "" {
		s.message(w, r, 409, "Not done", "A name needs letters a to z or digits.")
		return
	}
	// The first person signs in with the token that opened setup.
	p := model.Person{Name: name, Owner: first || r.PostForm.Get("owner") == "true"}
	token := s.token
	if !first {
		if err := owner(r); err != nil {
			s.message(w, r, 403, "Not done", err.Error())
			return
		}
		if s.site().Address != "" {
			s.message(w, r, 409, "Not done", "People come in with an invite here. Make one under Sign-in and invites.")
			return
		}
		token = newToken()
	}
	p.TokenHash = tokenHash(token)
	err := set.Update(func(c *model.Config) error {
		if first && len(c.People) > 0 {
			return errors.New("somebody was faster and is the owner now")
		}
		if _, ok := c.Person(name); ok {
			return fmt.Errorf("there is a %s already", name)
		}
		c.People = append(c.People, p)
		return nil
	}, nil)
	if err == nil {
		err = s.e.noteChange(cmp.Or(viewer(r).Name, name), "added the person %s", name)
	}
	if err != nil {
		s.message(w, r, 409, "Not done", err.Error())
		return
	}
	if first {
		s.signIn(w, r, p)
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	pg := s.people(s.scope(r))
	pg.NewName, pg.NewToken = name, token
	put(w, 200, pg)
}
