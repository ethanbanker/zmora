package daemon

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
)

// What happened, for somebody who has never seen a log: what was done, why, and what
// came of it. How it was done (commands, models, tokens, the records themselves) is
// kept in Tech and Raw, which the page folds away.

type uiEntry struct {
	TS, Icon, Tone string // tone is run, ok, bad, needs or empty
	Title          string
	Why            string
	Text           string // what came of it
	Meta           []string
	Quiet          bool // one line, no emphasis
	List           []uiLink
	Notes          []string

	Cmd, Out uiText
	Tech     []uiFact
	Raw      []core.Event

	CallID  string // of the command it started, if any
	Running bool   // that command has not ended, as far as the log knows

	did     uiDid
	verify  bool
	idle    bool // the check does nothing but keep the files
	started string
	settled bool
}

type uiLink struct{ Href, Text, After, Kind string }

type uiFact struct{ Label, Text string }

// uiHosts are the machines a text names in web addresses, each once.
func uiHosts(text string) []string {
	var out []string
	for _, a := range core.Addresses(text) {
		if u, err := url.Parse(a); err == nil && u.Hostname() != "" && !slices.Contains(out, u.Hostname()) {
			out = append(out, u.Hostname())
		}
	}
	return out
}

func (e *uiEntry) tech(label, text string) {
	if text != "" {
		e.Tech = append(e.Tech, uiFact{label, Visible(text)})
	}
}

func (e *uiEntry) title(s string) { e.Title = Visible(s) }

