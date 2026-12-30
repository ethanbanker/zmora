package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
)

func (s *web) scope(r *http.Request) scope {
	sc := scope{me: viewer(r), showing: r.URL.Query().Get("profile")}
	if _, ok := s.e.cfg.Settings.Config().Person(sc.showing); !ok || !sc.me.Owner {
		sc.showing = ""
	}
	return sc
}

func put(w http.ResponseWriter, code int, page any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var b strings.Builder
	if err := Render(&b, page); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	w.WriteHeader(code)
	io.WriteString(w, b.String())
}

func (s *web) message(w http.ResponseWriter, r *http.Request, code int, title, text string) {
	sh := s.shell(s.scope(r), title)
	sh.Error = text
	put(w, code, sh)
}

var errOwner = errors.New("only an owner can do this")

func owner(r *http.Request) error {
	if !viewer(r).Owner {
		return errOwner
	}
	return nil
}

func (s *web) get(path string, page func(r *http.Request, sc scope) any) {
	s.mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) { put(w, 200, page(r, s.scope(r))) })
}

// post runs do and goes to the address it returns.
func (s *web) post(path string, do func(r *http.Request) (string, error)) {
	s.mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		to, err := do(r)
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	})
}

func form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), 400)
		return false
	}
	return true
}

// theirs finds a task this person may act on. One they may not see does not
// exist, as far as they can tell.
func (s *web) theirs(r *http.Request) (core.Task, error) {
	t, ok := s.e.Task(r.PathValue("id"))
	if !ok || !(scope{me: viewer(r)}).sees(t.Profile) || !usedKey(r).mine(t) {
		return t, errors.New("there is no such task")
	}
	return t, nil
}

func (s *web) onTask(path string, do func(r *http.Request, t core.Task, by string) error) {
	s.post("/tasks/{id}/"+path, func(r *http.Request) (string, error) {
		t, err := s.theirs(r)
		if err != nil {
			return "", err
		}
		err = do(r, t, viewer(r).Name)
		return s.cameFrom(r.PostForm.Get("from"), t), err
	})
}

