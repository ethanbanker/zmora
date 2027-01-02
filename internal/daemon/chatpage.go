package daemon

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"zmora/internal/core"
)

const recentChats = 30

// allMay is what a new chat may do until somebody unticks it.
var allMay = May{Files: true, Web: true, Send: true, Accounts: true}

// chat fills the front page, or a conversation if there is one with this id.
func (s *web) chat(sc scope, id string) (ChatPage, bool) {
	p := ChatPage{Shell: s.shell(sc, "Chat"), May: allMay, Accounts: s.accountNames(sc.me.Name)}
	all := s.e.Tasks()
	by := make(map[string]core.Task, len(all))
	for _, t := range all {
		by[t.ID] = t
	}
	in := func(t core.Task) string { return chatRoot(by, t.ID) }
	var seen []core.Task
	for _, t := range all {
		if !sc.sees(t.Profile) {
			continue
		}
		seen = append(seen, t)
		needs := t.State == core.StateWaiting || s.e.needsPerson(t)
		root := in(t)
		if id != "" && root != id {
			// Work it handed out belongs to the conversation too.
			for up := t; up.Spec.ParentID != "" && root != id; {
				var ok bool
				if up, ok = by[up.Spec.ParentID]; !ok {
					break
				}
				root = in(up)
			}
		}
		if id != "" && root != id {
			continue
		}
		if t.State == core.StateWaiting {
			p.Pending = append(p.Pending, t)
		} else if needs {
			p.Decide = append(p.Decide, t)
		}
		if id == "" || t.Spec.ParentID != "" {
			continue
		}
		p.Turns = append(p.Turns, ChatTurn{T: t, Chat: id})
	}
	var open []core.Task
	for _, t := range seen {
		if !t.Terminal() && t.Profile == sc.me.Name && (id == "" || chatRoot(by, t.ID) == id) {
			open = append(open, t)
		}
	}
	p.Cards = s.cardViews(sc.me.Name, open)
	{
		prefs := s.e.ChatPrefsOf(sc.me.Name, id)
		if w := prefs.words(s.e.providerName(prefs.Provider)); w != "" {
			p.Locked = prefs.Provider != ""
			if id == "" {
				p.LockLine = "For your next chat: " + w
			} else {
				p.LockLine = w
			}
		}
	}
	p.Recent, p.More, p.Archived, p.Hidden = s.chats(sc.me.Name, seen, by)
	if id == "" {
		p.Projects = projectRefs(s.e.cfg.Settings.Projects(sc.me.Name))
		for _, h := range s.e.handViews(sc.me) {
			if h.First {
				p.Folder = path.Join(h.Dir, sc.me.Folder())
			}
		}
		return p, true
	}
	if len(p.Turns) == 0 {
		return p, false
	}
	p.ID, p.Title, p.In = id, cmp.Or(core.DisplayGoal(p.Turns[0].T.Spec), "Chat"), s.projectRef(p.Turns[0].T)
	last := &p.Turns[len(p.Turns)-1]
	last.Last = true
	p.May = mayOf(last.T.Spec)
	for i := 1; i < len(p.Turns); i++ {
		p.Turns[i].Before = p.Turns[i-1].T.Spec.Attached
	}
	for i := range p.Turns {
		p.Turns[i].Viewer = sc.me.Name
		for _, t := range all {
			if t.Spec.ParentID == p.Turns[i].T.ID && sc.sees(t.Profile) {
				p.Turns[i].Children = append(p.Turns[i].Children, Row{T: t})
			}
		}
		if !p.Turns[i].T.Terminal() {
			p.Turns[i].Facts = s.e.liveFactsOf(p.Turns[i].T, all, p.Shell.Halted != nil)
		}
		// The log is read only where the page needs it: for what was asked and
		// answered on the way, and for what goes on now.
		if t := &p.Turns[i]; !t.T.Terminal() || len(t.T.Prior) > 0 || len(t.Children) > 0 {
			var err error
			if t.Events, err = s.e.EventsOf(t.T); err != nil {
				p.Error = err.Error()
			}
		}
	}
	return p, true
}

