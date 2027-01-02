package model

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
)

const (
	// A provider that is back this soon is waited for. Falling back for a hiccup
	// would spend money to save a minute.
	WorthWaiting = time.Minute
)

// Router picks a provider for each call and remembers how each one is doing.
type Router struct {
	path, secretsPath string
	now               func() time.Time
	http              *http.Client

	mu      sync.Mutex
	cfg     Config
	secrets map[string]string // provider id -> key
	state   map[string]*state
	// snapshot is cfg cloned for handing out, built once and dropped whenever
	// cfg changes. Config is asked for constantly, and cloning it is a JSON
	// round trip of the whole file each time.
	snapshot *Config
	version  uint64 // of cfg; a snapshot is only for the version it was built from
}

type state struct {
	checked  time.Time
	signedIn bool
	problem  string // why it is not
	expires  string
	until    time.Time // resting: a limit, or it keeps failing
	why      string
	down     bool // resting because it keeps failing
	fails    int
	mode     string // of a local server: ready, busy, asleep, down, unknown
	word     string // what its status said
	since    time.Time
	listed   listed
	drop     map[string]bool // request fields its server refuses
	calls    map[*context.CancelCauseFunc]bool
	// models resting on their own, by model name. The fields above rest the
	// whole provider; these rest one model of it, and its siblings on the
	// same server stay usable.
	models map[string]*modelRest
}

// modelRest is one model resting: the same bookkeeping as a provider's rest,
// kept apart so a sibling model is not rested with it.
type modelRest struct {
	until time.Time
	why   string
	down  bool // resting because it keeps failing
	fails int
}

// Status is how a provider is doing.
type Status struct {
	ID      string    `json:"id"`
	Name    string    `json:"name"`
	Owner   string    `json:"owner"`
	Billing string    `json:"billing"`
	Slots   int       `json:"slots"` // calls at once this provider admits (configured; never changed here)
	State   string    `json:"state"` // ready, untested, signed-out, resting, asleep, busy, down, off
	Detail  string    `json:"detail,omitempty"`
	Word    string    `json:"word,omitempty"` // its status page's own word
	Checked time.Time `json:"checked,omitzero"`
	Expires string    `json:"expires,omitempty"`
	// SharedSignIn: the sign-in folder is not one Zmora made for this
	// provider alone, so another program may share the sign-in and a
	// renewal can invalidate either copy. See Provider.SharedSignIn.
	SharedSignIn bool      `json:"shared_sign_in,omitempty"`
	Until        time.Time `json:"until,omitzero"`
	Since        time.Time `json:"since,omitzero"`
	// RestingModels are resting on their own while the provider itself is
	// usable; their siblings can still be called.
	RestingModels []string    `json:"resting_models,omitempty"`
	Models        []ModelInfo `json:"-"`
	Listed        time.Time   `json:"-"` // when it last said which models it has
}

// Open reads the configuration and the keys. Both may not exist yet.
func Open(path, secretsPath string) (*Router, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}
	r := &Router{path: path, secretsPath: secretsPath, now: time.Now, cfg: cfg, secrets: map[string]string{}, state: map[string]*state{}}
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.ResponseHeaderTimeout = 3 * time.Minute // time for a sleeping server to load its model
	r.http = &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("it redirects elsewhere; use the final address") // a key must not follow
	}}
	b, err := os.ReadFile(secretsPath)
	if err == nil {
		err = json.Unmarshal(b, &r.secrets)
	} else if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	r.loadLists()
	return r, err
}

func (r *Router) of(id string) *state {
	s := r.state[id]
	if s == nil {
		s = &state{drop: map[string]bool{}, calls: map[*context.CancelCauseFunc]bool{}, models: map[string]*modelRest{}}
		r.state[id] = s
	}
	return s
}

// ofModel is the rest bookkeeping for one model of a provider.
func (s *state) ofModel(model string) *modelRest {
	m := s.models[model]
	if m == nil {
		m = &modelRest{}
		s.models[model] = m
	}
	return m
}

// Config is the configuration in force. It is a cached snapshot, rebuilt only
// after the configuration changes (Update, or pinning a sign-in's account:
// the two places cfg is replaced, both through setConfig). The file on disk
// is read once, in Open; nothing re-reads it, so there is no outside change
// to notice.
//
// The snapshot is shared between callers and must be treated as read-only:
// changing it would change what everyone else sees, and race with them. To
// change the configuration, use Update, which hands its function a clone.
func (r *Router) Config() Config {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.snapshot == nil {
		c := r.cfg.clone()
		r.snapshot = &c
	}
	return *r.snapshot
}

// setConfig puts next in force and drops the cached snapshot, so the next
// Config rebuilds it. Callers hold r.mu.
func (r *Router) setConfig(next Config) {
	r.cfg, r.snapshot = next, nil
	r.version++
}

// HasKey reports whether a key is stored. The key itself is never handed out.
func (r *Router) HasKey(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secrets[id] != ""
}

// Discord is where a person's notices go, or nothing. It is a secret: whoever has
// it can post there.
func (r *Router) Discord(person string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secrets[discordKey+person]
}

// SetDiscord sets that address, or takes it away.
func (r *Router) SetDiscord(person, address string) error {
	if address != "" && !Webhook.MatchString(address) {
		return errors.New("that is not a Discord webhook address; it starts with https://discord.com/api/webhooks/")
	}
	return r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Discord = address != ""
		return nil
	}, map[string]string{discordKey + person: address})
}

// SetNotesChangelog fills in a person's knowledge-base changelog note
// when none was set, and says whether it did. A changelog already set is
// never changed here: which note records changes is the person's choice,
// but leaving it unset must not make every kb write fail with no way for
// the agent to fix it (measured live: kb_update refused, field unset).
func (r *Router) SetNotesChangelog(person, changelog string) (bool, error) {
	set := false
	err := r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		if c.People[i].Notes == nil || c.People[i].Notes.Changelog != "" {
			return nil
		}
		c.People = slices.Clone(c.People)
		n := *c.People[i].Notes
		n.Changelog = changelog
		c.People[i].Notes = &n
		set = true
		return nil
	}, nil)
	return set, err
}

