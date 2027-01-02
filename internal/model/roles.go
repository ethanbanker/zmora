package model

import "zmora/internal/core"

// Role is work the harness does for itself or around a task. It runs on a chain
// of its own, or on that of the tier it follows until somebody chooses one.
type Role struct {
	ID, Name, Purpose string
	Follows           string // tier; "" means it needs models of its own
	Advice            string // what was measured, for the person choosing
	Without           string // what happens when it is off or cannot be done
	Extra             bool   // off until somebody turns it on
	Inline            bool   // a task waits for it, so nobody can be asked about a fallback
}

// Roles in the order people are shown them.
var Roles = []Role{
	{ID: core.RoleMemory, Name: core.RoleNames[core.RoleMemory], Follows: core.TierSmall,
		Purpose: "Reads finished tasks and notes the facts worth keeping",
		Advice:  "A good local model is enough here, and nothing leaves your own machines. Test it first: a model that guesses would fill memory with wrong facts.",
		Without: "Nothing new is learned from tasks. What is known stays."},
	{ID: core.RoleMerge, Name: core.RoleNames[core.RoleMerge], Follows: core.TierSmall,
		Purpose: "Finds facts that say the same in other words, so only one stays in use",
		Advice:  "Small, rare work. The smallest local model is enough; it goes first when one is set up for small work.",
		Without: "Facts in the same words are still joined; others may show up twice."},
	{ID: core.RoleRecall, Name: core.RoleNames[core.RoleRecall], Follows: core.TierSmall, Extra: true, Inline: true,
		Purpose: "Reads what memory found for a new task and keeps only what matters to it",
		Advice:  "Adds one small call to each task. Worth it once memory is large; local is best, because it runs so often.",
		Without: "A task gets the five closest records by words and age."},
	{ID: core.RoleEmbed, Name: core.RoleNames[core.RoleEmbed], Extra: true,
		Purpose: "Turns memory into numbers, so a record is found even when it uses other words",
		Advice:  "Built in: a small model (bge-small) runs on this machine, fetched once in the background, no account and no cost. Add an embedding model here only to use a different one; Claude has none.",
		Without: "Memory is searched by words only, so a question that shares no words with the record does not find it."},
	{ID: core.RoleSummary, Name: core.RoleNames[core.RoleSummary], Follows: core.TierSmall, Inline: true,
		Purpose: "Shortens the earlier steps of a task that has become too long",
		Advice:  "Reads a lot and writes little, so the smallest model that can take in long texts is right. Measured on five long tasks with 24 things to keep in each: a good local model kept 97%, Claude Haiku all of them, and larger models kept no more.",
		Without: "The oldest steps are left out, and the model is told so."},
	{ID: core.RoleJudge, Name: core.RoleNames[core.RoleJudge], Follows: core.TierOrchestrator, Inline: true,
		Purpose: "Frontier verification: reads a finished substantial helpers/small result (media, files, code, research) before it reaches you, and sends it back to be fixed if it is not what was asked for. On by default for that work; turn it on here to judge every tier, or off to judge none. Trivial exact slices keep deterministic checks only",
		Advice:  "It follows your Everyday models until you choose its own: a paid model there judges, with whatever fallback that chain has (a local fallback judges for free, more weakly). The material is bounded — the brief, the report, the files it names and the last steps — so each judgment is one capped call. Use a model at least as good as the one that did the work, better from another maker; a small one passes bad work and refuses good work. A command verifying part of substantial work does not replace this review: tests passing is not the result being what was asked. Point this chain at a frontier model if your orchestrator ever runs local.",
		Without: "Helpers and small results no command can check are taken once the files exist and the report is complete, on the word of the model that did the work."},
	{ID: core.RoleTitle, Name: core.RoleNames[core.RoleTitle], Follows: core.TierSmall, Inline: true, Purpose: "Names a task you started without a title",
		Advice:  "The smallest model you have is good enough. A local one answers in under a second.",
		Without: "The first line of what you wrote is the title."},
	{ID: core.RoleSize, Name: core.RoleNames[core.RoleSize], Follows: core.TierSmall, Inline: true,
		Purpose: "Reads a task that would start on your local model and sends long work to the orchestrator models instead",
		Advice:  "One small call for each task you leave the choice of model to. A small model does it well; a local one of 27B took some long work for short.",
		Without: "The local model starts on it and hands over once it has used what a small model gets."},
	{ID: core.RoleTrouble, Name: core.RoleNames[core.RoleTrouble], Follows: core.TierOrchestrator,
		Purpose: "Looks at what keeps going wrong and suggests a fix",
		Advice:  "Runs rarely and reads little, so a better model costs almost nothing here.",
		Without: "Repeated problems are still counted, but nobody explains them."},
}

func RoleOf(id string) (Role, bool) {
	for _, r := range Roles {
		if r.ID == id {
			return r, true
		}
	}
	return Role{}, false
}

