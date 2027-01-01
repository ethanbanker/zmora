package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// Full-access observability: what an owner's full-access seat may read about
// the whole installation, read-only — the people and their seats with access
// levels and budgets, the schedules, the disk, and each knowledge base's path
// and mount state. Plain seats and non-owners get none of it, and revoking
// Full revokes it on the next request, because the key is looked up every
// time. Nothing secret is in it: no keys, hashes, tokens, passwords, webhook
// addresses or personas, only access and budgets.

// fullSeat reports whether this key is an owner's full-access seat, the only
// seat observability is for.
func (e *Engine) fullSeat(k APIKey) bool {
	return k.Agent != nil && k.Agent.Full && e.ownerPerson(k.Person)
}

// auditObservability puts a full seat's look at the whole installation in the
// record, like its other full-access acts.
func (e *Engine) auditObservability(k APIKey) error {
	if e.store == nil {
		return nil // a test engine with no record
	}
	return e.noteChange(k.Person, "the agent %s read full observability (people, seats, schedules, disk, knowledge bases)", k.Name)
}

type seatView struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Person         string  `json:"person"`
	Rights         Rights  `json:"rights"` // in force: Full implies the rest
	Made           string  `json:"made,omitempty"`
	Used           string  `json:"used,omitempty"`
	LinkEnds       string  `json:"link_ends,omitempty"` // a link is waiting to be used; the link itself never shows
	SpentToday     float64 `json:"spent_today_usd"`
	SpentEstimated bool    `json:"spent_today_estimated,omitempty"` // some usage behind SpentToday was estimated
	HeldUSD        float64 `json:"held_usd"`
	Running        int     `json:"running_tasks"`
}

type kbView struct {
	Person    string `json:"person"`
	Folder    string `json:"folder"`
	Changelog string `json:"changelog,omitempty"`
	Private   int    `json:"private_folders"` // how many, never which
	Exists    bool   `json:"exists"`
	IsDir     bool   `json:"is_dir"`
	Mounted   bool   `json:"mounted"` // its own filesystem, not just a folder of its parent's
	Readable  bool   `json:"readable"`
	// State is the one word for what this folder is right now: ok,
	// empty, missing, not_a_folder or unreadable. Empty is its own
	// state, never ok: a mount that did not come up leaves an empty
	// folder behind, and notes written there would split from the
	// real knowledge base without anything saying so.
	State   string `json:"state"`
	Entries int    `json:"entries"` // names in the folder, when it can be read
	Detail  string `json:"detail,omitempty"`
}

type personView struct {
	Name      string     `json:"name"`
	Owner     bool       `json:"owner"`
	DailyUSD  *float64   `json:"daily_usd"` // none: nothing that charges by use runs
	Seats     []seatView `json:"seats"`
	Notes     *kbView    `json:"knowledge_base,omitempty"`
	Approvals string     `json:"approvals"`
	// YoloUntil is when YOLO ends, or ended (then Approvals is "ask" and
	// YoloEnded says so, so the expiry is never read as a plain ask).
	YoloUntil  string         `json:"yolo_until,omitempty"`
	YoloEnded  bool           `json:"yolo_ended,omitempty"`
	TaskCounts map[string]int `json:"tasks_by_state"`
}

type scheduleView struct {
	ID          string `json:"id"`
	Person      string `json:"person"`
	Name        string `json:"name"`
	Cron        string `json:"cron,omitempty"`
	Zone        string `json:"zone,omitempty"`
	Kind        string `json:"kind"`
	Enabled     bool   `json:"enabled"`
	Once        string `json:"once,omitempty"`
	NextRun     string `json:"next_run,omitempty"` // when it next fires (the ticker's own due time); empty when off
	LastRun     string `json:"last_run,omitempty"`
	LastTask    string `json:"last_task,omitempty"`
	LastOutcome string `json:"last_outcome,omitempty"`
	// The brief and a reminder's text stay out of observability: they are the
	// person's words. A full seat managing schedules may ask for them.
	Text  string          `json:"text,omitempty"`
	Brief json.RawMessage `json:"brief,omitempty"`
}

type diskView struct {
	What        string  `json:"what"`
	Path        string  `json:"path"`
	TotalBytes  int64   `json:"total_bytes"`
	FreeBytes   int64   `json:"free_bytes"`
	AvailBytes  int64   `json:"available_bytes"`
	UsedPercent float64 `json:"used_percent"`
	Detail      string  `json:"detail,omitempty"`
}

