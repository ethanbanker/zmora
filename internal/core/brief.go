package core

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
)

var (
	delegateTiers = []string{TierAuto, TierHelpers, TierSmall, TierOrchestrator, TierDeep}
	grantable     = []string{"read", "work", "web-read", "external-read", "external-write", "memory", CapAccounts, CapHost, CapConnect}
	slugRE        = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	toolRE        = regexp.MustCompile(`^[a-z][a-z0-9_]{1,40}$`)
)

const (
	DefaultTokens  = 32768
	DefaultWallS   = 1800
	DefaultCostUSD = 0.50

	MaxAttempts = 5 // at one brief at the same time
)

func in(s string, list []string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ParseBrief reads a brief strictly: an unknown field is an error, so a typo
// cannot silently drop a limit.
func ParseBrief(raw json.RawMessage) (Spec, []string) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return Spec{}, []string{"brief: not a JSON object"}
	}
	known := map[string]bool{}
	for _, k := range strings.Fields("goal brief tier lifetime playbook scope output verification capabilities budget escalate_if report uncertain sensitive sensitive_local_ok own_copy changes_nothing answer_only answer_format attempts skills notes notes_write hand project sandboxed") {
		known[k] = true
	}
	known["agent_name"] = true
	var bad []string
	for k := range fields {
		if !known[k] {
			bad = append(bad, k+": unknown field")
		}
	}
	var b map[string]json.RawMessage
	if json.Unmarshal(fields["budget"], &b) == nil {
		for k := range b {
			if k != "max_tokens" && k != "max_wall_seconds" && k != "max_cost_usd" {
				bad = append(bad, "budget."+k+": unknown field")
			}
		}
	}
	var sp Spec
	if err := json.Unmarshal(raw, &sp); err != nil {
		bad = append(bad, "brief: "+err.Error())
	}
	// A max_cost_usd the brief itself sets is an explicit cap (see
	// Budget.ExplicitCost): list price counts against it, subscription
	// included. One filled in later by defaults is not.
	if _, set := b["max_cost_usd"]; set && sp.Budget.MaxCostUSD > 0 {
		sp.Budget.ExplicitCost = true
	}
	// Old tier names (worker, local, light) still work in a brief; they
	// fold to the new ones here, so the log only ever holds the new.
	// Lead mode is the harness's to set, never a brief's.
	sp.Tier = NormalizeTier(sp.Tier)
	sp.SetLead(false)
	sp.External = false // the seat's mode decides, never a brief
	return sp, bad
}

// Normalize fills in defaults, so the log holds the brief that really applied.
func Normalize(sp Spec) Spec {
	def := func(s *string, v string) {
		if *s = strings.TrimSpace(*s); *s == "" {
			*s = v
		}
	}
	def(&sp.Goal, "")
	def(&sp.Verification, "")
	def(&sp.Output, "")
	sp.Tier = NormalizeTier(sp.Tier)
	def(&sp.Tier, TierAuto)
	sp.Failed = NormalizeTier(sp.Failed)
	if sp.Lead == nil {
		sp.SetLead(false)
	}
	def(&sp.Lifetime, Ephemeral)
	def(&sp.Playbook, "none")
	def(&sp.Report, "PASS|ISSUES|BLOCKED + evidence")
	if sp.Attempts > 1 {
		sp.OwnCopy = true
	}
	if sp.Sandboxed {
		sp.Trusted = false // asked for the jail: it wins over everything
	}
	if len(sp.Capabilities) == 0 {
		sp.Capabilities = []string{"read", "work"}
	}
	if sp.AnswerOnly {
		// It holds no tools, so it holds no capability a tool would
		// spend. Trimmed here rather than refused in Validate: a
		// brief that left capabilities to the default (read+work)
		// must not bounce for a default it never chose.
		sp.Capabilities = []string{"read"}
		sp.ChangesNothing = true
		sp.AnswerFormat = strings.TrimSpace(sp.AnswerFormat)
	}
	if sp.Budget.MaxTokens == 0 {
		sp.Budget.MaxTokens = DefaultTokens
	}
	if sp.Budget.MaxWallSeconds == 0 {
		sp.Budget.MaxWallSeconds = DefaultWallS
	}
	if sp.Budget.MaxCostUSD == 0 && !sp.Budget.ExplicitCost {
		// An explicit cap of nothing left is still a cap: only free work
		// may run. Refilling it with the default would spend past it.
		sp.Budget.MaxCostUSD = DefaultCostUSD
	}
	return sp
}