// Chain is what a person's tier or role runs on. The small tier is there to save
// money and time, so without one its work goes to the orchestrator tier.
// An old tier name (worker, local, light) is read as the new one.
func (c Config) Chain(person, tier string) Chain {
	tier = core.NormalizeTier(tier)
	ch := c.Chains[person][tier]
	if len(ch.Steps) > 0 {
		return ch
	}
	to := c.follows(person, tier)
	if to == "" {
		return ch
	}
	next := c.Chain(person, to)
	ch.Steps, ch.OnFallback = next.Steps, next.OnFallback // the rest is about the role
	if light := c.Chains[person][core.TierSmall].Steps; to == core.TierHelpers && len(light) > 0 {
		// What takes over from the local model for small work is the small tier. The
		// helpers chain may go on to the orchestrator tier, at some twenty times the price.
		if tier == core.RoleMerge || tier == core.RoleRecall || tier == core.RoleTitle {
			// Small classification work: the free steps of the small tier are
			// the small local model, so they go first and the bigger local
			// model is the fallback. Memory keeps the local head (its test
			// gates that model) and summary needs the longer context.
			ch.Steps = append(append(c.free(light), c.free(ch.Steps)...), light...)
		} else {
			ch.Steps = append(c.free(ch.Steps), light...)
		}
	}
	ch.Steps = dedupeSteps(ch.Steps)
	if r, _ := RoleOf(tier); r.Inline && ch.OnFallback == Ask {
		ch.OnFallback = Stop
	}
	if tier == core.TierSmall {
		ch.DailyUSD = next.DailyUSD
	}
	return ch
}

// StandIn is the tier that takes a new task over because its own has no models, or "".
// Without it, whoever has one provider could not have a file changed: a brief with a
// command to check it is meant for local. The task then says where it ran and why.
func (c Config) StandIn(person, tier string) string {
	if (tier == core.TierHelpers || tier == core.TierDeep) && len(c.Chain(person, tier).Steps) == 0 && len(c.Chain(person, core.TierOrchestrator).Steps) > 0 {
		return core.TierOrchestrator
	}
	return ""
}

// follows is whose chain an empty one uses, or "".
func (c Config) follows(person, tier string) string {
	if tier == core.TierSmall {
		return core.TierOrchestrator
	}
	r, _ := RoleOf(tier)
	if local := len(c.Chains[person][core.TierHelpers].Steps) > 0; local && (tier == core.RoleMemory || tier == core.RoleMerge) {
		return core.TierHelpers // what is remembered stays at home, if the model passes its test
	} else if light := len(c.Chains[person][core.TierSmall].Steps) > 0; local && r.Follows == core.TierSmall && tier != core.RoleSize && (!light || len(c.free(c.Chains[person][core.TierHelpers].Steps)) > 0) {
		return core.TierHelpers // small work: free, and measured to be good enough
		// Not for the size of a task: a local model took long work for its own.
	}
	return r.Follows
}

// dedupeSteps drops a provider and model named twice in one derived chain:
// the free steps of the local chain and the light chain often name the same
// small model, and asking it twice in a row is never a fallback.
func dedupeSteps(steps []Step) []Step {
	seen := map[Step]bool{}
	var out []Step
	for _, st := range steps {
		key := Step{Provider: st.Provider, Model: st.Model}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, st)
	}
	return out
}

// free are the steps that cost nothing.
func (c Config) free(steps []Step) (out []Step) {
	for _, s := range steps {
		if p, _ := c.Provider(s.Provider); p.Bills() == Free {
			out = append(out, s)
		}
	}
	return out
}

// Follows is the tier whose models a role uses now because it has none itself, or "".
func (c Config) Follows(person, role string) string {
	if len(c.Chains[person][role].Steps) > 0 {
		return ""
	}
	return c.follows(person, role)
}

// RoleSwitch is what the person set for a role: On, Off, or "" for what
// the role comes with. The judge's default ("") is on for local/light
// work only; On is the person's explicit choice to judge every tier.
func (c Config) RoleSwitch(person, role string) string {
	return c.Chains[person][role].Switch
}

// Does says whether a role is to be done. Work a task can go on without is skipped
// if there is nothing to run it on. The rest is not: a job then waits on the board,
// and a result nobody can judge stops, where a person sees it.
func (c Config) Does(person, role string) bool {
	r, _ := RoleOf(role)
	ch := c.Chain(person, role)
	on := ch.Switch == On || ch.Switch == "" && !r.Extra
	return on && (len(ch.Steps) > 0 || !r.Optional())
}

// Optional is work whose lack only makes the result plainer.
func (r Role) Optional() bool { return r.Inline && r.ID != core.RoleJudge || r.ID == core.RoleEmbed }

// History is how many bytes of earlier steps a task may carry on a tier: what the
// person set, or less if the tier's serving model cannot take that much in.
func (c Config) History(person, tier string) int {
	kb := c.Chains[person][core.RoleSummary].HistoryKB
	if kb == 0 {
		kb = DefaultHistoryKB
	}
	n := kb * 1000
	// Only the serving step caps the history: the first step of the chain
	// is the model that normally answers, and a small-context fallback
	// further down must not shorten every long task as if it were
	// serving. If the first step's context is unknown, the person's
	// setting stands (safe fallback); a fallback that does serve a
	// shorter context still gets a prompt the provider can refuse and
	// fall through from, rather than every call paying for it in advance.
	if steps := c.Chain(person, tier).Steps; len(steps) > 0 && steps[0].Context > 0 {
		s := steps[0]
		reply := s.MaxTokens
		if reply == 0 {
			reply = DefaultTokens
		}
		// Three bytes a token leaves room in most languages; the rest is for
		// the instructions, the tools and the brief.
		n = min(n, max(6000, (s.Context-reply-5000)*3))
	}
	return n
}
