package daemon

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"zmora/internal/core"
	"zmora/internal/model"
)

// An agent from outside has an account of its own: a key with limits. It works for one
// person, whose models it uses, and sees only what it started itself. What it may do is
// checked here, when its brief comes in, and holds for everything that brief leads to.

const (
	agentsDir = "agents"       // the folders of agents, inside their person's
	linkLasts = 24 * time.Hour // a link that nobody used is worth nothing after this
	leastUSD  = 0.02           // less is not enough for one step of anything
	mostUSD   = 10_000
)

// Rights are what an agent may do. A field that is not there is a no.
type Rights struct {
	Files    bool    `json:"files,omitempty"`    // make and change files
	Web      bool    `json:"web,omitempty"`      // read web pages
	Send     bool    `json:"send,omitempty"`     // ask to send something out; a person still says yes each time
	Memory   bool    `json:"memory,omitempty"`   // be told what is remembered, and add to it
	Whole    bool    `json:"whole,omitempty"`    // work in all of its person's folder, not only in its own
	Logs     bool    `json:"logs,omitempty"`     // read the record of what happened; owners only can give it
	Settings bool    `json:"settings,omitempty"` // read and change settings as its person; owners only
	Full     bool    `json:"full,omitempty"`     // everything: all tasks, logs, settings, files, memory, host and update; owners only
	TaskUSD  float64 `json:"task_usd"`           // most for one task, at list price
	DayUSD   float64 `json:"day_usd"`            // most in a day, at list price
	Ends     string  `json:"ends,omitempty"`     // when the account stops; "" is never
	// External: this seat is an agent that lives elsewhere (Duet, a
	// cloud agent). Work handed to it (@mention, delegate brief) does
	// not run on a model here: it waits in the seat's inbox until the
	// agent claims it with its key, reports progress, and completes
	// or fails it. Without it, a seat is internal: delegation runs
	// here under its rights, folder and budget.
	External bool `json:"external,omitempty"`
	// Webhook is an https address pinged (task id only, never the
	// brief) when work lands in an external seat's inbox, so the
	// agent need not poll. Empty is poll-only.
	Webhook string `json:"webhook,omitempty"`
}

// all: Full implies every other right, at check time only. Stored rights keep
// Full alone (postedRights does not expand it), so unchecking Full in People
// takes the implied rights away on the next request.
func (g Rights) all() Rights {
	if g.Full {
		g.Files, g.Web, g.Send, g.Memory, g.Whole, g.Logs, g.Settings = true, true, true, true, true, true, true
	}
	return g
}

func (g Rights) problem() error {
	for _, x := range []float64{g.TaskUSD, g.DayUSD} {
		if math.IsNaN(x) || x < leastUSD || x > mostUSD {
			return fmt.Errorf("say how much it may use for one task and in a day, from $%.2f", leastUSD)
		}
	}
	if g.TaskUSD > g.DayUSD {
		return errors.New("the limit for one task cannot be higher than the one for a day")
	}
	if g.Webhook != "" {
		if _, err := model.HookAddress(g.Webhook); err != nil {
			return err
		}
	}
	return nil
}

// over: the account has run out.
func (g *Rights) over(now time.Time) bool { return g != nil && g.Ends != "" && !now.Before(at(g.Ends)) }

// own is the agent's folder inside its person's. The id keeps two agents with names
// that look alike apart.
func (k APIKey) own() string {
	if k.Agent.all().Whole {
		return ""
	}
	s := strings.Trim(strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return unicode.ToLower(r)
		}
		return '-'
	}, k.Name), "-")
	return path.Join(agentsDir, strings.Trim(s[:min(len(s), 30)], "-")+"-"+k.ID[:6])
}

// mine: the key may see and touch this task. A program's key can do so with all of its
// person's; an agent only with what it started, and what came of that.
func (k APIKey) mine(t core.Task) bool {
	return k.Agent == nil || k.Agent.Full || t.Spec.Agent != nil && t.Spec.Agent.ID == k.ID
}

func newSecret(prefix string) string {
	raw := make([]byte, 32)
	rand.Read(raw)
	return prefix + base64.RawURLEncoding.EncodeToString(raw)
}