func uiTimeline(evs []core.Event) []uiEntry {
	var out []*uiEntry
	add := func(ev core.Event, icon, tone, title string) *uiEntry {
		e := &uiEntry{TS: ev.TS, Icon: icon, Tone: tone, Raw: []core.Event{ev}}
		e.title(title)
		out = append(out, e)
		return e
	}
	// fold keeps a record that says nothing new to a person with the entry before it.
	fold := func(ev core.Event) *uiEntry {
		if len(out) == 0 {
			return add(ev, "queue", "", "Getting ready")
		}
		e := out[len(out)-1]
		e.Raw = append(e.Raw, ev)
		return e
	}
	drop := func(e *uiEntry) { out = slices.DeleteFunc(out, func(x *uiEntry) bool { return x == e }) }

	var ask, call *uiEntry // the model request and the tool call under way
	var held *uiEntry      // a model's turn that ended in a tool call, until that call is known
	var born, begun string
	var outsideAgent string // set when the work went to an external agent's inbox
	var named []string      // files the last answer names
	who := func(s string) string { return uiUpper(s) }
	of := func(ev core.Event, icon, tone, title string) *uiEntry {
		if call == nil {
			call = add(ev, icon, tone, title)
		} else {
			call.Raw = append(call.Raw, ev)
		}
		return call
	}
	for _, ev := range evs {
		// A payload that does not parse still shows under Advanced.
		get := func(p any) { json.Unmarshal(ev.Payload, p) }
		switch ev.Type {
		case core.EvTaskCreated:
			var p core.Spec
			get(&p)
			born = ev.TS
			e := add(ev, "plus", "", "Took on the request")
			if p.ByKey != "" {
				e.title("Took on a request that came in with the key " + p.ByKey)
			}
			if p.Agent != nil && p.Agent.Name != "" {
				e.title("Delegated to @" + p.Agent.Name)
				if p.External {
					outsideAgent = "@" + p.Agent.Name
				}
				e.Meta = append(e.Meta, "agent seat @"+p.Agent.Name)
				if p.External {
					e.Text = "Sent to @" + p.Agent.Name + "'s inbox. Nothing runs here; it waits for @" + p.Agent.Name + " to claim it."
				}
				if p.Agent.From != "" {
					e.tech("Handed over by", p.Agent.From)
				}
			}
			if said := core.Said(p); said != "" && e.Text == "" {
				e.Text = "“" + uiLine(200, said) + "”"
			}
			if p.Locked() {
				e.Meta = append(e.Meta, "locked to "+p.LockedProvider+"/"+core.ModelDisplayName(p.LockedModel))
				e.tech("Locked route", p.LockedProvider+"/"+core.ModelDisplayName(p.LockedModel)+" only; /model auto unlocks")
			} else if p.LocalOnly {
				e.Meta = append(e.Meta, "local only")
			}
		case core.EvTaskDispatched:
			var p core.Dispatched
			get(&p)
			var e *uiEntry
			if begun == "" && len(out) > 0 {
				e = fold(ev)
			} else {
				e = add(ev, "run", "", "Started again")
			}
			begun = ev.TS
			e.Why = uiWhyTier(p.Tier, p.Reason)
			e.Meta = []string{core.NormalizeTier(p.Tier) + " tier"}
			e.tech("Kind of model", uiTier(p.Tier))
			e.tech("Chosen because", p.Reason)
			e.tech("Asks first", strings.Join(uiEach(p.Ask, uiRuleWords), ", "))
			if p.Small != nil {
				e.tech("Handed to a stronger model after", fmt.Sprintf("%d steps or %d tokens written", p.Small.Steps, p.Small.Tokens))
			}

		case core.EvModelRequested:
			var p core.ModelRequested
			get(&p)
			ask = add(ev, "spark", "run", "Thinking about what to do next")
			ask.Quiet = true
			ask.Meta = []string{routeWords(p)}
			ask.tech("Model", core.ModelDisplayName(p.Model))
			ask.tech("Provider", p.Provider)
			ask.tech("Tier", p.Tier)
			ask.tech("Billing", p.Billing)
			if p.FallbackFrom != "" {
				ask.Notes = append(ask.Notes, Visible("Fell back from "+p.FallbackFrom+": "+p.FallbackWhy))
			}
			if p.Duplicate {
				ask.Notes = append(ask.Notes, "Asked again after an interruption, so this one may count twice.")
			}
		case core.EvModelResponded:
			var p core.ModelResponded
			get(&p)
			if ask == nil {
				ask = add(ev, "spark", "", "")
			} else {
				ask.Raw = append(ask.Raw, ev)
			}
			e := ask
			ask = nil
			if p.Usage.CostUSD > 0 {
				e.Meta = append(e.Meta, uiUSD(p.Usage.CostUSD))
			} else {
				// A no-cost model step says why, instead of looking like
				// missing data. Billing is on the request entry's tech,
				// which the model facts below replace.
				for _, f := range e.Tech {
					if f.Label == "Billing" {
						if why := noCostWords(f.Text, 0, p.Usage.Estimated); why != "" {
							e.Notes = append(e.Notes, Visible(why)+".")
						}
					}
				}
			}
			e.Tone, e.Tech = "", append([]uiFact(nil), uiModelFacts(p.Model, p.Usage)...)
			switch p.Action.Kind {
			case core.ActTool:
				// The tool call says it better.
				held = e
				e.title("Decided what to do next")
			case core.ActBlocked:
				e.Icon, e.Quiet, e.Text = "ask", false, Visible(p.Action.Reason)
				e.title("Had a question")
			case core.ActInvalid:
				e.Icon, e.Tone, e.Quiet = "fail", "bad", false
				e.title("Gave an answer that could not be used")
				e.Text = "It is asked again, and told what was wrong."
				e.tech("What was wrong", p.Action.Reason)
			case core.ActBudget:
				e.Icon, e.Tone, e.Quiet, e.Text = "halt", "needs", false, Visible(p.Action.Reason)
				e.title("Stopped at the cost budget")
			case core.ActRefused:
				e.Icon, e.Tone, e.Quiet, e.Text = "halt", "bad", false, Visible(p.Action.Reason)
				e.title("The provider refused to answer")
			case core.ActComplete:
				named = p.Action.Artifacts
				e.Quiet = false
				e.title("Wrote the answer")
				if len(named) > 0 {
					e.title("Wrote the answer and handed in " + uiCount(len(named), "file"))
				}
				e.Why = uiRests(p.Action.Evidence)
			}
		case core.EvModelFailed:
			var p core.ModelFailed
			get(&p)
			if ask == nil {
				ask = add(ev, "fail", "bad", "")
			} else {
				ask.Raw = append(ask.Raw, ev)
			}
			ask.Icon, ask.Tone, ask.Quiet, ask.Text = "fail", "bad", false, Visible(p.Error)
			ask.title("The model did not answer")
			if p.Usage.Estimated {
				ask.tech("Usage", "not reported; counted from what was sent, so unknown rather than nothing")
			} else if p.Usage.TokensIn+p.Usage.TokensOut > 0 {
				ask.tech("Read and wrote", uiTok(p.Usage.TokensIn)+" and "+uiTok(p.Usage.TokensOut)+" tokens")
			}
			ask = nil

		case core.EvToolRequested:
			var p core.ToolRequested
			get(&p)
			did := uiDoing(p.Tool, p.Input)
			if p.Verify {
				did = uiDid{"Tested the result", "Test the result", "Testing the result", "", ""}
			}
			call = add(ev, did.icon(), "run", did.Past)
			call.did, call.verify = did, p.Verify
			call.idle = p.Verify && strings.HasPrefix(uiInput(p.Input), "true #")
			if did.Href != "" {
				call.List = []uiLink{{Href: did.Href, Text: Visible(strings.TrimPrefix(strings.TrimPrefix(did.Href, "https://"), "http://"))}}
			}
			call.Cmd = uiCode(uiInput(p.Input))
			call.Meta = []string{p.Tool}
			call.tech("Tool", p.Tool)
			if len(p.Command) > 0 {
				call.tech("Given to the program", strings.Join(p.Command, " "))
			}
			if held != nil {
				// The route and cost of the turn that chose this call stay on
				// the call's step, beside the tool's name.
				call.TS, call.Raw = held.TS, append(held.Raw, call.Raw...)
				call.Meta = append(append([]string(nil), held.Meta...), call.Meta...)
				call.Tech, call.Notes = append(call.Tech, held.Tech...), held.Notes
				drop(held)
				held = nil
			}
		case core.EvApprovalRequested:
			var p core.Approval
			get(&p)
			e := of(ev, "ask", "needs", "Asked for a yes")
			e.Icon, e.Tone = "ask", "needs"
			if e.did.Do != "" {
				e.title("Wants to " + uiLower(e.did.Do))
			}
			e.Meta = append(e.Meta, "waiting for a yes or no")
			if p.Why != "" {
				e.Why = "Asked because " + p.Why
			}
		case core.EvApprovalDecided:
			var p core.Decided
			get(&p)
			e := of(ev, "ask", "", "A decision")
			e.Meta = slices.DeleteFunc(e.Meta, func(m string) bool { return m == "waiting for a yes or no" })
			waited := uiSpan(time.Duration(p.WaitedMS) * time.Millisecond)
			if p.Decision == core.Deny {
				e.Icon, e.Tone, e.settled = "kill", "bad", true
				if e.did.Do != "" {
					e.title("Did not " + uiLower(e.did.Do))
				}
				e.Why = Visible(who(p.By) + " said no after " + waited)
				if p.Reason != "" {
					e.Why += ": " + Visible(p.Reason)
				}
				break
			}
			e.Icon, e.Tone = e.did.icon(), "run"
			n := who(p.By) + " said yes after " + waited
			if len(p.Input) > 0 {
				n = who(p.By) + " changed this and said yes after " + waited
				e.Cmd = uiCode(uiInput(p.Input))
				if e.did.Past != "" {
					tool := ""
					for _, f := range e.Tech {
						if f.Label == "Tool" {
							tool = f.Text
						}
					}
					e.did = uiDoing(tool, p.Input)
				}
			}
			if e.did.Past != "" {
				e.title(e.did.Past)
			}
			e.Notes = append(e.Notes, Visible(n)+".")
		case core.EvToolStarted:
			var p core.ToolStarted
			get(&p)
			if call == nil || call.settled {
				var again uiEntry
				if call != nil {
					again = *call
				}
				call = add(ev, "term", "run", "Did it again")
				call.Cmd, call.did, call.verify, call.idle = again.Cmd, again.did, again.verify, again.idle
				if again.did.Past != "" {
					call.title(again.did.Past + " again")
				}
			} else {
				call.Raw = append(call.Raw, ev)
			}
			call.started, call.CallID = ev.TS, p.CallID
			call.Meta = append(slices.DeleteFunc(call.Meta, func(m string) bool { return m == "waiting for a yes or no" }), "still going")
			call.tech("Ran on", p.Hand)
		case core.EvToolFinished:
			var p core.ToolFinished
			get(&p)
			e := of(ev, "term", "", "A command ended")
			e.settled, e.Icon, e.Tone = true, "done", "ok"
			e.Meta = slices.DeleteFunc(e.Meta, func(m string) bool { return m == "still going" || m == "waiting for a yes or no" })
			if e.started != "" {
				e.Meta = append(e.Meta, uiMS(at(ev.TS).Sub(at(e.started)).Milliseconds()))
			}
			uiOutcome(e, p)
		case core.EvToolLost:
			var p core.ToolLost
			get(&p)
			e := of(ev, "ask", "needs", "A command")
			e.settled, e.Icon, e.Tone, e.Meta = true, "ask", "needs", []string{"may or may not have run"}
			e.Text = Visible(uiUpper(p.Reason)) + "."

		case core.EvGateChecked:
			var p core.GateChecked
			get(&p)
			switch {
			case len(p.Missing) > 0:
				e := add(ev, "fail", "bad", "It named files that do not exist")
				e.Text = Visible(strings.Join(p.Missing, "\n"))
			case len(named) > 0:
				e := add(ev, "done", "", "Made sure the "+map[bool]string{true: "file is", false: "files are"}[len(named) == 1]+" really there")
				e.Quiet, e.Text = true, Visible(strings.Join(named, "\n"))
			default:
				fold(ev) // it named none, so nothing was looked at
			}
		case core.EvGateRefused:
			var p core.GateRefused
			get(&p)
			e := add(ev, "fail", "bad", "The answer was not accepted")
			e.Text = Visible(strings.Join(p.Reasons, "\n"))
		case core.EvAttemptFailed:
			var p core.AttemptFailed
			get(&p)
			e := add(ev, "fail", "bad", "The work did not pass its test")
			e.Text = "It has another go."
			e.Out = uiCode(p.Detail)
		case core.EvTaskEscalated:
			var p core.Escalated
			get(&p)
			title := "Handed over to a stronger model"
			if core.NormalizeTier(p.To) == core.TierHelpers && core.NormalizeTier(p.From) != core.TierHelpers {
				title = "Moved to a free local model"
			}
			e := add(ev, "up", "", title)
			e.Why = uiSentence(p.Reason)
			e.tech("From", uiTier(p.From))
			e.tech("To", uiTier(p.To))
		case core.EvTaskDelegated:
			var p core.Delegated
			get(&p)
			e := add(ev, "branch", "", "Split the work into "+uiCount(len(p.Children), "smaller task"))
			if held != nil {
				e.TS, e.Raw, e.Tech = held.TS, append(held.Raw, e.Raw...), held.Tech
				e.Meta = append(append([]string(nil), held.Meta...), e.Meta...)
				drop(held)
				held = nil
			}
			for _, c := range p.Children {
				l := uiLink{Text: uiLine(90, c.Goal)}
				if c.ID != "" {
					l.Href = "/tasks/" + c.ID
				}
				if len(c.Refused) > 0 {
					l.After = "not started: " + Visible(strings.Join(c.Refused, "; "))
				} else if c.Queued {
					l.After = "waiting for a free place"
					if c.Note != "" {
						l.After += ": " + Visible(c.Note)
					}
				}
				e.List = append(e.List, l)
			}
		case core.EvTaskReturned:
			var p core.Returned
			get(&p)
			e := add(ev, "branch", "", "The smaller tasks reported back")
			for _, c := range p.Results {
				l := uiLink{Text: uiLine(90, c.Goal), After: uiStateOf(core.Task{State: c.State}, false).Word}
				if c.Summary != "" {
					l.After += ": " + uiLine(140, c.Summary)
				}
				if c.ID != "" {
					l.Href = "/tasks/" + c.ID
				}
				e.List = append(e.List, l)
			}
		case core.EvTaskBlocked, core.EvBudgetExceeded:
			var p core.Blocked
			get(&p)
			e := add(ev, "halt", "needs", "Stopped: "+uiLower(uiStuckOf(core.Task{Reason: p.Reason}).Title))
			e.Text = Visible(p.Detail)
		case core.EvTaskResolved:
			var p core.Resolved
			get(&p)
			did := map[string]string{core.ResolveRan: "said that it ran", core.ResolveRerun: "had it run again", core.ResolveRetry: "let it go on", core.ResolveRaise: "gave it to a stronger model", core.ResolveAccept: "took the result as it is", core.ResolveFail: "gave up on it", core.ResolveAllow: "let it use another provider"}[p.Decision]
			if did == "" {
				did = "decided what happens next"
			}
			by := who(p.By)
			if p.Agent != "" {
				by, did = "The agent "+Visible(p.Agent), "answered"
			}
			e := add(ev, "person", "", by+" "+did)
			e.Text = Visible(p.Note)
		case core.EvTaskMarked:
			var p core.Marked
			get(&p)
			add(ev, "person", "", who(p.By)+" "+cmp.Or(map[string]string{core.MarkRight: "said the answer was right", core.MarkWrong: "said the answer was wrong"}[p.Mark], "took back what they said about the answer"))
		case core.EvTaskAdjusted:
			var p core.Adjusted
			get(&p)
			did := "gave it to a stronger model"
			if p.Priority != nil {
				did = map[int]string{1: "put it first", 0: "put it back in line", -1: "put it last"}[*p.Priority]
			}
			add(ev, "person", "", who(p.By)+" "+did)
		case core.EvTaskHeld:
			var p core.Held
			get(&p)
			e := add(ev, "queue", "needs", "Had to wait")
			e.Why = uiSentence(p.Why)
		case core.EvTaskUnheld:
			var p core.Unheld
			get(&p)
			e := add(ev, "run", "", "Went on after "+uiSpan(time.Duration(p.WaitedMS)*time.Millisecond))
			e.Quiet = true

		case core.EvBrowserTaken:
			var p core.BrowserTaken
			get(&p)
			e := add(ev, "person", "", who(p.By)+" took over the browser")
			e.Why = "What they did there is not written down."
		case core.EvBrowserGiven:
			var p core.BrowserTaken
			get(&p)
			add(ev, "person", "", who(p.By)+" gave the browser back")

		case core.EvAsideRequested:
			fold(ev)
		case core.EvAsideAnswered:
			var p core.AsideAnswered
			get(&p)
			uiAside(ev, p, add, fold)

		case core.EvTaskClaimed:
			var p core.Claim
			get(&p)
			e := add(ev, "run", "", "@"+p.Name+" claimed it from its inbox")
			e.Quiet = true // renewals ride along; progress says the news
		case core.EvTaskProgress:
			var p core.Progress
			get(&p)
			add(ev, "run", "", "@"+p.Name+" says how it goes").Text = Visible(p.Note)
		case core.EvTaskReleased:
			var p core.Released
			get(&p)
			add(ev, "queue", "needs", "Back in @"+p.Name+"'s inbox").Text = uiSentence(p.Why)
		case core.EvTaskCompleted:
			var p core.Completed
			get(&p)
			title := "Finished"
			if outsideAgent != "" {
				title = outsideAgent + " reported it done"
			}
			e := add(ev, "done", "ok", title)
			if from := at(born); !from.IsZero() {
				e.Meta = []string{"after " + uiMS(at(ev.TS).Sub(from).Milliseconds())}
			}
			for i, f := range p.Artifacts {
				e.List = append(e.List, uiLink{Href: fmt.Sprintf("/tasks/%s/files/%d", url.PathEscape(ev.TaskID), i), Text: Visible(f)})
			}
			if len(e.List) > 0 {
				e.Text = "It left " + uiCount(len(e.List), "file") + ":"
			}
		case core.EvTaskFailed:
			var p core.Failed
			get(&p)
			add(ev, "fail", "bad", "It did not work out").Text = uiSentence(p.Reason)
		case core.EvTaskKilled:
			var p core.Killed
			get(&p)
			if p.Reason == core.Outran {
				add(ev, "kill", "", "Not needed any more").Text = "Another attempt at the same work passed first, and that one was kept."
				break
			}
			add(ev, "kill", "bad", who(p.By)+" ended it").Text = Visible(p.Reason)
		case core.EvTaskCompacted:
			e := add(ev, "queue", "", "The steps of this task were cleared away")
			e.Quiet, e.Why = true, "It ended long ago. What it was asked and what came of it are kept."
		default:
			fold(ev) // something the program notes for itself
		}
	}
	if ask != nil && len(out) > 0 && out[len(out)-1] != ask {
		ask.Tone = "" // something came after it, so it is not thinking any more
		ask.title("Thought about what to do next")
	}
	done := make([]uiEntry, len(out))
	for i, e := range out {
		e.Running = e.CallID != "" && !e.settled
		if e.Running && e.did.Now != "" && e.Tone == "run" {
			e.title(e.did.Now)
		}
		done[i] = *e
	}
	return done
}