func (s *web) routes() {
	e := s.e
	s.chatRoutes()
	s.givenRoutes()
	s.markRoutes()
	s.get("/board", func(r *http.Request, sc scope) any { return s.board(r.Context(), sc) })
	s.get("/costs", func(r *http.Request, sc scope) any { return s.costs(sc) })
	s.get("/health", func(r *http.Request, sc scope) any { return s.health(r, sc) })
	s.get("/schedules", func(r *http.Request, sc scope) any { return s.schedules(sc) })
	s.mux.HandleFunc("GET /seq", func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, "%d.%d", e.seq.Load(), e.cardTick.Load()) })
	s.mux.HandleFunc("GET /tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.theirs(r)
		if err != nil {
			s.message(w, r, 404, "Not found", "There is no such task.")
			return
		}
		p := s.task(s.scope(r), t)
		p.Live = s.e.Live(r.Context(), t)
		put(w, 200, p)
	})
	s.mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		s.message(w, r, 404, "Not found", "There is no such page.")
	})

	// Anyone may stop everything; that only ever makes things safer.
	s.post("/halt", func(r *http.Request) (string, error) {
		_, err := e.Halt(r.Context(), viewer(r).Name, r.PostForm.Get("reason"))
		return "/", err
	})
	s.post("/resume", func(r *http.Request) (string, error) {
		if err := owner(r); err != nil {
			return "", err
		}
		return "/", e.Resume(viewer(r).Name)
	})
	// Signing out ends the session here too, so a copy of the cookie stops working.
	out := func(everywhere bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if everywhere && r.PathValue("name") != viewer(r).Name {
				s.message(w, r, 403, "Not done", "You can only sign yourself out everywhere. To sign out somebody else, give them a new token.")
				return
			}
			if err := s.ended.end(session(r), everywhere); err != nil {
				s.message(w, r, 500, "Not signed out", err.Error())
				return
			}
			s.signOut(w, r)
			http.Redirect(w, r, "/login", http.StatusSeeOther)
		}
	}
	s.mux.HandleFunc("POST /logout", out(false))
	s.mux.HandleFunc("POST /people/{name}/signout", out(true))

	s.post("/tasks", func(r *http.Request) (string, error) {
		if id := r.PostForm.Get("follows"); id != "" {
			t, ok := e.Task(id)
			if !ok || !(scope{me: viewer(r)}).sees(t.Profile) {
				return "", errors.New("there is no such task")
			}
			id, err := e.Follow(viewer(r).Name, t, r.PostForm.Get("brief"))
			return "/tasks/" + id, err
		}
		b, err := json.Marshal(e.normal(viewer(r).Name, postedSchedule(r.PostForm).spec()))
		if err != nil {
			return "", err
		}
		id, err := e.Create(viewer(r).Name, b)
		return "/tasks/" + id, err
	})
	s.onTask("kill", func(r *http.Request, t core.Task, by string) error {
		return e.Kill(t.ID, core.Killed{By: by, Reason: r.PostForm.Get("reason")})
	})
	s.onTask("resolve", func(r *http.Request, t core.Task, by string) error {
		return e.Resolve(r.Context(), t.ID, core.Resolved{Decision: r.PostForm.Get("decision"), By: by, Note: r.PostForm.Get("note")})
	})
	s.onTask("choose", func(r *http.Request, t core.Task, by string) error {
		return e.Choose(r.Context(), t.ID, r.PostForm.Get("choice"), by)
	})
	s.onTask("decide", func(r *http.Request, t core.Task, by string) error { return s.decide(r.PostForm, t, by) })

	s.mux.HandleFunc("POST /schedules", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		f := postedSchedule(r.PostForm)
		x, err := f.schedule()
		if err == nil {
			_, err = e.SaveSchedule(viewer(r).Name, x)
		}
		if err != nil {
			p := s.schedules(s.scope(r))
			p.Form, p.Problem = f, err.Error()
			put(w, 409, p)
			return
		}
		http.Redirect(w, r, "/schedules", http.StatusSeeOther)
	})
	s.mux.HandleFunc("POST /reminders", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		get := func(name string) string { return strings.TrimSpace(r.PostForm.Get(name)) }
		f := ReminderForm{Text: get("text"), Date: get("date"), Time: get("time"), Days: get("days"), Zone: get("zone")}
		x, err := f.schedule(time.Now())
		if err == nil {
			_, err = e.SaveSchedule(viewer(r).Name, x)
		}
		if err != nil {
			p := s.schedules(s.scope(r))
			p.Remind, p.Problem = f, err.Error()
			put(w, 409, p)
			return
		}
		http.Redirect(w, r, "/schedules", http.StatusSeeOther)
	})
	s.post("/schedules/{id}/remove", func(r *http.Request) (string, error) {
		x, err := s.schedule(r)
		if err != nil {
			return "", err
		}
		return "/schedules", e.RemoveSchedule(x.Profile, x.ID)
	})
	s.post("/schedules/{id}/run", func(r *http.Request) (string, error) {
		x, err := s.schedule(r)
		if err != nil {
			return "", err
		}
		return "/schedules", e.RunNow(x.Profile, x.ID)
	})
	s.post("/schedules/{id}/enabled", func(r *http.Request) (string, error) {
		x, err := s.schedule(r)
		if err != nil {
			return "", err
		}
		x.Enabled = r.PostForm.Get("enabled") == "true"
		_, err = e.SaveSchedule(x.Profile, x)
		return "/schedules", err
	})
	s.libraryRoutes()
	s.settingsRoutes()
	s.webhookRoutes()
	s.handRoutes()
}

func (s *web) schedule(r *http.Request) (core.Schedule, error) {
	for _, x := range s.e.Schedules("") {
		if x.ID == r.PathValue("id") && (scope{me: viewer(r)}).sees(x.Profile) {
			return x, nil
		}
	}
	return core.Schedule{}, errors.New("there is no such schedule")
}

func (s *web) decide(f url.Values, t core.Task, by string) error {
	d := Decision{CallID: f.Get("call_id"), Decision: f.Get("decision"), Shown: f.Get("shown"), By: by, Reason: f.Get("reason")}
	if d.Decision == "approve-always" {
		d.Decision, d.Always = core.Approve, true
	}
	if d.Decision == "approve-edited" || d.Decision == core.Approve {
		in, ok := core.Next(t).(core.AwaitDecision)
		if !ok {
			return errors.New("this approval is no longer open")
		}
		var err error
		if d.Input, err = edited(in.Approval.Input, f); err != nil {
			return err
		}
		if d.Decision == core.Approve && d.Input != nil {
			return errors.New("you changed the text but pressed Approve as asked, which would have run the original; nothing was run. Go back and use Approve my edit, or undo your change")
		}
		if d.Decision != core.Approve && d.Input == nil {
			return errors.New("nothing was changed; to approve it as it is, use the other button")
		}
		d.Decision = core.Approve
	}
	return s.e.Decide(t.ID, d)
}

