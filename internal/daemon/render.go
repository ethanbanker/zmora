package daemon

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"math"
	"mime"
	"net/http"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/sso"
	"zmora/internal/store"
)

// This file turns the page structs of view.go into HTML. It decides words,
// order and emphasis, and nothing else: no page reads the engine from here.
//
// Every untrusted string passes Visible (as "v", "line" or "rich" in the
// templates) and then html/template's escaping.

//go:embed web/ui
var uiFiles embed.FS

// uiVersion changes with any asset, so browsers may keep them for ever.
var uiVersion = func() string {
	h := sha256.New()
	es, _ := uiFiles.ReadDir("web/ui")
	for _, e := range es {
		b, _ := uiFiles.ReadFile("web/ui/" + e.Name())
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:10]
}()

func renderBoard(w io.Writer, p BoardPage) error         { return uiExec(w, "ui-board", p) }
func renderTask(w io.Writer, p TaskPage) error           { return uiExec(w, "ui-task", p) }
func renderCosts(w io.Writer, p CostsPage) error         { return uiExec(w, "ui-costs", p) }
func renderHealth(w io.Writer, p HealthPage) error       { return uiExec(w, "ui-health", p) }
func renderSchedules(w io.Writer, p SchedulesPage) error { return uiExec(w, "ui-schedules", p) }
func renderSkills(w io.Writer, p SkillsPage) error       { return uiExec(w, "ui-skills", p) }
func renderMemory(w io.Writer, p MemoryPage) error       { return uiExec(w, "ui-memory", p) }
func renderProviders(w io.Writer, p ProvidersPage) error { return uiExec(w, "ui-providers", p) }
func renderProvider(w io.Writer, p ProviderPage) error   { return uiExec(w, "ui-provider", p) }
func renderPeople(w io.Writer, p PeoplePage) error       { return uiExec(w, "ui-people", p) }
func renderRules(w io.Writer, p RulesPage) error         { return uiExec(w, "ui-rules", p) }
func renderSetup(w io.Writer, p SetupPage) error         { return uiExec(w, "ui-setup", p) }

// renderMessage says one thing, usually why something was not done: Title and Error.
func renderMessage(w io.Writer, s Shell) error { return uiExec(w, "ui-message", s) }

func renderHost(w io.Writer, p HostPage) error { return uiExec(w, "ui-host", p) }

// renderPhoneGuide says how to put the page on a phone. It has no secrets in it.
func renderPhoneGuide(w io.Writer, p PhonePage) error { return uiExec(w, "ui-phone-guide", p) }

// renderOffline is what the app on a phone shows without a connection.
func renderOffline(w io.Writer, app string) error {
	return uiExec(w, "ui-offline", Shell{App: app, Title: "Not reached"})
}

// Render draws any page struct. It exists for cmd/uidev; handlers call the
// typed functions above.
func Render(w io.Writer, page any) error {
	switch p := page.(type) {
	case ChatPage:
		return renderChat(w, p)
	case FilePage:
		return renderFile(w, p)
	case BrowserPage:
		return uiExec(w, "ui-browser", p)
	case BoardPage:
		return renderBoard(w, p)
	case TaskPage:
		return renderTask(w, p)
	case CostsPage:
		return renderCosts(w, p)
	case HealthPage:
		return renderHealth(w, p)
	case SchedulesPage:
		return renderSchedules(w, p)
	case SitesPage:
		return uiExec(w, "ui-sites", p)
	case SkillsPage:
		return renderSkills(w, p)
	case MemoryPage:
		return renderMemory(w, p)
	case SearchPage:
		return uiExec(w, "ui-search", p)
	case NotePage:
		return uiExec(w, "ui-note", p)
	case DataPage:
		return uiExec(w, "ui-data", p)
	case ProvidersPage:
		return renderProviders(w, p)
	case ProviderPage:
		return renderProvider(w, p)
	case PeoplePage:
		return renderPeople(w, p)
	case RulesPage:
		return renderRules(w, p)
	case PhonePage:
		return uiExec(w, "ui-phone", p)
	case SetupPage:
		return renderSetup(w, p)
	case HostPage:
		return renderHost(w, p)
	case ProjectsPage:
		return uiExec(w, "ui-projects", p)
	case AgentsPage:
		return uiExec(w, "ui-agentboard", p)
	case ProjectPage:
		return uiExec(w, "ui-project", p)
	case AccountsPage:
		return uiExec(w, "ui-accounts", p)
	case HandsPage:
		return renderHands(w, p)
	case LoginPage:
		return uiExec(w, "ui-login", p)
	case DoorPage:
		return uiExec(w, "ui-door", p)
	case MePage:
		return uiExec(w, "ui-me", p)
	case AccessPage:
		return uiExec(w, "ui-access", p)
	case AskPage:
		return uiExec(w, "ui-knock", p)
	case LetInPage:
		return uiExec(w, "ui-letin", p)
	case Shell:
		return renderMessage(w, p)
	}
	return fmt.Errorf("no page for %T", page)
}

// uiExec writes a whole page or nothing.
func uiExec(w io.Writer, name string, data any) error {
	var b bytes.Buffer
	if err := uiPages.ExecuteTemplate(&b, name, data); err != nil {
		return err
	}
	_, err := w.Write(b.Bytes())
	return err
}