func uiEach(in []string, f func(string) string) (out []string) {
	for _, s := range in {
		out = append(out, f(s))
	}
	return out
}

// uiRuleWords is what a rule asks about, in words.
func uiRuleWords(class string) string {
	switch class {
	case core.AskMadeUp:
		return "opening a web address that nobody gave it"
	case core.ClassWork:
		return "changing files or running commands"
	case core.ClassExternalRead:
		return "reading from the internet"
	}
	return class
}

// routeWords is the route of one model call, shown on the timeline itself:
// tier, provider, model and how it is billed, so nobody has to unfold Advanced
// to tell what ran.
func routeWords(p core.ModelRequested) string {
	r := core.ModelDisplayName(p.Model)
	if p.Provider != "" {
		r = p.Provider + "/" + r
	}
	if p.Tier != "" {
		r = p.Tier + ": " + r
	}
	if p.Billing != "" {
		r += " (" + p.Billing + ")"
	}
	return Visible(r)
}

func uiModelFacts(name string, u core.Usage) (out []uiFact) {
	if name == "" {
		return nil
	}
	read := uiTok(u.TokensIn) + " and " + uiTok(u.TokensOut) + " tokens"
	if u.Estimated {
		read = "about " + uiTok(u.TokensIn) + " tokens sent; what it wrote is not known"
	}
	out = []uiFact{{"Model", Visible(name)}, {"Read and wrote", read}, {"Took", uiMS(u.LatencyMS)}}
	if u.CacheRead > 0 && u.TokensIn > 0 {
		out = append(out, uiFact{"Read before", fmt.Sprintf("%d%% of it, so it was quicker and cheaper", 100*u.CacheRead/u.TokensIn)})
	}
	if u.CostUSD > 0 {
		out = append(out, uiFact{"List price", uiUSD(u.CostUSD)})
	}
	return out
}