// addAgent makes an account and the link code that turns into its key, once.
func (k *keyStore) addAgent(person, name string, g Rights) (string, APIKey, error) {
	name, err := keyName(name)
	if err = errors.Join(err, g.problem()); err != nil {
		return "", APIKey{}, err
	}
	id := make([]byte, 8)
	rand.Read(id)
	code := newSecret("za_")
	x := APIKey{ID: hex.EncodeToString(id), Person: person, Name: name, Made: stamp(time.Now()), Agent: &g, Link: keyHash(code), LinkEnds: stamp(time.Now().Add(linkLasts))}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return "", APIKey{}, k.err
	}
	if slices.ContainsFunc(k.keys, func(o APIKey) bool { return o.Person == person && strings.EqualFold(o.Name, name) }) {
		return "", APIKey{}, fmt.Errorf("there is a key or an agent called %s already", name)
	}
	return code, x, k.save(append(slices.Clone(k.keys), x))
}

// relink makes a new link for an agent. Its key works until the link is used.
func (k *keyStore) relink(may func(APIKey) bool) (code string, x APIKey, err error) {
	code = newSecret("za_")
	x, err = k.change(may, func(x *APIKey) error {
		x.Link, x.LinkEnds = keyHash(code), stamp(time.Now().Add(linkLasts))
		return nil
	})
	return code, x, err
}

// change edits the one agent for which may is true.
func (k *keyStore) change(may func(APIKey) bool, do func(*APIKey) error) (APIKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return APIKey{}, k.err
	}
	keys := slices.Clone(k.keys)
	for i := range keys {
		if keys[i].Agent != nil && may(keys[i]) {
			g := *keys[i].Agent
			keys[i].Agent = &g
			if err := do(&keys[i]); err != nil {
				return APIKey{}, err
			}
			return keys[i], k.save(keys)
		}
	}
	return APIKey{}, errNoAgent
}

var errNoAgent = errors.New("there is no such agent")

var errLink = errors.New("this link does not work: it was used already, it is older than a day, or it was taken back. Ask for a new one")

func linked(code string) func(APIKey) bool {
	h := keyHash(code)
	return func(x APIKey) bool { return x.Link != "" && same(h, x.Link) && time.Now().Before(at(x.LinkEnds)) }
}

// redeem turns a link code into the agent's key. The code is worth nothing afterwards,
// and neither is the key the agent had before.
func (k *keyStore) redeem(code string) (string, APIKey, error) {
	key := newSecret("zk_")
	x, err := k.change(linked(code), func(x *APIKey) error {
		if x.Agent.over(time.Now()) {
			return errLink
		}
		x.Hash, x.Link, x.LinkEnds = keyHash(key), "", ""
		return nil
	})
	if err != nil {
		return "", APIKey{}, errLink
	}
	return key, x, nil
}

// Spent is what an agent used today, and what its running tasks may still use.
type Spent struct {
	Today, Held float64
	Estimated   bool // some of Today's usage was estimated, not measured
	Running     int  // open tasks holding budget
	Working     int  // of those, actually running now (not queued in an inbox)
}

func (e *Engine) agentSpent(id string) (s Spent) {
	y, m, d := time.Now().Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
	for _, t := range e.Tasks() {
		if t.Spec.Agent == nil || t.Spec.Agent.ID != id {
			continue
		}
		if !t.Terminal() || !at(t.UpdatedAt).Before(day) {
			s.Today += t.Usage.CostUSD // each its own, so that nothing is counted twice
			s.Estimated = s.Estimated || t.Usage.Estimated
		}
		if !t.Terminal() && (t.Spec.ParentID == "" || t.Spec.Lifetime == core.Board) {
			s.Running++
			if t.State == core.StateRunning {
				s.Working++
			}
			s.Held += max(0, t.Spec.Budget.MaxCostUSD-t.Usage.CostUSD-t.ChildCost)
		}
	}
	return s
}

// allowed is the capabilities a brief under this seat may hold.
func (g Rights) allowed() []string {
	g = g.all()
	ok := []string{"read", "work"}
	if g.Full {
		// A full-access seat's brief may hold everything an owner's chat
		// holds, this machine and connecting accounts included.
		ok = append(ok, "web-read", core.ClassExternalRead, core.ClassExternalWrite, "memory", core.CapAccounts, core.CapHost, core.CapConnect)
	}
	for _, x := range []struct {
		on  bool
		cap []string
	}{{g.Web, []string{"web-read", core.ClassExternalRead}}, {g.Send, []string{core.ClassExternalWrite}}, {g.Memory, []string{"memory"}}} {
		if x.on {
			ok = append(ok, x.cap...)
		}
	}
	return ok
}