type observability struct {
	People         []personView   `json:"people"`
	Seats          []seatView     `json:"seats"` // every agent seat, whoever it works for
	Schedules      []scheduleView `json:"schedules"`
	Disk           []diskView     `json:"disk"`
	KnowledgeBases []kbView       `json:"knowledge_bases"`
	// KnowledgeBaseChanges is the kb audit trail (newest first), and
	// AlwaysAllows the standing always-allow grants: both used to be
	// visible only on web pages (the changelog note, Rules), so an
	// agent could neither see what it had changed nor what a person
	// had always allowed.
	KnowledgeBaseChanges []kbChangeView `json:"knowledge_base_changes"`
	AlwaysAllows         []grantView    `json:"always_allows"`
}

func diskOf(what, path string) diskView {
	d := diskView{What: what, Path: path}
	var fs syscall.Statfs_t
	if err := syscall.Statfs(path, &fs); err != nil {
		d.Detail = err.Error()
		return d
	}
	d.TotalBytes = int64(fs.Blocks) * fs.Bsize
	d.FreeBytes = int64(fs.Bfree) * fs.Bsize
	d.AvailBytes = int64(fs.Bavail) * fs.Bsize
	if d.TotalBytes > 0 {
		d.UsedPercent = 100 * float64(d.TotalBytes-d.FreeBytes) / float64(d.TotalBytes)
	}
	return d
}

func (e *Engine) knowledgeBase(person string, folder, changelog string, private int) kbView {
	kb := kbView{Person: person, Folder: folder, Changelog: changelog, Private: private}
	fi, err := os.Stat(folder)
	if err != nil {
		kb.State, kb.Detail = "missing", err.Error()
		return kb
	}
	kb.Exists, kb.IsDir = true, fi.IsDir()
	if !kb.IsDir {
		kb.State = "not_a_folder"
		kb.Detail = "it is a file, not a folder"
		return kb
	}
	if kb.IsDir {
		if names, err := os.ReadDir(folder); err == nil {
			kb.Readable, kb.Entries = true, len(names)
			if len(names) == 0 {
				kb.State = "empty"
				kb.Detail = "the folder is there but empty: either a knowledge base nobody has written in yet, or its mount did not come up and this empty folder is standing in for it — notes written now would go here, not to the real one"
			} else {
				kb.State = "ok"
			}
		} else {
			kb.State, kb.Detail = "unreadable", err.Error()
		}
		// A mount of its own (a NAS share, say) is a different device than
		// the folder above it; a plain folder is not.
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			if up, err := os.Stat(filepath.Dir(folder)); err == nil {
				if ust, ok := up.Sys().(*syscall.Stat_t); ok {
					kb.Mounted = st.Dev != ust.Dev
				}
			}
		}
	}
	return kb
}

// observabilityOf builds the whole picture. Callers check fullSeat first.
func (e *Engine) observabilityOf() observability {
	cfg := e.cfg.Settings.Config()
	out := observability{People: []personView{}, Seats: []seatView{}, Schedules: []scheduleView{},
		Disk: []diskView{}, KnowledgeBases: []kbView{}, KnowledgeBaseChanges: []kbChangeView{},
		AlwaysAllows: []grantView{}}
	out.KnowledgeBaseChanges = append(out.KnowledgeBaseChanges, e.kbChanges("", 20)...)
	out.AlwaysAllows = append(out.AlwaysAllows, e.grantViews("")...)
	var seats []APIKey
	if e.agentsAll != nil {
		seats = e.agentsAll()
	}
	byPerson := map[string][]seatView{}
	for _, k := range seats {
		if k.Agent == nil {
			continue
		}
		sp := e.agentSpent(k.ID)
		v := seatView{ID: k.ID, Name: k.Name, Person: k.Person, Rights: k.Agent.all(),
			Made: k.Made, Used: k.Used, SpentToday: sp.Today, SpentEstimated: sp.Estimated, HeldUSD: sp.Held, Running: sp.Running}
		if k.Link != "" {
			v.LinkEnds = k.LinkEnds
		}
		out.Seats = append(out.Seats, v)
		byPerson[k.Person] = append(byPerson[k.Person], v)
	}
	slices.SortFunc(out.Seats, func(a, b seatView) int {
		return strings.Compare(a.Person+"/"+a.Name, b.Person+"/"+b.Name)
	})
	counts := map[string]map[string]int{}
	for _, t := range e.Tasks() {
		if counts[t.Profile] == nil {
			counts[t.Profile] = map[string]int{}
		}
		counts[t.Profile][t.State]++
	}
	for _, p := range cfg.People {
		v := personView{Name: p.Name, Owner: p.Owner, Seats: byPerson[p.Name],
			TaskCounts: counts[p.Name]}
		if v.Seats == nil {
			v.Seats = []seatView{}
		}
		if v.TaskCounts == nil {
			v.TaskCounts = map[string]int{}
		}
		if usd, ok := cfg.DailyUSD[p.Name]; ok {
			v.DailyUSD = &usd
		}
		if set, mode := e.ModeOf(p.Name); mode != "" {
			v.Approvals = mode
			if mode == core.ModeYolo {
				v.YoloUntil = set.Until
			}
		} else {
			v.Approvals = "ask"
			if yoloEnded(set, mode) {
				v.YoloUntil, v.YoloEnded = set.Until, true
			}
		}
		if p.Notes != nil && p.Notes.Folder != "" {
			kb := e.knowledgeBase(p.Name, p.Notes.Folder, p.Notes.Changelog, len(p.Notes.Private))
			v.Notes = &kb
			out.KnowledgeBases = append(out.KnowledgeBases, kb)
		}
		out.People = append(out.People, v)
	}
	for _, s := range e.Schedules("") {
		v := scheduleViewOf(s)
		v.Text, v.Brief = "", nil // observability never carries the person's words
		out.Schedules = append(out.Schedules, v)
	}
	if e.cfg.DataDir != "" {
		out.Disk = append(out.Disk, diskOf("zmora data", e.cfg.DataDir))
	}
	seen := map[string]bool{}
	for _, kb := range out.KnowledgeBases {
		if kb.Exists && !seen[kb.Folder] {
			seen[kb.Folder] = true
			out.Disk = append(out.Disk, diskOf("knowledge base of "+kb.Person, kb.Folder))
		}
	}
	return out
}