// Update changes the configuration: all of it or nothing. keys holds new keys by
// provider; an empty one removes it.
func (r *Router) Update(change func(*Config) error, keys map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	next := r.cfg.clone()
	if err := change(&next); err != nil {
		return err
	}
	if err := next.check(); err != nil {
		return err
	}
	secrets := map[string]string{}
	for id, key := range r.secrets {
		secrets[id] = key
	}
	maps.Copy(secrets, keys)
	maps.DeleteFunc(secrets, func(id, key string) bool {
		_, ok := next.Provider(id)
		if who, is := strings.CutPrefix(id, discordKey); is {
			p, _ := next.Person(who)
			ok = p.Discord
		} else if who, is := hookOf(id); is {
			p, _ := next.Person(who)
			ok = p.Webhook != nil
		} else if keep, is := connectionKeeps(next, id); is {
			ok = keep
		} else if keep, is := ssoKeeps(next, id); is {
			ok = keep
		} else if keep, is := tellKeeps(next, id); is {
			ok = keep
		} else if keep, is := channelKeeps(next, id); is {
			ok = keep
		}
		return !ok || key == ""
	})
	// Keys first: a provider without its key is a message, a key without its
	// provider would be a leftover.
	if !maps.Equal(secrets, r.secrets) {
		if err := writeFile(r.secretsPath, secrets); err != nil {
			return err
		}
	}
	if err := saveConfig(r.path, next); err != nil {
		return err
	}
	for _, p := range next.Providers {
		old, _ := r.cfg.Provider(p.ID)
		if old.URL != p.URL || old.LoginDir != p.LoginDir || old.Account != p.Account || old.StatusURL != p.StatusURL || secrets[p.ID] != r.secrets[p.ID] {
			delete(r.state, p.ID) // what was known is about something else
		}
	}
	r.setConfig(next)
	r.secrets = secrets
	return nil
}

func (r *Router) Slots(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, _ := r.cfg.Provider(id)
	return p.Slots
}

// ModelCap is one model's own admission cap on a provider, if set.
func (r *Router) ModelCap(id, model string) (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, _ := r.cfg.Provider(id)
	n, ok := p.ModelSlots[model]
	return n, ok
}

// ViaCLI reports whether calls to this provider go through the Claude
// Code program, which has no native tool list.
func (r *Router) ViaCLI(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, _ := r.cfg.Provider(id)
	k, _ := KindOf(p.Kind)
	return k.Speaks == speakClaudeCode
}

// spillSuitable says whether this task may start on a smaller sibling
// model instead of the one its chain put first, and why or why not.
// The capability gate is core.SmallSuitable (measured Dec 30, 2026:
// format/tool/non-counting extraction at parity on a 9B at effort off,
// reasoning/counting/long-context not — blind overflow dropped mean
// score 0.97 to 0.83). On top of it sit the dispatch guards the brief
// alone cannot see: person-facing chat, work that already failed
// lower, and wide scope/skills queue for the routed model.
func spillSuitable(t core.Task, tier string) (bool, string) {
	sp := t.Spec
	if ok, why := core.SmallSuitable(sp, tier); !ok {
		return false, why
	}
	switch {
	case sp.Chat:
		return false, "person-facing chat"
	case sp.NeedsSend:
		return false, "may send"
	case sp.Failed != "" || sp.Attempts > 1:
		return false, "already failed lower"
	case len(sp.Scope) > 8 || len(sp.Skills) > 2:
		return false, "wide scope or many skills"
	}
	return true, ""
}

// ChooseSpill is Choose plus capability-split dispatch for a queued
// task. Two moves, both gated by spillSuitable, both same-provider
// only (same billing, so dispatch never spends where the chain would
// not), never on a locked task or an ask/stop chain:
//
//   - small-first: suitable work starts on a later, smaller sibling
//     step (smaller known context, or effort off where the first step
//     thinks) even when the big model is free — freeing big slots for
//     work only it can do, at measured parity and higher throughput.
//   - spill: when the first model is full, suitable work starts on a
//     sibling with room instead of queueing beside idle hardware.
//
// Unsuitable work does neither: it queues for its routed model,
// because overflow must not silently drop quality. A running task
// keeps its seat — queued=false is plain Choose. The second return
// is a dispatch note for the timeline/hold message ("small-first to
// nine: playbook extraction…", "waiting for a free caldera slot; not
// spilled: counting over many rows"), "" when nothing to say. A
// sibling whose known context cannot hold the estimated prompt plus
// room to answer is skipped.
func (r *Router) ChooseSpill(t core.Task, tier string, spent Spent, queued bool, full func(provider, model string) bool) (Choice, string, error) {
	first, err := r.Choose(t, tier, spent)
	if err != nil || !queued || t.Spec.Locked() {
		return first, "", err
	}
	r.mu.Lock()
	ch := r.cfg.Chain(t.Profile, tier)
	r.mu.Unlock()
	if ch.OnFallback != Tell {
		return first, "", nil
	}
	at := -1
	for i, s := range ch.Steps {
		if s.Provider == first.Provider && s.Model == first.Model {
			at = i
			break
		}
	}
	if at < 0 {
		return first, "", nil
	}
	suitable, why := spillSuitable(t, tier)
	firstFull := full(first.Provider, first.Model)
	if !suitable {
		if firstFull {
			return first, fmt.Sprintf("waiting for a free %s slot; not spilled: %s", first.Model, why), nil
		}
		return first, "", nil
	}
	est := (len(t.Spec.Goal)+len(t.Spec.Brief)+len(t.Spec.Remembered)+len(t.Spec.Noted))/4 + 1200
	for i := at + 1; i < len(ch.Steps); i++ {
		s := ch.Steps[i]
		if s.Provider != first.Provider || s.Model == first.Model || full(s.Provider, s.Model) {
			continue
		}
		if s.Context > 0 && est+2048 > s.Context {
			continue
		}
		if !firstFull {
			// Small-first only to a step that is actually the smaller
			// model: smaller known window, or thinking off where the
			// first step thinks. A same-size sibling is fallthrough,
			// not dispatch, and waits for a failure or a full house.
			smaller := (s.Context > 0 && ch.Steps[at].Context > 0 && s.Context < ch.Steps[at].Context) ||
				(s.Effort == "off" && ch.Steps[at].Effort != "off")
			if !smaller {
				continue
			}
		}
		if c, err := r.Pick(t, tier, i, spent); err == nil {
			c.Plan.FallbackFrom, c.Plan.FallbackWhy = "", ""
			_, gate := core.SmallSuitable(t.Spec, tier)
			if firstFull {
				return c, fmt.Sprintf("%s slots full, spilled to %s: %s", first.Model, c.Model, gate), nil
			}
			return c, fmt.Sprintf("small-first to %s: %s", c.Model, gate), nil
		}
	}
	if firstFull {
		return first, fmt.Sprintf("waiting for a free %s slot; small sibling full or too small", first.Model), nil
	}
	return first, "", nil
}

