package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"slices"
	"strconv"
	"strings"

	"zmora/internal/core"
	"zmora/internal/memory"
	"zmora/internal/model"
)

// Commands in a chat: a line that starts with / is for Zmora itself, not a task.
// Typing / in the composer shows them, with what each one does; /models shows
// every model that can actually run and choosing one locks the chat to it.
//
//	/help              every command
//	/models            choose a model; the chat locks to that provider and model
//	/model auto        unlock; /model NAME locks by name; /model first NAME is the old global order
//	/local [on|off]    local (free) models only in this chat
//	/deep [words]      the next message thinks harder
//	/helpers [words]   the next message runs on the helpers tier (/small likewise; /light is its old name)
//	/swarm [n] [words] the next message is split among up to n helpers
//	/approve [all|ask] how Zmora asks you
//	/yolo [on|off]     YOLO, owners only, for 12 hours
//	/budget [dollars]  a spending cap for each task in this chat
//	/memory, /kb       search what is remembered, or your notes
//	/skills, /plugins, /connectors, /status, /timeline, /stop, /new
//
// A chat's choices (lock, local, budget, one-shot deep/swarm) are a settings
// event, folded on replay like modes: an older Zmora after a rollback reads
// only that settings changed, and replay never re-judges them. They are
// stamped into each task's spec when a message is admitted, so helpers
// inherit the lock and the record shows the route that was locked.

var errSlash = errors.New("that is not a command here. Try /help")

// SlashCommand is one entry of the composer's command menu.
type SlashCommand struct {
	Name string `json:"name"` // /models
	Args string `json:"args,omitempty"`
	What string `json:"what"`
	// Fill is what choosing it puts in the composer; empty means it runs as
	// written. Models means choosing it opens the model list instead.
	Fill   string `json:"fill,omitempty"`
	Models bool   `json:"models,omitempty"`
	Owner  bool   `json:"-"`
}

// slashCommands is the whole menu, in the order it is offered. Every one maps
// to something real; there are no dead commands.
var slashCommands = []SlashCommand{
	{Name: "/models", What: "Choose a model from any provider; this chat locks to it", Models: true},
	{Name: "/model", Args: "auto", What: "Unlock this chat, back to the usual routing", Fill: "/model auto"},
	{Name: "/local", Args: "on|off", What: "Local (free) models only in this chat"},
	{Name: "/deep", Args: "[message]", What: "Think harder on the next message", Fill: "/deep "},
	{Name: "/helpers", Args: "[message]", What: "Run the next message on the helpers tier", Fill: "/helpers "},
	{Name: "/small", Args: "[message]", What: "Run the next message on the small tier", Fill: "/small "},
	{Name: "/swarm", Args: "[n] [message]", What: "Split the next message among helpers in parallel", Fill: "/swarm "},
	{Name: "/approve", Args: "all|ask", What: "Approve all: files, web reading and upkeep stop asking", Fill: "/approve "},
	{Name: "/yolo", Args: "on|off", What: "YOLO for 12 hours: everything stops asking (owners only)", Fill: "/yolo ", Owner: true},
	{Name: "/budget", Args: "[dollars|off]", What: "A spending cap for each task in this chat", Fill: "/budget "},
	{Name: "/memory", Args: "words", What: "Search what is remembered; /memory remember … keeps a fact", Fill: "/memory "},
	{Name: "/kb", Args: "words", What: "Search your knowledge base notes", Fill: "/kb "},
	{Name: "/agents", What: "Agents you can delegate to with @name", Fill: "@"},
	{Name: "/skills", What: "The skills kept here"},
	{Name: "/plugins", What: "The plugins kept here"},
	{Name: "/connectors", What: "The accounts and services connected here"},
	{Name: "/status", What: "How this Zmora stands: models, approvals, this chat"},
	{Name: "/refusal-test", Args: "[direct|helper|chat|all|last] [followup]", What: "Ask benign-but-often-refused questions at each layer and score refuse/hedge/comply (owners; chat layer spends Claude calls)", Fill: "/refusal-test ", Owner: true},
	{Name: "/timeline", What: "What the last task in this chat did, step by step"},
	{Name: "/stop", What: "Stop what this chat is doing"},
	{Name: "/new", What: "Start a new chat"},
	{Name: "/help", What: "Every command, in words"},
}

// SlashCommandsFor is the menu a person may see: owners see YOLO, others do
// not (the command itself refuses them either way).
func (e *Engine) SlashCommandsFor(person string) []SlashCommand {
	p, _ := e.cfg.Settings.Config().Person(person)
	var out []SlashCommand
	for _, c := range slashCommands {
		if c.Owner && !p.Owner {
			continue
		}
		out = append(out, c)
	}
	return out
}