func (s *web) observabilityRoute(m *http.ServeMux) {
	m.HandleFunc("GET /api/v1/admin/observability", func(w http.ResponseWriter, r *http.Request) {
		k := usedKey(r)
		if !s.e.fullSeat(k) {
			refuse(w, 403, "this is for an owner's full-access seat; an owner can give full access under People")
			return
		}
		if err := s.e.auditObservability(k); err != nil {
			refuse(w, 500, "the look could not be put in the record, so it was not answered")
			return
		}
		reply(w, 200, s.e.observabilityOf())
	})
}

// platformState is what GET /api/v1/platform and the platform tool say. A
// full-access seat of an owner also gets the observability picture in it.
func (e *Engine) platformState(ctx context.Context, person string, k *APIKey) map[string]any {
	cfg := e.cfg.Settings.Config()
	site := cfg.Public()
	_, mode := e.ModeOf(person)
	type prov struct {
		Name   string `json:"name"`
		State  string `json:"state"`
		Slots  int    `json:"slots"`
		Detail string `json:"detail,omitempty"`
		// SignInExpires is when a subscription sign-in ends (RFC 3339), so
		// the date is visible long before the warning ladder (a week out); empty when
		// the provider has no sign-in or does not say when it ends.
		SignInExpires string `json:"sign_in_expires,omitempty"`
		// SignInWarning: the sign-in ends inside the warning window
		// (or already has), so a reader need not do date arithmetic
		// on SignInExpires to know it needs a person before then.
		SignInWarning bool `json:"sign_in_warning,omitempty"`
		// SignInShared: the folder is not one Zmora made for this
		// provider alone; another program may share the sign-in.
		SignInShared bool     `json:"sign_in_shared,omitempty"`
		Models       []string `json:"models,omitempty"`
	}
	var provs []prov
	for _, st := range e.model.Statuses() {
		p := prov{Name: st.Name, State: st.State, Slots: st.Slots, Detail: st.Detail, SignInExpires: st.Expires, SignInShared: st.SharedSignIn}
		if ends := at(st.Expires); st.State != "off" && !ends.IsZero() && time.Until(ends) < expiryWarning {
			p.SignInWarning = true
		}
		for _, md := range st.Models {
			p.Models = append(p.Models, md.ID)
		}
		provs = append(provs, p)
	}
	chains := map[string][]string{}
	for tier, ch := range cfg.Chains[person] {
		for _, st := range ch.Steps {
			chains[tier] = append(chains[tier], st.Model)
		}
	}
	// effective is every kind of work as it will actually run, the harness's
	// own small jobs included: a role with no chain of its own follows a
	// tier, and that derived route is the answer to "what names my tasks,
	// what reads my memory" — the saved chains above do not say it.
	type effStep struct {
		Provider string `json:"provider"`
		Name     string `json:"provider_name,omitempty"`
		Model    string `json:"model"`
		// ModelDisplay is Model as people read it (display_name or
		// known-model label); Model stays the routing id.
		ModelDisplay string `json:"model_display,omitempty"`
		Billing      string `json:"billing"`
		Context      int    `json:"context,omitempty"`
		Slots        int    `json:"slots,omitempty"`
	}
	type effChain struct {
		On      *bool     `json:"on,omitempty"`      // roles only: whether the work is done at all
		Follows string    `json:"follows,omitempty"` // the tier whose chain it uses, when it has none of its own
		Steps   []effStep `json:"steps"`
	}
	effective := map[string]effChain{}
	work := slices.Clone(model.Tiers)
	for _, r := range model.Roles {
		work = append(work, r.ID)
	}
	for _, tier := range work {
		ch := cfg.Chain(person, tier)
		ec := effChain{Follows: cfg.Follows(person, tier), Steps: []effStep{}}
		if _, isRole := model.RoleOf(tier); isRole {
			on := cfg.Does(person, tier)
			ec.On = &on
		}
		for _, st := range ch.Steps {
			prov, _ := cfg.Provider(st.Provider)
			ec.Steps = append(ec.Steps, effStep{Provider: st.Provider, Name: prov.Name, Model: st.Model,
				ModelDisplay: st.Display(), Billing: prov.Bills(), Context: st.Context, Slots: prov.Slots})
		}
		effective[tier] = ec
	}
	text, _ := e.hostStatus(ctx, person)
	execution := "sandboxed"
	if e.ownerPerson(person) {
		execution = "trusted unless a task asks to be sandboxed"
	}
	counts := map[string]int{}
	for _, t := range e.Tasks() {
		if t.Profile != person && !e.ownerPerson(person) {
			continue
		}
		if k != nil && k.Agent != nil && !k.Agent.Full && t.Profile != person {
			continue
		}
		counts[t.State]++
	}
	waiting, longestWait := e.slotTotals(person)
	slots, helpersRule := e.slotState(person)
	out := map[string]any{
		"version": cmp.Or(e.cfg.Build.Version, "dev"), "commit": e.cfg.Build.Commit,
		"address": site.Address, "open": site.Open, "approvals": cmp.Or(mode, "ask"),
		"approvals_detail": e.approvalsDetail(person),
		"helper":           HostHere(), "providers": provs, "chains": chains, "effective_chains": effective, "status": text,
		"execution": execution, "tasks_by_state": counts,
		"waiting_for_slot": waiting, "longest_slot_wait_seconds": longestWait,
		"prompt_first_call": e.promptFirstCall(), "delegation": e.delegationStats(person),
		"helpers_concurrent_rule": helpersRule, "slots": slots,
		"update": map[string]any{"helper_here": HostHere(),
			"check": "POST /api/v1/admin/host/update_check with full access; the answer lands in the record and on the Machines page"},
		"docs": map[string]string{"guide": "/api/v1/guide", "platform": "/api/v1/platform",
			"timeline": "/api/v1/tasks/ID/timeline", "tasks": "/api/v1/tasks",
			"observability": "/api/v1/admin/observability (full access only)"},
	}
	if stale := e.kbStaleNotes(person, time.Now()); len(stale) > 0 {
		// Notes the platform disagrees with, or nobody has touched: said
		// here so an agent fixes them (kb_update) instead of reading them
		// as true. Capped; kb_list flags every one.
		if len(stale) > 20 {
			stale = stale[:20]
		}
		out["knowledge_base_stale"] = stale
	}
	owner := e.ownerPerson(person) && (k == nil || k.Agent == nil || k.Agent.Full)
	if blocked := e.blockedCards(person, owner); len(blocked) > 0 {
		out["blocked_on_card"] = blocked
	}
	if plugins := e.pluginSummary(person); len(plugins) > 0 {
		out["plugins"] = plugins
	}
	if changes := e.kbChanges(person, 10); len(changes) > 0 {
		out["knowledge_base_changes"] = changes
	}
	if grants := e.grantViews(person); len(grants) > 0 {
		out["always_allows"] = grants
	}
	if errs := e.driveErrors(); len(errs) > 0 {
		out["drive_errors"] = errs
	}
	if k != nil && k.Agent != nil {
		out["you"] = e.self(*k)
		if e.fullSeat(*k) {
			out["observability"] = e.observabilityOf()
		}
	}
	return out
}

