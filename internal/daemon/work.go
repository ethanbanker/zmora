package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
)

// The list of work that agents from outside share. Each works somewhere else with means
// of its own, so what counts here is that no two do the same thing, or change the same
// files, without knowing. Taking is one step under one lock: of two that ask at once, one
// gets it. A hold ends by itself when its agent is not heard of again.

const (
	holdLasts   = 6 * time.Hour // from the last word of its agent
	holdMost    = 3             // that one agent can hold at once
	workMost    = 300           // open ones of one person
	workByAgent = 60            // of these, added by one agent
	workNotes   = 30            // steps kept for showing, for each
	workLately  = 200
	workAreas   = 20
)

// WorkStep is one step in the story of a piece of work.
type WorkStep struct {
	TS, Work, Title, Project, What, By, Agent, Note string
	UsedUSD                                         float64
}

type workKept struct {
	core.Work
	person, changed string
	steps           []WorkStep
}

// sharedWork is that list, folded from the log. Its readers hold mu.
type sharedWork struct {
	all    map[string]workKept
	lately map[string][]WorkStep  // by person, newest last
	credit map[string]core.Credit // by agent
	used   map[string]map[string]float64
	nudged map[string]string // the day its person was last told that credit is left
}

// localDay is the day a time falls in, here.
func localDay(ts string) string { return at(ts).Local().Format("2006-01-02") }

func (s *sharedWork) observe(ev core.Event) {
	if s.all == nil {
		s.all, s.lately, s.credit, s.used = map[string]workKept{}, map[string][]WorkStep{}, map[string]core.Credit{}, map[string]map[string]float64{}
		s.nudged = map[string]string{}
	}
	if ev.Type == core.EvCredit {
		var c core.Credit
		json.Unmarshal(ev.Payload, &c)
		if c.Unused > 0 {
			s.nudged[c.Agent] = localDay(ev.TS)
			return
		}
		if s.credit[c.Agent] = c; c.DayUSD <= 0 {
			delete(s.credit, c.Agent)
		}
		return
	}
	var c core.WorkChanged
	json.Unmarshal(ev.Payload, &c)
	st := WorkStep{ev.TS, c.Work.ID, c.Work.Title, c.Work.Project, c.What, c.By, c.Agent, c.Note, c.UsedUSD}
	k := s.all[c.Work.ID]
	k.Work, k.person, k.changed = c.Work, ev.Profile, ev.TS
	k.steps = lastOf(append(slices.Clone(k.steps), st), workNotes)
	s.all[c.Work.ID] = k
	s.lately[ev.Profile] = lastOf(append(slices.Clone(s.lately[ev.Profile]), st), workLately)
	if c.Agent != "" && c.UsedUSD > 0 {
		if s.used[c.Agent] == nil {
			s.used[c.Agent] = map[string]float64{}
		}
		s.used[c.Agent][localDay(ev.TS)] += c.UsedUSD
	}
}

func lastOf[T any](all []T, n int) []T { return all[max(0, len(all)-n):] }

// works lists what a person has on the list, in its order.
func (e *Engine) works(person string) []workKept {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []workKept
	for _, w := range e.shared.all {
		if w.person == person {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b workKept) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), strings.Compare(a.Made+a.ID, b.Made+b.ID))
	})
	return out
}

func (e *Engine) workSteps(person string) []WorkStep {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.shared.lately[person])
}

// workWaits counts what agents wait for this person with.
func (e *Engine) workWaits(person string) (n int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, w := range e.shared.all {
		if w.person == person && (w.State == core.WorkAsks || w.State == core.WorkLook) {
			n++
		}
	}
	return n
}

// CreditLeft is what an agent can still use elsewhere today, going by what it says.
type CreditLeft struct {
	DayUSD  float64 `json:"day_usd"`
	UsedUSD float64 `json:"used_today_usd"`
	LeftUSD float64 `json:"left_today_usd"`
	Ends    string  `json:"ends,omitempty"`
}

