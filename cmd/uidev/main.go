// Command uidev shows every page of the web UI with made-up data, to look at
// and to work on. Nothing behind it is real, and no button does anything
// except the ones that edit a fallback order.
//
//	go run ./cmd/uidev            then open http://127.0.0.1:7795/as/busy
package main

import (
	"flag"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"zmora/internal/daemon"
	"zmora/internal/name"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:7795", "where to listen")
	flag.Parse()
	log.Printf("http://%s/as/{%s}", *addr, strings.Join(states, ","))
	log.Fatal(http.ListenAndServe(*addr, handler()))
}

func handler() http.Handler {
	var seq atomic.Int64
	var flip atomic.Value // the state every visitor gets after /become, for trying live refresh
	flip.Store("")
	mux := http.NewServeMux()
	mux.HandleFunc("GET /as/{state}", func(w http.ResponseWriter, r *http.Request) {
		if !slices.Contains(states, r.PathValue("state")) {
			http.NotFound(w, r)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: "as", Value: r.PathValue("state"), Path: "/"})
		flip.Store("")
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /become/{state}", func(w http.ResponseWriter, r *http.Request) {
		flip.Store(r.PathValue("state"))
		seq.Add(1)
	})
	mux.HandleFunc("GET /slash-book", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(daemon.SlashBookJSON(daemon.AllSlashCommands(), []daemon.AvailableModel{
			{Provider: "box", ProviderName: "Home box", Model: "small-9b", Name: "small-9b", Kind: "local", Facts: "takes in 64k tokens · free", Slots: 4, Locked: true},
			{Provider: "plan", ProviderName: "Plan", Model: "sonnet", Name: "Sonnet", Kind: "subscription", Facts: "in your plan", Slots: 2},
			{Provider: "api", ProviderName: "Metered", Model: "big-1", Name: "big-1", Kind: "paid", Facts: "$3 in, $15 out per million", Slots: 1},
		})))
	})
	mux.HandleFunc("GET /seq", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(strconv.FormatInt(seq.Load(), 10)))
	})
	page := func(pattern string, f func(state string, r *http.Request) any) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			state := "busy"
			if c, err := r.Cookie("as"); err == nil && slices.Contains(states, c.Value) {
				state = c.Value
			}
			if s := flip.Load().(string); s != "" {
				state = s
			}
			p := f(state, r)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			if err := daemon.Render(w, withSeq(p, seq.Load(), r.URL.Query().Get("profile"))); err != nil {
				log.Print(r.URL, ": ", err)
				http.Error(w, err.Error(), 500)
			}
		})
	}
	page("GET /{$}", func(s string, r *http.Request) any { return chat(s, "") })
	page("GET /c/{id}", func(s string, r *http.Request) any { return chat(s, r.PathValue("id")) })
	page("GET /tasks/{id}/files/{n}", func(s string, r *http.Request) any { return file(s) })
	page("GET /tasks/{id}/browser", func(s string, r *http.Request) any { return browserPage(s) })
	page("GET /board", func(s string, r *http.Request) any { return board(s) })
	page("GET /tasks/{id}", func(s string, r *http.Request) any { return taskPage(s, r.PathValue("id")) })
	page("GET /costs", func(s string, r *http.Request) any { return costs(s) })
	page("GET /health", func(s string, r *http.Request) any { return health(s) })
	page("GET /schedules", func(s string, r *http.Request) any { return schedules(s) })
	page("GET /skills", func(s string, r *http.Request) any { return skills(s) })
	page("GET /memory", func(s string, r *http.Request) any { return memory(s, r.URL.Query().Get("q")) })
	page("GET /providers", func(s string, r *http.Request) any { return providersPage(s) })
	page("GET /providers/new", func(s string, r *http.Request) any { return providerPage(s, "", r.URL.Query().Get("kind")) })
	page("GET /providers/{id}", func(s string, r *http.Request) any { return providerPage(s, r.PathValue("id"), "") })
	page("GET /rules", func(s string, r *http.Request) any { return rules(s) })
	page("GET /phone", func(s string, r *http.Request) any { return phone(s) })
	page("GET /people", func(s string, r *http.Request) any { return people(s) })
	page("GET /projects", func(s string, r *http.Request) any { return projects(s) })
	page("GET /projects/{id}", func(s string, r *http.Request) any { return project(s, r.PathValue("id")) })
	page("GET /agents", func(s string, r *http.Request) any { return agentBoard(s) })
	page("GET /accounts", func(s string, r *http.Request) any { return accounts(s) })
	page("GET /setup", func(s string, r *http.Request) any {
		step := r.URL.Query().Get("step")
		if step == "" {
			step = "account"
		}
		return setup(step)
	})
	page("GET /door/{step}", func(s string, r *http.Request) any { return door(r.PathValue("step")) })
	page("GET /me", func(s string, r *http.Request) any { return account(s) })
	page("GET /access", func(s string, r *http.Request) any { return access(s) })
	page("GET /login", func(s string, r *http.Request) any {
		return daemon.LoginPage{Shell: daemon.Shell{App: name.App, Title: "Sign in", Error: r.URL.Query().Get("error")}}
	})
	page("GET /login/ask", func(s string, r *http.Request) any {
		return daemon.AskPage{Shell: daemon.Shell{App: name.App, Title: "Waiting to sign in"}, Number: "204 981", Nobody: s == "fresh"}
	})
	page("GET /phone/let-in", func(s string, r *http.Request) any {
		return daemon.LetInPage{Shell: shell(s, "Let a device in"), Asked: daemon.Asked{Number: "204 981", Device: "Safari on iPhone", From: "192.0.2.14"}}
	})
	page("POST /chains/{tier}", func(s string, r *http.Request) any { return reorder(s, r) })
	page("POST /", func(s string, r *http.Request) any {
		p := shell(s, "This is only a preview")
		r.ParseForm()
		log.Printf("POST %s %v", r.URL.Path, r.PostForm)
		p.Error = "Nothing behind it is real, so this button did nothing."
		return p
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", daemon.ContentPolicy)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		if !daemon.UIAsset(w, r) && !daemon.AppFiles(name.App, nil, w, r) {
			mux.ServeHTTP(w, r)
		}
	})
}