// FilterSlash is the menu narrowed by what has been typed after the slash.
// The composer's script does the same filtering live; this is the rule, kept
// where it can be tested.
func FilterSlash(cmds []SlashCommand, typed string) []SlashCommand {
	typed = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(typed, "/")))
	if typed == "" {
		return cmds
	}
	var starts, holds []SlashCommand
	for _, c := range cmds {
		name := strings.TrimPrefix(c.Name, "/")
		switch {
		case strings.HasPrefix(name, typed):
			starts = append(starts, c)
		case strings.Contains(name, typed) || strings.Contains(strings.ToLower(c.What), typed):
			holds = append(holds, c)
		}
	}
	return append(starts, holds...)
}

// SlashBookJSON is the composer's menu data: commands and available models,
// as compact arrays so the chat page stays light. It rides in a JSON script
// tag; json.Marshal escapes <, > and &, so nothing in a name can break out.
func SlashBookJSON(cmds []SlashCommand, models []AvailableModel, agents ...[]AgentChoice) template.JS {
	cs := make([][]any, 0, len(cmds))
	for _, c := range cmds {
		cs = append(cs, []any{c.Name, c.Args, c.What, c.Fill, c.Models})
	}
	ms := make([][]any, 0, len(models))
	for _, m := range models {
		ms = append(ms, []any{m.Provider, m.ProviderName, m.Model, m.Kind, m.Facts, m.Slots, m.Locked})
	}
	as := [][]any{}
	if len(agents) > 0 {
		for _, a := range agents[0] {
			as = append(as, []any{a.Name, a.What, a.TaskUSD, a.DayUSD})
		}
	}
	book, _ := json.Marshal([]any{cs, ms, as})
	return template.JS(book)
}

// AllSlashCommands is the menu with owner commands included, for fixtures.
func AllSlashCommands() []SlashCommand { return slices.Clone(slashCommands) }

// chatPrefs are one chat's slash choices. Chat is the conversation's first
// task, or "" for the choices waiting for the person's next new chat.
type chatPrefs struct {
	Chat      string  `json:"chat,omitempty"`
	Provider  string  `json:"provider,omitempty"`
	Model     string  `json:"model,omitempty"`
	LocalOnly bool    `json:"local_only,omitempty"`
	BudgetUSD float64 `json:"budget_usd,omitempty"`
	DeepNext  bool    `json:"deep_next,omitempty"`
	SwarmNext int     `json:"swarm_next,omitempty"`
	// TierNext is a one-shot tier for the next message (/helpers, /small),
	// stored under its new name whatever was typed.
	TierNext string `json:"tier_next,omitempty"`
}

func (p chatPrefs) empty() bool {
	return p.Provider == "" && !p.LocalOnly && p.BudgetUSD == 0 && !p.DeepNext && p.SwarmNext == 0 && p.TierNext == ""
}

// words is the lock line the chat shows, or "" when nothing is set.
func (p chatPrefs) words(providerName string) string {
	var parts []string
	if p.Provider != "" {
		name := providerName
		if name == "" {
			name = p.Provider
		}
		parts = append(parts, "Locked to "+name+" / "+p.Model)
	}
	if p.LocalOnly {
		parts = append(parts, "local only")
	}
	if p.BudgetUSD > 0 {
		parts = append(parts, fmt.Sprintf("budget $%g a task", p.BudgetUSD))
	}
	if p.DeepNext {
		parts = append(parts, "next message thinks harder")
	}
	if p.SwarmNext > 0 {
		parts = append(parts, fmt.Sprintf("next message splits among up to %d helpers", p.SwarmNext))
	}
	if p.TierNext != "" {
		parts = append(parts, "next message runs on the "+core.NormalizeTier(p.TierNext)+" tier")
	}
	return strings.Join(parts, " · ")
}

type chatChange struct {
	What string     `json:"what"`
	Chat *chatPrefs `json:"chat_prefs,omitempty"`
	Vis  *chatVis   `json:"chat_visibility,omitempty"`
}

// observeChats folds chat choices. Needs mu. Replay only folds; it never
// re-checks whether the provider still exists or the person may use it —
// that is judged when a call is planned, where it can be said plainly.
func (e *Engine) observeChats(ev core.Event) {
	if ev.Type != core.EvSettings {
		return
	}
	var c chatChange
	if json.Unmarshal(ev.Payload, &c) != nil {
		return
	}
	if c.Vis != nil {
		if e.chatVis == nil {
			e.chatVis = map[string]string{}
		}
		key := ev.Profile + "\x00" + c.Vis.Chat
		if c.Vis.State == "" {
			delete(e.chatVis, key)
		} else {
			e.chatVis[key] = c.Vis.State
		}
	}
	if c.Chat == nil {
		return
	}
	if e.chats == nil {
		e.chats = map[string]chatPrefs{}
	}
	key := ev.Profile + "\x00" + c.Chat.Chat
	if c.Chat.empty() {
		delete(e.chats, key)
	} else {
		e.chats[key] = *c.Chat
	}
}