// uiWhyTier says why a kind of model was chosen. The reasons are written by
// core.Route for the log; one that is not known here is shown as it is.
func uiWhyTier(tier, reason string) string {
	kind := map[string]string{core.TierHelpers: "a model on your own machine", core.TierSmall: "a small, quick model", core.TierOrchestrator: "the orchestrator model", core.TierDeep: "the strongest model"}[core.NormalizeTier(tier)]
	if kind == "" {
		return ""
	}
	has := func(s string) bool { return strings.Contains(reason, s) }
	why := ""
	switch {
	case has("sends nothing out"), has("may send something out"):
		why = "it may send things out of this machine, and that is not left to a smaller one"
	case has("already failed"):
		why = "a smaller one already failed at this"
	case has("no command can verify"):
		why = "nothing can test the result by itself, so it needs some judgment"
	case has("a command can verify"):
		why = "a test can tell whether the result is right"
	case has("explicitly"):
		why = "that was asked for"
	case has("ambigu"):
		why = "the request leaves room for interpretation"
	case has("needs judgment"), has("needs a little judgment"):
		why = "this kind of work needs judgment"
	case has("DEEP-REASONING"), has("uncertain"):
		why = "it was marked as hard"
	case has("mechanical"):
		why = "this kind of work is routine"
	case has("the harness's own work"), reason == "":
		return ""
	default:
		why = reason
	}
	return Visible("Went to " + kind + ", because " + why + ".")
}

