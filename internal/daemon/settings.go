package daemon

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/store"
)

// Pages for providers, fallback order, budgets, people and the first run.

func (s *web) kinds(me model.Person) (out []ProviderKind) {
	for _, k := range model.Kinds {
		if !k.Local || me.Owner {
			out = append(out, kindOf(k))
		}
	}
	return out
}

func kindOf(k model.Kind) ProviderKind {
	return ProviderKind{ID: k.ID, Name: k.Name, Description: k.Description, Billing: k.Billing, OwnerOnly: k.Local, KeyURL: k.KeyURL, Note: k.Note}
}

const (
	byUse   = "It charges by use"
	forFree = "It is free to use"
)

// providerFields is the form for a provider. A stored key is never put in it.
func (s *web) providerFields(k model.Kind, p model.Provider) (out []SetupField) {
	add := func(f SetupField) { out = append(out, f) }
	num := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	add(SetupField{Name: "name", Label: "What to call it", Type: "text", Value: cmp.Or(p.Name, k.Name), Required: true, Help: "To tell your providers apart."})
	if k.Local {
		add(SetupField{Name: "url", Label: "Address", Type: "url", Value: p.URL, Placeholder: "http://127.0.0.1:8080/v1", Required: true})
	}
	if k.Key != "" {
		add(SetupField{Name: "key", Label: "API key", Type: "secret", Saved: s.e.cfg.Settings.HasKey(p.ID), Required: k.Key == "required", Help: "Stored in a file on this machine that only its user can read. It is never shown again."})
	}
	if k.Billing == "" {
		v := ""
		if p.Billing != "" {
			v = forFree
			if p.Billing == model.Metered {
				v = byUse
			}
		}
		add(SetupField{Name: "billing", Label: "What it costs", Type: "select", Options: []string{byUse, forFree}, Value: v, Required: true})
	}
	if k.Billing == model.Subscription {
		add(SetupField{Name: "login_dir", More: true, Label: "Claude Code settings folder", Type: "text", Value: p.LoginDir, Placeholder: s.claudeDir(), Help: "Leave empty for the usual one. A second account needs a folder of its own."})
	}
	add(SetupField{Name: "slots", Label: "Tasks at the same time", Type: "number", Value: cmp.Or(num(p.Slots), strconv.Itoa(core.DefaultExecutionConcurrency)), Required: true, Help: "More than the server or plan can take makes every task slower."})
	add(SetupField{Name: "model_slots", More: true, Label: "Tasks at the same time, per model", Type: "text", Value: modelSlotsText(p.ModelSlots), Placeholder: "big-model=8, small-model=8", Help: "Only for a server holding several models: each model admits this many, and small-model work (extraction, summary, format, classification, read-only test runs) starts on the smaller model and spills there when the big one is full; reasoning, counting and code edits queue for the big model rather than dropping quality. Empty means one shared pool. The total above still caps all models together."})
	add(SetupField{Name: "timeout_s", More: true, Label: "Longest wait for one answer, in seconds", Type: "number", Value: num(p.TimeoutS), Placeholder: strconv.Itoa(model.DefaultTimeoutS), Help: "After that the next choice gets the work. Slow models on your own machine may need more."})
	if (p.Bills() == model.Metered || p.Bills() == model.Subscription) && p.ID != "" {
		v := ""
		if p.SharedDailyUSD > 0 {
			v = strconv.FormatFloat(p.SharedDailyUSD, 'f', -1, 64)
		}
		add(SetupField{Name: "shared_daily_usd", Label: "Dollars a day for each other person", Type: "number", Value: v, Help: "Needed before you can share a provider that charges by use. For a shared team subscription, optional list-price cap for each other person."})
	}
	if k.Local {
		sleeps := "No"
		if p.Sleeps {
			sleeps = "Yes"
		}
		add(SetupField{Name: "sleeps", More: true, Label: "Does it unload the model when idle?", Type: "select", Options: []string{"No", "Yes"}, Value: sleeps, Help: "If yes, it is never contacted just to see whether it is there, because that would wake it."})
		add(SetupField{Name: "status_url", More: true, Label: "Status address", Type: "url", Value: p.StatusURL, Help: "Optional. For a machine that is sometimes used for something else: an address that answers with JSON."})
		add(SetupField{Name: "status_field", More: true, Label: "Field to read there", Type: "text", Value: p.StatusField, Placeholder: "engine.mode"})
		add(SetupField{Name: "busy_when", More: true, Label: "It is in use elsewhere when that says", Type: "text", Value: strings.Join(p.BusyWhen, ", "), Placeholder: "gaming, rendering"})
		add(SetupField{Name: "asleep_when", More: true, Label: "It is asleep when that says", Type: "text", Value: strings.Join(p.AsleepWhen, ", "), Placeholder: "idle"})
	}
	return out
}