// UIAsset serves /ui/... and reports whether it did. It must come before the
// sign-in check, because the sign-in page needs them too.
func UIAsset(w http.ResponseWriter, r *http.Request) bool {
	name, ok := strings.CutPrefix(r.URL.Path, "/ui/")
	if !ok {
		return false
	}
	b, err := uiFiles.ReadFile("web/ui/" + name)
	if err != nil || strings.HasSuffix(name, ".html") || (r.Method != "GET" && r.Method != "HEAD") {
		http.NotFound(w, r)
		return true
	}
	ct := mime.TypeByExtension(path.Ext(name))
	if path.Ext(name) == ".woff2" {
		ct = "font/woff2"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Write(b)
	return true
}

var uiPages = template.Must(template.New("ui").Funcs(uiFuncs).ParseFS(uiFiles, "web/ui/*.html"))

var uiFuncs = template.FuncMap{
	"v": Visible, "line": uiLine, "saidlines": uiSaidLines, "rich": uiRich, "code": uiCode, "relay": sso.Relay, "usualPrivate": func() []string { return usualPrivate },
	"asset":  func(name string) string { return "/ui/" + name + "?v=" + uiVersion },
	"athome": func(s uiShell) bool { return s.Here == "chat" && s.Path == "/" }, // the page the night lies behind
	"shell":  uiShellFor, "tree": uiTree, "finished": uiFinished, "state": uiStateOf,
	"asks": uiAsks, "choicekey": choiceKey, "ask": uiAskOf, "stuck": uiStuckOf, "stucks": uiStucks, "tier": uiTier,
	"usd": uiUSD, "tok": uiTok, "num": uiNum, "bytes": uiBytes, "pct": uiPct, "count": uiCount, "below": uiBelow,
	"ago": uiAgo, "until": uiUntil, "stamp": uiStamp, "clock": uiClock, "sincestamp": func(ts string) template.HTML {
		return uiTime("at", ts, strings.NewReplacer("Today", "today", "Yesterday", "yesterday", "Tomorrow", "tomorrow").Replace(uiDay(at(ts)))+" "+at(ts).Local().Format("15:04"))
	}, "took": uiTook, "runfor": func(ts string) template.HTML { return uiTime("for", ts, uiSpan(time.Since(at(ts)))) },
	"timeline": uiTimeline, "groupchat": uiGroupChat, "routes": routesLine, "steps": core.StepCount,
	"unconfirmed": core.Unconfirmed, "checkedby": uiCheckedBy, "json": uiJSON, "payload": uiJSON, "cost": uiCost,
	"night": uiNightOf, "working": uiWorking, "costs": uiCostView, "cells": uiCells, "engine": uiEngine, "login": uiLogin, "trouble": uiTrouble,
	"days": func() []dayChoice { return scheduleDays }, "tiers": func() []dayChoice { return taskTiers }, "newform": func() ScheduleForm { return ScheduleForm{} },
	"cron": uiCron, "diff": uiDiff, "skills": uiSkillGroups, "conflicts": uiConflicts, "confidence": uiConfidence,
	"provider": uiProviderState, "billing": uiBilling, "fallback": uiFallback, "chain": uiChainOf, "blank": uiBlankStep,
	"chains": func(cs []Chain, items []ProviderItem, from string) []uiChain {
		var out []uiChain
		for _, c := range cs {
			out = append(out, uiChainOf(c, items, from))
		}
		return out
	},
	"step": uiStepOf, "trial": uiTrialOf, "efforts": uiEfforts, "ownopen": uiOwnOpen,
	"command": func() string { return name.Command }, "canraise": func(t core.Task) bool {
		now, _ := core.TierFor(t)
		return t.Raise == "" && core.NextTier(now) != ""
	},
	"browses": usesBrowser, "metered": func(ps []ProviderItem) bool {
		return uiAny(ps, func(p ProviderItem) bool { return p.Billing == "metered" })
	},
	"join":  func(ss []string) string { return Visible(strings.Join(ss, ", ")) },
	"names": uiNames,
	"open":  func(p string) bool { return p == "draft" || p == "evaluated" },
	"add":   func(a, b int) int { return a + b },
	"money": func(s string) float64 { f, _ := strconv.ParseFloat(strings.TrimSpace(s), 64); return f },
	"list":  func(s ...string) []string { return s },
	"turn":  uiTurnOf, "livestatus": func(t core.Task) string { return liveStatus(t, liveFacts{}) }, "prose": uiProse, "gist": uiGist, "tries": func() []string { return uiTries },
	"lastturn": func(p ChatPage) uiTurn {
		if n := len(p.Turns); n > 0 {
			return uiTurnOf(p.Turns[n-1], p.Halted != nil)
		}
		return uiTurn{}
	},
	"asksfrom": func(ts []core.Task, halted bool, from string) []*uiAsk {
		out := uiAsks(ts, halted)
		for _, a := range out {
			a.From = from
		}
		return out
	},
	"stuckfrom": func(ts []core.Task, from string) []uiStuck {
		var out []uiStuck
		for _, s := range uiStucks(ts, false) {
			// In its own conversation a question is asked and answered as in any talk.
			if s.From = from; from != "chat" || !s.Question || !s.T.Spec.Chat {
				out = append(out, s)
			}
		}
		return out
	},
	"givenname": func(ref string) string { _, n, _ := strings.Cut(ref, " "); return n },
	"chatpath": func(id string) string {
		if id == "" {
			return "/"
		}
		return "/c/" + id
	},
	"mayfields": func(sp core.Spec) (out []string) {
		m := mayOf(sp)
		for _, x := range []struct {
			on   bool
			name string
		}{{m.Files, "files"}, {m.Web, "web"}, {m.Send, "send"}, {m.Accounts, "accounts"}, {m.Harder, "harder"}, {m.Sandboxed, "sandboxed"}} {
			if x.on {
				out = append(out, x.name)
			}
		}
		return out
	},
	"isprose": func(name string) bool { return strings.HasSuffix(strings.ToLower(name), ".md") },
	"program": func() string { return name.Command },
	"upper":   uiUpper,
	"pair":    func(a, b any) uiPair { return uiPair{a, b} },
	"invite": func(app, link string) string {
		return "You have an account on " + app + ", which does work you hand over. Open this link and do what it says: " + link
	},
	"mark":     func(key, word, icon string) uiState { return uiState{key, word, icon} },
	"joinsp":   func(ss []string) string { return strings.Join(ss, " ") },
	"len64":    func(s string) int64 { return int64(len(s)) },
	"slice8":   func(s string) string { return Visible(s[:min(len(s), 8)]) },
	"path":     func(id string) string { return "/tasks/" + id },
	"tasks":    func(t core.Task) []core.Task { return []core.Task{t} },
	"live":     func(t core.Task) bool { return !t.Terminal() },
	"jsontext": func(r json.RawMessage) string { return uiInput(r) },
	"proof":    uiProof,
	"whytier":  uiWhyTier,
	"book":     uiBook,
	"tone": func(s string) string {
		return map[string]string{"run": "running", "ok": "done", "bad": "failed", "needs": "needs"}[s]
	},
	"caps": uiCaps, "meter": uiMeterOf,
	"meterusd": func(label string, now, most float64) uiMeter {
		if most <= 0 {
			return uiMeter{}
		}
		return uiMeter{label, uiUSD(now), uiUSD(most), uiPct(now, most)}
	},
	"paidlabel": func(p string) string { return uiLine(40, p) + " today" },
	"span":      func(s int) string { return uiSpan(time.Duration(s) * time.Second) },
	"ms":        uiMS,
	"pcti":      func(a, b int) int { return uiPct(float64(a), float64(b)) },
	"pctf":      func(f float64) int { return uiPct(f, 1) },
	"iff": func(c bool, a, b string) string {
		if c {
			return a
		}
		return b
	},
	"falls": func() []uiFall { return []uiFall{uiFallback("tell"), uiFallback("ask"), uiFallback("stop")} },
	"inputtype": func(s string) string {
		switch s {
		case "secret":
			return "password"
		case "url":
			return "url"
		}
		return "text"
	},
	"provpath": func(p ProviderPage) string {
		if p.Item.ID == "" {
			return "/providers/new"
		}
		return "/providers/" + p.Item.ID
	},
	"propstate": func(s string) uiState {
		switch s {
		case "evaluated":
			return uiState{"needs", "Waiting for you", "ask"}
		case "approved":
			return uiState{"done", "Approved", "done"}
		case "rejected":
			return uiState{"killed", "Rejected", "kill"}
		case "rolled back":
			return uiState{"killed", "Rolled back", "loop"}
		}
		return uiState{"queued", "Being tested", "queue"}
	},
	"fixlevel": func(s string) uiState {
		switch s {
		case "code":
			return uiState{"ok", "Changes the program", "done"}
		case "gate":
			return uiState{"ok", "A check enforces it", "done"}
		case "skill":
			return uiState{"held", "Weak: only an instruction", "ask"}
		}
		return uiState{"held", "Weak: only a request", "ask"}
	},
	"judged": func(fs []learn.Found, status string) (out []learn.Found) {
		for _, f := range fs {
			if f.Status == status {
				out = append(out, f)
			}
		}
		return out
	},
	"few":   func(ss []string) []string { return ss[max(0, len(ss)-5):] },
	"times": func(f float64) string { return strconv.FormatFloat(f, 'f', 1, 64) },
	"spanf": func(s float64) string {
		if s < 600 {
			return strconv.Itoa(int(s+.5)) + "s"
		}
		return uiSpan(time.Duration(s * float64(time.Second)))
	},
	"width": func(g ByWidth) string {
		switch {
		case g.To == 1:
			return "One at a time"
		case g.To == 0:
			return fmt.Sprintf("%d or more at once", g.From)
		}
		return fmt.Sprintf("%d to %d at once", g.From, g.To)
	},
	"skillstate": func(s string) uiState {
		switch s {
		case "active":
			return uiState{"done", "In use", "done"}
		case "draft":
			return uiState{"queued", "Draft", "queue"}
		}
		return uiState{"killed", "Retired", "kill"}
	},
	"billgroups": uiBillGroups,
	"terminal":   func(t core.Task) bool { return t.Terminal() },
	"writable": func(sp core.Spec) string {
		if sp.Output == core.ReadOnly {
			return "Nothing, it only reads"
		}
		return Visible(sp.Output)
	},
}

type uiPair struct{ A, B any }

type uiMeter struct {
	Label, Now, Max string
	Pct             int
}

func uiMeterOf(label string, now, most int, unit string) uiMeter {
	if most <= 0 {
		return uiMeter{}
	}
	return uiMeter{label, uiTok(now) + unit, uiTok(most) + unit, uiPct(float64(now), float64(most))}
}

func uiCaps(cs []string) string {
	words := map[string]string{"read": "read files", "work": "change files in its folder", "web-read": "read web pages", "external-read": "read from the internet",
		"external-write": "send things out, after a yes", core.CapAccounts: "use your accounts", "destructive": "delete, after a yes", "spend": "spend money, after a yes"}
	var out []string
	for _, c := range cs {
		if w := words[c]; w != "" {
			c = w
		}
		out = append(out, Visible(c))
	}
	if len(out) == 0 {
		return "Nothing special"
	}
	return uiUpper(strings.Join(out, ", "))
}

type uiKindGroup struct {
	Title, Help, Icon string
	Kinds             []ProviderKind
}

// uiBillGroups sorts the choice of a first provider by the question people
// really have: what will this cost me?
func uiBillGroups(ks []ProviderKind) []uiKindGroup {
	gs := []uiKindGroup{{Title: "A plan you already pay for", Help: "No extra charge per use", Icon: "loop"}, {Title: "Free, on a machine of your own", Help: "Needs a model already running there", Icon: "home"},
		{Title: "Pay for each use", Help: "You set a daily limit", Icon: "coin"}, {Title: "Other", Icon: "plug"}}
	for _, k := range ks {
		i := map[string]int{"subscription": 0, "free": 1, "metered": 2}
		n, ok := i[k.Billing]
		if !ok {
			n = 3
		}
		gs[n].Kinds = append(gs[n].Kinds, k)
	}
	var out []uiKindGroup
	for _, x := range gs {
		if len(x.Kinds) > 0 {
			out = append(out, x)
		}
	}
	return out
}

func uiAny[T any](list []T, f func(T) bool) bool {
	for _, x := range list {
		if f(x) {
			return true
		}
	}
	return false
}

// uiShell is what the frame around a page needs besides the Shell.
type uiShell struct {
	Shell
	Here, Path string
	Nav        []uiNavItem
}

type uiNavItem struct {
	Key, Name, Href, Icon string
	Here                  bool
	Count                 int
	Main                  bool   // in the bar itself; the others are under Settings
	Tab                   bool   // in the bar of a phone
	What                  string // what a page under Settings is for
}

// InSettings: the page shown is one of those under Settings.
func (u uiShell) InSettings() bool {
	return slices.ContainsFunc(u.Nav, func(it uiNavItem) bool { return it.Here && !it.Main })
}

func uiShellFor(s Shell, here, p string) uiShell {
	if s.App == "" {
		s.App = name.App
	}
	q := ""
	if s.Showing != "" {
		q = "?" + "profile=" + template.URLQueryEscaper(s.Showing)
	}
	u := uiShell{Shell: s, Here: here, Path: p}
	add := func(key, name, href, icon, what string) {
		it := uiNavItem{Key: key, Name: name, Href: href + q, Icon: icon, Here: key == here, What: what, Main: what == "", Tab: key == "chat" || key == "board" || key == "schedules"}
		if key == "chat" {
			it.Count = s.Needs
		} else if key == "agents" {
			it.Count = s.NeedsWork
		}
		u.Nav = append(u.Nav, it)
	}
	add("chat", "Chat", "/", "chat", "")
	add("projects", "Projects", "/projects", "home", "")
	add("board", "Board", "/board", "board", "")
	add("agents", "Agents", "/agents", "people", "")
	add("schedules", "Schedules", "/schedules", "clock", "")
	add("sites", "Sites", "/sites", "globe", "")
	add("search", "Search", "/search", "search", "")
	add("memory", "Memory", "/memory", "book", "")
	add("skills", "Skills", "/skills", "spark", "")
	add("providers", "Models", "/providers", "plug", "What does the thinking, and in which order")
	add("rules", "Rules", "/rules", "rule", "What it may do by itself, and what it must ask")
	add("accounts", "Accounts", "/accounts", "key", "GitHub and others it may use for you, without seeing the key")
	add("phone", "Phone and notices", "/phone", "bell", "Get told, and answer from your phone")
	add("data", "Your data", "/data", "down", "Take your chats, memory, skills and notes away, or bring notes in")
	add("costs", "Costs", "/costs", "coin", "What was used, and what it would cost")
	add("health", "Health", "/health", "pulse", "Whether everything works")
	if s.Viewer.Name != "" {
		add("me", "Your account", "/me", "person", "How you sign in, and your passkeys")
	}
	if s.Viewer.Owner {
		add("access", "Sign-in and invites", "/access", "key", "Who can come in, and from where")
		add("people", "People", "/people", "people", "Who can sign in, and how it works for you")
	}
	return u
}

// Text.

// uiLine is one visible line of at most n characters.
func uiLine(n int, s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		s = strings.TrimSpace(string(r[:n])) + "…"
	}
	return Visible(s)
}