// Unavailable says why nothing can be called now.
type Unavailable struct {
	Why        string
	Hold       bool   // passes by itself; the task waits
	Ask        string // the provider that could take over if a person allows it
	OverBudget bool   // a daily budget is used up
	OverTask   bool   // the call could cost more than the task has left
}

func (u *Unavailable) Error() string { return u.Why }

// Choice is the call that would be made.
type Choice struct {
	Provider string
	Model    string
	Plan     core.Plan
}

func kindOfWork(tier string) string {
	if core.IsRole(tier) {
		return "work"
	}
	return "tier"
}

// Spent says what a person has spent today: on one provider, on one tier or, with "", on all.
type Spent func(person, provider, tier string) (float64, error)

// Choose returns the first step of the task's chain that can be used. A task
// locked to one provider and model (its person chose it with /models) uses
// that step and no other: no fall-through, no escalation, and a refusal says
// how to unlock. The embedding role is exempt. A local-only task (/local)
// may only use free steps, on whatever tier it runs.
func (r *Router) Choose(t core.Task, tier string, spent Spent) (Choice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if t.Spec.Locked() && tier != core.RoleEmbed {
		return r.chooseLocked(t, tier, spent)
	}
	ch := r.cfg.Chain(t.Profile, tier)
	if len(ch.Steps) == 0 {
		why := fmt.Sprintf("nothing is set up for the %s %s of %s", tier, kindOfWork(tier), t.Profile)
		if t.Spec.LocalOnly {
			why += ", and this chat is set to local only (/local off to change that)"
		}
		return Choice{}, &Unavailable{Why: why}
	}
	var why []string
	board := t.Spec.Lifetime == core.Board
	hold := false // nothing can be used, but that will change and nobody is kept waiting
	over, overTask := false, false
	skippedPaid := 0
	// Sensitive work is kept off free/local steps on every tier, not
	// only routed off the small ones: a worker chain that falls
	// through to the local model must not hand it the brief either
	// (core.SensitiveKeptLocal; an owner override, a lock or
	// local-only already cleared it). The harness's own role work
	// (title, summary, embedding) is exempt: it reads the task to
	// name and shorten it, and blocking it would break the task
	// around the sensitive brief rather than protect the brief.
	sensitive := !core.IsRole(tier) && core.SensitiveKeptLocal(t.Spec) != ""
	skippedFree := 0
	for i, s := range ch.Steps {
		p, _ := r.cfg.Provider(s.Provider)
		if t.Spec.LocalOnly && p.Bills() != Free {
			skippedPaid++
			continue
		}
		if sensitive && p.Bills() == Free {
			skippedFree++
			continue
		}
		problem, passes, modelOnly := r.problem(p, s.Model, r.now())
		if problem != "" {
			why = append(why, p.Name+": "+problem)
			// A hiccup is waited out. A machine lent to something else comes back
			// to the work on the board; a dead one may not, so that work moves on.
			// One model resting is never waited out while another step can run:
			// the next step may be its sibling on the same server, which is
			// exactly what resting only that model is for.
			if !modelOnly && (passes == inAMoment || (passes == whenFree && board)) {
				return Choice{}, &Unavailable{Why: why[len(why)-1], Hold: true}
			}
			hold = hold || passes == soon || (passes != "" && (board || t.Spec.ParentID == ""))
			continue
		}
		plan, problem := r.plan(p, s, t, tier, spent)
		if problem != "" {
			over = over || strings.Contains(problem, " is used and ")
			overTask = overTask || strings.HasPrefix(problem, taskMoney)
			why = append(why, p.Name+": "+problem)
			continue
		}
		if i > 0 {
			first, _ := r.cfg.Provider(ch.Steps[0].Provider)
			plan.FallbackFrom, plan.FallbackWhy = first.ID, strings.Join(why, "; ")
			if ch.OnFallback == Stop {
				return Choice{}, &Unavailable{Why: plan.FallbackWhy + ". This tier is set to stop rather than fall back", Hold: hold}
			}
			if ch.OnFallback == Ask && !t.FallbackOK {
				return Choice{}, &Unavailable{Why: fmt.Sprintf("%s. %s could take over if you allow it", plan.FallbackWhy, p.Name), Ask: p.Name}
			}
		}
		return Choice{Provider: p.ID, Model: s.Model, Plan: plan}, nil
	}
	if t.Spec.LocalOnly && skippedPaid > 0 && len(why) == 0 {
		return Choice{}, &Unavailable{Why: "this chat is set to local only (/local), and nothing free is set up for the " + tier + " " + kindOfWork(tier) + " of " + t.Profile + ". /local off lets it use the rest"}
	}
	if t.Spec.LocalOnly && len(why) > 0 {
		why = append(why, "this chat is set to local only (/local off to change that)")
	}
	if skippedFree > 0 {
		why = append(why, "sensitive work is kept off local/free models ("+core.SensitiveKeptLocal(t.Spec)+"); an owner override (sensitive_local_ok on a top-level brief, a model lock, or /local) is the way to run it there anyway")
	}
	return Choice{}, &Unavailable{Why: strings.Join(why, "; "), Hold: hold && !over && !overTask, OverBudget: over, OverTask: overTask && !over}
}