// ChatPrefsOf is a chat's choices (chat "" is the next new chat's).
func (e *Engine) ChatPrefsOf(person, chat string) chatPrefs {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.chats[person+"\x00"+chat]
}

func (e *Engine) setChatPrefs(person string, p chatPrefs, what string) error {
	return e.commit(core.EvSettings, person, "", chatChange{What: what, Chat: &p})
}

// IsSlash says whether text is a command for Zmora rather than something to do.
func IsSlash(text string) bool {
	f := strings.Fields(text)
	return len(f) > 0 && strings.HasPrefix(f[0], "/") && len(f[0]) > 1 && !strings.Contains(f[0][1:], "/")
}

// SlashResult is what a command came to. Go is a page to open instead; Say is
// a message to run in the chat as if the person had written it (/deep and
// /swarm with words after them).
type SlashResult struct {
	Text string
	Go   string
	Say  string
}

// Slash runs a chat command for person in chat ("" is a new chat not started
// yet; its choices wait for it) and says what came of it.
func (e *Engine) Slash(ctx context.Context, person, chat, text string) (SlashResult, error) {
	raw := strings.TrimSpace(text)
	f := strings.Fields(raw)
	cmd := strings.ToLower(f[0])
	rest := strings.TrimSpace(strings.TrimPrefix(raw, f[0]))
	arg := strings.ToLower(rest)
	prefs := e.ChatPrefsOf(person, chat)
	prefs.Chat = chat
	say := func(s string) (SlashResult, error) { return SlashResult{Text: s}, nil }

	switch cmd {
	case "/help", "/?":
		var lines []string
		for _, c := range e.SlashCommandsFor(person) {
			line := c.Name
			if c.Args != "" {
				line += " " + c.Args
			}
			lines = append(lines, line+": "+c.What+".")
		}
		return say(strings.Join(lines, "\n"))
	case "/new":
		return SlashResult{Go: "/"}, nil
	case "/approve":
		switch arg {
		case "", "status":
			return say(e.modeWords(person))
		case "all", "on", "everything":
			s, err := e.slashMode(person, core.ModeApproveAll)
			return SlashResult{Text: s}, err
		case "ask", "off", "none":
			s, err := e.slashMode(person, core.ModeAsk)
			return SlashResult{Text: s}, err
		}
		return SlashResult{}, errors.New("/approve all, or /approve ask")
	case "/yolo":
		switch arg {
		case "status":
			return say(e.modeWords(person))
		case "", "on":
			s, err := e.slashMode(person, core.ModeYolo)
			return SlashResult{Text: s}, err
		case "off":
			s, err := e.slashMode(person, core.ModeAsk)
			return SlashResult{Text: s}, err
		}
		return SlashResult{}, errors.New("/yolo on, or /yolo off")
	case "/models":
		if rest == "" {
			return say(e.availableWords(person, prefs))
		}
		return e.lockModel(person, prefs, rest)
	case "/model":
		switch {
		case rest == "" || arg == "status":
			return say(e.modelWords(person, prefs))
		case arg == "auto" || arg == "unlock" || arg == "off":
			if prefs.Provider == "" {
				return say("This chat is not locked to a model; the usual routing decides.")
			}
			was := prefs.Provider + "/" + prefs.Model
			prefs.Provider, prefs.Model = "", ""
			if err := e.setChatPrefs(person, prefs, "chat unlocked from "+was); err != nil {
				return SlashResult{}, err
			}
			return say("Unlocked from " + was + ". The usual routing decides again.")
		case strings.HasPrefix(arg, "first "):
			s, err := e.modelFirst(person, strings.TrimSpace(rest[len("first "):]))
			return SlashResult{Text: s}, err
		default:
			return e.lockModel(person, prefs, rest)
		}
	case "/local":
		on := prefs.LocalOnly
		switch arg {
		case "":
			on = !on
		case "on", "yes":
			on = true
		case "off", "no":
			on = false
		case "status":
			if on {
				return say("Local only is on for this chat: only free models on your own hardware run. /local off to change that.")
			}
			return say("Local only is off for this chat. /local on keeps it to free models on your own hardware.")
		default:
			return SlashResult{}, errors.New("/local on, or /local off")
		}
		prefs.LocalOnly = on
		if err := e.setChatPrefs(person, prefs, map[bool]string{true: "chat set to local only", false: "chat no longer local only"}[on]); err != nil {
			return SlashResult{}, err
		}
		if on {
			return say("Local only is on for this chat: only free models run, whatever the work. If none can run, it stops and says so instead of spending.")
		}
		return say("Local only is off for this chat.")
	case "/deep":
		prefs.DeepNext, prefs.TierNext = true, ""
		if err := e.setChatPrefs(person, prefs, "next message thinks harder"); err != nil {
			return SlashResult{}, err
		}
		if rest != "" {
			return SlashResult{Say: rest}, nil
		}
		return say("The next message in this chat thinks harder, on your strongest model" + lockNote(prefs) + ".")
	case "/helpers", "/small", "/light":
		// /light is the small tier's old name; it still works, and what is
		// stored and said back is the new name.
		tier := core.NormalizeTier(strings.TrimPrefix(cmd, "/"))
		prefs.TierNext, prefs.DeepNext, prefs.SwarmNext = tier, false, 0
		if err := e.setChatPrefs(person, prefs, "next message on the "+tier+" tier"); err != nil {
			return SlashResult{}, err
		}
		if rest != "" {
			return SlashResult{Say: rest}, nil
		}
		return say("The next message in this chat runs on the " + tier + " tier" + lockNote(prefs) + ".")
	case "/swarm":
		n, words := 8, rest
		if f := strings.Fields(rest); len(f) > 0 {
			if v, err := strconv.Atoi(f[0]); err == nil {
				n, words = v, strings.TrimSpace(strings.TrimPrefix(rest, f[0]))
			}
		}
		if n < 2 || n > 32 {
			return SlashResult{}, errors.New("/swarm takes a helper count from 2 to 32, as in /swarm 8 check these files")
		}
		prefs.SwarmNext, prefs.DeepNext, prefs.TierNext = n, false, ""
		if err := e.setChatPrefs(person, prefs, fmt.Sprintf("next message splits among up to %d helpers", n)); err != nil {
			return SlashResult{}, err
		}
		if words != "" {
			return SlashResult{Say: words}, nil
		}
		return say(fmt.Sprintf("The next message in this chat splits among up to %d helpers working in parallel%s.", n, lockNote(prefs)))
	case "/budget":
		switch arg {
		case "", "status":
			return say(e.budgetWords(person, prefs))
		case "off", "none", "auto":
			prefs.BudgetUSD = 0
			if err := e.setChatPrefs(person, prefs, "chat task budget cleared"); err != nil {
				return SlashResult{}, err
			}
			return say("No per-task budget on this chat. " + e.budgetWords(person, prefs))
		default:
			v, err := strconv.ParseFloat(strings.TrimPrefix(arg, "$"), 64)
			if err != nil || v <= 0 || v > 10000 {
				return SlashResult{}, errors.New("/budget takes dollars, as in /budget 2, or /budget off")
			}
			prefs.BudgetUSD = v
			if err := e.setChatPrefs(person, prefs, fmt.Sprintf("chat task budget $%g", v)); err != nil {
				return SlashResult{}, err
			}
			return say(fmt.Sprintf("Each task in this chat may cost at most $%g, counted at list price even on a subscription. Work that cannot run inside it stops and says so%s.", v, lockNote(prefs)))
		}
	case "/memory":
		if rest == "" {
			return SlashResult{}, errors.New("/memory takes words to search for, or /memory remember followed by a fact")
		}
		if strings.HasPrefix(arg, "remember ") {
			return e.rememberFact(person, chat, strings.TrimSpace(rest[len("remember "):]))
		}
		if e.memory == nil {
			return SlashResult{}, errors.New("memory is not open here")
		}
		hits, err := e.search(ctx, person, rest, memory.Grant{Profile: person, ReadShared: true}, 8)
		if err != nil {
			return SlashResult{}, err
		}
		if len(hits) == 0 {
			return say("Nothing about that is remembered.")
		}
		return say(memory.ForBrief(hits))
	case "/kb":
		if rest == "" {
			return SlashResult{}, errors.New("/kb takes words to search your notes for")
		}
		notes, err := e.kbFor(core.Task{Profile: person}, false)
		if err != nil {
			return SlashResult{}, err
		}
		found, err := notes.Search(rest, 8)
		if err != nil {
			return SlashResult{}, err
		}
		if len(found.Passages) == 0 {
			return say(fmt.Sprintf("Nothing in your notes matches, of %d notes searched.", found.Searched))
		}
		var lines []string
		for _, p := range found.Passages {
			head := p.Path
			if p.Heading != "" {
				head += " — " + p.Heading
			}
			lines = append(lines, head+"\n"+short(strings.TrimSpace(p.Text), 400))
		}
		return say(strings.Join(lines, "\n\n"))
	case "/agents":
		agents := e.AgentsFor(person)
		if len(agents) == 0 {
			return say("No agents are set up for you yet. Settings, People, Agents is where one is made; then @name in chat hands it a task.")
		}
		var lines []string
		for _, a := range agents {
			lines = append(lines, fmt.Sprintf("- @%s — %s · $%g a task, $%g a day", a.Name, a.What, a.TaskUSD, a.DayUSD))
		}
		return say("Delegate with @name at the start of a message:\n" + strings.Join(lines, "\n"))
	case "/skills":
		out, err := e.skillList(core.Task{Profile: person}, "")
		if err != nil || rest == "" {
			return SlashResult{Text: out}, err
		}
		var lines []string
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(strings.ToLower(l), arg) {
				lines = append(lines, l)
			}
		}
		if len(lines) == 0 {
			return say("No skill here matches " + rest + ".")
		}
		return say(strings.Join(lines, "\n"))
	case "/plugins":
		out, err := e.pluginList(core.Task{Profile: person}, rest)
		return SlashResult{Text: out}, err
	case "/connectors":
		conns := e.cfg.Settings.Connections(person)
		if len(conns) == 0 {
			return say("No accounts or services are connected yet. Ask in chat to connect one, or use Accounts.")
		}
		var lines []string
		for _, c := range conns {
			kind := "read-only"
			if c.Send {
				kind = "may ask to change things"
			}
			if c.Open {
				kind = "public, no key, read-only"
			}
			lines = append(lines, "- "+c.Name+" ("+kind+")")
		}
		return say(strings.Join(lines, "\n"))
	case "/status", "/platform":
		return say(e.statusWords(person, prefs))
	case "/refusal-test":
		return e.refusalTest(person, arg)
	case "/timeline":
		if chat == "" {
			return say("No task yet in a new chat. Send a message first, then /timeline says what it did.")
		}
		turns := e.Conversation(chat)
		if len(turns) == 0 || turns[0].Profile != person {
			return SlashResult{}, errors.New("there is no such conversation")
		}
		last := turns[len(turns)-1]
		evs, err := e.EventsOf(last)
		if err != nil {
			return SlashResult{}, err
		}
		var lines []string
		for _, s := range routeOf(evs) {
			line := s.Kind
			if s.Provider != "" {
				line += " " + s.Provider + "/" + s.Model
			}
			if s.Tool != "" {
				line += " " + s.Tool
			}
			if s.Detail != "" {
				line += ": " + short(s.Detail, 200)
			}
			lines = append(lines, "- "+line)
		}
		if len(lines) == 0 {
			return say("Nothing recorded yet for the last task here.")
		}
		return say("Last task here (" + last.State + "):\n" + strings.Join(lines, "\n"))
	case "/stop":
		if chat == "" {
			return say("Nothing is running in a new chat.")
		}
		turns := e.Conversation(chat)
		if len(turns) == 0 || turns[0].Profile != person {
			return SlashResult{}, errors.New("there is no such conversation")
		}
		last := turns[len(turns)-1]
		if last.Terminal() {
			return say("Nothing is running here; the last task already ended (" + last.State + ").")
		}
		if err := e.Kill(last.ID, core.Killed{By: person, Reason: "stopped with /stop"}); err != nil {
			return SlashResult{}, err
		}
		return say("Stopped. What it had done so far is on its timeline.")
	}
	return SlashResult{}, errSlash
}