// uiSaidLines is what a /command came to, a line at a time: at most 60, so
// /help and /models fit whole.
func uiSaidLines(s string) []string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = uiLine(400, l); l != "" && len(out) < 60 {
			out = append(out, l)
		}
	}
	return out
}

// uiGist is the start of a text too long to read among others, without its marks. It is
// empty for a short one, which is shown whole.
func uiGist(s string) string {
	if len([]rune(s)) <= 220 && strings.Count(s, "\n") < 4 {
		return ""
	}
	return uiLine(150, strings.NewReplacer("**", "", "`", "", "#", "").Replace(s))
}

// uiRich shows `text in backticks` as something to type, with a copy button
// when scripts run. Everything is made visible and escaped first.
func uiRich(s string) template.HTML {
	var b strings.Builder
	parts := strings.Split(Visible(s), "`")
	for i, p := range parts {
		p = template.HTMLEscapeString(p)
		if i%2 == 1 && i < len(parts)-1 {
			b.WriteString(`<code class="type" data-copy>` + p + `</code>`)
		} else {
			if i%2 == 1 {
				b.WriteString("`")
			}
			b.WriteString(p)
		}
	}
	return template.HTML(b.String())
}

// uiText is a block of exact text and how much of it there is.
type uiText struct {
	Text  string
	Long  bool
	Lines int
	Chars int
}

func uiCode(s string) uiText {
	t := uiText{Text: Visible(s), Lines: strings.Count(s, "\n") + 1, Chars: len([]rune(s))}
	t.Long = t.Lines > 16 || t.Chars > 1400
	return t
}

func uiJSON(v any) string {
	if r, ok := v.(json.RawMessage); ok && len(r) == 0 {
		return ""
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false) // the template escapes; \u003c would be harder to read
	enc.SetIndent("", "  ")
	if enc.Encode(v) != nil {
		return Visible(fmt.Sprint(v))
	}
	return Visible(strings.TrimSpace(b.String()))
}