// chooseLocked plans the one step a locked task may use. Budgets are judged
// exactly as for a chain step, so a lock never spends past a cap; it just
// has nowhere else to go, and says so. Needs mu.
func (r *Router) chooseLocked(t core.Task, tier string, spent Spent) (Choice, error) {
	provider, model := t.Spec.LockedProvider, t.Spec.LockedModel
	unlock := ". This chat is locked to " + provider + "/" + model + " and will not move to another provider or model; /model auto unlocks it"
	p, ok := r.cfg.Provider(provider)
	if !ok {
		return Choice{}, &Unavailable{Why: "the provider this chat is locked to (" + provider + ") is not set up any more" + unlock}
	}
	if !p.MayUse(t.Profile) {
		return Choice{}, &Unavailable{Why: p.Name + " is not one " + t.Profile + " may use any more" + unlock}
	}
	// Borrow price, context and effort from a chain step that names this
	// model, if there is one; the provider's own list is the other source
	// plan() already consults for a price.
	step := Step{Provider: provider, Model: model}
	for _, tiers := range []map[string]Chain{r.cfg.Chains[t.Profile]} {
		for _, ch := range tiers {
			for _, s := range ch.Steps {
				if s.Provider == provider && s.Model == model {
					step = s
				}
			}
		}
	}
	if problem, passes, _ := r.problem(p, model, r.now()); problem != "" {
		hold := passes == inAMoment || (passes == whenFree && t.Spec.Lifetime == core.Board)
		return Choice{}, &Unavailable{Why: p.Name + ": " + problem + unlock, Hold: hold}
	}
	plan, problem := r.plan(p, step, t, tier, spent)
	if problem != "" {
		return Choice{}, &Unavailable{Why: p.Name + ": " + problem + unlock,
			OverBudget: strings.Contains(problem, " is used and "),
			OverTask:   strings.HasPrefix(problem, taskMoney)}
	}
	return Choice{Provider: p.ID, Model: model, Plan: plan}, nil
}

const taskMoney = "the task's own budget"

// TokensLeft keeps one answer within what the task's token budget has left, so
// that a long one cannot go past it. If less than MinTokens is left, it says why
// not to call: with less, a model that thinks may answer nothing. Work of the
// harness on a task, such as the judge's, looks at an answer already given and is
// not limited here.
func TokensLeft(t core.Task, tier string, plan *core.Plan) string {
	most := t.Spec.Budget.MaxTokens
	if most <= 0 || core.IsRole(tier) {
		return ""
	}
	left := most - t.Usage.TokensOut
	if left < MinTokens {
		return fmt.Sprintf("%s of %d tokens: %d are left, and an answer needs room for %d", taskMoney, most, max(0, left), MinTokens)
	}
	if plan.MaxTokens == 0 || plan.MaxTokens > left {
		plan.MaxTokens = left
	}
	return ""
}

// PickModel plans a call to the chain step naming this provider and
// model, if there is one and it can run now. It is the seat affinity a
// spilled task needs: admitted on the sibling model, its calls stay
// there instead of re-choosing the saturated first model every step.
func (r *Router) PickModel(t core.Task, tier, provider, model string, spent Spent) (Choice, bool) {
	if t.Spec.Locked() {
		return Choice{}, false
	}
	r.mu.Lock()
	steps := r.cfg.Chain(t.Profile, tier).Steps
	r.mu.Unlock()
	for i, s := range steps {
		if s.Provider == provider && s.Model == model {
			c, err := r.Pick(t, tier, i, spent)
			return c, err == nil
		}
	}
	return Choice{}, false
}

// Pick plans a call to one step of a chain, whatever comes before it.
func (r *Router) Pick(t core.Task, tier string, i int, spent Spent) (Choice, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	steps := r.cfg.Chain(t.Profile, tier).Steps
	if i < 0 || i >= len(steps) {
		return Choice{}, errors.New("there is no such step any more")
	}
	p, _ := r.cfg.Provider(steps[i].Provider)
	if !core.IsRole(tier) && core.SensitiveKeptLocal(t.Spec) != "" && p.Bills() == Free {
		return Choice{}, &Unavailable{Why: "sensitive work is kept off local/free models (" + core.SensitiveKeptLocal(t.Spec) + ")"}
	}
	why, _, _ := r.problem(p, steps[i].Model, r.now())
	var plan core.Plan
	if why == "" {
		plan, why = r.plan(p, steps[i], t, tier, spent)
	}
	if why != "" {
		return Choice{}, &Unavailable{Why: why}
	}
	return Choice{Provider: p.ID, Model: steps[i].Model, Plan: plan}, nil
}

const (
	inAMoment = "in a moment"
	whenFree  = "when it is free"
	whenUp    = "when it is up"
	soon      = "soon, if it recovers" // the next one takes over, but if there is none this is waited for
)

func clock(t time.Time) string { return t.Local().Format("Jan 2 15:04") }

