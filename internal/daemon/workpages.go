package daemon

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
)

// The page of the agents from outside: who has what, what is free, what waits for the
// person, and what happened.

const stepsShown = 40

func (s *web) agents(sc scope) AgentsPage {
	who, now := sc.who(), time.Now()
	p := AgentsPage{Shell: s.shell(sc, "Agents"), Yours: who == sc.me.Name}
	names, here := map[string]string{}, s.e.workCosts()
	for _, x := range s.e.cfg.Settings.Projects(who) {
		if names[x.ID] = x.Name; x.Closed == "" {
			p.Projects = append(p.Projects, ProjectRef{ID: x.ID, Name: x.Name})
		}
	}
	accounts := s.keys.list(func(k APIKey) bool { return k.Agent != nil && k.Person == who })
	called := map[string]string{}
	for _, k := range accounts {
		called[k.ID] = k.Name
	}
	groups := map[string]*WorkGroup{}
	var rows []WorkRow
	for _, w := range s.e.works(who) {
		x := WorkRow{Work: w.Work, In: names[w.Project], Free: free(w.Work, now), Quiet: quiet(w.Work, now), Changed: w.changed, Here: here[w.ID], Story: w.steps}
		x.Status, x.Next = workStands(w.Work, now)
		if x.For = called[w.For]; w.For != "" && x.For == "" {
			x.For = "an agent that was removed"
		}
		for _, st := range w.steps {
			if st.Note != "" {
				x.Last = st.Note
			}
		}
		rows = append(rows, x)
		switch g := groups[w.Project]; {
		case w.Ended():
			p.Ended = append(p.Ended, x)
		case w.State == core.WorkAsks || w.State == core.WorkLook:
			p.Waits = append(p.Waits, x)
		default:
			if g == nil {
				g = &WorkGroup{Name: x.In}
				groups[w.Project] = g
			}
			if x.Free {
				g.Free = append(g.Free, x)
			} else {
				g.Taken = append(g.Taken, x)
			}
		}
	}
	for _, g := range groups {
		p.Groups = append(p.Groups, *g)
	}
	slices.SortFunc(p.Groups, func(a, b WorkGroup) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(p.Ended, func(a, b WorkRow) int { return strings.Compare(b.Changed, a.Changed) })
	p.Ended = p.Ended[:min(len(p.Ended), 50)]

	p.Steps = s.e.workSteps(who)
	live := map[string][]core.Task{}
	for _, t := range s.e.Tasks() {
		if t.Profile != who || t.Spec.Agent == nil || t.Spec.ParentID != "" && !s.e.needsPerson(t) {
			continue
		}
		id := t.Spec.Agent.ID
		if s.e.needsPerson(t) || t.State == core.StateWaiting {
			p.Asks = append(p.Asks, t)
		}
		if t.Spec.ParentID != "" {
			continue
		}
		name := cmp.Or(called[id], t.Spec.ByKey)
		what := "started the task"
		if t.Spec.External {
			what = "was handed the task; it waits in its inbox to be claimed"
		}
		p.Steps = append(p.Steps, WorkStep{TS: t.CreatedAt, Work: t.ID, Title: t.Spec.Goal, Project: t.Spec.Project, What: what, By: name, Agent: id})
		if t.Spec.External && t.Claim != nil {
			p.Steps = append(p.Steps, WorkStep{TS: t.StartedAt, Work: t.ID, Title: t.Spec.Goal, Project: t.Spec.Project, What: "claimed the task from its inbox", By: name, Agent: id})
		}
		for _, pr := range t.ProgressNotes {
			p.Steps = append(p.Steps, WorkStep{TS: pr.At, Work: t.ID, Title: t.Spec.Goal, Project: t.Spec.Project, What: "said how it goes", By: name, Agent: id, Note: pr.Note})
		}
		if st, note := outside(t); t.Terminal() {
			p.Steps = append(p.Steps, WorkStep{TS: t.UpdatedAt, Work: t.ID, Title: t.Spec.Goal, Project: t.Spec.Project, What: "had the task end, " + st, By: name, Agent: id, Note: note})
		} else {
			live[id] = append(live[id], s.e.soFar(t))
		}
	}
	slices.SortStableFunc(p.Steps, func(a, b WorkStep) int { return at(b.TS).Compare(at(a.TS)) })
	p.Steps = p.Steps[:min(len(p.Steps), stepsShown)]

	for _, k := range accounts {
		c := AgentCard{AgentItem: s.agentItem(sc.me.Name, k), Place: s.e.placeOf(k), Credit: s.e.creditOf(k.ID, now), Live: live[k.ID]}
		for _, x := range rows {
			if x.Holder == k.ID && !x.Ended() && !x.Quiet {
				c.Has = append(c.Has, x)
			}
		}
		c.Next, c.You = cardNext(c, p.Asks, rows)
		p.Agents = append(p.Agents, c)
	}
	return p
}

// cardNext says what has to happen now for an agent to go on, and whether that is up to
// its person.
func cardNext(c AgentCard, asks []core.Task, all []WorkRow) (string, bool) {
	switch c.State {
	case "waiting":
		return "Send it its link", true
	case "late":
		return "Its link ran out. Make a new one", true
	case "over":
		return "Its account ran out", true
	}
	for _, t := range asks {
		if t.Spec.Agent.ID == c.ID {
			return "Decide about its task", true
		}
	}
	for _, x := range c.Has {
		if x.State == core.WorkAsks {
			return "Answer it", true
		}
	}
	for _, t := range c.Live {
		if t.State == core.StateWaiting {
			return "Decide about its task", true
		}
	}
	if c.External && c.Inbox > 0 {
		if c.Online {
			return "Work waits in its inbox; it is here and should claim it", false
		}
		return "Work waits in its inbox for it to claim; it has not been seen lately", false
	}
	for _, x := range c.Has {
		if x.State == core.WorkTaken {
			return "It works", false
		}
	}
	if len(c.Live) > 0 {
		return liveStatus(c.Live[0], liveFacts{}), false
	}
	if c.External {
		if c.Online {
			return "Here, inbox empty. Hand it work with @mention", false
		}
		return "Not seen lately. Hand it work with @mention; it waits in its inbox", true
	}
	for _, x := range c.Has {
		if x.State == core.WorkLook {
			return "Look at what it did", true
		}
	}
	for _, x := range all {
		if x.Free && (x.For == "" || x.Work.For == c.ID) {
			return "Tell it to take work from the list", true
		}
	}
	return "There is nothing for it to take", true
}

func dollars(s string) (float64, error) {
	s = strings.Replace(strings.TrimPrefix(strings.TrimSpace(s), "$"), ",", ".", 1)
	if s == "" {
		return 0, nil
	}
	n, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, errors.New("say the amount as a number, such as 5")
	}
	return n, nil
}