func (s *web) claudeDir() string { return claudeHome() }

// fill reads the form into p. Problems are put with their field.
func fill(k model.Kind, p *model.Provider, form map[string][]string, usualDir string) (key string, setKey bool, problems map[string]string) {
	problems = map[string]string{}
	get := func(name string) (string, bool) {
		v := form["field:"+name]
		if len(v) == 0 {
			return "", false
		}
		return strings.TrimSpace(v[0]), true
	}
	list := func(name string, to *[]string) {
		if v, ok := get(name); ok {
			*to = nil
			for _, x := range strings.Split(v, ",") {
				if x = strings.TrimSpace(x); x != "" {
					*to = append(*to, x)
				}
			}
		}
	}
	if p.Name, _ = get("name"); p.Name == "" {
		problems["name"] = "Give it a name."
	}
	n, _ := get("slots")
	var err error
	if p.Slots, err = strconv.Atoi(n); err != nil || p.Slots < 1 || p.Slots > 64 {
		problems["slots"] = "A whole number from 1 to 64."
	}
	if v, ok := get("model_slots"); ok {
		p.ModelSlots = nil
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part == "" {
				continue
			}
			name, num, found := strings.Cut(part, "=")
			n, err := strconv.Atoi(strings.TrimSpace(num))
			if !found || strings.TrimSpace(name) == "" || err != nil || n < 1 || n > 64 {
				problems["model_slots"] = "Like big-model=8, small-model=8: each 1 to 64, or empty."
				break
			}
			if p.ModelSlots == nil {
				p.ModelSlots = map[string]int{}
			}
			p.ModelSlots[strings.TrimSpace(name)] = n
		}
	}
	if v, ok := get("timeout_s"); ok {
		p.TimeoutS = 0
		if v != "" {
			if p.TimeoutS, err = strconv.Atoi(v); err != nil || p.TimeoutS < 10 || p.TimeoutS > model.MostTimeoutS {
				problems["timeout_s"] = "From 10 seconds to an hour (3600), or empty."
			}
		}
	}
	if v, ok := get("url"); ok && k.Local {
		if p.URL = strings.TrimRight(v, "/"); p.URL == "" {
			problems["url"] = "Say where it is."
		}
	}
	if v, ok := get("billing"); ok && k.Billing == "" {
		switch v {
		case byUse, model.Metered:
			p.Billing = model.Metered
		case forFree, model.Free:
			p.Billing = model.Free
		default:
			problems["billing"] = "Choose one. If you are not sure, it charges by use."
		}
	}
	if k.Billing == model.Subscription {
		v, _ := get("login_dir")
		p.LoginDir = filepath.Clean(cmp.Or(v, p.LoginDir, usualDir))
	}
	if v, ok := get("shared_daily_usd"); ok {
		p.SharedDailyUSD = 0
		if v != "" {
			if p.SharedDailyUSD, err = strconv.ParseFloat(v, 64); err != nil || !(p.SharedDailyUSD > 0) {
				problems["shared_daily_usd"] = "An amount in dollars, such as 2.50."
			}
		}
	}
	if k.Local {
		v, _ := get("sleeps")
		p.Sleeps = v == "Yes"
		p.StatusURL, _ = get("status_url")
		if p.StatusField, _ = get("status_field"); p.StatusURL != "" && p.StatusField == "" {
			problems["status_field"] = "Say which field of the answer to read."
		}
		list("busy_when", &p.BusyWhen)
		list("asleep_when", &p.AsleepWhen)
	}
	key, _ = get("key")
	return key, key != "", problems
}

