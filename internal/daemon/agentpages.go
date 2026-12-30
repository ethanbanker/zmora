package daemon

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"zmora/internal/core"
)

// The accounts of agents, on the People page.

func (s *web) agentItem(me string, k APIKey) AgentItem {
	sp := s.e.agentSpent(k.ID)
	viewer, _ := s.e.cfg.Settings.Config().Person(me)
	it := AgentItem{ID: k.ID, Person: k.Person, Name: k.Name, Made: k.Made, Used: k.Used, Yours: k.Person == me, Owner: viewer.Owner, Rights: *k.Agent, Can: k.Agent.list(k.own(), s.e.placeOf(k)),
		Today: sp.Today, TodayEstimated: sp.Estimated, Held: sp.Held, Running: sp.Running, State: agentState(k, time.Now()), LinkEnds: k.LinkEnds, Apps: k.SignIns,
		External: k.Agent.External, Online: s.e.seatOnline(k)}
	for _, x := range s.e.inboxOf(k) {
		if x.State == "waiting" {
			it.Inbox++
		}
	}
	return it
}

// agentState is waiting, late (the link ran out unused), over or on.
func agentState(k APIKey, now time.Time) string {
	switch {
	case k.Agent.over(now):
		return "over"
	case len(k.SignIns) > 0:
		return "on"
	case k.Hash == "" && now.Before(at(k.LinkEnds)):
		return "waiting"
	case k.Hash == "":
		return "late"
	}
	return "on"
}

// agentLine is one account for the list.
func agentLine(k APIKey, now time.Time) AgentLine {
	state := agentState(k, now)
	switch state {
	case "late":
		state = "link ran out"
	case "on":
		state = "connected"
	}
	return AgentLine{k.Name, k.Person, state, k.Used, k.Agent.Ends, k.Agent.TaskUSD, k.Agent.DayUSD}
}

// list says what the account may do, for its person.
func (g Rights) list(folder, in string) (out []string) {
	external := g.External
	g = g.all()
	if external {
		out = append(out, "Lives outside: work handed to it waits in its inbox for it to claim and report")
	}
	where := "your whole folder"
	if !g.Whole {
		where = "its own folder, " + folder
	}
	if in != "" {
		where = "the project " + in
	}
	if g.Files {
		out = append(out, "Changes files in "+where)
	} else {
		out = append(out, "Reads files in "+where)
	}
	if g.Web {
		out = append(out, "Reads the web")
	}
	if g.Send {
		out = append(out, "May ask you to send things out")
	}
	if g.Memory {
		out = append(out, "Knows what you had it remember")
	}
	if g.Logs {
		out = append(out, "Reads the record of what happened")
	}
	if g.Settings {
		out = append(out, "Reads and changes your settings")
	}
	if g.Full {
		out = append(out, "Full access: every task, the record, settings, files, memory, this machine and updates")
	}
	return out
}

func postedRights(f url.Values) (g Rights, err error) {
	on := func(name string) bool { return f.Get(name) != "" }
	g = Rights{Files: on("files"), Web: on("web"), Send: on("send"), Memory: on("memory"), Whole: on("whole"), Logs: on("logs"), Settings: on("settings"), Full: on("full"), External: on("external"), Webhook: strings.TrimSpace(f.Get("webhook"))} // stored as posted: Full alone, so unchecking it revokes what it implied
	for _, x := range []struct {
		name string
		to   *float64
	}{{"task_usd", &g.TaskUSD}, {"day_usd", &g.DayUSD}} {
		n, bad := strconv.ParseFloat(strings.Replace(strings.TrimPrefix(strings.TrimSpace(f.Get(x.name)), "$"), ",", ".", 1), 64)
		if bad != nil {
			err = errors.New("its limits have to be numbers, such as 0.5")
		}
		*x.to = n
	}
	if d := f.Get("days"); d != "" && d != "0" {
		n, bad := strconv.Atoi(d)
		if bad != nil || n < 0 || n > 3650 {
			err = errors.New("how long it lasts has to be a number of days")
		}
		g.Ends = stamp(time.Now().AddDate(0, 0, n))
	}
	if err == nil {
		err = g.problem()
	}
	return g, err
}