// timelineOf is one task's timeline as the API, MCP and the task_timeline
// tool all show it.
func (e *Engine) timelineOf(t core.Task) (map[string]any, error) {
	evs, err := e.EventsOf(t)
	if err != nil {
		return nil, err
	}
	steps := e.displaySteps(routeOf(evs))
	if blocked := e.blockedOn(t); blocked != "" {
		steps = append(steps, RouteStep{TS: stamp(time.Now()), Kind: "blocked", Detail: blocked})
	}
	var cost, children, metered, childMetered float64
	estimated := t.Usage.Estimated || t.ChildEstimated
	for _, st := range steps {
		switch st.Kind {
		case "model":
			cost, metered = cost+st.CostUSD, metered+st.MeteredUSD
		case "returned":
			children, childMetered = children+st.CostUSD, childMetered+st.MeteredUSD
		}
		estimated = estimated || st.UsageEstimated
	}
	// cost_usd is list price; metered_usd is money actually spent (free and
	// subscription work lists a price but spends nothing as it runs).
	slots, helpersRule := e.slotState(t.Profile)
	return map[string]any{"task": e.apiTaskOf(e.soFar(t)), "timeline": steps,
		"helpers_concurrent_rule": helpersRule, "slots": slots,
		"routes": e.routesLineOf(evs), "model_cost_usd": cost,
		"children_cost_usd": children, "total_cost_usd": cost + children,
		"model_metered_usd": metered, "children_metered_usd": childMetered,
		"total_metered_usd": metered + childMetered, "usage_estimated": estimated}, nil
}