func withSeq(p any, seq int64, showing string) any {
	set := func(s *daemon.Shell) { s.Seq, s.Showing = strconv.FormatInt(seq, 10), showing }
	switch p := p.(type) {
	case daemon.ChatPage:
		set(&p.Shell)
		return p
	case daemon.FilePage:
		set(&p.Shell)
		return p
	case daemon.BrowserPage:
		set(&p.Shell)
		return p
	case daemon.BoardPage:
		set(&p.Shell)
		return p
	case daemon.TaskPage:
		set(&p.Shell)
		return p
	case daemon.CostsPage:
		set(&p.Shell)
		return p
	case daemon.HealthPage:
		set(&p.Shell)
		return p
	case daemon.SchedulesPage:
		set(&p.Shell)
		return p
	case daemon.SkillsPage:
		set(&p.Shell)
		return p
	case daemon.MemoryPage:
		set(&p.Shell)
		return p
	case daemon.ProvidersPage:
		set(&p.Shell)
		return p
	case daemon.ProviderPage:
		set(&p.Shell)
		return p
	case daemon.MePage:
		set(&p.Shell)
		return p
	case daemon.AccessPage:
		set(&p.Shell)
		return p
	case daemon.PeoplePage:
		set(&p.Shell)
		return p
	case daemon.ProjectsPage:
		set(&p.Shell)
		return p
	case daemon.AgentsPage:
		set(&p.Shell)
		return p
	case daemon.ProjectPage:
		set(&p.Shell)
		return p
	case daemon.AccountsPage:
		set(&p.Shell)
		return p
	case daemon.RulesPage:
		set(&p.Shell)
		return p
	}
	return p
}

// reorder answers the buttons of a fallback order as the server must: from
// what was posted, saving nothing.
func reorder(state string, r *http.Request) any {
	r.ParseForm()
	f := r.PostForm
	var steps []daemon.ChainStep
	at := func(k string, i int) string {
		if i < len(f[k]) {
			return f[k][i]
		}
		return ""
	}
	for i := range f["provider"] {
		s := daemon.ChainStep{Provider: at("provider", i), Model: at("model", i), MaxTokens: at("max_tokens", i), Temperature: at("temperature", i), PriceIn: at("price_in", i), PriceOut: at("price_out", i)}
		for _, p := range providers(state) {
			if p.ID == s.Provider {
				s.ProviderName, s.Billing, s.Status = p.Name, p.Billing, p.Status
			}
		}
		steps = append(steps, s)
	}
	op, arg, _ := strings.Cut(f.Get("op"), ":")
	n, _ := strconv.Atoi(arg)
	switch {
	case op == "add":
		steps = append(steps, daemon.ChainStep{})
	case n < 0 || n >= len(steps):
	case op == "up" && n > 0:
		steps[n-1], steps[n] = steps[n], steps[n-1]
	case op == "down" && n < len(steps)-1:
		steps[n+1], steps[n] = steps[n], steps[n+1]
	case op == "remove":
		steps = slices.Delete(steps, n, n+1)
	}
	put := func(cs []daemon.Chain) {
		for i := range cs {
			if cs[i].Tier == r.PathValue("tier") {
				cs[i].Steps, cs[i].Using, cs[i].OnFallback, cs[i].Editing = steps, -1, f.Get("on_fallback"), true
			}
		}
	}
	if f.Get("from") == "setup" {
		p := setup("models")
		put(p.Chains)
		return p
	}
	p := providersPage(state)
	put(p.Chains)
	return p
}