// chats are the conversations among these tasks, the newest first, split
// by where person put them: home (and whether there are more than fit),
// archived, hidden. by has every task there is.
func (s *web) chats(person string, ts []core.Task, by map[string]core.Task) (out []ChatItem, more bool, archived, hidden []ChatItem) {
	vis := s.e.chatVisMap(person)
	at := map[string]int{}
	var all []ChatItem
	for _, t := range ts {
		root := chatRoot(by, t.ID)
		if root != "" && t.ID == root {
			at[root] = len(all)
			all = append(all, ChatItem{ID: root, Title: cmp.Or(core.DisplayGoal(t.Spec), firstLine(core.Said(t.Spec))), In: s.projectRef(t), State: vis[root]})
		}
		if i, ok := at[root]; ok {
			all[i].Last, all[i].Needs = t, t.State == core.StateWaiting || s.e.needsPerson(t)
		}
	}
	slices.SortStableFunc(all, func(a, b ChatItem) int { return cmp.Compare(b.Last.UpdatedAt, a.Last.UpdatedAt) })
	for i := range all {
		if !all[i].Last.Terminal() {
			st := uiStateOf(all[i].Last, false)
			all[i].Now, all[i].NowKey = st.Word, st.Key
		}
	}
	for _, c := range all {
		switch c.State {
		case ChatArchived:
			archived = append(archived, c)
		case ChatHidden:
			hidden = append(hidden, c)
		default:
			out = append(out, c)
		}
	}
	return out[:min(len(out), recentChats)], len(out) > recentChats, archived, hidden
}

func mayOf(sp core.Spec) May {
	return May{Files: sp.Output != core.ReadOnly, Web: slices.Contains(sp.Capabilities, "web-read"),
		Send: slices.Contains(sp.Capabilities, core.ClassExternalWrite), Accounts: slices.Contains(sp.Capabilities, core.CapAccounts), Harder: sp.Tier == core.TierDeep, Sandboxed: sp.Sandboxed}
}

func postedMay(f url.Values) May {
	return May{Files: f.Get("files") != "", Web: f.Get("web") != "", Send: f.Get("send") != "", Accounts: f.Get("accounts") != "", Harder: f.Get("harder") != "", Sandboxed: f.Get("sandboxed") != ""}
}

