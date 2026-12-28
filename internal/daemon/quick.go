package daemon

import (
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/model"
)

const quickSep = "|" // between a provider and a model; an ID never has one

// quickPicks are the questions of the first run: which model for most work, and if
// there are more, for hard and for small work and to fall back to. They are answered
// already where the kind of provider says which of its models is meant for what.
func quickPicks(items []ProviderItem) []QuickPick {
	var groups []QuickGroup
	var all []string
	pick := map[string]string{}
	for _, it := range items {
		if !it.Enabled || len(it.Models) == 0 {
			continue
		}
		g := QuickGroup{Name: it.Name, Billing: it.Billing}
		for _, m := range it.Models {
			if m.Use != "" {
				continue
			}
			g.Models = append(g.Models, QuickModel{it.ID + quickSep + m.ID, m.Name})
			all = append(all, it.ID+quickSep+m.ID)
		}
		groups = append(groups, g)
		if k, _ := model.KindOf(it.Kind); len(k.Models) > 2 && pick["most"] == "" {
			pick["most"], pick["hard"], pick["small"] = it.ID+quickSep+k.Models[0], it.ID+quickSep+k.Models[1], it.ID+quickSep+k.Models[2]
		} else if other := pick["most"]; other != "" && pick["then"] == "" && len(k.Models) > 0 {
			pick["then"] = it.ID + quickSep + k.Models[0] // a second sign-in of the same kind
		}
	}
	if len(all) == 0 {
		return nil
	}
	if pick["most"] == "" {
		pick["most"] = all[0]
	}
	out := []QuickPick{{Name: "most", Label: "For most work", Help: "Questions, writing, files, looking things up.", Needed: true}}
	if len(all) > 1 {
		out = append(out, QuickPick{Name: "hard", Label: "For hard problems", None: "The same one", Help: "Used when you ask it to think harder, or when the first did not manage."},
			QuickPick{Name: "small", Label: "For small jobs", None: "The same one", Help: "Fast and cheap: naming things, sorting, remembering."},
			QuickPick{Name: "then", Label: "If the first cannot be used", None: "Wait until it can", Help: "It tells you when it changes over."})
	}
	for i := range out {
		out[i].Pick, out[i].Groups = pick[out[i].Name], groups
	}
	return out
}

// quickModels saves the answers as the models of each kind of work. It says whether a
// price is still missing for one of them.
func (e *Engine) quickModels(me model.Person, f url.Values) (unpriced bool, err error) {
	get := func(name string) (string, string) {
		p, m, _ := strings.Cut(strings.TrimSpace(f.Get(name)), quickSep)
		return p, m
	}
	if p, m := get("most"); p == "" || m == "" {
		return false, errors.New("choose a model for most work")
	}
	cfg := e.cfg.Settings.Config()
	local := func(id string) bool {
		p, _ := cfg.Provider(id)
		k, _ := model.KindOf(p.Kind)
		return k.Local
	}
	chain := func(names ...string) url.Values {
		v := url.Values{}
		var had []string
		for _, n := range names {
			p, m := get(n)
			if p == "" || m == "" || slices.Contains(had, p+quickSep+m) {
				continue
			}
			had = append(had, p+quickSep+m)
			v.Add("provider", p)
			v.Add("model", m)
			if x, ok := cfg.Provider(p); ok && x.Bills() == model.Metered {
				unpriced = unpriced || !e.priced(p, m)
			}
		}
		return v
	}
	set := []struct {
		tier string
		v    url.Values
	}{{core.TierWorker, chain("most", "then")}, {core.TierOrchestrator, chain("most", "then")}}
	if f.Get("hard") != "" {
		set = append(set, struct {
			tier string
			v    url.Values
		}{core.TierDeep, chain("hard", "most", "then")})
	}
	if p, _ := get("small"); p != "" {
		tier := core.TierLight
		if local(p) {
			tier = core.TierLocal // what it writes is checked more strictly there
		}
		set = append(set, struct {
			tier string
			v    url.Values
		}{tier, chain("small", "most", "then")})
	}
	for _, x := range set {
		if steps, err := e.saveChain(me, x.tier, x.v); err != nil {
			for _, s := range steps {
				if s.Problem != "" {
					return unpriced, errors.New(s.Problem)
				}
			}
			return unpriced, err
		}
	}
	return unpriced, nil
}

func (e *Engine) priced(provider, name string) bool {
	for _, st := range e.model.Statuses() {
		if st.ID != provider {
			continue
		}
		for _, m := range st.Models {
			if m.ID == name {
				return m.PriceIn != nil && m.PriceOut != nil
			}
		}
	}
	return false
}

func (s *web) quickRoute() {
	s.mux.HandleFunc("POST /setup/models", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		unpriced, err := s.e.quickModels(viewer(r), r.PostForm)
		if err == nil && !unpriced {
			http.Redirect(w, r, "/setup", http.StatusSeeOther)
			return
		}
		p := s.setup(r.Context(), s.scope(r), "models")
		code := 409
		if err != nil {
			p.Problem = uiUpper(err.Error()) + "."
			for i := range p.Quick {
				p.Quick[i].Pick = r.PostForm.Get(p.Quick[i].Name)
			}
		} else {
			code = 200
			p.Problem = "Saved. One of these is paid for by use, and its price is not known yet. It does not run until you fill in both prices: press Change, then Advanced."
		}
		put(w, code, p)
	})
}
