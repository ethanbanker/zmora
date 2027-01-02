package daemon

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"zmora/internal/core"
)

// A conversation is a row of tasks, each the answer to one thing a person said. So
// everything that holds for a task holds for it: it survives a crash, runs nothing
// twice, and asks before anything leaves the machine.

// May is what a person lets one message do, and how hard it is worth thinking about.
type May struct{ Files, Web, Send, Accounts, Harder, Sandboxed bool }

const chatBefore = 12_000 // bytes of a conversation that are told again

// Conversation is every part of the one a task belongs to, the oldest first. It is
// empty for a task that is not part of any.
func (e *Engine) Conversation(id string) []core.Task {
	all := e.Tasks()
	by := make(map[string]core.Task, len(all))
	for _, t := range all {
		by[t.ID] = t
	}
	root := chatRoot(by, id)
	if root == "" {
		return nil
	}
	var out []core.Task
	for _, t := range all {
		if t.Spec.Chat && chatRoot(by, t.ID) == root {
			out = append(out, t)
		}
	}
	return out
}

// chatRoot is the first part of the conversation a task is in, or "".
func chatRoot(by map[string]core.Task, id string) string {
	t, ok := by[id]
	if !ok || !t.Spec.Chat {
		return ""
	}
	for {
		up, ok := by[t.Spec.Follows]
		if !ok || !up.Spec.Chat || up.Profile != t.Profile {
			return t.ID
		}
		t = up
	}
}

// Say adds what a person said to a conversation, or starts one if in is "". It
// answers with the first task of the conversation. While a question is open, the text
// is its answer. A new one can be in a project; it stays where it began.
func (e *Engine) Say(ctx context.Context, person, in, project, text string, may May, files ...string) (string, error) {
	if text = strings.TrimSpace(text); text == "" {
		return "", errors.New("write something first")
	}
	e.talk.Lock()
	defer e.talk.Unlock()
	if in == "" {
		all, err := e.attach(person, "", nil, files)
		if err != nil {
			return "", err
		}
		return e.say(person, project, text, may, nil, all)
	}
	turns := e.Conversation(in)
	if len(turns) == 0 || turns[0].Profile != person {
		return "", errors.New("there is no such conversation")
	}
	root, last := turns[0].ID, turns[len(turns)-1]
	all, err := e.attach(person, "", last.Spec.Attached, files)
	if err != nil {
		return "", err
	}
	switch {
	case last.Terminal():
	case last.State == core.StateBlocked && core.Settled(last):
		if last.Reason == core.ReasonWorker || last.Reason == core.ReasonPerson {
			// A question is open — a worker's, or an outside
			// agent's needs_person: what they type is its answer.
			return root, e.Resolve(ctx, last.ID, core.Resolved{Decision: core.ResolveRetry, By: person, Note: text, Attached: all})
		}
		if !letGo(last.Reason) {
			return "", errors.New("one step is still open. Answer it first, then go on")
		}
		if err := e.Resolve(ctx, last.ID, core.Resolved{Decision: core.ResolveFail, By: person, Note: "went on without it"}); err != nil {
			return "", err
		}
		turns = e.Conversation(in)
	case last.State == core.StateWaiting:
		return "", errors.New("it is waiting for your yes or no. Answer that first, then go on")
	case last.Spec.External:
		// Handed to an outside agent: it may take a while to claim
		// and report. The conversation goes on; the report lands in
		// that turn when it comes.
	default:
		return "", errors.New("it is still working on what you said before. Wait until it is done, or stop it")
	}
	_, err = e.say(person, "", text, may, turns, all)
	return root, err
}

// letGo: nothing is lost or left open by going on without this one. A command that
// may have run is something a person has to look at.
func letGo(reason string) bool {
	return !slices.Contains([]string{core.ReasonMayHaveRun, core.ReasonFallback, core.ReasonApproval, core.ReasonHand}, reason)
}