// uiRests says what an answer rests on, if the model said so in a few words.
func uiRests(evidence json.RawMessage) string {
	var m map[string]json.RawMessage
	var from string
	if json.Unmarshal(evidence, &m) != nil || json.Unmarshal(m["from"], &from) != nil || strings.TrimSpace(from) == "" {
		return ""
	}
	return "Based on " + uiLine(200, uiLower(strings.TrimRight(from, ". "))) + "."
}

// uiProof is the evidence of a result as a list a person can read: a label, what it
// says, and an address to open if that is what it is.
type uiProofRow struct {
	Label string
	Texts []uiLink
}

func uiProof(evidence json.RawMessage) (out []uiProofRow) {
	var m map[string]any
	if json.Unmarshal(evidence, &m) != nil {
		var s string
		if json.Unmarshal(evidence, &s) == nil && s != "" {
			return []uiProofRow{{"It says", []uiLink{uiProofText(s)}}}
		}
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		row := uiProofRow{Label: Visible(uiUpper(strings.NewReplacer("_", " ", "-", " ").Replace(k)))}
		if k == "from" {
			row.Label = "Based on"
		}
		uiProofTexts(m[k], "", &row.Texts)
		if len(row.Texts) > 0 {
			out = append(out, row)
		}
	}
	return out
}