func (s *web) workPages() {
	s.get("/agents", func(r *http.Request, sc scope) any { return s.agents(sc) })
	mine := func(r *http.Request, id string) (k APIKey, err error) {
		me := viewer(r).Name
		if ks := s.keys.list(func(k APIKey) bool { return k.Agent != nil && k.Person == me && k.ID == id }); len(ks) == 1 {
			return ks[0], nil
		}
		return k, errors.New("you have no such agent")
	}
	s.post("/work", func(r *http.Request) (string, error) {
		f := r.PostForm
		size, err := dollars(f.Get("size_usd"))
		if err != nil {
			return "", err
		}
		if f.Get("for") != "" {
			if _, err := mine(r, f.Get("for")); err != nil {
				return "", err
			}
		}
		_, err = s.e.AddWork(viewer(r).Name, nil, WorkForm{Title: f.Get("title"), About: f.Get("about"), Project: f.Get("project"), For: f.Get("for"),
			Look: f.Get("look") != "", SizeUSD: size, Areas: strings.FieldsFunc(f.Get("areas"), func(c rune) bool { return c == '\n' || c == ',' })})
		return "/agents", err
	})
	s.post("/work/{id}", func(r *http.Request) (string, error) {
		return "/agents", s.e.DecideWork(viewer(r).Name, r.PathValue("id"), r.PostForm.Get("do"), r.PostForm.Get("note"))
	})
	s.post("/agents/{id}/credit", func(r *http.Request) (string, error) {
		k, err := mine(r, r.PathValue("id"))
		if err != nil {
			return "", err
		}
		c := core.Credit{Agent: k.ID}
		if c.DayUSD, err = dollars(r.PostForm.Get("day_usd")); err != nil {
			return "", err
		}
		if d := r.PostForm.Get("ends"); d != "" {
			day, err := time.ParseInLocation("2006-01-02", d, time.Local)
			if err != nil {
				return "", fmt.Errorf("%s is not a day", Visible(d))
			}
			c.Ends = stamp(day.AddDate(0, 0, 1)) // through that day
		}
		return "/agents", s.e.SetCredit(k.Person, c)
	})
}