// Validate returns one message per bad field; none means the brief is usable.
// top is true for a brief a person or schedule made, not a model.
func Validate(sp Spec, top bool) []string {
	var bad []string
	add := func(field, msg string) { bad = append(bad, field+": "+msg) }
	switch {
	case sp.Goal == "":
		add("goal", "missing")
	case strings.Contains(sp.Goal, "\n") || len(sp.Goal) > 300:
		add("goal", "must be one line of at most 300 characters")
	}
	if strings.TrimSpace(sp.Brief) == "" {
		add("brief", "missing")
	}
	if !in(NormalizeTier(sp.Tier), delegateTiers) && !(sp.Job != nil && sp.Tier == sp.Job.Role()) {
		add("tier", fmt.Sprintf("%q is not one of %s", sp.Tier, strings.Join(delegateTiers, ", ")))
	}
	if sp.Lifetime != Ephemeral && sp.Lifetime != Board {
		add("lifetime", fmt.Sprintf("%q is not ephemeral or board", sp.Lifetime))
	}
	if !slugRE.MatchString(sp.Playbook) {
		add("playbook", "must be a name like bug-fix, or none")
	}
	if len(sp.Scope) == 0 {
		add("scope", "missing (list the paths the task may touch)")
	}
	for _, p := range sp.Scope {
		if msg := badPath(p); msg != "" {
			add("scope", msg)
		}
	}
	if sp.Output == "" {
		add("output", "missing (a path only this task writes, or read-only)")
	} else if sp.Output != ReadOnly {
		if msg := badPath(sp.Output); msg != "" {
			add("output", msg)
		} else if len(sp.Scope) > 0 && !Within(sp.Output, sp.Scope) {
			add("output", sp.Output+" is outside scope")
		}
	}
	if strings.TrimSpace(strings.TrimPrefix(sp.Verification, "$")) == "" {
		add("verification", "missing (a check that proves it is done; start it with $ to have the harness run it)")
	}
	for _, c := range sp.Capabilities {
		if c == "destructive" || c == "spend" {
			add("capabilities", c+" cannot be granted; a person has to say yes every time")
		} else if !in(c, grantable) {
			add("capabilities", fmt.Sprintf("%q is not one of %s", c, strings.Join(grantable, ", ")))
		}
	}
	if sp.Budget.MaxTokens < 0 || sp.Budget.MaxWallSeconds < 0 || sp.Budget.MaxCostUSD < 0 {
		add("budget", "limits must be positive")
	}
	for _, p := range append(append([]string(nil), sp.Notes...), sp.NotesWrite...) {
		if msg := badPath(p); msg != "" {
			add("notes", msg)
		}
	}
	for _, p := range sp.NotesWrite {
		if !Within(p, sp.Notes) {
			add("notes_write", p+" is not among the notes it may read")
		}
	}
	if len(sp.Skills) > 8 {
		add("skills", "at most 8, so that the task itself is not lost among them")
	}
	if sp.ChangesNothing && sp.Output != ReadOnly {
		add("changes_nothing", "goes with output read-only")
	}
	if sp.AnswerOnly {
		// The contract is summary-only: anything that needs a tool, a
		// file or a command check contradicts it, and saying so at
		// brief time beats a slice discovering it mid-run.
		if sp.Output != ReadOnly {
			add("answer_only", "goes with output read-only: the summary is the whole result")
		}
		if VerifyCommand(sp) != "" {
			add("answer_only", "cannot have a $ verification command: nothing runs; name the summary shape in answer_format instead")
		}
		if sp.OwnCopy || sp.Attempts > 1 {
			add("answer_only", "cannot have own_copy or attempts: it changes no files")
		}
		if len(sp.Attached) > 0 || len(sp.Notes) > 0 {
			add("answer_only", "cannot have attached files or notes: put what it needs in the brief itself")
		}
		if len(sp.Skills) > 0 {
			add("answer_only", "cannot have skills: their evidence fields break summary-only completion; put the instructions in the brief itself")
		}
		for _, c := range sp.Capabilities {
			if c != "read" {
				add("answer_only", "takes no capability but read: it holds no tools (drop "+c+")")
			}
		}
	}
	if len(sp.AnswerFormat) > 500 {
		add("answer_format", "must be at most 500 characters: name the shape, put examples in the brief")
	}
	if sp.AnswerFormat != "" && !sp.AnswerOnly {
		add("answer_format", "goes with answer_only: true")
	}
	if sp.OwnCopy && (sp.Output == ReadOnly || sp.IsLead()) {
		add("own_copy", "is for a task that changes files")
	}
	switch {
	case sp.Attempts == 0 || sp.Attempts == 1:
	case sp.Attempts < 0 || sp.Attempts > MaxAttempts:
		add("attempts", fmt.Sprintf("must be 1 to %d", MaxAttempts))
	case top:
		add("attempts", "is for work that is delegated")
	case VerifyCommand(sp) == "":
		add("attempts", "needs a verification that starts with $, or nothing can tell which attempt is good")
	}
	if sp.ParentID != "" {
		add("parent_id", "is set by the harness")
	}
	return bad
}

func badPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return "empty path"
	}
	if path.IsAbs(p) {
		return p + " must be relative to the workspace"
	}
	if c := path.Clean(p); c == ".." || strings.HasPrefix(c, "../") {
		return p + " leaves the workspace"
	}
	return ""
}

// Within reports whether p is one of roots or inside one.
func Within(p string, roots []string) bool {
	p = path.Clean(p)
	for _, r := range roots {
		r = path.Clean(r)
		if p == r || (r == "." && !path.IsAbs(p)) || strings.HasPrefix(p, strings.TrimSuffix(r, "/")+"/") {
			return true
		}
	}
	return false
}

// Place is where a task writes, seen from the whole workspace.
func Place(sp Spec) string {
	if sp.Output == ReadOnly || sp.Output == "" {
		return sp.Output
	}
	return path.Join(sp.Folder, sp.Output)
}

// Collide reports whether two tasks may not run at the same time because both would
// write the same place. Copies are compared before they are kept, so two of those may.
// A lead writes nothing itself. A conversation may touch the whole folder, and is no
// reason to refuse a task that writes one file in it, or the other way round: a copy is
// not kept over a file that somebody is writing, see Request.Busy.
func Collide(a, b Spec) bool {
	if a.IsLead() || b.IsLead() || a.OwnCopy && b.OwnCopy {
		return false
	}
	pa, pb := Place(a), Place(b)
	if !Overlap(pa, pb) {
		return false
	}
	inside := func(small, wide string) bool {
		return path.Clean(small) != path.Clean(wide) && Within(small, []string{wide})
	}
	return !(a.OwnCopy && inside(pb, pa) || b.OwnCopy && inside(pa, pb))
}

// Overlap reports whether two output paths are the same or nested.
func Overlap(a, b string) bool {
	if a == ReadOnly || b == ReadOnly || a == "" || b == "" {
		return false
	}
	return Within(a, []string{b}) || Within(b, []string{a})
}

// VerifyCommand is the command that proves completion, if there is one.
func VerifyCommand(sp Spec) string {
	if c, ok := strings.CutPrefix(sp.Verification, "$"); ok {
		return strings.TrimSpace(c)
	}
	return ""
}