func (s *web) chatRoutes() {
	// The composer's slash menu, fetched the first time / is typed so the
	// chat page itself stays light and the model list is fresh.
	s.mux.HandleFunc("GET /slash-book", func(w http.ResponseWriter, r *http.Request) {
		me := viewer(r)
		in := r.URL.Query().Get("in")
		if in != "" {
			if turns := s.e.Conversation(in); len(turns) == 0 || turns[0].Profile != me.Name {
				refuse(w, 404, "there is no such conversation")
				return
			}
		}
		prefs := s.e.ChatPrefsOf(me.Name, in)
		models := s.e.AvailableModels(me.Name)
		for i := range models {
			models[i].Locked = models[i].Provider == prefs.Provider && models[i].Model == prefs.Model
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(SlashBookJSON(s.e.SlashCommandsFor(me.Name), models, s.e.AgentsFor(me.Name))))
	})
	s.get("/{$}", func(r *http.Request, sc scope) any {
		p, _ := s.chat(sc, "")
		p.Draft = uiLine(400, r.URL.Query().Get("say"))
		return p
	})
	s.mux.HandleFunc("GET /c/{id}", func(w http.ResponseWriter, r *http.Request) {
		p, ok := s.chat(s.scope(r), r.PathValue("id"))
		if !ok {
			s.message(w, r, 404, "Not found", "There is no such conversation.")
			return
		}
		put(w, 200, p)
	})
	s.mux.HandleFunc("POST /say", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		in, text := r.PostForm.Get("in"), r.PostForm.Get("text")
		project := r.PostForm.Get("project")
		if IsSlash(text) && len(r.PostForm["given"]) == 0 {
			if f := strings.Fields(strings.ToLower(text)); f[0] == "/yolo" && (len(f) == 1 || f[1] == "on") && s.sure(r) != nil {
				http.Redirect(w, r, sureBack(r, "/rules#mode"), http.StatusSeeOther) // a fresh passkey first, for non-owners
				return
			}
			if in != "" {
				if turns := s.e.Conversation(in); len(turns) == 0 || turns[0].Profile != viewer(r).Name {
					s.message(w, r, 404, "Not found", "There is no such conversation.")
					return
				}
			}
			res, err := s.e.Slash(r.Context(), viewer(r).Name, in, text)
			if errors.Is(err, errSlash) && !strings.HasPrefix(strings.TrimSpace(text), "/help") && len(strings.Fields(text)) > 3 {
				goto task // a path, likely, in something to do
			}
			if err == nil && res.Go != "" {
				http.Redirect(w, r, res.Go, http.StatusSeeOther)
				return
			}
			if err == nil && res.Say != "" {
				text = res.Say // /deep or /swarm with words: run them as the message
				goto task
			}
			said := res.Text
			p, ok := s.chat(s.scope(r), in)
			if !ok {
				s.message(w, r, 404, "Not found", "There is no such conversation.")
				return
			}
			if p.Said = said; err != nil {
				p.Draft, p.Problem = text, err.Error()
			}
			// It could have changed how this person is asked: the bar says so.
			if m, on := s.e.ModeOf(viewer(r).Name); on != core.ModeAsk {
				p.Shell.Mode, p.Shell.YoloEnded = m, ""
			} else {
				p.Shell.Mode = core.ModeSet{}
				p.Shell.YoloEnded = ""
				if yoloEnded(m, on) {
					p.Shell.YoloEnded = m.Until
				}
			}
			put(w, cmp.Or(map[bool]int{true: 409}[err != nil], 200), p)
			return
		}
	task:
		id, err := s.e.Say(r.Context(), viewer(r).Name, in, project, text, postedMay(r.PostForm), r.PostForm["given"]...)
		if err == nil {
			http.Redirect(w, r, "/c/"+cmp.Or(in, id)+"#end", http.StatusSeeOther)
			return
		}
		p, ok := s.chat(s.scope(r), in)
		if !ok {
			s.message(w, r, 404, "Not found", "There is no such conversation.")
			return
		}
		p.Given = r.PostForm["given"][:min(len(r.PostForm["given"]), mostGiven)]
		p.Draft, p.Problem, p.May = text, err.Error(), postedMay(r.PostForm)
		if x, ok := s.e.cfg.Settings.Project(viewer(r).Name, project); ok && in == "" {
			p.In = ProjectRef{x.ID, x.Name}
		}
		put(w, 409, p)
	})
	s.mux.HandleFunc("GET /tasks/{id}/files/{n}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.theirs(r)
		n, bad := strconv.Atoi(r.PathValue("n"))
		if err != nil || bad != nil {
			s.message(w, r, 404, "Not found", "There is no such file.")
			return
		}
		file, b, err := s.e.ReadFile(r.Context(), t, n)
		if err != nil {
			s.message(w, r, 404, "Cannot open this file", uiUpper(err.Error())+".")
			return
		}
		if r.URL.Query().Has("download") {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(file))
			w.Write(b)
			return
		}
		look, kind := lookOf(file, b)
		if r.URL.Query().Has("look") && look != "" {
			// Only inside the page made for it, which keeps it from going anywhere. By itself
			// it could send this browser to another site, with words of the file in the address.
			if r.Header.Get("Sec-Fetch-Site") != "same-origin" || !slices.Contains([]string{"iframe", "image"}, r.Header.Get("Sec-Fetch-Dest")) {
				http.Redirect(w, r, r.URL.Path, http.StatusSeeOther)
				return
			}
			w.Header().Set("Content-Security-Policy", lookPolicy)
			w.Header().Set("Content-Type", kind)
			w.Write(b)
			return
		}
		p := FilePage{Shell: s.shell(s.scope(r), file), T: t, Chat: s.chatOf(t), N: n, Name: file, Size: int64(len(b)), Look: look}
		if look == "page" {
			w.Header().Set("Content-Security-Policy", ContentPolicy+"; frame-src 'self'")
		}
		if utf8.Valid(b) && !strings.Contains(string(b), "\x00") {
			p.Text = string(b)
		}
		put(w, 200, p)
	})
}