func (e *Engine) say(person, project, text string, may May, turns []core.Task, files []core.Attached) (string, error) {
	// "@name do this" delegates the turn to a configured agent seat: it
	// runs under that seat's rights, folder and budget, and its answer
	// lands in this conversation like any turn. Only the person's own
	// seats can be mentioned; an unknown name is refused plainly rather
	// than silently becoming words for the usual model.
	var seat *APIKey
	if name, rest, ok := mentionOf(text); ok {
		k, err := e.seatNamed(person, name)
		if err != nil {
			return "", err
		}
		if rest == "" {
			return "", errors.New("say what @" + k.Name + " should do")
		}
		seat, text = &k, rest
	}
	sp := ScheduleForm{Brief: text, Scope: ".", Files: may.Files, Web: may.Web, Send: may.Send, Accounts: may.Accounts, Project: project}.spec()
	sp.Chat, sp.Attached, sp.Sandboxed = true, files, may.Sandboxed
	// A person's own notes are part of what they talk about: a conversation may read
	// them, never change them. Folders they keep private stay out all the same.
	if p, ok := e.cfg.Settings.Config().Person(person); ok && p.Notes != nil {
		sp.Notes = []string{"."}
	}
	// An owner's chat holds everything by default, toggles or not, so its
	// helpers can inherit it: files, the web, sending (asked each time),
	// accounts, memory, connecting an account, and this machine where the
	// helper for that is installed. It runs trusted unless sandboxed was
	// ticked. Everybody else's chat holds what its toggles say.
	if p, ok := e.cfg.Settings.Config().Person(person); ok && p.Owner {
		sp.CapsInherited = true // held for helpers; NeedsSend still says what this turn needs
		for _, c := range ownerCaps {
			if c == core.CapHost && !HostHere() {
				continue
			}
			if !has(sp.Capabilities, c) {
				sp.Capabilities = append(sp.Capabilities, c)
			}
		}
		if sp.Output == core.ReadOnly {
			sp.Output, sp.ChangesNothing = ".", false
		}
	}
	// A chat may ask its person to connect an account, on a card only they fill in.
	if !has(sp.Capabilities, core.CapConnect) {
		sp.Capabilities = append(sp.Capabilities, core.CapConnect)
	}
	if may.Harder {
		sp.Tier = core.TierDeep
	}
	// What /commands set on this chat: a locked model, local only, a budget,
	// and the one-shot /deep, /swarm and tier pins. Stamped into the spec, so helpers
	// inherit it and the timeline records the route that was locked.
	chatID := ""
	if len(turns) > 0 {
		chatID = turns[0].ID
	}
	prefs := e.ChatPrefsOf(person, chatID)
	sp.LockedProvider, sp.LockedModel, sp.LocalOnly = prefs.Provider, prefs.Model, prefs.LocalOnly
	if prefs.BudgetUSD > 0 {
		sp.Budget.MaxCostUSD, sp.Budget.ExplicitCost = prefs.BudgetUSD, true
	}
	if prefs.DeepNext && prefs.SwarmNext == 0 {
		sp.Tier = core.TierDeep
	}
	if prefs.TierNext != "" && prefs.SwarmNext == 0 {
		sp.Tier = core.NormalizeTier(prefs.TierNext)
	}
	if prefs.SwarmNext > 0 {
		sp.Tier, sp.SwarmHelpers, sp.OwnCopy = core.TierOrchestrator, prefs.SwarmNext, false // a lead writes nothing itself
		sp.SetLead(true)
	}
	// A chat turn is the orchestrator: it talks, decides and presents,
	// and holds no work tools — workers do everything else (Ethan,
	// Jan 1 2027, after it fetched dog pictures itself instead of
	// delegating). The exceptions are the person's own explicit pins:
	// a locked model (talk to that model itself), a one-shot tier or
	// deep pin, "harder", and an @seat turn, which the seat works.
	if seat == nil && !may.Harder && !prefs.DeepNext && prefs.TierNext == "" && sp.LockedModel == "" {
		sp.SetLead(true)
		sp.OwnCopy = false // a lead writes nothing itself
	}
	if n := len(turns); n > 0 {
		last := turns[n-1]
		sp.Goal, sp.Follows, sp.Hand, sp.Given, sp.Project = firstLine(text), last.ID, last.Spec.Hand, core.SaidAddresses(last.Spec), last.Spec.Project
		sp.Brief = text + "\n\nThis follows an earlier task. What is above is what they say now; what is below was said before.\n" + told(turns)
	}
	if seat != nil {
		// The seat bounds the turn: capabilities beyond its rights are
		// dropped (not refused — the person asked the seat, not the
		// owner chat), output follows its files right, and its budget
		// caps the turn. A plain seat's turn stays in the jail.
		g := seat.Agent.all()
		keep := []string{"read", "work"}
		if g.Web {
			keep = append(keep, "web-read", core.ClassExternalRead)
		}
		if g.Send {
			keep = append(keep, core.ClassExternalWrite)
		}
		if g.Memory {
			keep = append(keep, "memory")
		}
		if g.Full {
			keep = append(keep, core.CapAccounts, core.CapHost, core.CapConnect)
		}
		sp.Capabilities = slices.DeleteFunc(sp.Capabilities, func(c string) bool { return !has(keep, c) })
		sp.CapsInherited = false
		if !g.Files {
			sp.Output, sp.ChangesNothing, sp.OwnCopy = core.ReadOnly, true, false
		}
		if bad := e.applySeat(*seat, &sp, person); len(bad) > 0 {
			return "", BriefError(bad)
		}
		sp.Brief = "Delegated to @" + seat.Name + " by " + person + ".\n\n" + sp.Brief
	}
	id, err := e.admit(person, sp, nil)
	if err != nil {
		return "", err
	}
	// The one-shots are spent, and choices made before a new chat existed
	// now belong to it. A failure here only means they apply once more.
	if prefs.DeepNext || prefs.SwarmNext > 0 || prefs.TierNext != "" || chatID == "" && !prefs.empty() {
		kept := prefs
		kept.DeepNext, kept.SwarmNext, kept.TierNext = false, 0, ""
		if chatID == "" {
			kept.Chat = id
			_ = e.setChatPrefs(person, kept, "chat choices from before it started")
			_ = e.setChatPrefs(person, chatPrefs{}, "chat choices moved into the new chat")
		} else {
			kept.Chat = chatID
			_ = e.setChatPrefs(person, kept, "one-shot chat choice spent")
		}
	}
	return id, nil
}