func uiProofTexts(v any, lead string, out *[]uiLink) {
	if len(*out) >= 40 {
		return
	}
	put := func(s string) {
		l := uiProofText(s)
		l.Text = Visible(lead) + l.Text
		*out = append(*out, l)
	}
	switch v := v.(type) {
	case string:
		if strings.TrimSpace(v) != "" {
			put(v)
		}
	case bool:
		put(map[bool]string{true: "Yes", false: "No"}[v])
	case float64:
		put(strconv.FormatFloat(v, 'f', -1, 64))
	case []any:
		for _, x := range v {
			uiProofTexts(x, lead, out)
		}
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			uiProofTexts(v[k], lead+strings.ReplaceAll(k, "_", " ")+": ", out)
		}
	}
}

func uiProofText(s string) uiLink {
	l := uiLink{Text: uiLine(600, s)}
	if href := uiWeb(s); href != "" {
		l.Href = href
	}
	return l
}

// uiWeb is s if it is a plain web address and nothing else, or "".
func uiWeb(s string) string {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || Visible(s) != s || strings.ContainsAny(strings.TrimSpace(s), " \n\t") {
		return ""
	}
	return u.String()
}

func uiAside(ev core.Event, p core.AsideAnswered, add func(core.Event, string, string, string) *uiEntry, fold func(core.Event) *uiEntry) {
	facts := uiModelFacts(p.Model, p.Usage)
	judge := strings.HasPrefix(p.Key, "judge/")
	if p.Error != "" && !judge || !judge && p.Used == "" {
		e := fold(ev) // it was only a help, and the task went on without it
		e.Tech = append(e.Tech, facts...)
		return
	}
	var e *uiEntry
	switch {
	case judge && p.Error != "":
		e = add(ev, "ask", "needs", "Nobody could check the answer")
		e.Why = uiSentence(p.Error)
	case judge && p.Pass:
		e = add(ev, "done", "ok", "Another model checked the answer and found it good")
		e.Text = Visible(p.Used)
	case judge:
		e = add(ev, "fail", "bad", "Another model checked the answer and sent it back")
		e.Text = Visible(p.Used)
	case p.Key == core.AsideTitle:
		e = add(ev, "pencil", "", "Named it “"+uiLine(120, p.Used)+"”")
		e.Quiet = true
	case p.Key == core.AsideRecall:
		e = add(ev, "book", "", "Looked at what earlier work left behind")
		e.Text = uiLine(300, p.Used)
	case strings.HasPrefix(p.Key, "history/"):
		e = add(ev, "pencil", "", "Summed up its earlier steps to have room to go on")
		e.Quiet = true
	default:
		e = fold(ev)
	}
	e.Tech = append(e.Tech, facts...)
}

// uiOutcome says what came of a command.
func uiOutcome(e *uiEntry, p core.ToolFinished) {
	text, landed := p.Output, []string(nil)
	if e.verify { // only then does the hand say which files it kept
		text, landed = uiLanded(p.Output)
	}
	lines := uiLines(text)
	last := ""
	if len(lines) > 0 {
		last = uiLine(240, lines[len(lines)-1])
	}
	good := p.State == "done" && p.ExitCode == 0
	switch {
	case p.State == core.Interrupted || p.State == "stopped":
		e.Icon, e.Tone, e.Text = "kill", "bad", "It was stopped before it was done."
	case !good:
		e.Icon, e.Tone, e.Text = "fail", "bad", "It did not work."
		if e.did.Do != "" {
			e.title("Tried to " + uiLower(e.did.Do))
		}
		if e.verify {
			e.title("Tested the result, and it did not pass")
			e.Text = ""
		}
		if last != "" {
			e.Text = strings.TrimSpace(e.Text + " It said: " + last)
		}
		e.tech("Exit code", strconv.Itoa(p.ExitCode))
	case e.idle:
		// Nothing was tested. Only the files were kept, and that is what it says.
		e.Icon, e.Tone, e.Quiet = "done", "", true
		e.title("Kept the files it worked on")
		if landed == nil {
			e.title("No files were changed")
		}
		e.Notes = append(e.Notes, "No test was given with this request, so none was run.")
	case e.verify:
		e.title("Tested the result, and it passed")
	case e.did.Href != "":
		if len(lines) == 0 {
			e.Text = "The page was empty."
		} else {
			e.Text = "It says: " + uiLine(200, lines[0])
		}
	case len(lines) == 0:
		e.Text = "Done. There was nothing to report."
	case len(lines) == 1 && len(lines[0]) <= 200:
		e.Text = "The answer: " + last
	default:
		e.Text = uiCount(len(lines), "line") + " came back."
	}
	for _, f := range landed {
		e.List = append(e.List, uiLink{Text: Visible(f), After: "in the work folder"})
	}
	e.Out = uiCode(p.Output)
	if p.OutputSize > int64(len(p.Output)) {
		e.Notes = append(e.Notes, "It printed "+uiBytes(p.OutputSize)+". Part of it is under Advanced.")
	}
	for _, r := range p.Refused {
		e.Notes = append(e.Notes, "Not allowed, and thrown away: "+Visible(r))
	}
	for _, n := range p.Notes {
		e.Notes = append(e.Notes, Visible(n))
	}
	for _, r := range p.Kept {
		e.Notes = append(e.Notes, "Would have been deleted, but nobody asked for that, so it was kept: "+Visible(r))
	}
}

