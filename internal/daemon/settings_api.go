package daemon

import (
	"cmp"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Settings on the local socket, for the command line. Each change is made as a
// person, with the values the browser's form would post, and goes through the
// same code as the form. Keys go in and never come out.

// SettingsChange is a change as somebody makes it.
type SettingsChange struct {
	As   string     `json:"as"`
	Form url.Values `json:"form"`
}

// ProviderView is a provider as the command line shows it.
type ProviderView struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Kind           string  `json:"kind"`
	Owner          string  `json:"owner"`
	Billing        string  `json:"billing"`
	State          string  `json:"state"`
	Detail         string  `json:"detail,omitempty"`
	URL            string  `json:"url,omitempty"`
	Off            bool    `json:"off,omitempty"`
	Shared         bool    `json:"shared,omitempty"`
	SharedDailyUSD float64 `json:"shared_daily_usd,omitempty"`
	Slots          int     `json:"slots"`
	TimeoutS       int     `json:"timeout_s,omitempty"`
	HasKey         bool    `json:"has_key"`
}

// RulesView is what holds for tasks, with what is not set shown as its default.
type RulesView struct {
	Depth       int     `json:"depth"`
	Helpers     int     `json:"helpers"`
	Tokens      int     `json:"tokens"`
	Minutes     int     `json:"minutes"`
	USD         float64 `json:"usd"`
	HelperWaitM int     `json:"helper_wait_minutes"`
	WaitH       int     `json:"wait_hours"`
	SmallSteps  int     `json:"small_steps"`
	SmallTokens int     `json:"small_tokens"`
	AskWork     bool    `json:"ask_work"`
	AskWeb      bool    `json:"ask_web"`
	AskMadeUp   bool    `json:"ask_made_up_address"`
}

// SettingsView is what one person has set up.
type SettingsView struct {
	Person         string                 `json:"person"`
	Owner          bool                   `json:"owner"`
	Providers      []ProviderView         `json:"providers"`
	Chains         map[string]model.Chain `json:"chains"`
	DailyUSD       *float64               `json:"daily_usd"` // none: nothing that charges by use runs
	SpentUSD       float64                `json:"spent_today_usd"`
	SpentEstimated bool                   `json:"spent_today_estimated,omitempty"` // some of SpentUSD was estimated
	Rules          RulesView              `json:"rules"`
	OwnRules       bool                   `json:"own_rules"`
	Common         RulesView              `json:"common_rules"`
	SkillsDir      string                 `json:"skills_dir,omitempty"` // for an owner
}

func rulesView(r model.Rules) RulesView {
	b := r.TaskBudget
	return RulesView{Depth: r.Limits.Depth(), Helpers: r.Limits.Children(), Tokens: cmp.Or(b.MaxTokens, core.DefaultTokens),
		Minutes: cmp.Or(b.MaxWallSeconds, core.DefaultWallS) / 60, USD: cmp.Or(b.MaxCostUSD, core.DefaultCostUSD),
		HelperWaitM: cmp.Or(r.ApprovalWaitS, model.DefaultWaitS) / 60, WaitH: cmp.Or(r.BoardApprovalWaitS, model.DefaultBoardWaitS) / 3600,
		SmallSteps: cmp.Or(r.HandOver.Steps, model.DefaultSmallSteps), SmallTokens: cmp.Or(r.HandOver.Tokens, model.DefaultSmallTokens),
		AskWork: slices.Contains(r.Ask(), core.ClassWork), AskWeb: slices.Contains(r.Ask(), core.ClassExternalRead), AskMadeUp: slices.Contains(r.Ask(), core.AskMadeUp)}
}

// someone is the person a change on the socket is made as.
func (e *Engine) someone(name string) (model.Person, error) {
	cfg := e.cfg.Settings.Config()
	if len(cfg.People) == 0 {
		return model.Person{}, fmt.Errorf("nobody is set up here yet; open the web page and finish setup first")
	}
	p, ok := cfg.Person(name)
	if !ok {
		return p, fmt.Errorf("there is nobody called %q here", name)
	}
	return p, nil
}

