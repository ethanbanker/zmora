package daemon

import (
	"fmt"
	"math"
	"strings"
	"time"

	"zmora/internal/core"
)

// @agent mentions and delegation to configured agent seats.
//
// A seat is an agent account set up in Settings (People → Agents): it has
// rights (files/web/send/memory/folder), a per-task and per-day budget, and
// an identity distinct from its person. Delegating hands work to that seat:
// the task runs under the seat's rights, folder and budget, whoever asked —
// a person typing "@muse …" in chat, or an orchestrator fanning out briefs
// with "agent_name": "muse" in delegate. The seat's person is whose models
// and folder it uses, so only that person (or an owner, for their own seats)
// may delegate to it: nobody spends somebody else's seat by mentioning it.
// Revoking or expiring the seat stops new delegations at admission; work
// already running is stopped by the existing remove-agent path.

// AgentChoice is one seat a person may delegate to, for menus and listings.
type AgentChoice struct {
	Name    string  `json:"name"`
	Person  string  `json:"person"`
	What    string  `json:"what"`
	TaskUSD float64 `json:"task_usd"`
	DayUSD  float64 `json:"day_usd"`
	Full    bool    `json:"full,omitempty"`
	// External: work handed to this seat waits in its inbox for the
	// agent itself to claim; it does not run on a model here.
	External bool `json:"external,omitempty"`
	Online   bool `json:"online,omitempty"` // seen polling/heartbeating recently
}

// AgentsFor lists the seats person may delegate to: their own, unexpired.
func (e *Engine) AgentsFor(person string) []AgentChoice {
	if e.agentsAll == nil {
		return nil
	}
	var out []AgentChoice
	for _, k := range e.agentsAll() {
		if k.Agent == nil || k.Person != person || k.Agent.over(time.Now()) {
			continue
		}
		out = append(out, AgentChoice{Name: k.Name, Person: k.Person, What: seatWhat(k), TaskUSD: k.Agent.TaskUSD, DayUSD: k.Agent.DayUSD, Full: k.Agent.Full, External: k.Agent.External, Online: e.seatOnline(k)})
	}
	return out
}

func seatWhat(k APIKey) string {
	g := k.Agent.all()
	var can []string
	if k.Agent.External {
		can = append(can, "external agent: claims work from its inbox")
	}
	if g.Full {
		can = append(can, "full access")
	} else {
		if g.Files {
			can = append(can, "files")
		}
		if g.Web {
			can = append(can, "web")
		}
		if g.Send {
			can = append(can, "send (asked each time)")
		}
		if g.Memory {
			can = append(can, "memory")
		}
		if len(can) == 0 {
			can = append(can, "read-only")
		}
		if !g.Whole {
			can = append(can, "own folder")
		}
	}
	return strings.Join(can, " · ")
}

// seatNamed resolves a delegation target for person. Only their own seats:
// a mention must never spend another person's seat.
func (e *Engine) seatNamed(person, name string) (APIKey, error) {
	name = strings.TrimSpace(strings.TrimPrefix(name, "@"))
	if name == "" {
		return APIKey{}, fmt.Errorf("agent_name: say which agent")
	}
	if e.agentsAll == nil {
		return APIKey{}, fmt.Errorf("agent_name: no agents are set up here (Settings, People, Agents)")
	}
	var names []string
	for _, k := range e.agentsAll() {
		if k.Agent == nil || k.Person != person {
			continue
		}
		if strings.EqualFold(k.Name, name) {
			if k.Agent.over(time.Now()) {
				return APIKey{}, fmt.Errorf("agent_name: %s has ended; renew it in Settings, People, Agents", k.Name)
			}
			return k, nil
		}
		names = append(names, "@"+k.Name)
	}
	if len(names) == 0 {
		return APIKey{}, fmt.Errorf("agent_name: you have no agents set up (Settings, People, Agents)")
	}
	return APIKey{}, fmt.Errorf("agent_name: no agent called %s of yours; yours are %s", name, strings.Join(names, ", "))
}

// applySeat puts a spec under a seat: rights refused plainly, folder and
// identity stamped, budget capped by the seat's per-task and remaining-day
// allowance. from says who handed it over, for the timeline. It returns
// refusal reasons in brief style; empty means admitted under the seat.
func (e *Engine) applySeat(k APIKey, sp *core.Spec, from string) []string {
	g := k.Agent.all()
	if strings.TrimSpace(sp.Output) == "" {
		sp.Output = core.ReadOnly
	}
	sp.ChangesNothing = sp.ChangesNothing || !g.Files
	g.intersect(sp, k.Name)
	bad := reachesOthers(*sp, core.Spec{})
	sp.Agent = &core.ByAgent{ID: k.ID, Name: k.Name, From: from, Folder: k.own(), Memory: g.Memory, Full: k.Agent.Full, External: k.Agent.External}
	sp.ToAgent = k.Name
	// An external seat works elsewhere: the task waits in its inbox
	// for it to claim, instead of running on a model here. Trusted
	// host execution and inherited owner capabilities are for work
	// that runs here; an inbox task gets neither.
	sp.External = k.Agent.External
	if sp.External {
		sp.Trusted, sp.CapsInherited = false, false
	}
	if k.Agent.Full && !sp.External && e.ownerPerson(k.Person) && !sp.Sandboxed {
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
	s := e.agentSpent(k.ID)
	left := g.DayUSD - s.Today - s.Held
	switch {
	case left < leastUSD:
		bad = append(bad, fmt.Sprintf("budget: @%s has used today's $%.2f (held by %d running tasks); it goes on tomorrow, or when one ends", k.Name, g.DayUSD, s.Running))
	case sp.Budget.MaxCostUSD > g.TaskUSD:
		// Delegation caps rather than refuses: the seat's limit is the
		// promise, and the timeline records the capped budget.
		sp.Budget.MaxCostUSD = g.TaskUSD
	}
	if sp.Budget.MaxCostUSD == 0 || sp.Budget.MaxCostUSD > left {
		sp.Budget.MaxCostUSD = math.Floor(min(g.TaskUSD, left)*100) / 100
	}
	return bad
}

// mentionOf splits a leading "@name rest" chat message. ok is false when the
// text does not start with a mention token.
func mentionOf(text string) (name, rest string, ok bool) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "@") {
		return "", text, false
	}
	name, rest, _ = strings.Cut(text[1:], " ")
	name = strings.Trim(name, ".,:;")
	if name == "" || strings.ContainsAny(name, "/\\") {
		return "", text, false
	}
	return name, strings.TrimSpace(rest), true
}