func uiUpper(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

func uiCount(n int, one string) string {
	many := one + "s"
	if strings.HasSuffix(one, "y") && !strings.HasSuffix(one, "day") {
		many = one[:len(one)-1] + "ies"
	}
	if n == 1 {
		return "1 " + one
	}
	return uiNum(n) + " " + many
}

func uiNames(ss []string) string {
	var out []string
	for _, s := range ss {
		out = append(out, uiTier(s))
	}
	return Visible(strings.Join(out, ", "))
}

// Numbers.

func uiUSD(f float64) string {
	switch {
	case f == 0:
		return "$0"
	case f < 0.01:
		return "under 1¢"
	case f >= 1000:
		return "$" + uiNum(int(math.Round(f)))
	}
	return fmt.Sprintf("$%.2f", f)
}

// uiBelow says what the tasks under one are doing, and what they cost with it.
func uiBelow(b Below, usd float64) string {
	var s []string
	for _, x := range []struct {
		n int
		w string
	}{{b.Working, "working"}, {b.Queued, "queued"}, {b.Waiting, "waiting for a person"}, {b.Done, "done"}, {b.Failed, "failed"}} {
		if x.n > 0 {
			s = append(s, strconv.Itoa(x.n)+" "+x.w)
		}
	}
	return strings.Join(append(s, uiUSD(usd)+" list price in all"), ", ")
}

func uiNum(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func uiTok(n int) string {
	switch {
	case n >= 1e6:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10000:
		return fmt.Sprintf("%dk", n/1000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk", float64(n)/1000)
	}
	return strconv.Itoa(n)
}

func uiBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d kB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

func uiPct(a, b float64) int {
	if b <= 0 {
		return 0
	}
	return max(0, min(100, int(math.Round(100*a/b))))
}

// Time. The script keeps these current, so it must format them the same way.

func uiSpan(d time.Duration) string {
	d = d.Abs()
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		if m := int(d.Minutes()) % 60; m > 0 {
			return fmt.Sprintf("%dh %dm", int(d.Hours()), m)
		}
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func uiTime(kind, ts, text string) template.HTML {
	t := at(ts)
	if t.IsZero() {
		return template.HTML(template.HTMLEscapeString(Visible(ts)))
	}
	return template.HTML(fmt.Sprintf(`<time datetime="%s" title="%s" data-%s>%s</time>`,
		t.UTC().Format(time.RFC3339), t.Local().Format("Mon Jan 2 2006, 15:04:05"), kind, text))
}

func uiAgo(ts string) template.HTML {
	return uiTime("ago", ts, uiSpan(time.Since(at(ts)))+" ago")
}

func uiUntil(ts string) template.HTML {
	d := time.Until(at(ts))
	if d <= 0 {
		return uiTime("until", ts, uiSpan(d)+" ago")
	}
	return uiTime("until", ts, "in "+uiSpan(d))
}

func uiClock(ts string) template.HTML {
	return uiTime("at", ts, at(ts).Local().Format("15:04:05"))
}

func uiDay(t time.Time) string {
	n := time.Now()
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, time.Local)
	switch d := t.Local(); {
	case !d.Before(today) && d.Before(today.AddDate(0, 0, 1)):
		return "Today"
	case !d.Before(today.AddDate(0, 0, -1)) && d.Before(today):
		return "Yesterday"
	case !d.Before(today) && d.Before(today.AddDate(0, 0, 2)):
		return "Tomorrow"
	case d.After(today.AddDate(0, 0, -300)):
		return d.Format("Mon Jan 2")
	default:
		return d.Format("Jan 2, 2006")
	}
}

func uiStamp(ts string) template.HTML {
	t := at(ts)
	return uiTime("at", ts, uiDay(t)+" "+t.Local().Format("15:04"))
}

// uiTook is how long a task has run, waited or took, for its row.
func uiTook(t core.Task) template.HTML {
	switch {
	case t.Terminal() && t.StartedAt != "":
		return template.HTML(uiSpan(at(t.UpdatedAt).Sub(at(t.StartedAt))))
	case t.Terminal():
		return "not started"
	case t.State == core.StateQueued:
		return uiTime("for", t.CreatedAt, uiSpan(time.Since(at(t.CreatedAt))))
	case t.State == core.StateBlocked:
		return uiTime("for", t.UpdatedAt, uiSpan(time.Since(at(t.UpdatedAt))))
	}
	return uiTime("for", t.StartedAt, uiSpan(time.Since(at(t.StartedAt))))
}

// Tasks.

func uiTier(s string) string {
	if n := core.TierNames[core.NormalizeTier(cmp.Or(s, core.TierAuto))]; n != "" {
		return n
	}
	if r, ok := model.RoleOf(s); ok {
		return r.Name
	}
	return Visible(uiUpper(s))
}

type uiState struct{ Key, Word, Icon string }

// uiWorking says how many open tasks are at work and how many are held up. A task
// that waits for an answer is not running, and a finished part of one is neither.
func uiWorking(p BoardPage) string {
	run, wait := 0, 0
	for _, r := range p.Running {
		switch k := uiStateOf(r.T, p.Halted != nil).Key; {
		case r.T.Terminal():
		case k == "running":
			run++
		default:
			wait++
		}
	}
	s := strconv.Itoa(run) + " running, "
	if wait > 0 {
		s += strconv.Itoa(wait) + " held up, "
	}
	return s + strconv.Itoa(len(p.Queued)) + " queued"
}

func uiStateOf(t core.Task, halted bool) uiState {
	if t.Spec.External && !t.Terminal() {
		if askingPerson(t) {
			return uiState{"needs", agentName(t) + " needs you", "ask"}
		}
		if t.Claim != nil {
			return uiState{"running", "With @" + t.Claim.Name, "run"}
		}
		name := "the agent"
		if t.Spec.Agent != nil {
			name = "@" + t.Spec.Agent.Name
		}
		return uiState{"queued", "Waiting for " + name + " to claim", "queue"}
	}
	switch t.State {
	case core.StateRunning:
		if halted {
			return uiState{"held", "Paused", "pause"}
		}
		return uiState{"running", "Running", "run"}
	case core.StateQueued:
		return uiState{"queued", "Queued", "queue"}
	case core.StateWaiting:
		return uiState{"needs", "Needs a yes", "ask"}
	case core.StateBlocked:
		return uiState{"needs", "Stopped", "halt"}
	case core.StateDone:
		return uiState{"done", "Done", "done"}
	case core.StateFailed:
		return uiState{"failed", "Failed", "fail"}
	case core.StateKilled:
		return uiState{"killed", "Ended early", "kill"}
	}
	return uiState{"queued", Visible(t.State), "queue"}
}

func uiCost(t core.Task) float64 { return t.Usage.CostUSD + t.ChildCost }

// uiNode is a row with the ones under it.
type uiNode struct {
	Row
	State uiState
	Note  string // why it is not moving, or how it ended
	Open  bool   // show the children
	Kids  []uiNode
}

// uiTree nests rows by depth. A row whose parent is not in the list stands at
// the top.
func uiTree(rows []Row, halted bool) []uiNode {
	i := 0
	var walk func(depth int) []uiNode
	walk = func(depth int) []uiNode {
		var out []uiNode
		for i < len(rows) && rows[i].Depth >= depth {
			n := uiNode{Row: rows[i], State: uiStateOf(rows[i].T, halted), Note: uiLine(200, rows[i].Reason)}
			t := n.T
			if n.Note == "" {
				switch {
				case t.State == core.StateDone && t.Result != nil:
					n.Note = uiLine(200, t.Result.Summary)
				case t.State == core.StateFailed || t.State == core.StateKilled:
					n.Note = uiLine(200, strings.Trim(uiUpper(t.Reason)+". "+t.Detail, ". "))
				case t.State == core.StateBlocked:
					n.Note = uiLine(200, uiStuckOf(t).Title+". "+t.Detail)
				}
			}
			i++
			n.Kids = walk(rows[i-1].Depth + 1)
			n.Open = !t.Terminal() || uiAny(n.Kids, func(k uiNode) bool { return !k.T.Terminal() })
			out = append(out, n)
		}
		return out
	}
	return walk(0)
}

type uiDayGroup struct {
	Day   string
	Nodes []uiNode
}

type uiDone struct {
	First, Rest []uiDayGroup
	RestCount   int
}

// uiFinished groups by day and keeps all but the newest folded away.
func uiFinished(rows []Row, halted bool) uiDone {
	const show = 20
	var d uiDone
	for i, n := range uiTree(rows, halted) {
		to := &d.First
		if i >= show {
			to = &d.Rest
			d.RestCount++
		}
		day := uiDay(at(n.T.UpdatedAt))
		if len(*to) == 0 || (*to)[len(*to)-1].Day != day {
			*to = append(*to, uiDayGroup{Day: day})
		}
		g := &(*to)[len(*to)-1]
		g.Nodes = append(g.Nodes, n)
	}
	return d
}

// Approvals.

type uiField struct {
	field
	Label string
	Code  uiText
	Main  bool // decides what happens, so it is shown largest
}

type uiAsk struct {
	core.Approval
	T        core.Task
	Class    uiClass
	Title    string
	Fields   []uiField
	Preview  string
	Yes      string
	Editable bool
	Expired  bool
	Soon     bool
	Halted   bool
	OnTask   bool   // shown on the task's own page
	From     string // where to go back to: task, chat, home, or "" for the board
	Always   string // the words of the always-allow button; "" when there is none
	Asks     string // why this is asked every time, when it is
	// Batch says where this card sits in a step that asked for several
	// calls at once. Cards are asked one at a time per task (the next
	// appears after this answer), so without this a second card looks
	// like the first one came back.
	Batch string
	// BatchShort is Batch's first sentence alone, for the collapsed
	// summary bar: simultaneous cards must be distinguishable before
	// any of them is opened, not only inside the opened card.
	BatchShort string
}

type uiClass struct{ Tone, Word, Icon, Help string }

func uiClassOf(c string) uiClass {
	switch c {
	case core.ClassExternalWrite:
		return uiClass{"warn", "Sends something out", "send", "Other people or systems will see the result. It cannot be called back."}
	case core.ClassDestructive:
		return uiClass{"danger", "Cannot be undone", "trash", "This deletes or overwrites something for good."}
	case core.ClassSpend:
		return uiClass{"danger", "Spends money", "coin", "This costs real money."}
	case core.ClassExternalRead:
		return uiClass{"warn", "Reads from outside", "globe", "It fetches something from the internet. Nothing is sent except the request."}
	case core.ClassWork:
		return uiClass{"warn", "Changes files", "pencil", "It works inside its own folder."}
	case core.ClassHost:
		return uiClass{"warn", "Looks after this machine", "loop", "Only Zmora itself changes. An update is checked against its signature and backed up first, and Zmora goes back by itself if the new one does not start."}
	case core.ClassRead:
		return uiClass{"warn", "Only reads", "eye", "Nothing is changed."}
	}
	return uiClass{"danger", "Unknown risk: " + Visible(c), "ask", "This kind of action is not recognised, so treat it as risky."}
}

// uiRank puts what matters most for a decision first.
func uiRank(name string) int {
	for i, n := range []string{"to", "recipient", "recipients", "cc", "bcc", "channel", "url", "host", "amount", "account", "command", "path", "paths", "subject", "title", "body", "message", "text", "content"} {
		if strings.EqualFold(name, n) {
			return i
		}
	}
	return 50
}

func uiAskOf(t core.Task, halted, onTask bool) *uiAsk {
	in, ok := core.Next(t).(core.AwaitDecision)
	if !ok {
		return nil
	}
	a := &uiAsk{Approval: in.Approval, T: t, Class: uiClassOf(in.Approval.Class), Halted: halted, OnTask: onTask, Yes: "Yes, run it"}
	if n := len(t.Steps); n > 0 {
		calls := t.Steps[n-1].Calls()
		if len(calls) > 1 {
			waiting := 0
			for i, c := range calls {
				if c != nil && c.CallID == a.CallID {
					a.BatchShort = fmt.Sprintf("Call %d of %d asked together", i+1, len(calls))
					a.Batch = a.BatchShort + ". "
				}
				if c != nil && c.State != core.CallFinished && c.CallID != a.CallID {
					waiting++
				}
			}
			if a.Batch != "" && waiting > 0 {
				a.Batch += "The rest wait for this answer; any that need a yes are asked one at a time, next."
			}
		}
	}
	if onTask {
		a.From = "task"
	}
	for _, f := range fields(a.Input) {
		a.Fields = append(a.Fields, uiField{field: f, Label: uiUpper(strings.ReplaceAll(f.Name, "_", " ")), Code: uiCode(f.Text)})
		a.Editable = a.Editable || f.Editable
		if r := uiRank(f.Name); r < 5 {
			a.Yes = "Yes, send it"
		}
	}
	sort.SliceStable(a.Fields, func(i, j int) bool { return uiRank(a.Fields[i].Name) < uiRank(a.Fields[j].Name) })
	if a.Approval.Class == core.ClassSpend {
		a.Yes = "Yes, spend it"
	}
	var bits []string
	for i := range a.Fields {
		a.Fields[i].Main = i == 0 || a.Fields[i].Name == "command"
		bits = append(bits, a.Fields[i].Text)
	}
	a.Preview = uiLine(140, strings.Join(bits, " · "))
	switch a.Tool {
	case "shell":
		a.Title = "Run this command in its folder?"
		if a.Why != "" {
			a.Title = "Run this command anyway?"
		}
	case "network_shell":
		a.Title = "Let this command use the network?"
		var in struct{ Command string }
		json.Unmarshal(a.Input, &in)
		if h := uiHosts(in.Command); len(h) == 1 {
			// Only what it names; the command below may reach more.
			a.Title = "Let this command reach " + uiLine(120, h[0]) + "?"
		}
	case "web_get":
		a.Title = "Fetch this page?"
		if core.MadeUp(t, core.ToolRequested{CallID: a.CallID, Tool: a.Tool, Input: a.Input}) {
			a.Title = "Open an address you did not give it?"
			a.Class.Help = "You did not give it this address, and no page it read has it. Whatever is written in an address reaches that site, so look at all of it."
		}
	case core.Browse:
		a.Title, a.Command = "Open this page in its browser?", nil
		if core.MadeUp(t, core.ToolRequested{CallID: a.CallID, Tool: a.Tool, Command: core.BrowserCommand, Input: a.Input}) {
			a.Title = "Open an address you did not give it?"
			a.Class.Help = "You did not give it this address, and no page it read has it. Whatever is written in an address reaches that site, so look at all of it."
		}
	case core.BrowseAct:
		uiAskSteps(a)
	default:
		if _, base, ok := core.AccountOf(a.Command); ok {
			// Zmora's own words: what the account is called is its person's.
			a.Title = "Change something at " + uiLine(120, strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")) + "?"
			a.Class.Help = "It goes there with your key, which the agent never sees. It cannot be called back."
			if tool, is := core.ServiceToolOf(a.Command); is {
				a.Title = "Use " + uiLine(60, tool) + " at " + strings.TrimPrefix(a.Title, "Change something at ")
				a.Class.Help = "What is below goes there, with your key if it has one. The agent never sees the key. It cannot be called back."
			} else if a.Approval.Class == core.ClassExternalRead {
				a.Title, a.Class.Help = "Read from "+strings.TrimPrefix(a.Title, "Change something at "), "It is read with your key, which the agent never sees."
			}
			break
		}
		a.Title = "Use " + Visible(a.Tool) + "?"
		for _, x := range t.Tools {
			if x.Name == a.Tool && x.Description != "" {
				a.Title = uiLine(160, x.Description)
			}
		}
	}
	if a.Why != "" {
		// The classification reason, on the card itself: ordinary shell
		// runs card-free, so this one is here for its shape.
		if core.SmallHelper(t) {
			// Approve-all/YOLO do not lift this card in a small
			// helper (core.ModeSaysForTask); say so, or the card
			// reads as a mode that failed to apply.
			a.Asks = "Asked because " + a.Why + ". Ordinary commands run without a card; in a local/light helper this shape always asks a person — approve-all and YOLO do not lift it here, and nothing can always allow it."
		} else {
			a.Asks = "Asked because " + a.Why + ". Ordinary commands run without a card; approve-all or YOLO would let this one run too, and nothing can always allow it."
		}
		a.Class.Help = "This is broader or harder to undo than ordinary shell work, so it asks first."
	} else if s, ok := core.ScopeOf(a.Approval); ok {
		a.Always = uiAlways(s)
	} else if !core.Grantable(a.Approval.Class) {
		a.Asks = "Sending out, deleting and spending are asked every time. Nothing can always allow them."
	}
	left := time.Until(at(a.ExpiresAt))
	a.Expired, a.Soon = left <= 0, left < 15*time.Minute
	return a
}

// uiAlways is what an always-allow of this scope would say yes to, as a button.
func uiAlways(s core.Scope) string {
	site := uiLine(60, s.Site)
	switch s.Tool {
	case "web_get":
		return "Always allow pages from " + site
	case core.Browse:
		return "Always allow opening " + site + " in its browser"
	case "shell":
		return "Always allow commands in its folder"
	case core.HostUpkeep:
		return map[string]string{"update_check": "Always allow checking for updates", "update_apply": "Always allow installing signed updates",
			"restart": "Always allow restarting Zmora", "rollback": "Always allow going back to the program before"}[s.Action]
	}
	w := "Always allow " + Visible(s.Tool)
	if s.Action != "" && s.Action != s.Tool {
		w = "Always allow " + Visible(s.Action)
	}
	if site != "" {
		w += " at " + site
	}
	return w
}

// uiAsks lists the open approvals, the one that closes first on top.
func uiAsks(ts []core.Task, halted bool) []*uiAsk {
	var out []*uiAsk
	for _, t := range ts {
		if a := uiAskOf(t, halted, false); a != nil {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { // what runs out first, then what already did
		if a, b := out[i], out[j]; a.Expired != b.Expired {
			return b.Expired
		}
		return at(out[i].ExpiresAt).Before(at(out[j].ExpiresAt))
	})
	return out
}

// uiStuck is a stopped task in words, with the answers that can work.
type uiStuck struct {
	T        core.Task
	Title    string
	Help     string
	Label    string // of the note
	Retry    string // button, empty when it cannot continue
	MayRun   bool
	Allow    bool // a yes to the next provider
	CanRan   bool // "it ran" makes no sense for a check
	Cmd      uiText
	OnTask   bool
	From     string
	Question bool
	Raise    bool // can start again one tier up
	Accept   bool // a person may take the result unjudged
}

func uiStuckOf(t core.Task) uiStuck {
	s := uiStuck{T: t, Label: "Note for the agent (optional)", Retry: "Try again"}
	switch t.Reason {
	case core.ReasonMayHaveRun:
		s.Title, s.Help = "A command may have run", "Contact was lost while this was running. Check whether it took effect, then say what happened."
		s.MayRun, s.CanRan, s.Label = true, true, "What you found, or its output if you know it (optional)"
		if n := len(t.Steps); n > 0 {
			for _, c := range t.Steps[n-1].Calls() {
				if c != nil && c.State == core.CallLost {
					s.Cmd, s.CanRan = uiCode(uiInput(c.Input)), !c.Verify
				}
			}
		}
	case core.ReasonWorker:
		s.Title, s.Question = "It has a question", true
		s.Label, s.Retry = "Your answer", "Answer and continue"
	case core.ReasonPerson:
		s.Title, s.Question = agentName(t)+" needs you", true
		s.Help = "Only you can answer this. Your answer goes back to " + agentName(t) + ", which claims the work again and carries on."
		s.Label, s.Retry = "Your answer", "Answer and continue"
	case core.ReasonRefusals:
		s.Title, s.Help = "It kept giving answers that could not be used", "Say what to do differently."
	case core.ReasonFailures:
		s.Title, s.Help = "Its work failed the check twice", "Say what to change, then let it try again."
	case core.ReasonOutgrown:
		s.Title, s.Help = "Too much for the small model", "The orchestrator model takes over by itself."
	case core.ReasonSteps:
		s.Title, s.Help, s.Retry = "It took too many steps", "It cannot continue. Start a new, smaller task instead.", ""
	case core.ReasonBudget:
		s.Title, s.Help, s.Retry = "It used up its limit", "It cannot continue. Start a new task with a larger limit instead.", ""
	case core.ReasonParentEnded:
		s.Title, s.Help, s.Retry = "The task that needed this has ended", "Nobody is waiting for the result any more.", ""
	case core.ReasonModel:
		s.Title, s.Help = "No model was available", "Check Providers, then try again. It picks up where it stopped."
	case core.ReasonFallback:
		s.Title, s.Help, s.Retry, s.Allow = "Its first choice is not available", "You asked to be asked before it moves on to the next provider. A yes counts for this task only.", "Use the next provider", true
	case core.ReasonCutOff:
		s.Title, s.Help = "The model was cut off several times", "Trying again picks up where it stopped."
	case core.ReasonHand:
		s.Title, s.Help = "The command runner did not answer", "Check Health, then try again. It picks up where it stopped."
	case core.ReasonJudge:
		s.Title, s.Help, s.Retry, s.Accept = "Nobody looked over its result", "The result is there, but the judge could not be asked. Read it yourself, or have the judge try again.", "Ask the judge again", true
	case core.ReasonGate:
		s.Title, s.Help = "Its result could not be checked", "Trying again picks up where it stopped."
	case core.ReasonApproval:
		s.Title, s.Help, s.Retry = "Nobody answered in time", "Nothing was run. You can have it ask again.", "Ask me again"
	case core.ReasonDenied:
		s.Title, s.Help = "You said no several times", "Say what it should do instead."
	case core.ReasonProvider:
		s.Title, s.Help = "The provider refused to answer", "Above is what it said. Nothing else was asked, here or elsewhere. Change what you ask in a new task, or try again as it is."
	default:
		s.Title = Visible(uiUpper(strings.ReplaceAll(t.Reason, "_", " ")))
	}
	s.Raise = core.CanRaise(t)
	return s
}

func uiStucks(ts []core.Task, onTask bool) []uiStuck {
	var out []uiStuck
	for _, t := range ts {
		s := uiStuckOf(t)
		if s.OnTask = onTask; onTask {
			s.From = "task"
		}
		out = append(out, s)
	}
	return out
}

// uiInput is a call's input as a person would write it: the bare command, or
// one line per field.
func uiInput(in json.RawMessage) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(in, &m) != nil {
		return string(in)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := uiRank(keys[i]), uiRank(keys[j]); a != b {
			return a < b
		}
		return keys[i] < keys[j]
	})
	var out []string
	for _, k := range keys {
		s := string(m[k])
		json.Unmarshal(m[k], &s)
		if len(keys) > 1 || (k != "command" && k != "url") {
			s = k + ": " + s
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

// Engine, sign-ins and capacity.

type uiEngineView struct{ Key, Word, Icon, Help string }

func uiEngine(l LocalEngine) uiEngineView {
	switch l.Mode {
	case "ready":
		return uiEngineView{"ok", "Ready", "done", "Taking work."}
	case "busy":
		word := "In use"
		if l.Label != "" {
			word = Visible(uiUpper(l.Label))
		}
		return uiEngineView{"off", word, "pause", "The machine is being used for something else, so local work waits."}
	case "asleep":
		return uiEngineView{"off", "Asleep", "moon", "It wakes when there is work for it."}
	case "down":
		return uiEngineView{"bad", "Not answering", "fail", "Local work waits until it is back."}
	}
	return uiEngineView{"off", "Not tried yet", "queue", "It has not had any work yet."}
}

// uiLogin says how a sign-in is doing.
type uiLoginView struct {
	Key, Word, Icon string
	When            template.HTML
	Do              string
}

func uiLogin(l model.Status) uiLoginView {
	usable, problem, expires, until, why := l.State != "signed-out", l.Detail, l.Expires, l.Until.Format(time.RFC3339), l.Detail
	left, hasEnd := time.Until(at(expires)), !at(expires).IsZero()
	switch {
	case usable && time.Until(at(until)) > 0:
		return uiLoginView{"off", "Resting", "pause", uiUntil(until), uiUpper(Visible(why)) + ". Work moves to the next provider in the chain, or waits."}
	case !usable && hasEnd && left <= 0:
		return uiLoginView{"bad", "Sign-in ended", "fail", uiUntil(expires), "Sign in again to use it. Until then work moves on or waits."}
	case !usable:
		return uiLoginView{"bad", uiUpper(Visible(problem)), "fail", "", "Sign in again to use it. Until then work moves on or waits."}
	case hasEnd && left < expiryWarning:
		do := "Sign in again before then, on its Providers page, so nothing stops."
		if l.SharedSignIn {
			do += " Its folder may be shared with another program; signing in again in Zmora gives it a folder of its own."
		}
		return uiLoginView{"soon", "Sign-in ends soon", "ask", uiUntil(expires), do}
	case l.EndUnknown():
		return uiLoginView{"ok", "Works", "done", "", endUnknown}
	}
	return uiLoginView{"ok", "Works", "done", uiUntil(expires), ""}
}

// uiCells is one mark per call that can run at once.
func uiCells(s SlotUse) []bool {
	out := make([]bool, min(max(s.Total, s.Used), 24))
	for i := range out {
		out[i] = i < s.Used
	}
	return out
}

type uiIssue struct{ Text, Href string }

// uiTrouble lists what is wrong on the health page, worst first.
func uiTrouble(p HealthPage) []uiIssue {
	var out []uiIssue
	if p.HandDown {
		out = append(out, uiIssue{"The command runner is not answering, so no command can run", "#runner"})
	}
	for _, h := range p.Hands {
		if !h.First && h.State != "works" && h.State != handOff && h.State != "unknown" {
			out = append(out, uiIssue{"The machine " + Visible(h.Name) + ": " + Visible(h.Words), "#hand-" + h.ID})
		}
	}
	for _, l := range p.Logins {
		if v := uiLogin(l); v.Key == "bad" {
			out = append(out, uiIssue{"The sign-in " + Visible(l.Name) + " does not work", "#sign-ins"})
		} else if v.Key == "soon" {
			out = append(out, uiIssue{"The sign-in " + Visible(l.Name) + " ends soon", "#sign-ins"})
		}
	}
	if p.Local.Mode == "down" {
		out = append(out, uiIssue{"The local model is not answering", "#local"})
	}
	for _, x := range p.Paid {
		if x.Blocked {
			out = append(out, uiIssue{"The paid budget of " + Visible(x.Profile) + " is used up for today", "#paid"})
		}
	}
	return out
}

// Costs.

type uiBar struct {
	X, W, Mid            string // percent
	LocalY, LocalH       int
	CloudY, CloudH       int
	Label, Title         string
	ShowWide, ShowNarrow bool
	Today                bool
	Day                  CostDay
}

type uiCosts struct {
	Bars                     []uiBar
	Height, Water            int
	MaxLocal, MaxCloud       int
	Share, TokShare          int
	Local, Cloud             int
	LocalTokens, CloudTokens int
	List, Paid               float64
	Estimated                int // calls in the window whose usage was estimated
	PaidEstimated            int // of those, metered: inside the Money spent figure
	From                     string
	Rows                     []store.CostRow
	Any                      bool
}

const uiCostDays = 30

// uiCostView covers the last 30 days. Days without calls keep their place, so
// the axis is honest.
func uiCostView(p CostsPage) uiCosts {
	c := uiCosts{Height: 248}
	by := map[string]CostDay{}
	for _, d := range p.Days {
		by[d.Day] = d
	}
	n := time.Now()
	last := time.Date(n.Year(), n.Month(), n.Day(), 12, 0, 0, 0, time.Local)
	first := last
	for _, d := range p.Days {
		if t, err := time.ParseInLocation("2006-01-02", d.Day, time.Local); err == nil && t.Before(first) {
			first = t.Add(12 * time.Hour)
		}
	}
	if lo := last.AddDate(0, 0, 1-uiCostDays); first.Before(lo) {
		first = lo
	}
	if hi := last.AddDate(0, 0, -6); first.After(hi) {
		first = hi // a week at least, or one day fills the page
	}
	c.From = first.Format("Jan 2")
	var days []CostDay
	for d := first; !d.After(last.Add(time.Hour)); d = d.AddDate(0, 0, 1) {
		k := d.Format("2006-01-02")
		x := by[k]
		x.Day = k
		days = append(days, x)
		c.Local += x.LocalCalls
		c.Cloud += x.CloudCalls
		c.LocalTokens += x.LocalTokens
		c.CloudTokens += x.CloudTokens
		c.List += x.ListUSD
		c.Paid += x.PaidUSD
		c.Estimated += x.EstimatedCalls
		c.PaidEstimated += x.PaidEstimatedCalls
		c.MaxLocal, c.MaxCloud = max(c.MaxLocal, x.LocalCalls), max(c.MaxCloud, x.CloudCalls)
	}
	c.Any = c.Local+c.Cloud > 0
	c.Share = uiPct(float64(c.Local), float64(c.Local+c.Cloud))
	if c.Share == 100 && c.Cloud > 0 {
		c.Share = 99 // never claim all of it
	}
	c.TokShare = uiPct(float64(c.LocalTokens), float64(c.LocalTokens+c.CloudTokens))
	// Local rises above the line, cloud hangs below it, on one scale.
	const top, bottom, room = 18, 18, 24
	plot := c.Height - top - bottom - room
	scale := float64(plot) / float64(max(1, c.MaxLocal+c.MaxCloud))
	c.Water = top + int(float64(c.MaxLocal)*scale)
	w := 100.0 / float64(len(days))
	every := max(1, int(math.Ceil(float64(len(days))/15)))
	for i, d := range days {
		t, _ := time.ParseInLocation("2006-01-02", d.Day, time.Local)
		back := len(days) - 1 - i
		b := uiBar{Day: d, X: fmt.Sprintf("%.3f%%", w*float64(i)+w*0.14), W: fmt.Sprintf("%.3f%%", w*0.72), Mid: fmt.Sprintf("%.3f%%", w*(float64(i)+0.5)),
			Label: t.Format("Jan 2"), Today: back == 0, ShowWide: back%every == 0, ShowNarrow: back%max(every, int(math.Ceil(float64(len(days))/5))) == 0,
			Title: fmt.Sprintf("%s: %s local, %s cloud", t.Format("Jan 2"), uiCount(d.LocalCalls, "call"), uiCount(d.CloudCalls, "call"))}
		b.LocalH, b.CloudH = int(math.Ceil(float64(d.LocalCalls)*scale)), int(math.Ceil(float64(d.CloudCalls)*scale))
		b.LocalY, b.CloudY = c.Water-b.LocalH, c.Water+2
		c.Bars = append(c.Bars, b)
	}
	sum := map[store.CostRow]store.CostRow{}
	for _, r := range p.Rows {
		if r.Day < days[0].Day {
			continue
		}
		k := store.CostRow{Profile: r.Profile, Tier: r.Tier, Model: r.Model, Billing: r.Billing, Provider: r.Provider}
		s := sum[k]
		k.Calls, k.TokensIn, k.TokensOut, k.CostUSD, k.EstimatedCalls = s.Calls+r.Calls, s.TokensIn+r.TokensIn, s.TokensOut+r.TokensOut, s.CostUSD+r.CostUSD, s.EstimatedCalls+r.EstimatedCalls
		sum[store.CostRow{Profile: r.Profile, Tier: r.Tier, Model: r.Model, Billing: r.Billing, Provider: r.Provider}] = k
	}
	for _, r := range sum {
		c.Rows = append(c.Rows, r)
	}
	sort.Slice(c.Rows, func(i, j int) bool {
		a, b := c.Rows[i], c.Rows[j]
		if a.Calls != b.Calls {
			return a.Calls > b.Calls
		}
		return a.Profile+a.Tier+a.Model+a.Provider < b.Profile+b.Tier+b.Model+b.Provider
	})
	return c
}

// Schedules.

// uiCron puts common cron lines in words. Others stay as they are.
func uiCron(s string) string {
	f := strings.Fields(s)
	if len(f) != 5 {
		return Visible(s)
	}
	min, hour, dom, mon, dow := f[0], f[1], f[2], f[3], f[4]
	months := ""
	if mon != "*" {
		var ms []string
		for _, x := range strings.Split(mon, ",") {
			n, err := strconv.Atoi(x)
			if err != nil || n < 1 || n > 12 {
				return Visible(s)
			}
			ms = append(ms, time.Month(n).String())
		}
		months = uiAnd(ms)
	}
	if n, ok := strings.CutPrefix(min, "*/"); ok && hour == "*" && dom == "*" && dow == "*" {
		return "Every " + Visible(n) + " minutes"
	}
	m, err := strconv.Atoi(min)
	if err != nil || m < 0 || m > 59 {
		return Visible(s)
	}
	day := ""
	names := map[string]string{"0": "Sunday", "1": "Monday", "2": "Tuesday", "3": "Wednesday", "4": "Thursday", "5": "Friday", "6": "Saturday", "7": "Sunday"}
	switch {
	case dom == "*" && dow == "*":
		day = "Every day"
	case dom == "*" && dow == "1-5":
		day = "Every weekday"
	case dom == "*" && names[dow] != "":
		day = "Every " + names[dow]
	case dow == "*":
		if d, err := strconv.Atoi(dom); err == nil {
			day = "On day " + strconv.Itoa(d) + " of every month"
			if months != "" {
				day = "On day " + strconv.Itoa(d) + " of " + months
			}
		}
	}
	if day == "" || (months != "" && dow != "*") || (months != "" && dom == "*") {
		return Visible(s)
	}
	if hour == "*" {
		if day == "Every day" {
			return fmt.Sprintf("Every hour at :%02d", m)
		}
		return Visible(s)
	}
	if n, ok := strings.CutPrefix(hour, "*/"); ok && day == "Every day" {
		return "Every " + Visible(n) + " hours"
	}
	var at []string
	for _, h := range strings.Split(hour, ",") {
		x, err := strconv.Atoi(h)
		if err != nil || x < 0 || x > 23 {
			return Visible(s)
		}
		at = append(at, fmt.Sprintf("%02d:%02d", x, m))
	}
	return day + " at " + uiAnd(at)
}

func uiAnd(ss []string) string {
	n := len(ss)
	if n < 2 {
		return strings.Join(ss, "")
	}
	return strings.Join(ss[:n-1], ", ") + " and " + ss[n-1]
}

// Skills and memory.

type uiSkill struct {
	Name     string
	Versions []SkillItem // the one in use first
	Tasks    int
}

func uiSkillGroups(items []SkillItem) []uiSkill {
	var out []uiSkill
	pos := map[string]int{}
	for _, it := range items {
		i, ok := pos[it.Kind+"/"+it.Name]
		if !ok {
			i = len(out)
			pos[it.Kind+"/"+it.Name] = i
			out = append(out, uiSkill{Name: it.Name})
		}
		out[i].Versions = append(out[i].Versions, it)
		out[i].Tasks += it.Runs
	}
	rank := map[string]int{"active": 0, "draft": 1, "retired": 2}
	for _, g := range out {
		sort.SliceStable(g.Versions, func(i, j int) bool { return rank[g.Versions[i].Status] < rank[g.Versions[j].Status] })
	}
	return out
}

type uiDiffLine struct{ Kind, Mark, Text string }

func uiDiff(s string) []uiDiffLine {
	var out []uiDiffLine
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		d := uiDiffLine{"same", " ", Visible(l)}
		switch {
		case strings.HasPrefix(l, "@@"), strings.HasPrefix(l, "+++"), strings.HasPrefix(l, "---"):
			d.Kind = "head"
		case strings.HasPrefix(l, "+"):
			d = uiDiffLine{"new", "+", Visible(l[1:])}
		case strings.HasPrefix(l, "-"):
			d = uiDiffLine{"old", "−", Visible(l[1:])}
		case strings.HasPrefix(l, " "):
			d.Text = Visible(l[1:])
		}
		out = append(out, d)
	}
	return out
}

func uiConfidence(f float64) string {
	switch {
	case f >= 0.85:
		return "Well supported"
	case f >= 0.6:
		return "Likely"
	}
	return "Uncertain"
}

type uiConflict struct {
	ID, Text string
	Here     bool
	Open     string // the conflict to settle
}

// uiConflicts finds what a memory contradicts among those on the page.
func uiConflicts(m MemoryItem, all []MemoryItem) []uiConflict {
	var out []uiConflict
	for i, id := range m.Conflicts {
		c := uiConflict{ID: id}
		if i < len(m.Open) {
			c.Open = m.Open[i]
		}
		for _, x := range all {
			if x.ID == id {
				c.Text, c.Here = uiLine(160, x.Text), true
			}
		}
		out = append(out, c)
	}
	return out
}

// Providers and chains.

type uiProvider struct{ Key, Word, Icon string }

func uiProviderState(s string) uiProvider {
	switch s {
	case "ready":
		return uiProvider{"ok", "Ready", "done"}
	case "untested", "":
		return uiProvider{"off", "Not tested yet", "queue"}
	case "signed-out":
		return uiProvider{"bad", "Signed out", "fail"}
	case "resting":
		return uiProvider{"off", "Resting", "pause"}
	case "asleep":
		return uiProvider{"off", "Asleep", "moon"}
	case "busy":
		return uiProvider{"off", "Busy", "pause"}
	case "down":
		return uiProvider{"bad", "Not answering", "fail"}
	case "no-price":
		return uiProvider{"soon", "Needs a price", "ask"}
	case "off":
		return uiProvider{"off", "Turned off", "kill"}
	}
	return uiProvider{"bad", "Has a problem", "fail"}
}

type uiBill struct{ Key, Word, Icon, Help string }

func uiBilling(s string) uiBill {
	switch s {
	case "free", "local":
		return uiBill{"free", "Free", "home", "Runs without a bill, usually on a machine of your own."}
	case "subscription":
		return uiBill{"sub", "Subscription", "loop", "Uses a plan you already pay for. No extra charge per use."}
	case "metered", "paid":
		return uiBill{"paid", "Pay per use", "coin", "Costs money for each use, up to your daily budget."}
	}
	return uiBill{"none", Visible(uiUpper(s)), "queue", ""}
}

type uiFall struct{ Key, Word, Icon, Choice, Help string }

func uiFallback(s string) uiFall {
	switch s {
	case "tell":
		return uiFall{s, "if not, move on and tell me", "bell", "Carry on and tell me", "It moves to the next one and you get a notice."}
	case "ask":
		return uiFall{s, "if not, ask me first", "ask", "Ask me first", "The task waits for your yes before it moves on."}
	case "stop":
		return uiFall{s, "if not, stop here", "stop", "Stop", "The task waits until the first one works again. The rest are not used."}
	}
	return uiFall{"", "if not, still to decide", "ask", "", ""}
}

type uiChain struct {
	Chain
	Items               []ProviderItem
	Steps               []uiStep
	Fall                uiFall
	From                string // "setup" on the setup page
	Works               bool
	Stand               string // which one is in use, in words
	StandKey, StandIcon string
	Path                bool     // draw the steps
	Brief               *uiStep  // the one in use, in place of the steps of the tier it follows
	Edit                []uiStep // what the form starts with; none while it follows a tier
	Own                 string   // the tier it would follow without models of its own
	IfNone              string
	Spend               string
}

type uiStep struct {
	ChainStep
	N, Last int
	Items   []ProviderItem
	Tier    string
	State   uiProvider
	Bill    uiBill
	Use     string     // using, passed (tried and not usable), spare
	Open    bool       // the details need attention
	Choices []ModelRow // of its provider, for browsers without scripts
	Unknown bool       // the chosen model is not among them
}

func uiChainOf(c Chain, items []ProviderItem, from string) uiChain {
	u := uiChain{Chain: c, Items: items, Fall: uiFallback(c.OnFallback), From: from, Works: c.Using >= 0 && c.Using < len(c.Steps)}
	for i, s := range c.Steps {
		x := uiStepOf(s, i, len(c.Steps)-1, c.Tier, items)
		switch {
		case i == c.Using:
			x.Use = "using"
		case i < c.Using:
			x.Use = "passed"
		default:
			x.Use = "spare"
		}
		u.Steps = append(u.Steps, x)
	}
	u.Edit, u.Path, u.IfNone = u.Steps, len(c.Steps) > 0, "The task waits, and you are told."
	switch r := c.Role; {
	case r != nil && !r.On:
		u.Stand, u.StandKey, u.StandIcon, u.Path = "Off", "off", "kill", false
	case len(c.Steps) == 0:
		u.Stand, u.StandKey, u.StandIcon = "Nothing chosen yet", "off", "queue"
	case !u.Works, r != nil && r.Paused != "":
		u.Stand, u.StandKey, u.StandIcon = "Not working", "bad", "fail"
	case c.Using > 0:
		u.Stand, u.StandKey, u.StandIcon = "On fallback", "soon", "down"
	case r != nil && r.Follows != "":
		u.Stand, u.StandKey, u.StandIcon = "Uses your "+r.Follows+" models", "ok", "done"
	default:
		u.Stand, u.StandKey, u.StandIcon = "On first choice", "ok", "done"
	}
	if r := c.Role; r != nil {
		if r.Follows != "" && !c.Editing {
			if u.Edit = nil; u.Path {
				u.Path, u.Brief = false, &u.Steps[max(0, min(c.Using, len(u.Steps)-1))]
			}
		}
		if x, _ := model.RoleOf(c.Tier); x.Follows != "" {
			u.Own = uiTier(x.Follows)
		}
		if x, _ := model.RoleOf(c.Tier); x.Optional() {
			u.IfNone = r.Without
		} else if x.ID == core.RoleJudge {
			u.IfNone = "The result waits for you to look at it."
		} else {
			u.IfNone = "The work waits, and you are told."
		}
	}
	switch {
	case c.DailyUSD != "":
		u.Spend = "$" + strconv.FormatFloat(c.SpentUSD, 'f', 2, 64) + " of $" + c.DailyUSD + " used today"
	case c.SpentUSD > 0:
		u.Spend = "$" + strconv.FormatFloat(c.SpentUSD, 'f', 2, 64) + " used today"
	}
	return u
}

type uiTrial struct {
	Key, Icon, Word, At string
	Refused             bool // it is not used until somebody says so
}

func uiTrialOf(tier string, t *StepTrial) uiTrial {
	score := fmt.Sprintf("%d of %d right", t.Right, t.Of)
	if t.Rounds > 1 {
		score = fmt.Sprintf("passed %d of %d rounds, %s", t.Passed, t.Rounds, score)
	}
	if t.Untrue > 0 {
		score += fmt.Sprintf(", %d made up", t.Untrue)
	}
	switch {
	case t.Error != "":
		return uiTrial{"bad", "fail", "Could not be tested: " + t.Error, t.At, tier == core.RoleMemory && t.Of > 0 && !t.Fit && t.Accepted == ""}
	case t.Of == 0:
		return uiTrial{}
	case t.Fit:
		return uiTrial{"ok", "done", score, t.At, false}
	case t.Accepted != "":
		return uiTrial{"soon", "ask", score + ", used because you said so", t.At, false}
	}
	return uiTrial{"bad", "fail", score + ": not good enough for this", t.At, tier == core.RoleMemory}
}

type uiEffort struct{ Key, Word string }

func uiEfforts() []uiEffort {
	return []uiEffort{{"", "What suits the work"}, {"off", "Off"}, {"low", "A little"}, {"medium", "Medium"}, {"high", "A lot"}}
}

// uiOwnOpen: something in the fold on the setup page needs to be seen.
func uiOwnOpen(cs []uiChain) bool {
	return slices.ContainsFunc(cs, func(c uiChain) bool { return c.Role != nil && (c.Editing || c.Problem != "" || c.Role.Paused != "") })
}

func uiStepOf(s ChainStep, i, last int, tier string, items []ProviderItem) uiStep {
	x := uiStep{ChainStep: s, N: i, Last: last, Items: items, Tier: tier, State: uiProviderState(s.Status), Bill: uiBilling(s.Billing)}
	priced := s.PriceIn != "" && s.PriceOut != "" || s.Row != nil && s.Row.Price
	for _, it := range items {
		if it.ID == s.Provider {
			x.Choices = it.Models
		}
	}
	// A page has many of these lists, so a long one is left to the script.
	if len(x.Choices) > 60 {
		x.Choices = nil
		if s.Row != nil {
			x.Choices = []ModelRow{*s.Row}
		}
	}
	x.Unknown = s.Model != "" && !slices.ContainsFunc(x.Choices, func(m ModelRow) bool { return m.ID == s.Model })
	x.Open = s.Problem != "" || (s.Billing == "metered" && !priced) || s.Effort != "" || s.Context != ""
	return x
}

func uiBlankStep(c uiChain) uiStep {
	return uiStepOf(ChainStep{}, len(c.Steps), len(c.Steps), c.Tier, c.Items)
}

func uiLower(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func uiMS(ms int64) string {
	if ms < 10000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return uiSpan(time.Duration(ms) * time.Millisecond)
}

// uiCheckedBy says who looked at a result, for a person who has to decide how far to
// trust it.
func uiCheckedBy(t core.Task) string {
	switch core.CheckedBy(t) {
	case core.ByCommand:
		return "The check that came with the task was run, and it passed."
	case core.ByJudge:
		return "Another model read the result and found it good."
	case core.ByPerson:
		return "A person accepted it. Nothing else checked it."
	case core.ByAuthor:
		return "Nobody checked this but the task itself."
	}
	return ""
}