func (s *web) agentPages() {
	// Each of these is or makes a way in: a fresh sign-in for non-owners;
	// an owner who is signed in is not asked again (see sure).
	made := func(w http.ResponseWriter, r *http.Request, do func(me string) (code string, k APIKey, did string, err error)) {
		if !form(w, r) {
			return
		}
		me := viewer(r).Name
		if me == "" {
			s.message(w, r, 409, "Not done", "Finish setting up first.")
			return
		}
		if s.sure(r) != nil {
			http.Redirect(w, r, sureBack(r, "/people#agents"), http.StatusSeeOther)
			return
		}
		code, k, did, err := do(me)
		if err == nil {
			err = s.e.noteChange(me, "%s", did)
		}
		p := s.people(s.scope(r))
		if err != nil {
			p.AgentProblem = err.Error()
			if k.Agent != nil {
				p.AgentForm.Name, p.AgentForm.Rights, p.AgentForm.Owner = r.PostForm.Get("name"), *k.Agent, viewer(r).Owner
			}
			put(w, 409, p)
			return
		}
		p.LinkName, p.Link = k.Name, s.base(r)+linkPath+code
		put(w, 200, p)
	}
	s.mux.HandleFunc("POST /agents", func(w http.ResponseWriter, r *http.Request) {
		made(w, r, func(me string) (string, APIKey, string, error) {
			g, err := postedRights(r.PostForm)
			if err == nil && (g.Logs || g.Settings || g.Full) && !viewer(r).Owner {
				err = errors.New("only an owner can give an agent the record, settings or full access")
			}
			if err != nil {
				return "", APIKey{Agent: &g}, "", err
			}
			code, k, err := s.keys.addAgent(me, r.PostForm.Get("name"), g)
			if err != nil {
				k.Agent = &g
			}
			return code, k, fmt.Sprintf("made an account for the agent %s: %s", k.Name, g.words(s.e.placeOf(k))), err
		})
	})
	mine := func(r *http.Request) func(APIKey) bool {
		me, id := viewer(r), r.PathValue("id")
		return func(k APIKey) bool { return k.ID == id && keyOwner(me, k) }
	}
	s.mux.HandleFunc("POST /agents/{id}/link", func(w http.ResponseWriter, r *http.Request) {
		made(w, r, func(string) (string, APIKey, string, error) {
			code, k, err := s.keys.relink(mine(r))
			return code, k, "made a new link for the agent " + k.Name, err
		})
	})
	s.post("/agents/{id}/rights", func(r *http.Request) (string, error) {
		if err := s.sure(r); err != nil {
			return "", err
		}
		g, err := postedRights(r.PostForm)
		if err == nil && (g.Logs || g.Settings || g.Full) && !viewer(r).Owner {
			err = errors.New("only an owner can give an agent the record, settings or full access")
		}
		if err != nil {
			return "", err
		}
		owner := viewer(r).Owner
		k, err := s.keys.change(mine(r), func(k *APIKey) error {
			if r.PostForm.Get("days") == "" {
				g.Ends = k.Agent.Ends
			}
			if !owner {
				// The owner-only boxes are not shown to a non-owner, so
				// saving limits must not silently take them away.
				g.Logs, g.Settings, g.Full = k.Agent.Logs, k.Agent.Settings, k.Agent.Full
			}
			*k.Agent = g
			return nil
		})
		if err != nil {
			return "", err
		}
		return "/people#agents", s.e.noteChange(viewer(r).Name, "changed what the agent %s may do: %s", k.Name, g.words(s.e.placeOf(k)))
	})
	s.post("/agents/{id}/signout", func(r *http.Request) (string, error) {
		app, k, err := s.keys.signOut(mine(r), r.PostForm.Get("app"))
		if err != nil {
			return "", err
		}
		return "/people#agents", s.e.noteChange(viewer(r).Name, "signed %s out of the account of the agent %s", app, k.Name)
	})
	s.post("/agents/{id}/remove", func(r *http.Request) (string, error) {
		may := mine(r)
		gone, err := s.keys.remove(func(k APIKey) bool { return k.Agent != nil && may(k) })
		if err == nil && len(gone) == 0 {
			err = errors.New("there is no such agent")
		}
		if err != nil {
			return "", err
		}
		// First the key, so that it starts nothing new meanwhile.
		if _, in := s.e.projectOf(gone[0]); in {
			err = s.e.cfg.Settings.PlaceAgent(gone[0].Person, gone[0].ID, "")
		}
		n, bad := s.e.stopAgent(viewer(r).Name, gone[0])
		return "/people#agents", errors.Join(err, bad, s.e.dropHolds(gone[0], viewer(r).Name), s.e.noteChange(viewer(r).Name, "removed the agent %s of %s; %s stopped", gone[0].Name, gone[0].Person, uiCount(n, "task")))
	})
}