// LastCheck is the command the harness runs before a task is done. A task with its
// own copy always has one, because its files are kept by the same call.
func LastCheck(sp Spec) string {
	if c := VerifyCommand(sp); c != "" || !sp.OwnCopy {
		return c
	}
	return "true # no check was given, only keep the files"
}

var (
	mechanical = []string{"extraction", "compression", "summary", "test-run", "swarm-slice", "format"}
	light      = []string{"classification", "triage", "first-pass"}
	judgment   = []string{"review", "prose", "design", "architect", "interrogate", "arena-judge", "planning", "feature"}

	// The structural signals below do most of the work. These words catch
	// briefs whose fields look complete while the request is not.
	vagueRE = regexp.MustCompile(`(?i)\b(clean ?up|tidy|stakeholders?|old (files|stuff|things)|as (needed|appropriate)|whatever|somehow|figure out|if necessary|and so on|the usual)\b`)
	judgeRE = regexp.MustCompile(`(?i)\b(review|critique|judge|evaluate|recommend|decide|design|draft|rewrite|persuade|brainstorm|compose|(write|polish|edit) (a |an |the |some )?([a-z]+ )?(post|email|letter|essay|copy|article|announcement|docs?|readme))\b`)
	// Small-model weak spots, measured Dec 30, 2026 (CAPABILITY-SPLIT):
	// counting/aggregation over many rows, and multi-step money/percent
	// arithmetic. Words alone do not disqualify — a count over a few
	// lines is fine — so counting needs rows behind it.
	countRE     = regexp.MustCompile(`(?i)\b(count|how many|tally)\b`)
	aggregateRE = regexp.MustCompile(`(?i)\b(sum|total|average|mean|median)\b`)
	moneyMathRE = regexp.MustCompile(`(?i)\b(compute|calculate|how much)\b[^.]{0,80}(%|\$|tax|discount|interest|percent)|\b(tax|discount|interest)\b[^.]{0,80}\b(compute|calculate|how much|total)\b`)
)

// TierFor is Route, unless a person moved the task up.
func TierFor(t Task) (tier, reason string) {
	if t.Raise != "" {
		return t.Raise, "moved up by a person"
	}
	return Route(t.Spec)
}

// SameBrief tells whether two briefs ask for the same thing. How it would be verified is
// left out: an easier check does not make it another request.
func SameBrief(a, b Spec) bool {
	words := func(sp Spec) string {
		return strings.ToLower(strings.Join(strings.Fields(sp.Goal+"\n"+sp.Brief), " "))
	}
	return a.Output == b.Output && strings.Join(a.Scope, "\n") == strings.Join(b.Scope, "\n") && words(a) == words(b)
}

// DidNotManage tells whether a task ended because whoever did it could not, and not
// because of a person, a provider or a machine.
func DidNotManage(t Task) bool {
	return t.State == StateBlocked && in(t.Reason, []string{ReasonFailures, ReasonWorker, ReasonRefusals, ReasonSteps, ReasonBudget, ReasonOutgrown})
}

// Above reports whether one tier is above another.
func Above(a, b string) bool {
	for b = NextTier(b); b != ""; b = NextTier(b) {
		if a == b {
			return true
		}
	}
	return false
}

// StandingCap names a standing-power capability this brief actually
// exercises — host, accounts or connect — or "". Inherited caps (held
// by a chat only so helpers may be granted them) do not count.
func StandingCap(sp Spec) string {
	if sp.CapsInherited {
		return ""
	}
	for _, c := range []string{CapHost, CapAccounts, CapConnect} {
		if in(c, sp.Capabilities) {
			return c
		}
	}
	return ""
}