// lookPolicy is what a page that a task made may do: run by itself, as a stranger. It has
// no part in the sign-in of whoever looks at it, loads nothing and sends nothing.
const lookPolicy = "sandbox allow-scripts; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src data: blob:; font-src data:; media-src data: blob:; form-action 'none'; base-uri 'none'; frame-ancestors 'self'; webrtc 'block'"

// lookOf says how a file can be looked at, and as what it is sent then.
func lookOf(name string, b []byte) (look, kind string) {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		if len(b) > 0 && utf8.Valid(b) {
			return "page", "text/html; charset=utf-8"
		}
	case ".svg":
		return "picture", "image/svg+xml"
	case ".pdf":
		return "pdf", "application/pdf"
	default:
		if k := http.DetectContentType(b); slices.Contains([]string{"image/png", "image/jpeg", "image/gif", "image/webp"}, k) {
			return "picture", k
		}
	}
	return "", ""
}

// cameFrom is where a form goes when it is done: the place it was sent from.
func (s *web) cameFrom(from string, t core.Task) string {
	switch from {
	case "task":
		return "/tasks/" + t.ID
	case "home":
		return "/"
	case "project":
		if t.Spec.Project != "" {
			return "/projects/" + t.Spec.Project
		}
	case "chat":
		if id := s.chatOf(t); id != "" {
			return "/c/" + id + "#end"
		}
		return "/"
	}
	return "/board"
}

// chatOf is the conversation a task belongs to, itself or through the one that handed
// it out, or "".
func (s *web) chatOf(t core.Task) string {
	for t.Spec.ParentID != "" {
		up, ok := s.e.Task(t.Spec.ParentID)
		if !ok {
			return ""
		}
		t = up
	}
	if turns := s.e.Conversation(t.ID); len(turns) > 0 {
		return turns[0].ID
	}
	return ""
}

// uiTries are things a person can press to see what this is for.
var uiTries = []string{
	"What is in my work folder, and what is it for?",
	"Write a packing list for a rainy week away and save it as a file",
	"Explain compound interest with one example I can check by hand",
	"Read https://example.com and tell me what it says",
}

func renderChat(w io.Writer, p ChatPage) error { return uiExec(w, "ui-chat", p) }
func renderFile(w io.Writer, p FilePage) error { return uiExec(w, "ui-file", p) }

// uiTurn is one thing a person said and what came of it, in the words of the page.
type uiTurn struct {
	T       core.Task
	Said    string
	Talk    []uiSaid // questions and answers on the way
	Doing   []uiEntry
	Now     string // what it does at the moment; "" once it is over
	Answer  template.HTML
	Files   []uiLink
	Given   []uiLink // what they attached to it
	Set     []string // reminders, as they really are
	Bad     string   // why there is no answer
	Again   bool     // saying the same once more can help
	Last    bool
	Chat    string
	Asking  bool   // a question of its own is open
	Copy    string // the answer as it was written
	OwnIron bool   // it ran on their own hardware
	Room    gcView // worker group room, when helpers were spawned
	Workers int
	Working int
	Worked  int
}