func (e *Engine) creditOf(agent string, now time.Time) *CreditLeft {
	e.mu.Lock()
	defer e.mu.Unlock()
	c, ok := e.shared.credit[agent]
	if !ok || c.Ends != "" && !now.Before(at(c.Ends)) {
		return nil
	}
	used := e.shared.used[agent][now.Local().Format("2006-01-02")]
	return &CreditLeft{c.DayUSD, used, max(0, c.DayUSD-used), c.Ends}
}

// SetCredit says what an agent of this person has elsewhere for each day.
func (e *Engine) SetCredit(person string, c core.Credit) error {
	if math.IsNaN(c.DayUSD) || c.DayUSD < 0 || c.DayUSD > mostUSD {
		return errors.New("say how much it has for a day, or 0 for none")
	}
	c.Unused = 0
	return e.commit(core.EvCredit, person, "", c)
}

const (
	nudgeFrom  = 17  // o'clock, here: late enough to know, early enough to use it
	nudgeLeast = 0.2 // of a day's credit
)

// nudge tells a person once a day that an agent of theirs is about to lose credit. A
// web app cannot be woken from here; only its person can go and tell it.
func (e *Engine) nudge(k APIKey, now time.Time) (c core.Credit, due bool) {
	left := e.creditOf(k.ID, now)
	day := now.Local().Format("2006-01-02")
	e.mu.Lock()
	told := e.shared.nudged[k.ID] == day
	e.mu.Unlock()
	if left == nil || told || now.Local().Hour() < nudgeFrom || left.LeftUSD < nudgeLeast*left.DayUSD || !k.usable() || k.Agent.over(now) {
		return c, false
	}
	n := 0
	for _, w := range e.works(k.Person) {
		if w.Holder == k.ID && w.State == core.WorkTaken && !quiet(w.Work, now) {
			return c, false // it is at it
		}
		if free(w.Work, now) && e.sees(k, w) && (w.For == "" || w.For == k.ID) && w.SizeUSD <= left.LeftUSD {
			n++
		}
	}
	return core.Credit{Agent: k.ID, Name: k.Name, DayUSD: left.DayUSD, Unused: left.LeftUSD, Free: n}, true
}