// Route picks the tier from the brief alone, and says why. Sensitive
// work (sensitive.go) never lands on a local/small tier by shape
// alone: it reroutes to orchestrator with the reason on the route, unless an
// owner override (SensitiveLocalOK) consciously keeps it local, which
// the reason names too. The router also skips free/local steps for
// it, so an orchestrator chain falling through cannot hand it to the local
// model either.
func Route(sp Spec) (tier, reason string) {
	sp.Tier, sp.Failed = NormalizeTier(sp.Tier), NormalizeTier(sp.Failed)
	tier, reason = routeShape(sp)
	if sp.Job == nil {
		if why := SensitiveReason(sp); why != "" {
			switch {
			case SensitiveLocalOK(sp):
				if Small(tier) {
					reason += "; " + why + ", but an owner override keeps it local (sensitive_local_ok, a model lock, or local-only)"
				}
			case Small(tier):
				tier, reason = TierOrchestrator, why+": sensitive work does not run on a local/small model, so the orchestrator tier takes it ("+reason+")"
			default:
				reason += "; " + why + ", kept off local/small models"
			}
		}
	}
	if up := NextTier(sp.Failed); up != "" && !Above(tier, sp.Failed) {
		return up, "the same brief already failed at " + sp.Failed
	}
	return tier, reason
}

func routeShape(sp Spec) (tier, reason string) {
	vague := vagueRE.FindString(sp.Goal + "\n" + sp.Brief)
	// Sending routes to the orchestrator only when this task needs to send. A
	// full-access seat and an owner's chat hold external-write by default
	// so helpers may inherit it; reading that as "it may send" forced
	// every such task onto the orchestrator (Sonnet) tier before it had done
	// anything (measured Dec 29: 32-42s before delegating).
	sends := in(ClassExternalWrite, sp.Capabilities) && (!sp.CapsInherited || sp.NeedsSend)
	// Standing power — this machine (host), the person's connected
	// accounts, asking to connect another — never runs on a small tier,
	// however the brief was routed there. Like sending, it reroutes to
	// worker instead of refusing: the work still gets done, by a model
	// whose judgment is worth it. Caps a chat merely holds for its
	// helpers (CapsInherited) are not this task exercising them.
	standing := StandingCap(sp)
	switch {
	case sp.Job != nil:
		return sp.Tier, "the harness's own work"
	case sp.Tier == TierHelpers && vague != "":
		return TierOrchestrator, fmt.Sprintf("asked for helpers, but ambiguity never runs on helpers (%q)", vague)
	// Words are easy to say differently. What a helper model could do wrong is not:
	// it invents recipients, and guesses what may go when nothing checks it.
	case sp.Tier == TierHelpers && sends:
		return TierOrchestrator, "asked for helpers, but a helper model sends nothing out"
	case sp.Tier == TierHelpers && sp.Output != ReadOnly && VerifyCommand(sp) == "" && !in(sp.Playbook, mechanical):
		return TierOrchestrator, "asked for helpers, but it changes files and no command can verify it"
	case sp.Tier == TierSmall && vague != "":
		return TierOrchestrator, fmt.Sprintf("asked for small, but it is ambiguous (%q)", vague)
	case sp.Tier == TierSmall && sends:
		return TierOrchestrator, "asked for small, but it may send something out"
	case (sp.Tier == TierHelpers || sp.Tier == TierSmall) && standing != "":
		return TierOrchestrator, "asked for " + sp.Tier + ", but the " + standing + " capability is standing power a small model does not exercise"
	case sp.AnswerOnly && (sp.Tier == TierAuto || sp.Tier == "") && !sends && standing == "":
		// A slice answered from its brief is small-model work by shape;
		// the format contract, not a bigger tier, is its check.
		return TierSmall, "answer-only slice: answered from the brief, format-checked"
	case sp.Tier != TierAuto && sp.Tier != "":
		return sp.Tier, "asked for explicitly"
	case strings.Contains(sp.Goal, "DEEP-REASONING"):
		return TierDeep, "goal is tagged DEEP-REASONING"
	case sp.Uncertain:
		return TierDeep, "orchestrator flagged it as uncertain"
	case vague != "":
		return TierOrchestrator, fmt.Sprintf("ambiguous (%q)", vague)
	case in(sp.Playbook, judgment):
		return TierOrchestrator, "playbook " + sp.Playbook + " needs judgment"
	case in(sp.Playbook, light) && !sends && standing == "":
		return TierSmall, "playbook " + sp.Playbook + " needs a little judgment, many times"
	case judgeRE.MatchString(sp.Goal):
		return TierOrchestrator, fmt.Sprintf("needs judgment (%q)", judgeRE.FindString(sp.Goal))
	case sends:
		return TierOrchestrator, "it may send something out"
	case standing != "":
		return TierOrchestrator, "the " + standing + " capability is standing power a small model does not exercise"
	case in(sp.Playbook, mechanical):
		return TierHelpers, "playbook " + sp.Playbook + " is mechanical"
	case VerifyCommand(sp) != "":
		return TierHelpers, "a command can verify it"
	}
	return TierOrchestrator, "no command can verify it"
}