// intersect bounds a brief to what the seat was given: capabilities, notes
// and file changes beyond its rights are dropped, recorded in sp.Dropped
// and noted in the brief itself, and the task goes on without them. A
// brief is never refused whole for an optional capability the seat lacks
// — a chat turn carries the person's notes by default, so "@duet hello"
// used to die on notes the person never asked the seat to use. What still
// refuses is reaching another person's things (reachesOthers, checked by
// the caller): that is not an optional capability, it is somebody else's.
func (g Rights) intersect(sp *core.Spec, seat string) {
	g = g.all()
	ok := g.allowed()
	var dropped []string
	sp.Capabilities = slices.DeleteFunc(sp.Capabilities, func(c string) bool {
		if has(ok, c) {
			return false
		}
		dropped = append(dropped, "capabilities: "+c+" (this agent was not given it)")
		return true
	})
	if !g.Memory && len(sp.Notes)+len(sp.NotesWrite) > 0 {
		dropped = append(dropped, "notes: an agent without memory cannot use anybody's notes")
		sp.Notes, sp.NotesWrite = nil, nil
	}
	if !g.Files && sp.Output != "" && sp.Output != core.ReadOnly {
		dropped = append(dropped, "output: this agent may not change files, so the task is read-only")
		sp.Output, sp.ChangesNothing, sp.OwnCopy = core.ReadOnly, true, false
	}
	if len(dropped) == 0 {
		return
	}
	sp.Dropped = append(sp.Dropped, dropped...)
	sp.Brief += "\n\n(Note from the harness: " + strings.Join(dropped, "; ") +
		" — dropped because @" + seat + " was not given it. Do the rest without it, and say so if it mattered.)"
}

// CreateByKey admits a brief a program sent with a key. The task says so, in the log.
func (e *Engine) CreateByKey(k APIKey, raw json.RawMessage) (string, error) {
	sp, bad := core.ParseBrief(raw)
	return e.startByKey(k, sp, bad)
}

// startByKey admits a task for a key, inside the limits of the agent if it is one's.
func (e *Engine) startByKey(k APIKey, sp core.Spec, bad []string) (string, error) {
	if k.Person == "" {
		return "", errors.New("a key belongs to a person")
	}
	sp.ByKey = k.Name
	if k.Agent != nil && !(k.Agent.Full && e.ownerPerson(k.Person)) {
		// sensitive_local_ok is an owner's override; a plain agent
		// seat cannot grant it to itself (delegate.go strips it
		// from model-written briefs the same way).
		sp.SensitiveLocalOK = false
	}
	if sp.Budget.MaxCostUSD < 0 {
		// A brief refuses this in ParseBrief; Ask and MCP build the spec
		// themselves, and a negative cap read as no cap at all downstream
		// (most > 0), so it must be refused here, on every key path.
		return "", BriefError{"budget.max_usd: a budget cannot be negative"}
	}
	if k.Agent == nil {
		return e.admit(k.Person, sp, bad)
	}
	e.allowance.Lock() // two at once must not both get what is left
	defer e.allowance.Unlock()
	g := k.Agent.all()
	if strings.TrimSpace(sp.Output) == "" {
		sp.Output = core.ReadOnly
	}
	sp.ChangesNothing = sp.ChangesNothing || !g.Files
	g.intersect(&sp, k.Name)
	bad = append(bad, reachesOthers(sp, core.Spec{})...)
	sp.Agent = &core.ByAgent{ID: k.ID, Name: k.Name, Folder: k.own(), Memory: g.Memory, Full: k.Agent.Full} // Full: own() is the whole folder
	if k.Agent.Full && e.ownerPerson(k.Person) && !sp.Sandboxed {
		// Full access of an owner runs trusted, with the owner's default
		// capabilities, so its helpers can inherit them. Sandboxed in the
		// brief still wins, and budget caps are unchanged below. The
		// capabilities are inherited, not needed: routing must not force
		// the orchestrator tier for a send this task never asked to make.
		sp.CapsInherited = true
		for _, c := range ownerCaps {
			if c == core.CapHost && !HostHere() {
				continue
			}
			if !has(sp.Capabilities, c) {
				sp.Capabilities = append(sp.Capabilities, c)
			}
		}
	}
	bad = append(bad, e.placed(k, &sp)...)
	s := e.agentSpent(k.ID)
	left := g.DayUSD - s.Today - s.Held
	switch asked := sp.Budget.MaxCostUSD; {
	case left < leastUSD:
		bad = append(bad, fmt.Sprintf("budget: the $%.2f for today are used or held by %d running tasks; it goes on tomorrow, or when one of them ends", g.DayUSD, s.Running))
	case asked > g.TaskUSD:
		bad = append(bad, fmt.Sprintf("budget: this agent may use at most $%.2f for one task", g.TaskUSD))
	case asked > left:
		bad = append(bad, fmt.Sprintf("budget: only $%.2f of today's $%.2f are left", left, g.DayUSD))
	case asked == 0:
		sp.Budget.MaxCostUSD = math.Floor(min(g.TaskUSD, left)*100) / 100
	}
	return e.admit(k.Person, sp, bad)
}