func (e *Engine) settingsOf(me model.Person) (SettingsView, error) {
	cfg := e.cfg.Settings.Config()
	v := SettingsView{Person: me.Name, Owner: me.Owner, Providers: []ProviderView{}, Chains: map[string]model.Chain{}}
	status := map[string]model.Status{}
	for _, s := range e.model.Statuses() {
		status[s.ID] = s
	}
	for _, p := range cfg.Providers {
		if !p.MayUse(me.Name) {
			continue
		}
		st := status[p.ID]
		x := ProviderView{ID: p.ID, Name: p.Name, Kind: p.Kind, Owner: p.Owner, Billing: p.Bills(), State: st.State, Detail: st.Detail,
			Off: p.Off, Shared: p.Shared, SharedDailyUSD: p.SharedDailyUSD, Slots: p.Slots, TimeoutS: p.TimeoutS}
		if p.Owner == me.Name {
			x.URL, x.HasKey = p.URL, e.cfg.Settings.HasKey(p.ID)
		}
		v.Providers = append(v.Providers, x)
	}
	for tier, ch := range cfg.Chains[me.Name] {
		v.Chains[tier] = ch
	}
	if usd, ok := cfg.DailyUSD[me.Name]; ok {
		v.DailyUSD = &usd
	}
	var err error
	v.SpentUSD, err = e.store.Spent(me.Name, "", "")
	if err == nil {
		v.SpentEstimated, err = e.store.SpentEstimated(me.Name)
	}
	v.Rules, v.Common = rulesView(cfg.RulesFor(me.Name)), rulesView(cfg.RulesFor(""))
	v.OwnRules = me.Rules != nil
	if me.Owner {
		v.SkillsDir = cfg.SkillsDir
	}
	return v, err
}

// problemsError puts the problems of a form in one sentence each, by field.
func problemsError(problems map[string]string) error {
	var out []string
	for f, p := range problems {
		out = append(out, strings.ReplaceAll(f, "_", " ")+": "+p)
	}
	sort.Strings(out)
	return fmt.Errorf("%s", strings.Join(out, " "))
}

// ProviderAdded is what adding a provider did, and what its test found.
type ProviderAdded struct {
	ID   string      `json:"id"`
	Test *TestResult `json:"test"`
}

func (e *Engine) settingsAPI(mux *http.ServeMux) {
	as := func(do func(r *http.Request, me model.Person, f url.Values) (any, error)) http.HandlerFunc {
		return act(func(r *http.Request, c SettingsChange) (any, error) {
			me, err := e.someone(c.As)
			if err != nil {
				return nil, err
			}
			return do(r, me, c.Form)
		})
	}
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		me, err := e.someone(r.URL.Query().Get("as"))
		if err != nil {
			refuse(w, 409, err.Error())
			return
		}
		v, err := e.settingsOf(me)
		if err != nil {
			refuse(w, 500, err.Error())
			return
		}
		reply(w, 200, v)
	})
	mux.HandleFunc("POST /settings/providers", as(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		p, problems, err := e.saveProvider(me, model.Provider{Kind: f.Get("kind"), Owner: me.Name}, f)
		if err == nil && len(problems) > 0 {
			err = problemsError(problems)
		}
		if err != nil {
			return nil, err
		}
		return ProviderAdded{ID: p.ID, Test: e.testProvider(r.Context(), p.ID)}, nil
	}))
	mux.HandleFunc("POST /settings/providers/{id}", as(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		p, err := e.editProvider(me, r.PathValue("id"), f)
		if err != nil {
			return nil, err
		}
		return map[string]any{"done": true, "id": p.ID, "name": p.Name, "billing": p.Bills()}, nil
	}))
	mux.HandleFunc("POST /settings/providers/{id}/remove", as(func(r *http.Request, me model.Person, _ url.Values) (any, error) {
		return nil, e.removeProvider(me, r.PathValue("id"))
	}))
	mux.HandleFunc("POST /settings/chains/{tier}", as(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		_, err := e.saveChain(me, r.PathValue("tier"), f)
		return nil, err
	}))
	mux.HandleFunc("POST /settings/budget", as(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		return nil, e.setBudget(me, f.Get("daily_usd"))
	}))
	mux.HandleFunc("POST /settings/rules", as(func(r *http.Request, me model.Person, f url.Values) (any, error) {
		_, err := e.saveRules(r.Context(), me, f)
		return nil, err
	}))
}