// SmallSuitable says whether a task is small-model work, and why or why
// not. Measured Dec 30, 2026 (CAPABILITY-SPLIT-2026-12-30): a 9B at
// effort off is at parity with the big local model on format, tool
// calls and non-counting extraction/summary/classification, and
// materially worse at reasoning, counting/aggregation over many rows,
// multi-step money arithmetic and long context — blind overflow
// dropped mean score 0.97 to 0.83, gated small-first kept parity at
// twice the wave throughput. One definition, shared by spill,
// small-first dispatch and delegate guidance, so the gate cannot drift
// between them. The reason is shown to the person when work queues
// instead of spilling, so it says what decided it in plain words.
func SmallSuitable(sp Spec, tier string) (bool, string) {
	// Helpers and small are the tiers that may run small; the old names
	// (local, light) fold to them, worker folds to orchestrator and
	// never runs small.
	tier = NormalizeTier(tier)
	if tier != TierHelpers && tier != TierSmall {
		return false, "tier " + tier + " never runs small"
	}
	if sp.Uncertain {
		return false, "uncertain"
	}
	if why := SensitiveKeptLocal(sp); why != "" {
		return false, "sensitive work (" + why + ")"
	}
	if in(ClassExternalWrite, sp.Capabilities) && (!sp.CapsInherited || sp.NeedsSend) {
		return false, "may send"
	}
	if c := StandingCap(sp); c != "" {
		return false, "holds the " + c + " capability"
	}
	// Estimated prompt: brief at ~4 chars a token plus the helper
	// system+tools overhead. Over ~8k the small model's window and
	// long-context quality both stop being safe (hard never >12k).
	est := (len(sp.Goal)+len(sp.Brief))/4 + 1200
	if est > 8000 {
		return false, "estimated prompt over 8k tokens"
	}
	text := strings.ToLower(sp.Goal + "\n" + sp.Brief)
	lines := strings.Count(sp.Brief, "\n") + 1
	if countRE.MatchString(text) && lines > 10 {
		return false, "counting over many rows"
	}
	if aggregateRE.MatchString(text) && lines > 25 {
		return false, "aggregating over many rows"
	}
	if moneyMathRE.MatchString(text) {
		return false, "multi-step money/percent arithmetic"
	}
	switch {
	case in(sp.Playbook, light):
		return true, "playbook " + sp.Playbook + " is small-model work"
	case in(sp.Playbook, []string{"extraction", "compression", "summary", "format"}):
		return true, "playbook " + sp.Playbook + " is small-model work"
	case in(sp.Playbook, []string{"test-run", "swarm-slice"}) && sp.Output == ReadOnly:
		return true, "read-only " + sp.Playbook
	case VerifyCommand(sp) != "" && sp.Output == ReadOnly:
		return true, "read-only and a command can verify it"
	}
	return false, "no small-model playbook"
}