func lockNote(p chatPrefs) string {
	if p.Provider != "" {
		return ", still locked to " + p.Provider + "/" + p.Model
	}
	return ""
}

func (e *Engine) slashMode(person, mode string) (string, error) {
	if _, err := e.SetMode(person, person, mode); err != nil {
		return "", err
	}
	return e.modeWords(person), nil
}

func (e *Engine) modeWords(person string) string {
	m, on := e.ModeOf(person)
	switch on {
	case core.ModeApproveAll:
		return "Approve all is on (" + m.By + " turned it on): Zmora says yes itself to files, reading the web, its own upkeep, root commands and broad shell commands, in your tasks and your agents' — except in a local/light helper, where root and broad shell always ask you. Sending, deleting and spending through a dedicated tool still ask. /approve ask turns it off."
	case core.ModeYolo:
		return "YOLO is on until " + m.Until + ": Zmora says yes to everything in your tasks and your agents', sending, deleting and spending too — except root and broad shell commands in a local/light helper, which always ask you. /yolo off turns it off."
	}
	if yoloEnded(m, on) {
		return "YOLO ended at " + m.Until + ", so Zmora asks you again for what needs a yes, except what you always allowed. /yolo on turns it on again; /approve all is the milder form."
	}
	return "Zmora asks you for what needs a yes, except what you always allowed. /approve all or /yolo on to change that."
}