// descendants are the ids of every helper under t, however deep.
func (e *Engine) descendants(t core.Task) map[string]bool {
	out := map[string]bool{}
	var walk func(core.Task)
	walk = func(x core.Task) {
		for _, s := range x.Steps {
			for _, c := range s.Children {
				if c.ID == "" || out[c.ID] {
					continue
				}
				out[c.ID] = true
				if kid, ok := e.Task(c.ID); ok {
					walk(kid)
				}
			}
		}
	}
	walk(t)
	return out
}

// recordLine is the harness's own line under a finished task that was blocked
// and retried: the version, the routes and the cost as the record has them at
// completion, so a summary written before the block cannot leave them stale.
// It is empty for a task that never blocked.
func (e *Engine) recordLine(t core.Task) string {
	evs, err := e.EventsOf(t)
	if err != nil {
		return ""
	}
	retried := false
	for _, ev := range evs {
		if ev.Type == core.EvTaskBlocked || ev.Type == core.EvBudgetExceeded || ev.Type == core.EvTaskResolved {
			retried = true
			break
		}
	}
	if !retried {
		return ""
	}
	return e.recordWords(t, evs)
}

func (e *Engine) recordWords(t core.Task, evs []core.Event) string {
	var routes []string
	approvals := 0
	seen := map[string]bool{}
	add := func(evs []core.Event) {
		for _, r := range strings.Split(e.routesLineOf(evs), " · ") {
			if r != "" && !seen[r] {
				seen[r] = true
				routes = append(routes, r)
			}
		}
		for _, st := range routeOf(evs) {
			if st.Kind == "approval" && strings.HasPrefix(st.Approval, "asked") {
				approvals++
			}
		}
	}
	add(evs)
	for id := range e.descendants(t) {
		if kid, ok := e.Task(id); ok {
			if kevs, err := e.EventsOf(kid); err == nil {
				add(kevs)
			}
		}
	}
	if len(routes) == 0 {
		routes = []string{"no model step in the record"}
	}
	est := ""
	if t.Usage.Estimated || t.ChildEstimated {
		est = " (includes estimated usage: a provider reported none, so the cost is not exact)"
	}
	return fmt.Sprintf("\n\n— Recorded by Zmora when this finished, from the record and not the model's memory: version %s; routes: %s; cost $%.3f in all ($%.3f this task, $%.3f helpers)%s; approval cards asked: %d.",
		cmp.Or(e.cfg.Build.Version, "dev"), strings.Join(routes, " · "),
		t.Usage.CostUSD+t.ChildCost, t.Usage.CostUSD, t.ChildCost, est, approvals)
}

// deterministicSummary stands in when rewriting a stale summary failed: the
// work passed its checks, so the task completes with the harness's record
// instead of words written before the block.
func (e *Engine) deterministicSummary(t core.Task) string {
	evs, _ := e.EventsOf(t)
	return "The work finished and passed its checks, but writing the final summary again failed, so this is Zmora's own record instead of the summary written before this task was blocked and retried." +
		e.recordWords(t, evs)
}