// NextTier is the tier above one a person can move a task up from, or "".
func NextTier(tier string) string {
	tier = NormalizeTier(tier)
	switch {
	case tier == TierHelpers, tier == TierSmall, IsRole(tier):
		return TierOrchestrator
	case tier == TierOrchestrator:
		return TierDeep
	}
	return ""
}

// CanRaise says whether starting again one tier up makes sense for a blocked task.
func CanRaise(t Task) bool {
	if t.Spec.External {
		return false // no tier here runs it; its person answers, or it ends
	}
	if t.Spec.IsLead() {
		return false // a lead is a mode, not a rung: there is no tier above it to raise to
	}
	if t.Spec.Locked() {
		return false // raising would leave the provider its person locked to
	}
	if t.State != StateBlocked || NextTier(t.Tier) == "" || t.NoDeep && NextTier(t.Tier) == TierDeep {
		return false
	}
	switch t.Reason {
	case ReasonMayHaveRun, ReasonBudget, ReasonSteps, ReasonParentEnded:
		return false
	}
	if budgetBarsEscalation(t) {
		return false
	}
	return true
}

// escalateTo is the tier a blocked task moves to by itself, or "".
// A helper explicitly briefed to the helpers tier is pinned there: moving it to a paid
// tier by itself spends money nobody consented to, so it stays blocked
// and its parent (or a person) decides — retry local, raise it openly,
// or take the failure. Auto-routed helpers work may still escalate: nobody
// pinned it. A lead task never escalates: before the rename it was its
// own tier with nothing above it, and lead mode keeps that.
// budgetBarsEscalation: an explicit cap that is tiny or already spent at
// list price must never be the reason work moves to a dearer tier. Measured
// Dec 29: max_usd 0.001 escalated orchestrator to deep Opus and spent 88x the cap
// at list price. A generous explicit cap with room left does not bar a
// genuine escalation (the model could not do it, and the budget allows the
// stronger one); a spent or tiny one does — the work falls through to a
// free route or stops, and a person may raise it openly.
func budgetBarsEscalation(t Task) bool {
	if !t.Spec.Budget.ExplicitCost {
		return false
	}
	return t.Spec.Budget.MaxCostUSD < MinChildCostUSD || t.BudgetLeft() <= 0
}

func escalateTo(t Task) string {
	if t.Spec.External {
		return "" // an outside agent's question waits for its person
	}
	if t.Spec.IsLead() {
		return "" // as CanRaise: a lead does not move to deep by itself
	}
	if t.Spec.Locked() {
		return "" // locked work never moves to another tier's provider by itself
	}
	if Small(t.Tier) && t.Spec.Tier == TierHelpers {
		return ""
	}
	if AnswerOnlyWork(t) {
		// A trivial slice must not become dearer work by itself (small
		// to orchestrator, or a sensitive slice already there to deep):
		// its parent takes the failure, re-briefs, or raises it openly.
		return ""
	}
	if budgetBarsEscalation(t) {
		return ""
	}
	switch t.Reason {
	case ReasonRefusals, ReasonFailures:
		switch {
		case Small(t.Tier):
			return TierOrchestrator
		case t.Tier == TierOrchestrator:
			if t.Spec.Job != nil || t.NoDeep {
				return "" // not worth the most expensive tier, or there is none
			}
			return TierDeep
		}
	case ReasonWorker, ReasonOutgrown:
		// A small model that lacks specifics gets a second opinion. A bigger
		// model that lacks them needs a person.
		if Small(t.Tier) {
			return TierOrchestrator
		}
	}
	return ""
}

// Briefs splits a delegate call into briefs: one object, or {"tasks": [...]}.
func Briefs(input json.RawMessage) []json.RawMessage {
	var many struct{ Tasks []json.RawMessage }
	if json.Unmarshal(input, &many) == nil && len(many.Tasks) > 0 {
		return many.Tasks
	}
	return []json.RawMessage{input}
}