// Ask is a task in an agent's own words, for one that does not write briefs.
type Ask struct {
	Request string `json:"request"`
	Title   string `json:"title,omitempty"`
	Files   bool   `json:"files,omitempty"`
	Web     bool   `json:"web,omitempty"`
	Send    bool   `json:"send,omitempty"`
	Harder  bool   `json:"harder,omitempty"`
	// Sandboxed asks for the jail even where the task would run trusted
	// (an owner's full-access seat): for untrusted code.
	Sandboxed bool    `json:"sandboxed,omitempty"`
	Check     string  `json:"check,omitempty"` // a command that must succeed before the task counts as done
	MaxUSD    float64 `json:"max_usd,omitempty"`
	// Attach names files that were sent before, each by the "file" that answered then.
	Attach []string `json:"attach,omitempty"`
	Work   string   `json:"work_id,omitempty"` // what it is a part of, of the shared list
}

func (e *Engine) AskByKey(k APIKey, a Ask) (string, error) {
	if strings.TrimSpace(a.Request) == "" {
		return "", BriefError{"request: say what should be done"}
	}
	// A full seat is not gated by the toggles — its rights come from the
	// seat (startByKey) — but the toggles still say what this task needs.
	// Forcing Files/Web/Send on made every full-seat task send-capable,
	// which routed it to the orchestrator tier and paid a ~7.6k-token first
	// call before delegating (measured Dec 29), even for work that sends
	// nothing and changes no files.
	sp := ScheduleForm{Goal: a.Title, Brief: a.Request, Scope: ".", Files: a.Files, Web: a.Web, Send: a.Send, Verification: a.Check}.spec()
	sp.Sandboxed = a.Sandboxed
	sp.Budget.MaxCostUSD = a.MaxUSD
	if a.MaxUSD > 0 {
		sp.Budget.ExplicitCost = true // max_usd is a promise: list price counts, subscription included
	}
	if a.Harder {
		sp.Tier = core.TierDeep
	}
	files, err := e.attach(k.Person, k.Name, nil, a.Attach)
	if err != nil {
		return "", BriefError{"attach: " + err.Error()}
	}
	sp.Attached = files
	if sp.Work = a.Work; a.Work != "" && !e.holds(k, a.Work) {
		return "", BriefError{"work_id: take that work first"}
	}
	return e.startByKey(k, sp, nil)
}

// FollowByKey goes on from a task that ended, with the rights that one had, as far as
// the agent still has them.
func (e *Engine) FollowByKey(k APIKey, t core.Task, text string) (string, error) {
	sp, err := following(t, text)
	if err != nil {
		return "", BriefError{err.Error()}
	}
	if e.holds(k, t.Spec.Work) {
		sp.Work = t.Spec.Work
	}
	return e.startByKey(k, sp, nil)
}

// AnswerByKey answers the question a task ended its turn with. Only that: whatever
// asks for a yes, or for somebody to look at what happened, waits for a person.
func (e *Engine) AnswerByKey(ctx context.Context, k APIKey, t core.Task, text string) error {
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("say what the answer is")
	}
	if k.Agent == nil {
		return errors.New("a key for programs cannot answer questions; an agent with an account of its own can answer those of its own tasks")
	}
	note := core.Ends(text, 8000)
	return e.resolve(ctx, t.ID, core.Resolved{Decision: core.ResolveRetry, By: k.Person, Note: note, Agent: k.Name}, func(t core.Task) error {
		if st, _ := outside(t); st != asksAgent || !k.mine(t) {
			return errors.New("this task has no question that you can answer")
		}
		return nil
	})
}