func (e *Engine) nudges(ctx context.Context) error {
	return every(ctx, time.Minute, func(context.Context) error {
		if e.agentsAll == nil {
			return nil
		}
		for _, k := range e.agentsAll() {
			if c, due := e.nudge(k, time.Now()); due {
				if err := e.commit(core.EvCredit, k.Person, "", c); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// usable: somebody has a way in to it.
func (k APIKey) usable() bool { return k.Hash != "" || len(k.SignIns) > 0 }

// free: anybody may take it, since nobody has it or its holder went quiet.
func free(w core.Work, now time.Time) bool {
	return w.State == core.WorkOpen || quiet(w, now)
}

// quiet: its holder was not heard of for so long that another may have it.
func quiet(w core.Work, now time.Time) bool {
	return w.State == core.WorkTaken && !now.Before(at(w.Until))
}

// locks: nobody else may touch its areas. That holds too while its holder waits for the
// person, and ends once it says that it is done.
func locks(w core.Work, now time.Time) bool {
	return w.State == core.WorkAsks || w.State == core.WorkTaken && !quiet(w, now)
}

// areas makes file and folder names comparable. "." is everything.
func areas(in []string) ([]string, error) {
	var out []string
	for _, a := range in {
		if a = strings.TrimSpace(a); a == "" {
			continue
		}
		a = strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(a, "*"), "*"), "/")
		if a = strings.TrimPrefix(path.Clean("/"+a), "/"); a == "" {
			a = "."
		}
		if utf8.RuneCountInString(a) > 200 || Visible(a) != a || strings.ContainsAny(a, "*?[\n\r\t") {
			return nil, errors.New("areas: name files or folders, such as site/shop, without wildcards")
		}
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	if len(out) > workAreas {
		return nil, fmt.Errorf("areas: at most %d; name the folder they are in", workAreas)
	}
	return out, nil
}

// overlap is the first area of a that is in, or around, one of b.
func overlap(a, b []string) string {
	in := func(x, y string) bool {
		x, y = strings.ToLower(x), strings.ToLower(y)
		return x == y || y == "." || strings.HasPrefix(x, y+"/")
	}
	for _, x := range a {
		for _, y := range b {
			if in(x, y) || in(y, x) {
				return x
			}
		}
	}
	return ""
}

// clash is who has something of the areas of w now, in the same project.
func clash(w core.Work, all []workKept, me string, now time.Time) error {
	for _, o := range all {
		if o.ID == w.ID || o.Project != w.Project || o.Holder == me || !locks(o.Work, now) {
			continue
		}
		if a := overlap(w.Areas, o.Areas); a != "" {
			return fmt.Errorf("%s is being changed by %s for %q (%s) now. Take something else, or this one later", a, o.Held, o.Title, o.ID)
		}
	}
	return nil
}

// WorkForm is a piece of work as somebody adds it.
type WorkForm struct {
	Title   string   `json:"title"`
	About   string   `json:"about,omitempty"`
	Project string   `json:"project,omitempty"`
	Areas   []string `json:"areas,omitempty"`
	For     string   `json:"-"`
	Look    bool     `json:"look,omitempty"`
	Lands   bool     `json:"lands,omitempty"`
	SizeUSD float64  `json:"size_usd,omitempty"`
}

// AddWork puts something on the list of a person. k is the agent that does, if one does.
func (e *Engine) AddWork(person string, k *APIKey, f WorkForm) (string, error) {
	f.Title, f.About = strings.Join(strings.Fields(f.Title), " "), strings.TrimSpace(f.About)
	where, err := areas(f.Areas)
	switch {
	case person == "":
		return "", errors.New("it belongs to a person")
	case f.Title == "" || utf8.RuneCountInString(f.Title) > 160:
		return "", errors.New("title: say in at most 160 characters what should be done")
	case utf8.RuneCountInString(f.About) > 8000:
		return "", errors.New("about: at most 8000 characters")
	case math.IsNaN(f.SizeUSD) || f.SizeUSD < 0 || f.SizeUSD > mostUSD:
		return "", errors.New("size_usd: roughly what it will use, or nothing")
	case err != nil:
		return "", err
	}
	if err := noKeys(f.Title, f.About, strings.Join(where, " ")); err != nil {
		return "", err
	}
	w := core.Work{ID: newID("w_"), Project: f.Project, Title: f.Title, About: f.About, State: core.WorkOpen, For: f.For, Look: f.Look || f.Lands, Lands: f.Lands, Areas: where, SizeUSD: f.SizeUSD, Made: now(), MadeBy: person}
	c := core.WorkChanged{What: "added", By: person}
	if k != nil {
		w.MadeBy, c.By = k.Name, k.Name
		for _, p := range e.cfg.Settings.Projects(person) { // agents know projects by name
			if strings.EqualFold(p.Name, f.Project) && p.Closed == "" {
				w.Project = p.ID
			}
		}
		if k.Agent != nil {
			c.Agent = k.ID
			if at, ok := e.projectOf(*k); ok || !k.Agent.all().Whole {
				w.Project = at.ID
			}
		}
	}
	if w.Project != "" {
		if p, ok := e.cfg.Settings.Project(person, w.Project); !ok || p.Closed != "" {
			return "", errors.New("project: there is no such open project")
		}
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	open, by := 0, 0
	for _, o := range e.works(person) {
		w.Order = max(w.Order, o.Order+1)
		if o.Ended() {
			continue
		}
		if open++; k != nil && o.MadeBy == k.Name {
			by++
		}
		if k != nil && o.Project == w.Project && strings.EqualFold(o.Title, w.Title) {
			return "", fmt.Errorf("that is on the list already, as %s", o.ID)
		}
	}
	if open >= workMost || by >= workByAgent {
		return "", errors.New("there is too much on the list already; finish or drop something first")
	}
	c.Work = w
	return w.ID, e.commit(core.EvWork, person, "", c)
}

var errNoWork = errors.New("there is no such work")

// sees: the agent may know of it. One that was placed in a project knows that project's,
// others what is in none, unless they work in all of their person's folder.
func (e *Engine) sees(k APIKey, w workKept) bool {
	if w.person != k.Person {
		return false
	}
	if p, ok := e.projectOf(k); ok {
		return w.Project == p.ID
	}
	return w.Project == "" || k.Agent == nil || k.Agent.all().Whole
}

// TakeWork gives an agent the work it names, or else the first it can have.
func (e *Engine) TakeWork(k APIKey, id string, where []string) (string, error) {
	if k.Agent == nil {
		return "", errors.New("a key for programs cannot take work; an agent with an account of its own can")
	}
	where, err := areas(where)
	if err != nil {
		return "", err
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	now, all, held := time.Now(), e.works(k.Person), 0
	for _, o := range all {
		if o.Holder == k.ID && locks(o.Work, now) {
			held++
		}
	}
	mine := e.creditOf(k.ID, now)
	try := func(w core.Work) error {
		switch {
		case w.Holder == k.ID && !w.Ended() && w.State != core.WorkOpen && !quiet(w, now):
			return errors.New("you have this one already")
		case w.State == core.WorkAsks || w.State == core.WorkTaken && !quiet(w, now):
			return fmt.Errorf("%s has this one", w.Held)
		case !free(w, now):
			return errors.New("this one is finished")
		case w.For != "" && w.For != k.ID:
			return errors.New("this one is meant for another agent")
		case held >= holdMost:
			return fmt.Errorf("you hold %d already; finish one or give it back", held)
		}
		if len(where) > 0 {
			w.Areas = where
		}
		if err := clash(w, all, k.ID, now); err != nil {
			return err
		}
		c := core.WorkChanged{What: "took", By: k.Name, Agent: k.ID}
		if quiet(w, now) && w.Holder != k.ID {
			c.Note = w.Held + " had it and was not heard of again"
		}
		w.State, w.Holder, w.Held, w.Until = core.WorkTaken, k.ID, k.Name, stamp(now.Add(holdLasts))
		c.Work = w
		return e.commit(core.EvWork, k.Person, "", c)
	}
	var why error
	for _, o := range all {
		if !e.sees(k, o) || id != "" && o.ID != id || id == "" && !free(o.Work, now) {
			continue
		}
		if id == "" && mine != nil && mine.LeftUSD > 0 && o.SizeUSD > mine.LeftUSD {
			why = cmp.Or(why, fmt.Errorf("%q needs about $%.2f, and you have $%.2f left today", o.Title, o.SizeUSD, mine.LeftUSD))
			continue
		}
		if err := try(o.Work); err == nil {
			return o.ID, nil
		} else if why == nil || id != "" {
			why = err
		}
	}
	switch {
	case id != "":
		return "", cmp.Or(why, errNoWork)
	case why != nil:
		return "", fmt.Errorf("nothing on the list can be taken now: %w", why)
	}
	return "", errors.New("nothing on the list is free")
}

// What an agent can say about work it has.
type WorkSays struct {
	State   string   `json:"state"` // working, needs_person, done, give_back
	Note    string   `json:"note,omitempty"`
	UsedUSD float64  `json:"used_usd,omitempty"`
	Areas   []string `json:"areas,omitempty"`
}

func (e *Engine) SayWork(k APIKey, id string, in WorkSays) error {
	in.Note = strings.TrimSpace(in.Note)
	where, err := areas(in.Areas)
	if err = errors.Join(err, noKeys(in.Note)); err != nil {
		return err
	}
	if math.IsNaN(in.UsedUSD) || in.UsedUSD < 0 || in.UsedUSD > mostUSD {
		return errors.New("used_usd: how much more of your own credit went into it since you last said")
	}
	if utf8.RuneCountInString(in.Note) > 4000 {
		return errors.New("note: at most 4000 characters; link to anything longer")
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	now, all := time.Now(), e.works(k.Person)
	i := slices.IndexFunc(all, func(o workKept) bool { return o.ID == id && e.sees(k, o) })
	if i < 0 {
		return errNoWork
	}
	w := all[i].Work
	if k.Agent == nil || w.Holder != k.ID || w.State == core.WorkOpen {
		return errors.New("you do not have this one; take it first")
	}
	if w.Ended() {
		return errors.New("this one is finished")
	}
	if len(where) > 0 {
		w.Areas = where
	}
	c := core.WorkChanged{By: k.Name, Agent: k.ID, Note: in.Note, UsedUSD: in.UsedUSD}
	switch in.State {
	case "working":
		c.What, w.State = "says", core.WorkTaken
		if err := clash(w, all, k.ID, now); err != nil {
			return err
		}
	case "needs_person":
		if in.Note == "" {
			return errors.New("note: say what you need")
		}
		c.What, w.State = "asks", core.WorkAsks
	case "done":
		if in.Note == "" {
			return errors.New("note: say what came of it, and where it is")
		}
		if c.What, w.State = "finished", core.WorkDone; w.Look {
			w.State = core.WorkLook
		}
	case "give_back":
		c.What, w.State, w.Holder, w.Held = "gave back", core.WorkOpen, "", ""
	default:
		return errors.New("state: working, needs_person, done or give_back")
	}
	if w.Until = ""; w.State == core.WorkTaken {
		w.Until = stamp(now.Add(holdLasts))
	}
	w.UsedUSD += in.UsedUSD
	c.Work = w
	return e.commit(core.EvWork, k.Person, "", c)
}

// DecideWork is what a person does with work of theirs.
func (e *Engine) DecideWork(person, id, do, note string) error {
	if note = strings.TrimSpace(note); utf8.RuneCountInString(note) > 4000 {
		return errors.New("say it in at most 4000 characters")
	}
	if err := noKeys(note); err != nil {
		return err
	}
	e.admission.Lock()
	defer e.admission.Unlock()
	all := e.works(person)
	i := slices.IndexFunc(all, func(o workKept) bool { return o.ID == id })
	if i < 0 {
		return errNoWork
	}
	w, c := all[i].Work, core.WorkChanged{What: do, By: person, Note: note}
	waits := w.State == core.WorkAsks || w.State == core.WorkLook
	back := func() { w.State, w.Holder, w.Held, w.Until = core.WorkOpen, "", "", "" }
	switch {
	case do == "answered" && waits:
		if note == "" {
			return errors.New("say what the answer is")
		}
		// What was finished no longer kept others off its files.
		if err := clash(w, all, w.Holder, time.Now()); err != nil {
			return err
		}
		w.State, w.Until = core.WorkTaken, stamp(time.Now().Add(holdLasts))
	case do == "done" && !w.Ended():
		w.State, w.Until = core.WorkDone, ""
	case do == "dropped" && !w.Ended():
		w.State, w.Until = core.WorkDropped, ""
	case do == "freed" && w.Holder != "" && !w.Ended(), do == "reopened" && w.Ended():
		back()
	// What zmora land does: it put it live, or it could not and the person has to.
	case do == "landed" && note != "" && (waits || w.State == core.WorkDone):
		w.State, w.Until = core.WorkDone, ""
	case do == "stuck" && note != "" && (waits || w.State == core.WorkDone):
	case do == "first" && w.State == core.WorkOpen:
		w.Order = all[0].Order - 1
	default:
		return errors.New("this cannot be done with it as it is now")
	}
	c.Work = w
	return e.commit(core.EvWork, person, "", c)
}

// dropHolds frees what an agent had, once its account is gone.
func (e *Engine) dropHolds(k APIKey, by string) (err error) {
	for _, w := range e.works(k.Person) {
		if w.Holder == k.ID && !w.Ended() && w.State != core.WorkLook { // that is finished, and still to be looked at
			err = errors.Join(err, e.DecideWork(k.Person, w.ID, "freed", "the agent "+k.Name+" was removed by "+by))
		}
	}
	if e.creditOf(k.ID, time.Now()) != nil {
		err = errors.Join(err, e.SetCredit(k.Person, core.Credit{Agent: k.ID}))
	}
	return err
}

// holds: the agent has this work now, so what it starts can count for it.
func (e *Engine) holds(k APIKey, id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	w, ok := e.shared.all[id]
	return ok && w.Holder == k.ID && !w.Ended() && w.State != core.WorkOpen
}

// workCosts is what tasks here used for each piece of work, at list price.
func (e *Engine) workCosts() map[string]float64 {
	out := map[string]float64{}
	for _, t := range e.Tasks() {
		if t.Spec.Work != "" {
			out[t.Spec.Work] += t.Usage.CostUSD + t.ChildCost
		}
	}
	return out
}

// WorkItem is a piece of work as an agent sees it.
type WorkItem struct {
	ID      string   `json:"work_id"`
	Title   string   `json:"title"`
	About   string   `json:"about,omitempty"`
	Project string   `json:"project,omitempty"`
	Status  string   `json:"status"` // free, taken, needs_person, to_look_at, done, dropped
	Next    string   `json:"next"`   // whose turn it is
	Yours   bool     `json:"yours"`
	Areas   []string `json:"areas,omitempty"`
	Until   string   `json:"held_until,omitempty"`
	SizeUSD float64  `json:"size_usd,omitempty"`
	AddedBy string   `json:"added_by"`
	Said    []string `json:"said,omitempty"` // newest last
}

func (e *Engine) workItem(k APIKey, w workKept, whole bool) WorkItem {
	now := time.Now()
	st, next := workStands(w.Work, now)
	x := WorkItem{ID: w.ID, Title: w.Title, Status: st, Next: next, Yours: w.Holder == k.ID && !w.Ended() && k.Agent != nil, Areas: w.Areas, SizeUSD: w.SizeUSD, AddedBy: w.MadeBy}
	if p, ok := e.cfg.Settings.Project(w.person, w.Project); ok {
		x.Project = p.Name
	}
	if w.State == core.WorkTaken {
		x.Until = w.Until
	}
	if whole {
		x.About = w.About
		for _, s := range lastOf(w.steps, 10) {
			if s.Note != "" {
				x.Said = append(x.Said, fmt.Sprintf("%s, %s %s: %s", at(s.TS).Local().Format("Jan 2 15:04"), s.By, s.What, s.Note))
			}
		}
	}
	return x
}

// workStands says how it stands and whose turn it is, in plain words.
func workStands(w core.Work, now time.Time) (status, next string) {
	switch {
	case quiet(w, now):
		return "free", "any agent; " + w.Held + " went quiet"
	case w.State == core.WorkOpen:
		return "free", "an agent"
	case w.State == core.WorkTaken:
		return "taken", w.Held
	case w.State == core.WorkAsks:
		return "needs_person", "the person"
	case w.State == core.WorkLook:
		return "to_look_at", "the person"
	}
	return w.State, "nobody"
}

// WorkList is what an agent is told of the list: what is under way or free, whole for
// what is its own, and the last few that ended.
type WorkList struct {
	Work   []WorkItem  `json:"work"`
	Credit *CreditLeft `json:"your_credit,omitempty"`
}

func (e *Engine) workList(k APIKey) WorkList {
	out := WorkList{Work: []WorkItem{}}
	if k.Agent != nil {
		out.Credit = e.creditOf(k.ID, time.Now())
	}
	var ended []workKept
	for _, w := range e.works(k.Person) {
		if !e.sees(k, w) {
			continue
		}
		if w.Ended() {
			ended = append(ended, w)
			continue
		}
		out.Work = append(out.Work, e.workItem(k, w, w.Holder == k.ID))
	}
	slices.SortFunc(ended, func(a, b workKept) int { return strings.Compare(b.changed, a.changed) })
	for _, w := range ended[:min(len(ended), 10)] {
		out.Work = append(out.Work, e.workItem(k, w, false))
	}
	return out
}

func (e *Engine) oneWork(k APIKey, id string) (WorkItem, error) {
	for _, w := range e.works(k.Person) {
		if w.ID == id && e.sees(k, w) {
			return e.workItem(k, w, true), nil
		}
	}
	return WorkItem{}, errNoWork
}