// spec is the brief a form describes. What it may do is ticked there, in words;
// nothing that is sent out or paid for skips the question.
func (f ScheduleForm) spec() core.Spec {
	sp := core.Spec{Goal: f.Goal, Brief: f.Brief, Tier: cmp.Or(f.Tier, core.TierAuto), Lifetime: core.Board, Output: f.Output, OwnCopy: f.OwnCopy,
		Verification: cmp.Or(f.Verification, byEye), Project: f.Project, Capabilities: []string{"read", "work"}}
	for _, l := range strings.Split(f.Scope, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			sp.Scope = append(sp.Scope, l)
		}
	}
	if sp.Output == "" {
		sp.Output = core.ReadOnly
	}
	if f.Files && sp.Output == core.ReadOnly {
		// No place was named: anywhere in reach. On a copy, so that tasks that run
		// at the same time do not keep each other out. A lead writes nothing itself.
		sp.Output, sp.OwnCopy = ".", sp.Tier != core.TierOrchestrator
		if len(sp.Scope) > 0 {
			sp.Output = sp.Scope[0]
		}
	}
	sp.ChangesNothing = sp.Output == core.ReadOnly
	if f.Web {
		sp.Capabilities = append(sp.Capabilities, "web-read")
	}
	if f.Send {
		sp.Capabilities = append(sp.Capabilities, core.ClassExternalWrite)
		sp.NeedsSend = true
	}
	if f.Accounts {
		sp.Capabilities = append(sp.Capabilities, core.CapAccounts)
	}
	return sp
}

func postedSchedule(f url.Values) ScheduleForm {
	get := func(name string) string { return strings.TrimSpace(f.Get(name)) }
	return ScheduleForm{Name: get("name"), Kind: get("kind"), Days: get("days"), Time: get("time"), Zone: get("zone"), Goal: get("goal"), Brief: get("brief"),
		Tier: get("tier"), Output: get("output"), Scope: get("scope"), Verification: get("verification"),
		Files: get("files") != "", Web: get("web") != "", Send: get("send") != "", Accounts: get("accounts") != "", OwnCopy: get("own_copy") != "", Project: get("project")}
}

var clockRE = regexp.MustCompile(`^([01]?\d|2[0-3]):([0-5]\d)$`)

// schedule turns days and times into a cron expression.
func (f ScheduleForm) schedule() (core.Schedule, error) {
	x := core.Schedule{Name: f.Name, Kind: f.Kind, Zone: f.Zone, Enabled: true}
	var hours []string
	minute := ""
	for _, t := range strings.Split(f.Time, ",") {
		m := clockRE.FindStringSubmatch(strings.TrimSpace(t))
		if m == nil {
			return x, fmt.Errorf("%q is not a time; write it like 09:00", strings.TrimSpace(t))
		}
		if minute != "" && m[2] != minute {
			return x, errors.New("several times need the same minutes; add a second schedule for the others")
		}
		minute = m[2]
		h, _ := strconv.Atoi(m[1])
		hours = append(hours, strconv.Itoa(h))
	}
	if !slices.ContainsFunc(scheduleDays, func(d dayChoice) bool { return d.Value == f.Days }) {
		return x, errors.New("choose the days")
	}
	n, _ := strconv.Atoi(minute)
	x.Cron = fmt.Sprintf("%d %s %s", n, strings.Join(hours, ","), f.Days)
	if x.Kind == core.RunsTask {
		x.Brief, _ = json.Marshal(f.spec())
	}
	return x, nil
}

type dayChoice struct{ Value, Name string }

var scheduleDays = []dayChoice{{"* * *", "Every day"}, {"* * 1-5", "Every weekday"}, {"* * 1", "Every Monday"}, {"* * 2", "Every Tuesday"}, {"* * 3", "Every Wednesday"},
	{"* * 4", "Every Thursday"}, {"* * 5", "Every Friday"}, {"* * 6", "Every Saturday"}, {"* * 0", "Every Sunday"}, {"1 * *", "On the first of every month"}}

var taskTiers = []dayChoice{{core.TierAuto, "Choose for me"}, {core.TierLocal, "Local: simple, checkable work"}, {core.TierLight, "Light: many small questions"}, {core.TierWorker, "Worker: needs judgment"}, {core.TierDeep, "Deep: hard problems"},
	{core.TierOrchestrator, "Lead: splits it up and hands the parts to others"}}