// problem says why p cannot be called now, whether that passes by itself, and
// whether it is only the one model (modelOnly): then the chain falls through
// to its next step at once, sibling models included, instead of waiting.
// With model "", only what holds for the whole provider is said.
func (r *Router) problem(p Provider, model string, now time.Time) (why, passes string, modelOnly bool) {
	s := r.of(p.ID)
	switch {
	case p.ID == "":
		return "removed", "", false
	case p.Off:
		return "turned off", "", false
	case s.mode == "busy":
		return "busy (" + s.word + ")", whenFree, false
	case now.Before(s.until) && s.down && s.until.Sub(now) <= WorthWaiting:
		return s.why, soon, false
	case now.Before(s.until) && s.until.Sub(now) <= WorthWaiting:
		return s.why + ", back in under a minute", inAMoment, false
	case now.Before(s.until) && s.down:
		return s.why, whenUp, false
	case now.Before(s.until):
		return s.why + ", back " + clock(s.until), whenUp, false
	case s.mode == "down":
		return "not answering", whenUp, false
	case s.problem != "":
		return s.problem, "", false
	case !s.signedIn && p.needsCheck():
		return "not tested yet", "", false
	}
	if m := s.models[model]; model != "" && m != nil && now.Before(m.until) {
		why = model + ": " + m.why
		switch {
		case m.down && m.until.Sub(now) <= WorthWaiting:
			return why, soon, true
		case m.until.Sub(now) <= WorthWaiting:
			return why + ", back in under a minute", inAMoment, true
		case m.down:
			return why, whenUp, true
		default:
			return why + ", back " + clock(m.until), whenUp, true
		}
	}
	return "", "", false
}

// needsCheck: there is an account behind it, and nothing runs before it is known
// to be the right one.
func (p Provider) needsCheck() bool { return p.Bills() != Free }

// plan fills in what the call will use. For a metered one it also sets aside the
// most the call can cost and refuses if the day's budget does not hold that.
func (r *Router) plan(p Provider, s Step, t core.Task, tier string, spent Spent) (core.Plan, string) {
	k, _ := KindOf(p.Kind)
	plan := core.Plan{Provider: p.ID, Billing: p.Bills(), MaxTokens: s.MaxTokens, Temperature: s.Temperature, Effort: s.Effort}
	if k.Speaks != speakClaudeCode && plan.MaxTokens == 0 {
		plan.MaxTokens = DefaultTokens
	}
	if why := TokensLeft(t, tier, &plan); why != "" {
		return plan, why
	}
	if plan.Billing == Free && k.Speaks == speakOpenAI && plan.Temperature == nil {
		x := defaultLocalTemperature
		plan.Temperature = &x
	}
	if plan.Billing == Free {
		return plan, ""
	}
	if plan.Billing == Subscription && !t.Spec.Budget.ExplicitCost && (p.Owner == t.Profile || p.SharedDailyUSD == 0) {
		// A default/split cap does not block subscription work (see
		// core/budget.go): it is already paid for, and list-price
		// accounting starved split helpers. An explicit cap the caller
		// set is guarded below, at list price, before the call.
		return plan, ""
	}
	in, out := r.price(p, s)
	if (in == nil || out == nil) && plan.Billing == Subscription {
		in, out = listPrice(s.Model)
	}
	if in == nil || out == nil {
		if plan.Billing == Subscription {
			// PreflightBudget words the refusal; with no price the call
			// cannot be held to the explicit cap, so it does not run and
			// the chain falls through to a free step if it has one.
			return plan, core.PreflightBudget(t, plan, 0)
		}
		return plan, "no price is set, so its cost cannot be limited"
	}
	plan.PriceIn, plan.PriceOut = *in, *out
	// Two characters a token is on the safe side for text and code alike.
	size := len(system(t, true)) + len(transcript(t)) + 8192
	// A Claude Code call has no token cap of ours unless the step sets one;
	// reserve for a bounded answer so the estimate is not prompt-only. The
	// CLI's own --max-budget-usd (what is left of the cap) is the in-call
	// guard behind this estimate.
	outTokens := plan.MaxTokens
	if outTokens == 0 {
		outTokens = 4096
	}
	plan.ReservedUSD = (float64(size)/2*plan.PriceIn*cacheWrite + float64(outTokens)*plan.PriceOut) / 1e6
	if most := t.Spec.Budget.MaxCostUSD; most > 0 || t.Spec.Budget.ExplicitCost {
		// Counted the way the cap counts: list price for an explicit cap,
		// metered spend for a default one (core.BudgetSpent).
		left := most - t.BudgetSpent()
		// A shorter answer may still fit.
		if plan.ReservedUSD > left && plan.PriceOut > 0 {
			fits := int((left - float64(size)/2*plan.PriceIn*cacheWrite/1e6) / plan.PriceOut * 1e6)
			if fits = min(fits, outTokens); fits >= MinTokens {
				plan.MaxTokens = fits
				plan.ReservedUSD = (float64(size)/2*plan.PriceIn*cacheWrite + float64(fits)*plan.PriceOut) / 1e6
			}
		}
		// The refusal itself is core's pre-flight, so the model layer and
		// the task layer judge the same numbers the same way. Role work is
		// exempt from the token cap (see TokensLeft), so it is lifted here
		// and only the dollar check speaks.
		checked := t
		if core.IsRole(tier) {
			checked.Spec.Budget.MaxTokens = 0
		}
		if why := core.PreflightBudget(checked, plan, size/2); why != "" {
			return plan, why
		}
	}
	if plan.Billing == Subscription {
		if p.Owner == t.Profile || p.SharedDailyUSD == 0 {
			return plan, ""
		}
		used, err := spent(t.Profile, p.ID, "")
		if err != nil {
			return plan, "cannot tell what was spent today: " + err.Error()
		}
		if used+plan.ReservedUSD > p.SharedDailyUSD {
			return plan, fmt.Sprintf("daily share of $%.2f: $%.2f is used and this call could cost $%.2f", p.SharedDailyUSD, used, plan.ReservedUSD)
		}
		return plan, ""
	}
	if plan.Billing != Metered {
		return plan, ""
	}
	type limit struct {
		usd                  float64
		provider, tier, name string
	}
	caps := []limit{{r.cfg.DailyUSD[t.Profile], "", "", "daily budget"}}
	if p.Owner != t.Profile {
		caps = append(caps, limit{p.SharedDailyUSD, p.ID, "", "daily share"})
	}
	if usd := r.cfg.Chain(t.Profile, tier).DailyUSD; usd > 0 {
		caps = append(caps, limit{usd, "", tier, "daily limit for this work"})
	}
	for _, c := range caps {
		if c.usd <= 0 {
			return plan, "charges by use, and no " + c.name + " is set"
		}
		used, err := spent(t.Profile, c.provider, c.tier)
		if err != nil {
			return plan, "cannot tell what was spent today: " + err.Error()
		}
		if used+plan.ReservedUSD > c.usd {
			return plan, fmt.Sprintf("%s of $%.2f: $%.2f is used and this call could cost $%.2f", c.name, c.usd, used, plan.ReservedUSD)
		}
	}
	return plan, ""
}