// modelSlotsText is model_slots as the form shows it, sorted by model.
func modelSlotsText(m map[string]int) string {
	var parts []string
	for _, name := range slices.Sorted(maps.Keys(m)) {
		parts = append(parts, fmt.Sprintf("%s=%d", name, m[name]))
	}
	return strings.Join(parts, ", ")
}

func (s *web) item(cfg model.Config, p model.Provider, me model.Person, speeds []store.Speed) ProviderItem {
	k, _ := model.KindOf(p.Kind)
	it := ProviderItem{ID: p.ID, Name: p.Name, Kind: p.Kind, KindName: k.Name, Owner: p.Owner, Billing: p.Bills(), Shared: p.Shared, Mine: p.Owner == me.Name, Enabled: !p.Off, Slots: p.Slots}
	for _, st := range s.e.model.Statuses() {
		if st.ID != p.ID {
			continue
		}
		it.Status, it.Detail, it.Checked, it.Until = st.State, st.Detail, stamp(st.Checked), stamp(st.Until)
		if it.Mine {
			it.Expires, it.EndUnknown, it.SharedSignIn = st.Expires, st.EndUnknown(), st.SharedSignIn
		}
		rows, ok := modelRows(st, k, speeds)
		it.Models, it.Asked = rows, asked(st, ok)
	}
	work := slices.Clone(model.Tiers)
	for _, r := range model.Roles {
		work = append(work, r.ID)
	}
	for _, tier := range work {
		if slices.ContainsFunc(cfg.Chains[me.Name][tier].Steps, func(x model.Step) bool { return x.Provider == p.ID }) {
			it.UsedBy = append(it.UsedBy, tier)
		}
	}
	return it
}

func (s *web) items(cfg model.Config, me model.Person) (out []ProviderItem) {
	speeds := s.speeds()
	for _, p := range cfg.Providers {
		if p.MayUse(me.Name) {
			out = append(out, s.item(cfg, p, me, speeds))
		}
	}
	return out
}

var tierPurpose = map[string]string{
	core.TierOrchestrator: "Most of what you ask: decides, delegates to helpers and puts their work together",
	core.TierHelpers:      "Small, exact jobs, mostly on your own hardware, checked by a command",
	core.TierSmall:        "Small questions and short jobs. Without one, the orchestrator takes them",
	core.TierDeep:         "Hard problems, when you ask it to think harder or the others did not manage",
}

func money(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}

// chains are a person's tiers, then the harness's own work.
func (s *web) chains(cfg model.Config, me model.Person) (out []Chain) {
	items := s.items(cfg, me)
	for _, tier := range model.Tiers {
		ch := cfg.Chains[me.Name][tier]
		c := s.chain(ch, items, me.Name, tier)
		c.Name, c.Purpose = uiTier(tier), tierPurpose[tier]
		out = append(out, c)
	}
	for _, r := range model.Roles {
		ch := cfg.Chain(me.Name, r.ID)
		c := s.chain(ch, items, me.Name, r.ID)
		c.Name, c.Purpose = r.Name, r.Purpose
		c.Role = &RoleInfo{On: ch.Switch == model.On || ch.Switch == "" && !r.Extra, Extra: r.Extra, Inline: r.Inline, Embeds: r.ID == core.RoleEmbed,
			Judge: r.ID == core.RoleJudge, Switch: ch.Switch,
			Advice: r.Advice, Without: r.Without, HasHistory: r.ID == core.RoleSummary}
		if to := cfg.Follows(me.Name, r.ID); to != "" {
			c.Role.Follows = uiTier(to)
			if to == core.TierHelpers && len(cfg.Chains[me.Name][core.TierSmall].Steps) > 0 {
				c.Role.Follows += ", then your " + uiTier(core.TierSmall)
			}
		}
		if ch.HistoryKB > 0 {
			c.Role.HistoryKB = strconv.Itoa(ch.HistoryKB)
		}
		// Meaning search is on by default with the built-in local
		// model; the switch only turns it off, or a chosen model
		// replaces it.
		if r.ID == core.RoleEmbed && ch.Switch != model.Off {
			c.Role.On = true
		}
		switch {
		case !c.Role.On:
			c.Problem, c.Using = "", -1
		case r.ID == core.RoleEmbed && len(ch.Steps) > 0:
			c.Role.Paused = s.e.EmbedTrouble(me.Name)
		case r.ID == core.RoleEmbed:
			c.Role.Paused = s.e.LocalEmbedStatus()
		case len(ch.Steps) > 0:
			c.Role.Paused = s.e.unfitNow(me.Name, r.ID)
		}
		out = append(out, c)
	}
	return out
}