func (e *Engine) budgetWords(person string, prefs chatPrefs) string {
	var parts []string
	if prefs.BudgetUSD > 0 {
		parts = append(parts, fmt.Sprintf("this chat: at most $%g a task (/budget off clears it)", prefs.BudgetUSD))
	} else {
		parts = append(parts, "this chat: no per-task cap set (/budget 2 sets one)")
	}
	if daily := e.cfg.Settings.Config().DailyUSD[person]; daily > 0 {
		spent, err := e.store.Spent(person, "", "")
		if err == nil {
			parts = append(parts, fmt.Sprintf("today: $%.2f of your $%g daily budget spent on metered models", spent, daily))
		} else {
			parts = append(parts, fmt.Sprintf("your daily budget is $%g", daily))
		}
	} else {
		parts = append(parts, "no daily budget is set, so metered models will not run until one is (Settings, Models)")
	}
	return "Budget — " + strings.Join(parts, "; ") + "."
}

func (e *Engine) statusWords(person string, prefs chatPrefs) string {
	cfg := e.cfg.Settings.Config()
	ready, total := 0, 0
	states := map[string]model.Status{}
	for _, st := range e.model.Statuses() {
		states[st.ID] = st
	}
	for _, p := range cfg.Providers {
		if !p.MayUse(person) {
			continue
		}
		total++
		if st, ok := states[p.ID]; ok && (st.State == "ready" || st.State == "busy" || st.State == "asleep") {
			ready++
		}
	}
	open := 0
	for _, t := range e.Tasks() {
		if t.Profile == person && !t.Terminal() {
			open++
		}
	}
	lines := []string{
		"Zmora " + cmpOr(e.cfg.Build.Version, "dev") + " on this machine.",
		fmt.Sprintf("Providers you may use: %d of %d ready.", ready, total),
		e.modeWords(person),
		e.budgetWords(person, prefs),
		fmt.Sprintf("Your open tasks: %d.", open),
	}
	if w := prefs.words(e.providerName(prefs.Provider)); w != "" {
		lines = append(lines, "This chat: "+w+".")
	} else {
		lines = append(lines, "This chat: usual routing, nothing locked. /models locks it to one model.")
	}
	if e.Halted() != nil {
		lines = append(lines, "Everything is stopped right now (the emergency stop is on).")
	}
	return strings.Join(lines, "\n")
}