// listPrice is the public list price of a subscription model alias, dollars
// per million tokens in/out, for holding an explicit cap to account before
// the call. Conservative (the dearer generation of each alias) so the
// estimate errs toward refusing a paid call and falling through to free.
// A price the person entered on the step, or the provider lists, wins.
func listPrice(model string) (in, out *float64) {
	name, _, _ := strings.Cut(strings.ToLower(model), "[")
	var pair [2]float64
	switch {
	case strings.Contains(name, "opus"):
		pair = [2]float64{15, 75}
	case strings.Contains(name, "sonnet"):
		pair = [2]float64{3, 15}
	case strings.Contains(name, "haiku"):
		pair = [2]float64{1, 5}
	default:
		return nil, nil
	}
	return &pair[0], &pair[1]
}

// BudgetFallthrough: a task whose tier cannot run within its dollar budget
// (its own cap, explicit or default, or a daily cap — every step refused by
// the pre-flight for money) falls through to the helpers tier when that tier
// has a free step that can run now, instead of blocking or escalating to a
// dearer tier because of the cap. Used at dispatch and again mid-task when
// a budget block lands. It says the tier to run on and why, or "" to stay.
// Chains and routing config are read, never changed.
func (r *Router) BudgetFallthrough(t core.Task, tier string, spent Spent) (string, string) {
	if t.Spec.Locked() {
		return "", "" // locked work stops at its budget; it never falls through
	}
	if tier == core.TierHelpers || core.IsRole(tier) || t.Spec.IsLead() {
		return "", ""
	}
	if _, err := r.Choose(t, tier, spent); err == nil {
		return "", "" // its own tier can run within the budget
	} else {
		var no *Unavailable
		if !errors.As(err, &no) || !no.OverTask && !no.OverBudget {
			return "", "" // unavailable for another reason; not a budget fallthrough
		}
	}
	c, err := r.Choose(t, core.TierHelpers, spent)
	if err != nil || c.Plan.Billing != Free {
		return "", ""
	}
	return core.TierHelpers, fmt.Sprintf("the budget cannot cover a paid call on the %s tier, so it runs on the helpers tier, on a free model, instead of escalating or stopping", tier)
}

// price is what the person entered, else what the provider itself lists.
func (r *Router) price(p Provider, s Step) (in, out *float64) {
	if s.PriceIn != nil && s.PriceOut != nil {
		return s.PriceIn, s.PriceOut
	}
	for _, m := range r.of(p.ID).listed.Models {
		if m.ID == s.Model {
			return cmp.Or(s.PriceIn, m.PriceIn), cmp.Or(s.PriceOut, m.PriceOut)
		}
	}
	return s.PriceIn, s.PriceOut
}

// Rest keeps a provider out of use, also when restored from the log.
func (r *Router) Rest(id string, until time.Time, why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rest(r.of(id), until, why, false)
}

// RestModel keeps one model of a provider out of use; its siblings stay
// usable. Also for restoring from the log: a recorded Problem with a Model
// is restored with this, one without with Rest.
func (r *Router) RestModel(id, model string, until time.Time, why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.restModel(r.of(id), model, until, why, false)
}

func (r *Router) rest(s *state, until time.Time, why string, down bool) {
	if until.After(s.until) {
		s.until, s.why, s.down = until, why, down
	}
}

func (r *Router) restModel(s *state, model string, until time.Time, why string, down bool) {
	if m := s.ofModel(model); until.After(m.until) {
		m.until, m.why, m.down = until, why, down
	}
}

// restProblem rests what a Problem is about: the one model it names, or the
// whole provider when it names none.
func (r *Router) restProblem(s *state, p *Problem) {
	if p.Model != "" {
		r.restModel(s, p.Model, p.Until, p.Why, false)
	} else {
		r.rest(s, p.Until, p.Why, false)
	}
}

// Statuses lists every provider in the order it was added.
func (r *Router) Statuses() []Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []Status{}
	for _, p := range r.cfg.Providers {
		out = append(out, r.statusOf(p))
	}
	return out
}

func (r *Router) statusOf(p Provider) Status {
	s, now := r.of(p.ID), r.now()
	st := Status{ID: p.ID, Name: p.Name, Owner: p.Owner, Billing: p.Bills(), Slots: p.Slots, State: "ready", Word: s.word,
		Checked: s.checked, Expires: s.expires, Since: s.since, Models: s.listed.models(), Listed: s.listed.At,
		SharedSignIn: p.SharedSignIn()}
	why, _, _ := r.problem(p, "", now)
	st.Detail = why
	for name, m := range s.models {
		if now.Before(m.until) {
			st.RestingModels = append(st.RestingModels, name)
		}
	}
	slices.Sort(st.RestingModels)
	switch {
	case p.Off:
		st.State = "off"
	case s.mode == "busy", s.mode == "asleep", s.mode == "down":
		st.State = s.mode
	case now.Before(s.until):
		st.State, st.Until = "resting", s.until
		if s.down {
			st.State = "down"
		}
	case s.problem != "":
		st.State = "signed-out"
	case s.checked.IsZero():
		st.State = "untested"
	}
	return st
}

// Check asks a provider who it is and whether it works, and returns the models
// it has. It costs nothing, but it wakes a server that sleeps.
func (r *Router) Check(ctx context.Context, id string) (Status, error) { return r.check(ctx, id, true) }