func (s *web) chain(ch model.Chain, items []ProviderItem, person, tier string) Chain {
	c := Chain{Tier: tier, OnFallback: cmp.Or(ch.OnFallback, model.Tell), Using: -1}
	if ch.DailyUSD > 0 {
		c.DailyUSD = strconv.FormatFloat(ch.DailyUSD, 'f', -1, 64)
	}
	c.SpentUSD, _ = s.e.store.Spent(person, "", tier)
	var problems []string
	if len(ch.Steps) > 0 {
		problems, c.Using, c.Problem = s.e.cfg.Settings.Explain(person, tier, s.e.store.Spent)
	}
	for i, st := range ch.Steps {
		x := ChainStep{Provider: st.Provider, Model: st.Model, DisplayName: st.DisplayName, Effort: st.Effort, Temperature: money(st.Temperature), PriceIn: money(st.PriceIn), PriceOut: money(st.PriceOut)}
		if st.MaxTokens > 0 {
			x.MaxTokens = strconv.Itoa(st.MaxTokens)
		}
		if st.Context > 0 {
			x.Context = strconv.Itoa(st.Context)
		}
		if i < len(problems) {
			x.Problem = problems[i]
		}
		r, on := s.e.Trial(person, tier, st)
		x.Trial = &StepTrial{r, on}
		c.Steps = append(c.Steps, describe(x, items, tier))
	}
	return c
}

func describe(x ChainStep, items []ProviderItem, tier string) ChainStep {
	for _, it := range items {
		if it.ID == x.Provider {
			x.ProviderName, x.Billing, x.Status, x.Detail = it.Name, it.Billing, it.Status, it.Detail
			x.Warn = unfit(it, x.Model, tier)
			if row, ok := findRow(it.Models, x.Model); ok {
				x.Row = &row
			}
		}
	}
	return x
}

func (s *web) budget(cfg model.Config, person string) Budget {
	b := Budget{Profile: person}
	if v, ok := cfg.DailyUSD[person]; ok {
		b.DailyUSD = strconv.FormatFloat(v, 'f', -1, 64)
	}
	b.SpentUSD, _ = s.e.store.Spent(person, "", "")
	return b
}

func (s *web) providers(ctx context.Context, sc scope) ProvidersPage {
	cfg := s.e.cfg.Settings.Config()
	p := ProvidersPage{Shell: s.shell(sc, "Providers"), Items: s.items(cfg, sc.me), Kinds: s.kinds(sc.me), Chains: s.chains(cfg, sc.me), Budget: s.budget(cfg, sc.me.Name)}
	if sc.me.Owner {
		p.Found = s.finds(ctx, cfg)
	}
	return p
}

// finds looks for sign-ins of Claude Code on this machine that nobody uses here
// yet. It asks Claude Code who is signed in and reads no credentials.
func (s *web) finds(ctx context.Context, cfg model.Config) (out []FoundLogin) {
	dirs, _ := filepath.Glob(s.claudeDir() + "*")
	for _, dir := range dirs {
		if fi, err := os.Stat(dir); err != nil || !fi.IsDir() || slices.ContainsFunc(cfg.Providers, func(p model.Provider) bool { return p.LoginDir == dir }) {
			continue
		}
		who, err := model.WhoIs(ctx, cfg.Claude, dir)
		if err != nil || slices.ContainsFunc(cfg.Providers, func(p model.Provider) bool { return p.Account != "" && strings.EqualFold(p.Account, who.Account) }) {
			continue
		}
		out = append(out, FoundLogin{ID: dir, Kind: "claude-code", Account: who.Account, Expires: who.Expires})
	}
	return out
}