func (e *Engine) providerName(id string) string {
	if p, ok := e.cfg.Settings.Config().Provider(id); ok {
		return p.Name
	}
	return ""
}

// rememberFact keeps a fact the person stated, as their own words. A fact
// needs a source task: this chat's last one, or their newest task.
func (e *Engine) rememberFact(person, chat, fact string) (SlashResult, error) {
	if e.memory == nil {
		return SlashResult{}, errors.New("memory is not open here")
	}
	if fact == "" {
		return SlashResult{}, errors.New("/memory remember takes the fact after it")
	}
	source := ""
	if turns := e.Conversation(chat); chat != "" && len(turns) > 0 && turns[0].Profile == person {
		source = turns[len(turns)-1].ID
	} else {
		for _, t := range e.Tasks() {
			if t.Profile == person {
				source = t.ID
			}
		}
	}
	if source == "" {
		return SlashResult{}, errors.New("send a message first, so the fact has a source to rest on; then /memory remember keeps it")
	}
	g := memory.Grant{Profile: person, ReadShared: true}
	err := e.record(func() ([]core.Event, error) {
		var ev core.Event
		err := e.memory.Read(func(s *memory.State) (err error) {
			ev, err = s.Learn(g, memory.Fact{Claim: fact, Task: source, Confidence: 1, Quote: fact, Speaker: "person", Status: "said"}, false)
			return err
		})
		return one(ev, err)
	})
	if errors.Is(err, memory.ErrKnown) {
		return SlashResult{Text: "Already remembered: " + fact}, nil
	}
	if err != nil {
		return SlashResult{}, err
	}
	return SlashResult{Text: "Remembered: " + fact}, nil
}