// check asks for the models of a sign-in only if somebody wants them now, or once a day.
func (r *Router) check(ctx context.Context, id string, wanted bool) (Status, error) {
	r.mu.Lock()
	wanted = wanted || r.now().Sub(r.of(id).listed.At) > 24*time.Hour
	p, ok := r.cfg.Provider(id)
	key, bin := r.secrets[id], r.cfg.Claude
	r.mu.Unlock()
	if !ok {
		return Status{}, errors.New("no such provider")
	}
	k, _ := KindOf(p.Kind)
	var who SignIn
	var models []ModelInfo
	var err error
	switch {
	case k.Speaks == speakClaudeCode:
		if who, err = identify(ctx, bin, p); err == nil && wanted {
			models = claudeModels(ctx, bin, p)
		}
	case k.Key == "required" && key == "":
		err = errors.New("no key is stored")
	default:
		models, err = r.list(ctx, p, k, key, true)
	}
	if ctx.Err() != nil {
		return Status{}, ctx.Err()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if now, _ := r.cfg.Provider(id); now.URL != p.URL || now.LoginDir != p.LoginDir || now.Account != p.Account || r.secrets[id] != key {
		return r.statusOf(now), errors.New("it was changed meanwhile")
	}
	s := r.of(id)
	s.checked = r.now()
	if err == nil && who.Account != "" {
		err = r.pin(id, who.Account)
	}
	var away *unreachable
	if errors.As(err, &away) {
		// Not reaching it says nothing about the account.
		r.rest(s, r.now().Add(2*WorthWaiting), away.Error(), true)
		return r.statusOf(p), err
	}
	s.signedIn, s.problem, s.expires = err == nil, "", who.Expires
	if err != nil {
		s.problem = err.Error()
		return r.statusOf(p), err
	}
	if s.fails = 0; s.down {
		s.until, s.why, s.down = time.Time{}, "", false
	}
	r.learnList(s, models, true)
	if s.mode == "down" || s.mode == "asleep" {
		s.mode, s.since = "ready", r.now()
	}
	return r.statusOf(p), nil
}

// pin remembers whose sign-in it is the first time, so that a later sign-in as
// somebody else is noticed. Nobody can use an account that is another person's.
func (r *Router) pin(id, account string) error {
	i := slices.IndexFunc(r.cfg.Providers, func(p Provider) bool { return p.ID == id })
	for _, o := range r.cfg.Providers {
		if o.Owner != r.cfg.Providers[i].Owner && strings.EqualFold(o.Account, account) {
			return errors.New("this account is in use by somebody else here")
		}
	}
	if r.cfg.Providers[i].Account != "" {
		return nil
	}
	next := r.cfg.clone()
	next.Providers[i].Account = account
	if err := saveConfig(r.path, next); err != nil {
		return err
	}
	r.setConfig(next)
	return nil
}

// Explain says how a person's chain is doing: what is wrong with each step, and
// which would be used now, or -1.
func (r *Router) Explain(person, tier string, spent Spent) (problems []string, using int, why string) {
	t := core.Task{Profile: person, Spec: core.Spec{Lifetime: core.Ephemeral}}
	c, err := r.Choose(t, tier, spent)
	if err != nil {
		why = err.Error()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	using = -1
	for i, s := range r.cfg.Chain(person, tier).Steps {
		p, _ := r.cfg.Provider(s.Provider)
		problem, _, _ := r.problem(p, s.Model, r.now())
		if problem == "" {
			_, problem = r.plan(p, s, t, tier, spent)
		}
		problems = append(problems, problem)
		if err == nil && using < 0 && problem == "" && s.Provider == c.Provider && s.Model == c.Model {
			using = i
		}
	}
	return problems, using, why
}

// CheckAll checks every account. Servers without one are left to Poll, and one
// that sleeps is left alone.
func (r *Router) CheckAll(ctx context.Context) []Status {
	var wg sync.WaitGroup
	for _, p := range r.Config().Providers {
		if !p.Off && p.needsCheck() {
			wg.Go(func() { r.check(ctx, p.ID, false) })
		}
	}
	wg.Wait()
	return r.Statuses()
}

// Mode is what a local server is up to.
type Mode struct {
	Provider string `json:"provider"`
	Mode     string `json:"mode"` // ready, busy, asleep, down, unknown
	Word     string `json:"word,omitempty"`
}

// Poll looks at local servers without waking them and returns what changed. When
// one is lent out, calls still running on it are ended at once.
func (r *Router) Poll(ctx context.Context) []Mode {
	var wg sync.WaitGroup
	var changed []Mode
	for _, p := range r.Config().Providers {
		if k, _ := KindOf(p.Kind); p.Off || !k.Local || (p.StatusURL == "" && (p.Sleeps || p.needsCheck())) {
			continue
		}
		wg.Go(func() {
			if m, ok := r.look(ctx, p); ok {
				r.mu.Lock()
				changed = append(changed, m)
				r.mu.Unlock()
			}
		})
	}
	wg.Wait()
	return changed
}

func (r *Router) look(ctx context.Context, p Provider) (Mode, bool) {
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	m := Mode{Provider: p.ID, Mode: "ready"}
	if p.StatusURL == "" {
		k, _ := KindOf(p.Kind)
		r.mu.Lock()
		key := r.secrets[p.ID]
		r.mu.Unlock()
		models, err := r.list(reqCtx, p, k, key, false)
		var away *unreachable
		if errors.As(err, &away) {
			m.Mode = "down"
		} else if err == nil {
			r.mu.Lock()
			r.learnList(r.of(p.ID), models, false)
			r.of(p.ID).checked = r.now()
			r.mu.Unlock()
		}
	} else if word, err := r.readStatus(reqCtx, p); err != nil {
		m.Mode = "unknown" // the page is down; the server itself may be fine
	} else if m.Word = word; slices.Contains(p.BusyWhen, word) {
		m.Mode = "busy"
	} else if slices.Contains(p.AsleepWhen, word) {
		m.Mode = "asleep"
	}
	if ctx.Err() != nil {
		return m, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.of(p.ID)
	if s.mode == m.Mode && s.word == m.Word {
		return m, false
	}
	changed := s.mode != m.Mode
	if changed {
		s.since = r.now()
	}
	s.mode, s.word = m.Mode, m.Word
	if changed && m.Mode == "busy" {
		for stop := range s.calls {
			(*stop)(errLentOut)
		}
	} else if changed && m.Mode == "ready" && s.down {
		s.until, s.fails, s.down = time.Time{}, 0, false
	}
	return m, changed
}

var errLentOut = errors.New("the server is busy with something else now")

func (r *Router) readStatus(ctx context.Context, p Provider) (string, error) {
	hr, err := http.NewRequestWithContext(ctx, "GET", p.StatusURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := r.http.Do(hr)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var v any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&v); err != nil {
		return "", err
	}
	for name := range strings.SplitSeq(p.StatusField, ".") {
		m, _ := v.(map[string]any)
		if v = m[name]; v == nil {
			return "", fmt.Errorf("no field %s in the status", p.StatusField)
		}
	}
	return fmt.Sprint(v), nil
}

// Call makes the call that Choose planned. A panic while reading one reply is
// that call failing, never the daemon dying: an open job is asked again after
// a restart, so a panic here crash-loops the whole machine (Dec 30).
func (r *Router) Call(ctx context.Context, t core.Task, req core.ModelRequested) (rep Reply, err error) {
	defer func() {
		if x := recover(); x != nil {
			rep, err = Reply{}, fmt.Errorf("reading the reply of %s went wrong inside Zmora (%v); the call failed, nothing else stopped", req.Model, x)
		}
	}()
	r.mu.Lock()
	p, ok := r.cfg.Provider(req.Provider)
	key, bin := r.secrets[p.ID], r.cfg.Claude
	r.mu.Unlock()
	if !ok || !p.MayUse(t.Profile) { // checked again here: this is where it would leak
		return Reply{}, fmt.Errorf("provider %q is not available to %s", req.Provider, t.Profile)
	}
	timeout := DefaultTimeoutS * time.Second
	if p.TimeoutS > 0 {
		timeout = time.Duration(p.TimeoutS) * time.Second
	}
	ctx, done := context.WithTimeout(ctx, timeout)
	defer done()
	callCtx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	r.mu.Lock()
	r.of(p.ID).calls[&stop] = true
	r.mu.Unlock()

	k, _ := KindOf(p.Kind)
	switch k.Speaks {
	case speakClaudeCode:
		rep, err = callClaude(callCtx, bin, p, t, req, r.now())
	case speakAnthropic:
		rep, err = r.callAnthropic(callCtx, p, key, t, req)
	default:
		rep, err = r.callOpenAI(callCtx, p, k, key, t, req)
	}
	r.learnWindow(p.ID, rep.Model, rep.window)
	// A hard failure with no result reports no usage at all (Claude Code
	// dying, an Anthropic reply breaking off). Recording plain zero would
	// say the call used nothing; it may well have read the whole prompt.
	// Count what was sent, the same rough size the reserve is counted
	// from, and mark it estimated so no reader takes it for measured.
	if err != nil && !free(err) && rep.Usage.TokensIn == 0 && rep.Usage.TokensOut == 0 {
		rep.Usage.TokensIn = (len(system(t, true)) + len(transcript(t)) + 8192) / 2
		rep.Usage.Estimated = true
	}
	if req.Billing == Metered {
		rep.Usage.CostUSD = cost(rep.Usage, req.Plan)
		if err != nil && rep.Usage.TokensOut == 0 && !free(err) {
			rep.Usage.CostUSD = req.ReservedUSD // unknown, so count the most it can be
			rep.Usage.Estimated = true
		}
	} else if req.Billing == Free {
		rep.Usage.CostUSD = 0
	}
	return rep, r.judge(ctx, p, req.Model, rep, err, context.Cause(callCtx) == errLentOut, &stop)
}

// judge keeps the books on how the provider and the model that was asked are
// doing, and turns a failure that is theirs into a Problem. A failure about
// the one model rests that model only, so the chain falls through to the next
// step — a sibling on the same server included. A failure about the account
// or reaching the server at all rests the provider, as before.
func (r *Router) judge(ctx context.Context, p Provider, model string, rep Reply, err error, lentOut bool, stop *context.CancelCauseFunc) error {
	var away *unreachable
	if errors.As(err, &away) && p.StatusURL != "" && ctx.Err() == nil {
		r.look(ctx, p) // it may just have been lent out or put to sleep
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.of(p.ID)
	delete(s.calls, stop)
	if rep.Rest != nil {
		r.restProblem(s, rep.Rest)
	}
	var gone *Problem
	switch {
	case err == nil:
		s.fails = 0
		if m := s.models[model]; m != nil {
			m.fails = 0
		}
		if s.mode == "asleep" || s.mode == "down" {
			s.mode, s.since = "ready", r.now()
		}
		if s.checked.IsZero() {
			s.checked = r.now() // doing work is the best test there is
		}
		return nil
	case errors.As(err, &gone):
		if gone.LoggedOut {
			s.signedIn, s.problem = false, gone.Why // until a check says otherwise
		} else {
			r.restProblem(s, gone)
		}
		return gone
	case lentOut || (away != nil && s.mode == "busy"):
		// The machine itself is lent out: every model on it is.
		return &Problem{Provider: p.ID, Until: r.now(), Why: errLentOut.Error()}
	case away != nil && away.onlyModel && model != "":
		m := s.ofModel(model)
		if m.fails++; m.fails < 2 {
			return err // once can be chance; try again
		}
		until := r.now().Add(min(30*time.Second<<min(m.fails-2, 5), 10*time.Minute))
		r.restModel(s, model, until, away.Error(), true)
		return &Problem{Provider: p.ID, Model: model, Until: until, Why: away.Error()}
	case away != nil:
		if s.fails++; s.fails < 2 {
			return err // once can be chance; try again
		}
		until := r.now().Add(min(30*time.Second<<min(s.fails-2, 5), 10*time.Minute))
		r.rest(s, until, away.Error(), true)
		return &Problem{Provider: p.ID, Until: until, Why: away.Error()}
	}
	return err
}