type uiSaid struct {
	Mine bool // the person's
	Open bool // the question that is open now
	Text string
}

// factsOf is the turn's live facts, with the page's halted state over
// whatever was gathered when the page was built.
func factsOf(c ChatTurn, halted bool) liveFacts {
	f := c.Facts
	f.Halted = halted
	return f
}

func uiTurnOf(c ChatTurn, halted bool) uiTurn {
	t := c.T
	u := uiTurn{T: t, Said: uiPlain(core.Said(t.Spec)), Last: c.Last, Chat: c.Chat, OwnIron: t.Tier == core.TierHelpers, Set: setIn(t), Given: newIn(t, c.Before)}
	if len(c.Children) > 0 {
		u.Room = uiGroupChat(TaskPage{T: t, Children: c.Children, Events: c.Events, Shell: Shell{Viewer: Viewer{Name: c.Viewer}}})
		u.Workers = len(u.Room.Threads)
		for _, th := range u.Room.Threads {
			if th.StateKey == "done" {
				u.Worked++
			} else if th.StateKey == "running" || th.StateKey == "queued" {
				u.Working++
			}
		}
	}
	open := ""
	for _, ev := range c.Events {
		switch ev.Type {
		case core.EvTaskBlocked:
			var p core.Blocked
			json.Unmarshal(ev.Payload, &p)
			if open = ""; p.Reason == core.ReasonWorker || p.Reason == core.ReasonPerson {
				open = p.Detail
			}
		case core.EvTaskResolved:
			var p core.Resolved
			json.Unmarshal(ev.Payload, &p)
			if open != "" && p.Decision == core.ResolveRetry && p.Note != "" {
				u.Talk = append(u.Talk, uiSaid{Text: uiPlain(open)}, uiSaid{Mine: true, Text: uiPlain(p.Note)})
			}
			open = ""
		}
	}
	switch t.State {
	case core.StateDone:
		if t.Result != nil {
			u.Answer, u.Copy = uiProse(t.Result.Summary), Visible(t.Result.Summary)
			for i, a := range t.Result.Artifacts {
				u.Files = append(u.Files, uiLink{Href: fmt.Sprintf("/tasks/%s/files/%d", t.ID, i), Text: Visible(a), Kind: artifactKind(a)})
			}
		}
		return u
	case core.StateFailed:
		u.Bad, u.Again = "This did not work out. "+uiSentence(cmp.Or(t.Detail, t.Reason)), c.Last
		return u
	case core.StateKilled:
		u.Bad, u.Again = "This was stopped before it was done.", c.Last
		return u
	case core.StateBlocked:
		if t.Reason == core.ReasonWorker || t.Reason == core.ReasonPerson {
			u.Asking = true
			u.Talk = append(u.Talk, uiSaid{Text: uiPlain(t.Detail), Open: true})
			return u
		}
		u.Now = liveStatus(t, factsOf(c, halted))
	default:
		u.Now = liveStatus(t, factsOf(c, halted))
	}
	for _, e := range uiTimeline(c.Events) {
		if t.State == core.StateWaiting && e.Icon == "ask" && e.Tone == "needs" {
			continue // it has not run: the card asks about it
		}
		if !e.Quiet && (e.Cmd.Text != "" || e.CallID != "") {
			u.Doing = append(u.Doing, e)
		}
	}
	if n := len(u.Doing); n > 4 {
		u.Doing = u.Doing[n-4:]
	}
	return u
}

func uiSentence(s string) string {
	if s = uiUpper(uiLine(500, s)); s != "" && !strings.ContainsAny(s[len(s)-1:], ".!?…") {
		s += "."
	}
	return s
}

// artifactKind: what can preview inline in chat.
func artifactKind(name string) string {
	switch strings.ToLower(path.Ext(name)) {
	case ".html", ".htm":
		return "page"
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".svg":
		return "picture"
	case ".pdf":
		return "pdf"
	}
	return ""
}