func uiLines(s string) (out []string) {
	for l := range strings.SplitSeq(s, "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, strings.TrimSpace(l))
		}
	}
	return out
}

// uiLanded takes what a hand adds about the files off the end of an output: see land in
// the hand.
func uiLanded(output string) (rest string, files []string) {
	t := strings.TrimSpace(output)
	if r, ok := strings.CutSuffix(t, "No files were changed."); ok && (r == "" || strings.HasSuffix(r, "\n")) {
		return r, nil
	}
	i := strings.LastIndex("\n"+t, "\nNow in the workspace: ")
	if i < 0 {
		return output, nil
	}
	list := t[i+len("Now in the workspace: "):]
	if strings.Contains(list, "\n") {
		return output, nil
	}
	return t[:i], strings.Split(list, ", ")
}

// uiDid is one thing done, said three ways: done, to be done, being done. Href is the
// page it read, if any.
type uiDid struct{ Past, Do, Now, Href, Icon string }

func (d uiDid) icon() string {
	if d.Icon != "" {
		return d.Icon
	}
	return "term"
}

func did(past, do, now, what string) uiDid {
	if what != "" {
		what = " " + what
	}
	return uiDid{Past: past + what, Do: do + what, Now: now + what}
}

// uiDoing says what a call does. A command is only put in words if it is one simple
// command that is known here: a wrong description would be worse than none.
func uiDoing(tool string, input json.RawMessage) uiDid {
	var in map[string]any
	json.Unmarshal(input, &in)
	get := func(k string) string { s, _ := in[k].(string); return s }
	q := func(s string) string { return "“" + uiLine(80, s) + "”" }
	switch tool {
	case "shell", "network_shell":
		d, ok := uiCommand(get("command"))
		if !ok {
			d = did("Ran", "Run", "Running", "a command")
		}
		if tool == "network_shell" {
			with := "with access to the internet"
			if h := uiHosts(get("command")); len(h) > 0 && len(h) < 4 {
				with = "that can reach " + strings.Join(h, ", ")
			}
			d = did("Ran", "Run", "Running", "a command "+with)
		}
		return d
	case "web_get":
		d := did("Read", "Read", "Reading", "a web page")
		if d.Href = uiWeb(get("url")); d.Href != "" {
			u, _ := url.Parse(d.Href)
			h := did("Read", "Read", "Reading", "a page on "+u.Hostname())
			h.Href, d = d.Href, h
		}
		d.Icon = "globe"
		return d
	case core.Browse:
		d := did("Looked", "Look", "Looking", "at the page in its browser")
		if at := uiWeb(get("url")); at != "" {
			u, _ := url.Parse(at)
			d = did("Opened", "Open", "Opening", u.Hostname()+" in its browser")
			d.Href = at
		} else if n, _ := in["link"].(float64); n > 0 {
			d = did("Followed", "Follow", "Following", "a link in its browser")
		}
		d.Icon = "globe"
		return d
	case core.BrowseAct:
		steps, _ := in["steps"].([]any)
		d := did("Did", "Do", "Doing", uiCount(len(steps), "step")+" on "+uiLine(80, get("site")))
		d.Icon = "globe"
		return d
	case "delegate":
		return did("Handed out", "Hand out", "Handing out", "part of the work")
	case "recall":
		return did("Searched", "Search", "Searching", "its memory for "+q(get("query")))
	case "remind":
		return did("Set", "Set", "Setting", "a reminder: "+q(get("text")))
	case "reminders":
		if get("remove") != "" {
			return did("Removed", "Remove", "Removing", "one of your reminders")
		}
		return did("Looked", "Look", "Looking", "at your reminders")
	case "notify_person":
		return did("Pinged", "Ping", "Pinging", "you: "+q(get("text")))
	case "remember":
		return did("Noted", "Note", "Noting", "something for later")
	case "retract":
		return did("Retracted", "Retract", "Retracting", "something from memory")
	case "restore":
		return did("Restored", "Restore", "Restoring", "something to memory")
	case "note_list":
		return did("Looked", "Look", "Looking", "through your notes")
	case "note_read":
		return did("Read", "Read", "Reading", "the note "+q(get("path")))
	case "note_search":
		return did("Searched", "Search", "Searching", "your notes for "+q(get("query")))
	case "site_publish":
		d := did("Published", "Publish", "Publishing", "the site /sites/"+get("name"))
		d.Icon = "globe"
		return d
	case "site_data":
		return did("Refreshed", "Refresh", "Refreshing", "the data of /sites/"+get("name"))
	case "site_list":
		return did("Looked", "Look", "Looking", "at your sites")
	case "site_unpublish":
		return did("Took down", "Take down", "Taking down", "the site /sites/"+get("name"))
	case "note_write":
		return did("Wrote", "Write", "Writing", "the note "+q(get("path")))
	}
	// The two tools of a connected account; what else is called so says it no worse.
	if id, ok := strings.CutSuffix(tool, "_read"); ok && get("path") != "" {
		return did("Read", "Read", "Reading", "from your "+id+" account")
	}
	if id, ok := strings.CutSuffix(tool, "_send"); ok && get("method") != "" {
		return did("Changed something", "Change something", "Changing something", "in your "+id+" account")
	}
	return did("Used", "Use", "Using", strings.ReplaceAll(tool, "_", " "))
}