func (s *web) people(sc scope) PeoplePage {
	p := PeoplePage{Shell: s.shell(sc, "People"), Address: s.site().Address}
	if x := s.site(); x.Agents && strings.HasPrefix(x.Address, "https://") {
		p.Connector = x.Address + mcpPath
	}
	if x := s.site(); sc.me.Owner && strings.HasPrefix(x.Address, "https://") {
		p.AgentsShut, p.AgentsOpen = !x.Agents, x.Agents
	}
	cfg := s.e.cfg.Settings.Config()
	for _, x := range cfg.People {
		if !sc.me.Owner && x.Name != sc.me.Name {
			continue
		}
		s.e.mu.Lock()
		seen := s.e.seen[x.Name]
		s.e.mu.Unlock()
		it := PersonItem{Name: x.Name, Owner: x.Owner, Ready: s.ready(cfg, x.Name), LastSeen: seen, You: x.Name == sc.me.Name, Notes: x.Notes, Discord: x.Discord}
		if it.You {
			it.Persona = x.Persona
		}
		if x.Webhook != nil && sc.me.Owner {
			it.Webhook = x.Webhook.Host
		}
		p.Items = append(p.Items, it)
	}
	for _, k := range s.keys.list(func(k APIKey) bool { return keyOwner(sc.me, k) }) {
		if k.Agent != nil {
			p.Agents = append(p.Agents, s.agentItem(sc.me.Name, k))
			continue
		}
		p.Keys = append(p.Keys, KeyItem{ID: k.ID, Person: k.Person, Name: k.Name, Made: k.Made, Used: k.Used, Yours: k.Person == sc.me.Name})
	}
	p.AgentForm.Rights = Rights{Files: true, Web: true, TaskUSD: 1, DayUSD: 5}
	p.AgentForm.Owner = sc.me.Owner
	if s.keys.err != nil {
		p.KeysUnavailable = s.keys.err.Error()
	}
	return p
}

func (s *web) setup(ctx context.Context, sc scope, step string) SetupPage {
	cfg := s.e.cfg.Settings.Config()
	me := sc.me.Name
	p := SetupPage{Shell: s.shell(sc, "Set up"), Kinds: s.kinds(sc.me), Providers: s.items(cfg, sc.me), Chains: s.chains(cfg, sc.me), Budget: s.budget(cfg, me)}
	metered := slices.ContainsFunc(p.Providers, func(x ProviderItem) bool { return x.Billing == model.Metered })
	_, budgeted := cfg.DailyUSD[me]
	p.Steps = []SetupStep{
		{ID: "account", Name: "Account", Done: me != "", Needed: true},
		{ID: "provider", Name: "Provider", Done: len(p.Providers) > 0, Needed: true},
		{ID: "models", Name: "Models", Done: s.ready(cfg, me), Needed: true},
		{ID: "budget", Name: "Budget", Done: budgeted, Needed: metered},
		{ID: "done", Name: "Done"},
	}
	p.Current = "done"
	for _, x := range p.Steps {
		if x.Needed && !x.Done {
			p.Current = x.ID
			break
		}
	}
	// Going back is fine; skipping ahead of something needed is not.
	at := func(id string) int {
		return slices.IndexFunc(p.Steps, func(x SetupStep) bool { return x.ID == id })
	}
	if i := at(step); i >= 0 && i < at(p.Current) && (i > 0 || me == "") {
		p.Current = step
	}
	if p.Current == "models" && !s.ready(cfg, me) {
		p.Quick = quickPicks(p.Providers)
	}
	if sc.me.Owner && p.Current == "provider" {
		p.Found = s.finds(ctx, cfg)
	}
	return p
}