// AgentAsk is an account made on the machine itself. Whoever can ask this owns it.
type AgentAsk struct {
	Name, For string
	Rights    Rights
	Days      int          // 0 is until it is removed
	Credit    *core.Credit // what it has elsewhere for each day
	Again     bool         // a new link for the agent of this name, with the rights it has
	Remove    bool
	List      bool // the accounts, only those of For if that is said
}

type AgentMade struct {
	Link, Person string
	Can          []string
	Stopped      int
	Agents       []AgentLine
}

// AgentLine is one account, without anything that opens it.
type AgentLine struct {
	Name    string  `json:"name"`
	Person  string  `json:"person"`
	State   string  `json:"state"` // waiting, connected, link ran out or over
	Used    string  `json:"used,omitempty"`
	Ends    string  `json:"ends,omitempty"`
	TaskUSD float64 `json:"task_usd"`
	DayUSD  float64 `json:"day_usd"`
}

func (s *web) agentFromHere(a AgentAsk) (m AgentMade, err error) {
	if a.List {
		for _, k := range s.keys.list(func(k APIKey) bool { return k.Agent != nil && (a.For == "" || strings.EqualFold(k.Person, a.For)) }) {
			m.Agents = append(m.Agents, agentLine(k, time.Now()))
		}
		return m, nil
	}
	cfg := s.e.cfg.Settings.Config()
	if a.For == "" && len(cfg.People) == 1 {
		a.For = cfg.People[0].Name
	}
	if _, ok := cfg.Person(a.For); !ok {
		return m, errors.New("say with --for who it works for, by the name on the People page")
	}
	m.Person = a.For
	this := func(k APIKey) bool {
		return k.Agent != nil && k.Person == a.For && strings.EqualFold(k.Name, strings.TrimSpace(a.Name))
	}
	var k APIKey
	code, did := "", "made a new link for the agent "
	switch {
	case a.Remove:
		gone, err := s.keys.remove(this)
		if err != nil || len(gone) == 0 {
			return m, errors.Join(err, errors.New("there is no such agent"))
		}
		m.Stopped, err = s.e.stopAgent(machine, gone[0])
		return m, errors.Join(err, s.e.dropHolds(gone[0], machine), s.e.noteChange(machine, "removed the agent %s of %s; %s stopped", gone[0].Name, a.For, uiCount(m.Stopped, "task")))
	case a.Credit != nil:
		has := s.keys.list(this)
		if len(has) == 0 {
			return m, errNoAgent
		}
		return m, s.e.SetCredit(has[0].Person, core.Credit{Agent: has[0].ID, DayUSD: a.Credit.DayUSD, Ends: a.Credit.Ends})
	case a.Again:
		code, k, err = s.keys.relink(this)
	default:
		if a.Rights.Ends = ""; a.Days > 0 {
			a.Rights.Ends = stamp(time.Now().AddDate(0, 0, a.Days))
		}
		did = "made an account for the agent "
		code, k, err = s.keys.addAgent(a.For, a.Name, a.Rights)
	}
	if err != nil {
		return m, err
	}
	m.Link, m.Can = s.baseHere()+linkPath+code, k.Agent.list(k.own(), s.e.placeOf(k))
	return m, s.e.noteChange(machine, "%s%s of %s: %s", did, k.Name, a.For, k.Agent.words(s.e.placeOf(k)))
}