// told is a conversation so far as the next answer needs it: the newest parts whole,
// for as far as they fit.
func told(turns []core.Task) string {
	var out []string
	left := chatBefore
	for i := len(turns) - 1; i >= 0; i-- {
		t := turns[i]
		var b strings.Builder
		fmt.Fprintf(&b, "THEY SAID: %s\n", core.Ends(core.Said(t.Spec), 3000))
		for _, p := range t.Prior {
			fmt.Fprintf(&b, "(on the way: %s)\n", core.Ends(p, 1000))
		}
		if r := t.Result; r != nil {
			fmt.Fprintf(&b, "YOU ANSWERED: %s\n", core.Ends(r.Summary, 4000))
			if len(r.Artifacts) > 0 {
				fmt.Fprintf(&b, "FILES YOU MADE: %s\n", core.Ends(strings.Join(r.Artifacts, ", "), 1000))
			}
			if t.Marked != nil && t.Marked.Mark == core.MarkWrong {
				b.WriteString("THEY MARKED THAT ANSWER AS WRONG. Do not build on it or repeat it: find what was wrong first.\n")
			}
		} else {
			fmt.Fprintf(&b, "YOU DID NOT FINISH: %s\n", core.Ends(strings.Trim(t.State+": "+t.Reason+" "+t.Detail, ": "), 600))
		}
		if left -= b.Len(); left < 0 && len(out) > 0 {
			out = append(out, fmt.Sprintf("(%d earlier parts are left out)\n", i+1))
			break
		}
		out = append(out, b.String())
	}
	slices.Reverse(out)
	return strings.Join(out, "\n")
}

const mostFile = 700_000 // bytes of a file that can be opened in the browser

// ReadFile is a file a task listed in its result, read where the task ran.
func (e *Engine) ReadFile(ctx context.Context, t core.Task, n int) (name string, b []byte, err error) {
	if t.Result == nil || n < 0 || n >= len(t.Result.Artifacts) {
		return "", nil, errors.New("there is no such file")
	}
	p := t.Result.Artifacts[n]
	if t.State == core.StateDone {
		t.Spec.OwnCopy = false // it has arrived
	}
	out, err := e.look(ctx, t, core.StepCount(t), fmt.Sprintf("if [ ! -f %[1]s ]; then echo none; elif [ $(wc -c < %[1]s) -gt %[2]d ]; then echo big; else echo file; base64 < %[1]s; fi", quote(p), mostFile))
	if err != nil {
		return "", nil, err
	}
	kind, body, _ := strings.Cut(out, "\n")
	switch kind {
	case "file":
		b, err = base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\n", ""))
		return path.Base(p), b, err
	case "big":
		return "", nil, fmt.Errorf("%s is too large to open here. It is in the work folder", p)
	}
	return "", nil, fmt.Errorf("%s is not there any more, or it is a folder", cmp.Or(p, "the file"))
}