// AvailableModel is one model the /models list offers: from a provider this
// person may use, enabled and answering, that writes text.
type AvailableModel struct {
	Provider     string `json:"provider"`
	ProviderName string `json:"provider_name"`
	Model        string `json:"model"`
	Display      string `json:"display,omitempty"` // Model as people read it; locking still uses Model
	Name         string `json:"name"`
	Kind         string `json:"kind"` // local, free, subscription, paid
	Facts        string `json:"facts,omitempty"`
	Context      int    `json:"context,omitempty"`
	Slots        int    `json:"slots,omitempty"`
	Locked       bool   `json:"locked,omitempty"`
}

// AvailableModels lists what can actually run for person now. A provider that
// is off, signed out, down or resting contributes nothing; a resting model is
// left out while its siblings stay. Models come from what the provider listed,
// the names its kind is known to take, and the person's own chains — never a
// hardcoded catalogue.
func (e *Engine) AvailableModels(person string) []AvailableModel {
	cfg := e.cfg.Settings.Config()
	states := map[string]model.Status{}
	for _, st := range e.model.Statuses() {
		states[st.ID] = st
	}
	var out []AvailableModel
	seen := map[string]bool{}
	add := func(p model.Provider, m model.ModelInfo, ctx int, facts string) {
		key := p.ID + "\x00" + m.ID
		if m.ID == "" || seen[key] || m.Use == model.UseEmbed || m.Use == model.UseOther {
			return
		}
		if p.Bills() == model.Metered && (m.PriceIn == nil || m.PriceOut == nil) &&
			!strings.Contains(facts, "per million") && !strings.Contains(facts, "no charge") {
			return // no price is known, so its cost cannot be limited: it cannot run
		}
		seen[key] = true
		k, _ := model.KindOf(p.Kind)
		kind := map[string]string{model.Free: "free", model.Subscription: "subscription", model.Metered: "paid"}[p.Bills()]
		if k.Local {
			kind = "local"
		}
		row := modelRow(m, p.Bills(), 0)
		if facts != "" {
			row.Facts = facts
		}
		name := row.Name
		if name == "" {
			name = m.ID
		}
		if ctx == 0 {
			ctx = m.Context
		}
		out = append(out, AvailableModel{Provider: p.ID, ProviderName: Visible(p.Name), Model: m.ID, Display: cfg.ModelDisplay(p.ID, m.ID),
			Name: name, Kind: kind, Facts: row.Facts, Context: ctx, Slots: p.Slots})
	}
	for _, p := range cfg.Providers {
		if !p.MayUse(person) || p.Off {
			continue
		}
		st, known := states[p.ID]
		if known {
			switch st.State {
			case "off", "signed-out", "down", "resting":
				continue
			case "untested":
				if p.Bills() != model.Free {
					continue // an account behind it is not known to be the right one yet
				}
			}
		}
		k, _ := model.KindOf(p.Kind)
		rows, _ := modelRows(st, k, nil)
		for _, r := range rows {
			if slices.Contains(st.RestingModels, r.ID) {
				continue
			}
			add(p, model.ModelInfo{ID: r.ID, Also: r.Also, Name: r.Name, Use: r.Use}, 0, r.Facts)
		}
		// The person's own chain steps name models they configured; those are
		// available even when the provider has no list to ask.
		for _, ch := range cfg.Chains[person] {
			for _, s := range ch.Steps {
				if s.Provider == p.ID && !slices.Contains(st.RestingModels, s.Model) {
					add(p, model.ModelInfo{ID: s.Model, PriceIn: s.PriceIn, PriceOut: s.PriceOut}, s.Context, "")
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b AvailableModel) int {
		if a.ProviderName != b.ProviderName {
			return strings.Compare(a.ProviderName, b.ProviderName)
		}
		return strings.Compare(a.Model, b.Model)
	})
	return out
}

func (e *Engine) availableWords(person string, prefs chatPrefs) string {
	models := e.AvailableModels(person)
	if len(models) == 0 {
		return "No model can run for you right now: no provider you may use is set up and answering. Settings, Models is where that changes."
	}
	var lines []string
	if prefs.Provider != "" {
		lines = append(lines, "This chat is locked to "+prefs.Provider+"/"+prefs.Model+". /model auto unlocks it.")
	}
	lines = append(lines, "Models that can run now — /model provider/model locks this chat to one:")
	for _, m := range models {
		line := "- " + m.Provider + "/" + cmp.Or(m.Display, m.Model) + " (" + m.ProviderName + ", " + m.Kind
		if m.Slots > 0 {
			line += fmt.Sprintf(", %d at a time", m.Slots)
		}
		line += ")"
		if m.Facts != "" {
			line += " — " + m.Facts
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

// lockModel locks the chat to the available model named by want:
// "provider/model", or a name that matches exactly one.
func (e *Engine) lockModel(person string, prefs chatPrefs, want string) (SlashResult, error) {
	models := e.AvailableModels(person)
	var hits []AvailableModel
	for _, m := range models {
		if strings.EqualFold(m.Provider+"/"+m.Model, want) || strings.EqualFold(m.Model, want) ||
			strings.Contains(strings.ToLower(m.Provider+"/"+m.Model), strings.ToLower(want)) {
			hits = append(hits, m)
		}
	}
	// An exact provider/model or model name wins over substring matches.
	var exact []AvailableModel
	for _, m := range hits {
		if strings.EqualFold(m.Provider+"/"+m.Model, want) || strings.EqualFold(m.Model, want) {
			exact = append(exact, m)
		}
	}
	if len(exact) > 0 {
		hits = exact
	}
	switch {
	case len(hits) == 0:
		return SlashResult{}, fmt.Errorf("no model that can run now matches %q. /models lists them", want)
	case len(hits) > 1:
		var names []string
		for _, m := range hits {
			names = append(names, m.Provider+"/"+m.Model)
		}
		return SlashResult{}, fmt.Errorf("%q could be %s: say which, as /model provider/model", want, strings.Join(names, " or "))
	}
	m := hits[0]
	prefs.Provider, prefs.Model = m.Provider, m.Model
	if err := e.setChatPrefs(person, prefs, "chat locked to "+m.Provider+"/"+m.Model); err != nil {
		return SlashResult{}, err
	}
	return SlashResult{Text: fmt.Sprintf("Locked to %s / %s (%s). Every task and helper in this chat runs on it alone — no fall-through or escalation to another provider. If it cannot run or the budget cannot cover it, work stops and says so. /model auto unlocks.",
		m.ProviderName, cmp.Or(m.Display, m.Model), m.Kind)}, nil
}

func (e *Engine) modelWords(person string, prefs chatPrefs) string {
	cfg := e.cfg.Settings.Config()
	var l []string
	if prefs.Provider != "" {
		l = append(l, "This chat is locked to "+prefs.Provider+"/"+prefs.Model+"; nothing else runs here. /model auto unlocks, /models chooses another.")
	}
	for _, tier := range model.Tiers {
		ch := cfg.Chain(person, tier)
		if len(ch.Steps) == 0 {
			continue
		}
		var names []string
		for _, s := range ch.Steps {
			names = append(names, s.Provider+"/"+s.Display())
		}
		l = append(l, core.WorkName(tier)+": "+strings.Join(names, ", then "))
	}
	if len(l) == 0 {
		return "No model is set up for you yet: Settings, Models."
	}
	return strings.Join(l, ". ") + ". /models locks this chat to one model; /model first NAME puts one first everywhere."
}

// modelFirst puts the model whose provider/model has name in it first, in each of the
// person's own lists that hold it. (The global order /model used to set.)
func (e *Engine) modelFirst(person, name string) (string, error) {
	name = strings.ToLower(name)
	cfg := e.cfg.Settings.Config()
	match := func(s model.Step) bool { return strings.Contains(strings.ToLower(s.Provider+"/"+s.Model), name) }
	var found []string
	for _, tier := range model.Tiers {
		for _, s := range cfg.Chain(person, tier).Steps {
			if match(s) && !slices.Contains(found, s.Provider+"/"+s.Model) {
				found = append(found, s.Provider+"/"+s.Model)
			}
		}
	}
	switch {
	case len(found) == 0:
		return "", fmt.Errorf("none of your models is called %q. %s", name, e.modelWords(person, chatPrefs{}))
	case len(found) > 1:
		return "", fmt.Errorf("%q could be %s: say which", name, strings.Join(found, " or "))
	}
	var moved []string
	err := e.saveSettings(person, nil, func(c *model.Config) error {
		if c.Chains[person] == nil {
			c.Chains[person] = map[string]model.Chain{}
		}
		for _, tier := range model.Tiers {
			ch := c.Chain(person, tier)
			i := slices.IndexFunc(ch.Steps, match)
			if i < 0 {
				continue
			}
			if i > 0 {
				ch.Steps = append([]model.Step{ch.Steps[i]}, slices.Delete(slices.Clone(ch.Steps), i, i+1)...)
				c.Chains[person][tier] = ch
			}
			moved = append(moved, core.WorkName(tier))
		}
		return nil
	}, "put %s first, from a chat", found[0])
	if err != nil {
		return "", err
	}
	e.tryFree(person)
	return found[0] + " comes first now for: " + strings.Join(moved, ", ") + ".", nil
}