// How a task stands, for whoever started it from outside.
const (
	asksAgent  = "needs_answer" // it asks something its agent can answer
	asksPerson = "needs_person" // somebody has to say yes, or look, in the web page
)

// outside is a task's state in words that need no knowledge of how it works in here,
// and one sentence with it.
func outside(t core.Task) (state, note string) {
	switch {
	case t.Spec.External && t.State == core.StateBlocked && t.Reason == core.ReasonPerson:
		// Only the person can answer an outside agent's question;
		// another agent answering it would be answering itself.
		return asksPerson, waitingForAgent(t)
	case t.Spec.External && !t.Terminal():
		if t.Claim != nil {
			return "working", waitingForAgent(t)
		}
		return "queued", waitingForAgent(t)
	case t.State == core.StateQueued:
		return "queued", liveStatus(t, liveFacts{})
	case t.State == core.StateWaiting:
		return asksPerson, waitsFor(t)
	case t.State == core.StateBlocked && !core.Settled(t):
		return "working", "A stronger model takes over."
	case t.State == core.StateBlocked && t.Reason == core.ReasonWorker:
		return asksAgent, core.Asked(t)
	case t.State == core.StateBlocked:
		return asksPerson, whyStopped(t)
	case t.State == core.StateDone:
		return "done", ""
	case t.State == core.StateFailed:
		return "failed", whyStopped(t)
	case t.State == core.StateKilled:
		return "stopped", t.Detail
	}
	return "working", liveStatus(t, liveFacts{})
}

// waitsFor says exactly what a waiting task wants a yes for, and why it is asked.
func waitsFor(t core.Task) string {
	var a *core.Approval
	if n := len(t.Steps); n > 0 {
		for _, c := range t.Steps[n-1].Calls() {
			if c != nil && c.Approval != nil && c.Approval.Decision == "" {
				a = c.Approval
			}
		}
	}
	if a == nil {
		return "It wants to do something that needs a yes from a person."
	}
	what := a.Tool
	var in struct{ Command, URL, Action, Address, Version, To string }
	json.Unmarshal(a.Input, &in)
	switch {
	case in.Command != "":
		what += ": " + core.Ends(in.Command, 300)
	case in.URL != "":
		what += " " + core.Ends(in.URL, 300)
	case in.Action != "":
		what += " " + strings.TrimSpace(in.Action+" "+in.Address+in.Version)
	case len(a.Command) > 0:
		what += ": " + core.Ends(strings.Join(a.Command, " "), 300)
	}
	why := map[string]string{
		core.ClassWork:          "it changes files, and your rules ask before that",
		core.ClassExternalRead:  "it reads the web, and your rules ask before that, or the address is not one it was given",
		core.ClassExternalWrite: "it reaches out of this machine (sends, pushes, or changes something elsewhere): asked every time",
		core.ClassDestructive:   "it deletes or cannot be undone: asked every time",
		core.ClassSpend:         "it spends money: asked every time",
		core.ClassHost:          "it changes this machine",
	}[a.Class]
	if why == "" {
		why = "it is " + a.Class
	}
	until := ""
	if a.ExpiresAt != "" {
		until = " Nothing runs unless a person says yes, in the web page, before " + a.ExpiresAt + "."
	}
	return "Needs a yes for " + what + " (" + a.Class + ": " + why + ")." + until
}

func whyStopped(t core.Task) string {
	s := uiStuckOf(t).Title
	if s != "" && t.Detail != "" {
		s += ": "
	}
	return s + t.Detail
}

// stopAgent stops everything an agent still has running.
func (e *Engine) stopAgent(by string, k APIKey) (n int, err error) {
	for _, t := range e.Tasks() {
		if t.Spec.Agent == nil || t.Spec.Agent.ID != k.ID || t.Terminal() {
			continue
		}
		if now, _ := e.Task(t.ID); now.Terminal() {
			continue // it ended with the one it was part of
		}
		x := e.Kill(t.ID, core.Killed{By: by, Reason: "the agent " + k.Name + " was removed"})
		var late rejected
		if x == nil {
			n++
		} else if !errors.As(x, &late) {
			err = errors.Join(err, x)
		}
	}
	return n, err
}

// keyOwner: who may see and remove a key from the web pages.
func keyOwner(me model.Person, k APIKey) bool { return me.Owner || k.Person == me.Name }