// WorkAsk is what whoever runs this machine asks of a person's list of work.
type WorkAsk struct {
	For, Agent string // the person, and the only agent that may take it
	List       bool
	Work       WorkForm
	Decide     *WorkDecide // what the person does with one, as on the web page
}

type WorkDecide struct{ ID, Do, Note string }

type WorkMade struct {
	ID   string
	Work []WorkLine
}

// WorkLine is one thing on the list, for a terminal.
type WorkLine struct {
	ID      string  `json:"id"`
	Title   string  `json:"title"`
	State   string  `json:"state"`
	Has     string  `json:"has,omitempty"`
	SizeUSD float64 `json:"size_usd,omitempty"`
	Lands   bool    `json:"lands,omitempty"`
	Folder  string  `json:"folder,omitempty"` // of the agent that has it, in the work folder
	Note    string  `json:"note,omitempty"`   // the last thing said with it
}

func (s *web) workFromHere(a WorkAsk) (m WorkMade, err error) {
	cfg := s.e.cfg.Settings.Config()
	if a.For == "" && len(cfg.People) == 1 {
		a.For = cfg.People[0].Name
	}
	if _, ok := cfg.Person(a.For); !ok {
		return m, errors.New("say with --as whose list it is, by the name on the People page")
	}
	if a.List {
		for _, w := range s.e.works(a.For) {
			l := WorkLine{ID: w.ID, Title: w.Title, State: w.State, Has: w.Held, SizeUSD: w.SizeUSD, Lands: w.Lands}
			if ks := s.keys.list(func(k APIKey) bool { return k.Agent != nil && k.ID == w.Holder }); len(ks) == 1 {
				l.Folder = ks[0].own()
			}
			if n := len(w.steps); n > 0 {
				l.Note = w.steps[n-1].Note
			}
			m.Work = append(m.Work, l)
		}
		return m, nil
	}
	if a.Decide != nil {
		return m, s.e.DecideWork(a.For, a.Decide.ID, a.Decide.Do, a.Decide.Note)
	}
	if a.Agent != "" {
		ks := s.keys.list(func(k APIKey) bool { return k.Agent != nil && k.Person == a.For && strings.EqualFold(k.Name, a.Agent) })
		if len(ks) == 0 {
			return m, errNoAgent
		}
		a.Work.For = ks[0].ID
	}
	if a.Work.Project != "" {
		for _, p := range s.e.cfg.Settings.Projects(a.For) {
			if strings.EqualFold(p.Name, a.Work.Project) && p.Closed == "" {
				a.Work.Project = p.ID
			}
		}
	}
	m.ID, err = s.e.AddWork(a.For, nil, a.Work)
	return m, err
}