var (
	uiCd     = regexp.MustCompile(`^cd +[^;&|<>` + "`" + `$()]+ *&& *`)
	uiShaped = regexp.MustCompile(` *\| *(head|tail|sort|uniq|wc)( +-[a-z]? ?[0-9]*)* *$`)
	uiQuiet  = regexp.MustCompile(` *2>(/dev/null|&1) *`)
	uiTests  = regexp.MustCompile(`^(go test|pytest|python3? -m (pytest|unittest)|npm (run )?test|yarn test|pnpm test|cargo test|make (test|check))\b`)
)

func uiCommand(c string) (uiDid, bool) {
	c = uiCd.ReplaceAllString(strings.TrimSpace(c), "")
	for {
		x := strings.TrimSpace(uiShaped.ReplaceAllString(uiQuiet.ReplaceAllString(c, " "), ""))
		if x == c {
			break
		}
		c = x
	}
	if c == "" || strings.ContainsAny(c, "\n`;<>&|$(){}\\#") {
		return uiDid{}, false
	}
	if uiTests.MatchString(c) {
		return did("Ran", "Run", "Running", "the tests"), true
	}
	args, ok := uiArgs(c)
	if !ok {
		return uiDid{}, false
	}
	var names []string // what is not an option
	for _, a := range args[1:] {
		if !strings.HasPrefix(a, "-") {
			names = append(names, a)
		}
	}
	files := func(l []string) string {
		if len(l) > 3 {
			return uiCount(len(l), "file")
		}
		for i := range l {
			l[i] = uiLine(80, l[i])
		}
		return strings.Join(l, ", ")
	}
	sub := ""
	if len(names) > 0 {
		sub = names[0]
	}
	switch path.Base(args[0]) {
	case "cat", "less", "more":
		if len(names) > 0 {
			return did("Read", "Read", "Reading", files(names)), true
		}
	case "head", "tail":
		// Only a file can hold a letter; the rest are numbers of lines.
		names = slices.DeleteFunc(names, func(s string) bool { _, err := strconv.Atoi(s); return err == nil })
		if len(names) > 0 {
			return did("Read", "Read", "Reading", "part of "+files(names)), true
		}
	case "ls", "tree":
		if len(names) == 0 || names[0] == "." {
			return did("Looked", "Look", "Looking", "at which files are there"), true
		}
		return did("Looked", "Look", "Looking", "at what is in "+files(names)), true
	case "grep", "rg":
		if len(names) > 0 && !slices.ContainsFunc(args[1:], func(a string) bool { return a == "-e" || a == "-f" || a == "-A" || a == "-B" || a == "-C" || a == "-m" }) {
			return did("Searched", "Search", "Searching", "the files for “"+uiLine(60, sub)+"”"), true
		}
	case "wc":
		if len(names) > 0 {
			return did("Counted", "Count", "Counting", "what is in "+files(names)), true
		}
	case "mkdir":
		if len(names) > 0 {
			return did("Made", "Make", "Making", "the folder "+files(names)), true
		}
	case "rm":
		if len(names) > 0 {
			return did("Deleted", "Delete", "Deleting", files(names)), true
		}
	case "mv":
		if len(names) == 2 {
			return did("Moved", "Move", "Moving", uiLine(80, names[0])+" to "+uiLine(80, names[1])), true
		}
	case "cp":
		if len(names) == 2 {
			return did("Copied", "Copy", "Copying", uiLine(80, names[0])+" to "+uiLine(80, names[1])), true
		}
	case "git":
		if len(args) > 1 {
			switch args[1] {
			case "status", "diff":
				return did("Looked", "Look", "Looking", "at what has changed"), true
			case "log", "show":
				return did("Looked", "Look", "Looking", "at earlier changes"), true
			}
		}
	case "date":
		if len(args) == 1 {
			return did("Looked", "Look", "Looking", "at the clock"), true
		}
	}
	return uiDid{}, false
}

// uiArgs splits a simple command at its spaces, minding quotes.
func uiArgs(c string) (out []string, ok bool) {
	var b strings.Builder
	var quote rune
	some := false
	for _, r := range c {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote == 0 && (r == '\'' || r == '"'):
			quote, some = r, true
		case quote == 0 && r == ' ':
			if some {
				out = append(out, b.String())
			}
			b.Reset()
			some = false
		default:
			b.WriteRune(r)
			some = true
		}
	}
	if some {
		out = append(out, b.String())
	}
	return out, quote == 0 && len(out) > 0
}
