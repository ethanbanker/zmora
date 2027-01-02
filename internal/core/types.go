// Package core is the agent state machine. It performs no I/O: it folds events
// into task state (Apply) and says what should happen next (Next). The host
// executes intents and appends the resulting events. purity_test.go enforces
// the import allowlist.
package core

import "encoding/json"

// Event is one persisted step. The log of these is the only source of truth.
type Event struct {
	Seq     int64           `json:"seq"`
	TS      string          `json:"ts"`
	Profile string          `json:"profile"`
	TaskID  string          `json:"task_id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

const (
	EvTaskCreated     = "task.created"
	EvTaskDispatched  = "task.dispatched"
	EvModelRequested  = "model.requested"
	EvModelResponded  = "model.responded"
	EvModelFailed     = "model.failed"
	EvToolRequested   = "tool.requested"
	EvToolStarted     = "tool.started"
	EvToolFinished    = "tool.finished"
	EvToolLost        = "tool.lost" // may have run; a human decides
	EvGateChecked     = "gate.checked"
	EvGateRefused     = "gate.refused"
	EvTaskResolved    = "task.resolved"
	EvTaskMarked      = "task.marked"   // a person said whether the answer was right
	EvTaskAdjusted    = "task.adjusted" // a person changed its priority or tier
	EvTaskBlocked     = "task.blocked"
	EvTaskCompleted   = "task.completed"
	EvTaskFailed      = "task.failed"
	EvTaskEscalated   = "task.escalated"
	EvTaskDelegated   = "task.delegated"
	EvTaskReturned    = "task.returned"  // children's results reached the parent
	EvAttemptFailed   = "attempt.failed" // the harness ran the verification and it failed
	EvBudgetExceeded  = "budget.exceeded"
	EvBriefRefused    = "brief.refused" // system event: a top-level brief never became a task
	EvAuthChecked     = "auth.checked"
	EvAuthFailed      = "auth.failed"
	EvLoginRested     = "login.rested" // a plan limit; nothing uses it until then
	EvAuthExpiring    = "auth.expiring"
	EvFallback        = "fallback.occurred" // a tier moved to another step of its chain, or back
	EvEngineMode      = "engine.mode"       // a local server was lent out, went to sleep, came back
	EvSettings        = "settings.changed"
	EvModelUsed       = "model.used"  // outside any task: embeddings, trying out a model
	EvModelTried      = "model.tried" // how one did on small cases with known answers
	EvSignedIn        = "person.signed_in"
	EvAccount         = "account.changed" // passkeys, invites, recovery: who can get in
	EvSpendStopped    = "spend.stopped"   // a daily budget is used up; once a day
	EvSpendNear       = "spend.near"      // a daily budget is nearly used up; once a day, before it stops
	EvScheduleSaved   = "schedule.saved"
	EvScheduleRemoved = "schedule.removed"
	EvScheduleRan     = "schedule.ran"
	EvWork            = "work.changed" // on the list that agents from outside share
	EvCredit          = "agent.credit" // what an agent has elsewhere, to use up each day
	EvHeartbeat       = "heartbeat.ran"
	EvTaskHeld        = "task.held" // nothing can run it now, and that will pass
	EvTaskUnheld      = "task.unheld"
	EvTaskClaimed     = "task.claimed"   // an external agent seat took it from its inbox
	EvTaskProgress    = "task.progress"  // the external agent said how it goes
	EvTaskReleased    = "task.released"  // claim lease ran out or was given back; it waits again
	EvTaskCompacted   = "task.compacted" // stands for all events of a task that ended long ago
	EvLogTidied       = "log.tidied"
	EvBackedUp        = "log.backed_up"
	EvJobApplied      = "job.applied"

	EvApprovalRequested = "approval.requested"
	EvApprovalDecided   = "approval.decided"
	EvTaskKilled        = "task.killed"
	EvBrowserTaken      = "browser.taken" // its person has the browser now, or gave it back
	EvBrowserGiven      = "browser.given"
	EvNoticeSent        = "notice.sent" // or given up on

	EvSystemStarted   = "system.started"
	EvSystemRecovered = "system.recovered"
	EvSystemStopped   = "system.stopped"
	EvSystemHalted    = "system.halted" // emergency stop; holds across restarts
	EvSystemResumed   = "system.resumed"
	EvSystemVersion   = "system.version" // the program that writes from here on; only when it changed
)

const (
	StateQueued  = "queued"
	StateRunning = "running"
	StateBlocked = "blocked"
	StateDone    = "done"
	StateFailed  = "failed"
	StateWaiting = "waiting-approval"
	StateKilled  = "killed"
)

// Risk classes. Every tool has one.
const (
	ClassRead          = "read"
	ClassWork          = "work"
	ClassExternalRead  = "external-read"
	ClassExternalWrite = "external-write"
	ClassDestructive   = "destructive"
	ClassSpend         = "spend"
	// ClassHost changes this machine's own Zmora: a signed update, a restart of its
	// service, going back to the program before. It can be undone and reaches nobody.
	ClassHost = "host"
)

// Tool is something a hand can do. Command is empty for the built-in ones.
type Tool struct {
	Name        string          `json:"name"`
	Class       string          `json:"class"`
	Description string          `json:"description,omitempty"`
	Input       json.RawMessage `json:"input,omitempty"` // JSON schema
	Command     []string        `json:"command,omitempty"`
	// From says where a hand's own tool comes from. The hand sets it, never a file.
	From string `json:"from,omitempty"`
}

// Limits that hold regardless of what a model does.
const (
	MaxRefusals    = 3
	MaxFailures    = 2 // at one tier; the next attempt goes up a tier
	MaxModelErrors = 3
	MaxRepeats     = 3 // the same call with the same result, in a row
	MaxSteps       = 100
	MaxDenials     = 3 // by a person, per task
	// MaxCutOff bounds re-asking after a crash: each cut-off call may be paid for.
	MaxCutOff = 5
)

const (
	ReasonMayHaveRun  = "may_have_run"
	ReasonRefusals    = "refusal_limit"
	ReasonFailures    = "two_failures"
	ReasonWorker      = "worker_blocked"
	ReasonPerson      = "needs_person" // an external agent asks its person; only the person can answer
	ReasonSteps       = "step_limit"
	ReasonOutgrown    = "outgrown" // a small tier used up what it may before a bigger one takes over
	ReasonBudget      = "budget_exceeded"
	ReasonModel       = "model_unavailable"
	ReasonFallback    = "fallback_needs_yes"
	ReasonCutOff      = "model_cut_off"
	ReasonHand        = "hand_unavailable"
	ReasonGate        = "gate_unverified"
	ReasonJudge       = "not_judged"
	ReasonParentEnded = "parent_ended"
	ReasonApproval    = "approval_timeout"
	ReasonDenied      = "denied"
	ReasonProvider    = "provider_refused" // a person decides; no other tier or provider is tried
)

// The tier constants are in tier.go, with the rename and its aliases.

const (
	Ephemeral = "ephemeral"
	Board     = "board"

	ReadOnly = "read-only"
)

// Budget is for the whole task, across attempts and tiers. Only the clock
// restarts, when a person answers a blocked task.
type Budget struct {
	MaxTokens      int     `json:"max_tokens,omitempty"` // generated tokens
	MaxWallSeconds int     `json:"max_wall_seconds,omitempty"`
	MaxCostUSD     float64 `json:"max_cost_usd,omitempty"` // at list price, including children
	// ExplicitCost: the caller set MaxCostUSD themselves (max_usd, or a
	// brief's max_cost_usd), rather than it being a default or a split of a
	// parent. An explicit cap is a promise: list-price cost counts against
	// it on subscription routes too, a call that could pass it is refused
	// before it is made, and the work falls through to a free route or
	// stops — it never escalates to a dearer tier because of the cap.
	// A default/split cap keeps the older guard (metered spend only), so
	// splitting a parent among helpers cannot starve them on list price.
	ExplicitCost bool `json:"explicit_cost,omitempty"`
}

// Spec is the delegation brief.
type Spec struct {
	ParentID     string   `json:"parent_id,omitempty"`
	Goal         string   `json:"goal"`
	Brief        string   `json:"brief"`
	Tier         string   `json:"tier"`
	Lifetime     string   `json:"lifetime"`
	Playbook     string   `json:"playbook,omitempty"`
	Scope        []string `json:"scope,omitempty"`
	Output       string   `json:"output,omitempty"`
	Verification string   `json:"verification,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	// CapsInherited: Capabilities were filled in by default (an owner's
	// chat, a full-access seat) so helpers may inherit them, not because
	// this task needs them. Routing must not read an inherited
	// external-write capability as "it may send something out" and force
	// the orchestrator tier; NeedsSend is the task actually needing to send.
	CapsInherited bool   `json:"caps_inherited,omitempty"`
	NeedsSend     bool   `json:"needs_send,omitempty"`
	Budget        Budget `json:"budget"`
	EscalateIf    string `json:"escalate_if,omitempty"`
	Report        string `json:"report,omitempty"`
	// Uncertain is the orchestrator saying a wrong guess costs more than the run.
	Uncertain bool `json:"uncertain,omitempty"`
	// Sensitive: this brief carries sensitive material (credentials,
	// financial/medical/personal identifiers), so it does not run on a
	// local/small model by shape alone: routing sends it to the worker
	// tier and the router skips free/local steps, visibly, unless an
	// owner override applies (SensitiveLocalOK). A brief may set it;
	// the classifier in sensitive.go also catches the shapes itself.
	Sensitive bool `json:"sensitive,omitempty"`
	// SensitiveLocalOK is an owner's explicit override: sensitive work
	// may run locally anyway. Honoured only on a top-level brief; the
	// daemon strips it from delegate briefs and plain agent seats, so
	// a model cannot wave its own reroute. It stands in the record
	// (this spec is the task.created event) and the route reason
	// names it when it applies.
	SensitiveLocalOK bool `json:"sensitive_local_ok,omitempty"`
	// ChangesNothing: neither it nor anything it hands out writes a file. Without
	// this, a task that is read-only itself can have helpers that write.
	ChangesNothing bool `json:"changes_nothing,omitempty"`
	// AnswerOnly: the whole input is in the brief and the whole result is
	// the summary. No tool is offered or run, the default judge does not
	// read it, and it never escalates by itself. AnswerFormat is the
	// summary's shape ("json" is checked by the harness; anything else
	// is said to the model and checked by whoever briefed it).
	AnswerOnly   bool   `json:"answer_only,omitempty"`
	AnswerFormat string `json:"answer_format,omitempty"`
	// OwnCopy: it works on a copy of the files that nobody else sees, and its changes
	// reach the workspace together, once its check has passed.
	OwnCopy bool `json:"own_copy,omitempty"`
	// Attempts asks for several workers on the same brief, each on its own copy. The
	// first whose check passes is kept. Race is what they share, and is set by the
	// harness.
	Attempts int    `json:"attempts,omitempty"`
	Race     string `json:"race,omitempty"`
	Try      int    `json:"try,omitempty"` // which of them this is, from 1
	// Notes are what it may read of its person's notes, NotesWrite what it may
	// change. Folders the person keeps private stay out whatever these say.
	Notes      []string `json:"notes,omitempty"`
	NotesWrite []string `json:"notes_write,omitempty"`
	// Dropped is what admission took out of the brief because the seat it
	// runs under was not given it (notes, a capability, file changes):
	// the task goes on without it instead of being refused whole, and
	// this stands in the record so the person and the parent can see
	// what was dropped and why. Set by the harness, never by a brief.
	Dropped []string `json:"dropped,omitempty"`
	// Skills are asked for as name or name@version. The other two are filled in
	// by the harness when it admits the brief, never by whoever wrote it.
	Skills    []string   `json:"skills,omitempty"`
	SkillPins []SkillPin `json:"skill_pins,omitempty"`
	// AutoSkills are the pins the harness attached itself at admission
	// because the goal matched the catalogue, each "name@version: score N
	// (threshold T), matched words". Set by the harness, never by a brief,
	// so the timeline and the tally can tell a chosen skill from an
	// attached one, and the score beside the task's outcome is the
	// evidence any threshold change has to rest on.
	AutoSkills []string `json:"auto_skills,omitempty"`
	// AutoNearMiss is the best catalogue match that scored one under the
	// auto-attach threshold and was not attached, in the same words. It
	// exists only as tuning evidence: without it, lowering the threshold
	// could never be judged, because near misses left no trace.
	AutoNearMiss []string `json:"auto_near_miss,omitempty"`
	// DraftOnly: the harness made this task to draft a skill from trouble
	// findings for its person to review. It is never trusted and its
	// skill_write stays a proposal, however trusted its person is.
	DraftOnly bool   `json:"draft_only,omitempty"`
	Folder    string `json:"folder,omitempty"` // the part of the workspace that is its whole world; "" for all
	// Project is the id of the space of its person that it works in, "" for none.
	// ProjectSays is what that person says about it, kept as it was when this was made.
	Project        string   `json:"project,omitempty"`
	ProjectSays    string   `json:"project_says,omitempty"`
	EvidenceFields []string `json:"evidence_fields,omitempty"`
	Job            *Job     `json:"job,omitempty"` // the harness's own work; see Job
	// Remembered is what memory had about this when the task was made. It is kept so
	// that the log shows what the model was told.
	Remembered string `json:"remembered,omitempty"`
	// Noted is what of its notes fitted it well, kept the same way. A memory picker
	// does not replace it.
	Noted string `json:"noted,omitempty"`
	// Untitled: the person gave no title, and Goal is only how the brief starts.
	Untitled bool `json:"untitled,omitempty"`
	// ByKey names the key a program started it with. Set by the harness; a brief
	// that says it is refused as an unknown field.
	ByKey string `json:"by_key,omitempty"`
	// Work is the piece of shared work that an agent started this for. Set by the harness.
	Work string `json:"work,omitempty"`
	// Agent is set when an agent with an account of its own started this, or what this
	// is a part of. Set by the harness too.
	Agent *ByAgent `json:"agent,omitempty"`
	// Failed is the tier where this same brief already ended without success for the
	// same request, so this one starts above it. Set by the harness too.
	Failed string `json:"failed,omitempty"`
	// Given are the web addresses in the brief that its parent did not make up. Set by
	// the harness too.
	Given []string `json:"given,omitempty"`
	// Follows is the task a person asked more about. Set by the harness too.
	Follows string `json:"follows,omitempty"`
	// Chat: a person said this in a conversation, and the summary is the answer they
	// read. Set by the harness too.
	Chat bool `json:"chat,omitempty"`
	// Hand is where its commands run. A brief may name a hand; the harness puts
	// that hand's id here when it admits it, or its parent's. "" is the first.
	Hand string `json:"hand,omitempty"`
	// Attached are the files its person gave with it, or with what it follows, the
	// oldest first. Set by the harness too.
	Attached []Attached `json:"attached,omitempty"`
	// Sandboxed is an explicit opt-in to the jail: no host network, no real
	// filesystem, writes only in scope. A brief may ask for it (for untrusted
	// code); a child of a sandboxed task is sandboxed too and cannot opt out.
	// Tasks that are not trusted (below) run sandboxed whether this is set or not.
	Sandboxed bool `json:"sandboxed,omitempty"`
	// Trusted is set by the harness, never by a brief: this task runs on the host
	// as the service user, with the network and the real filesystem. Ordinary
	// shell runs card-free; a broad or destructive shell shape, spending,
	// deleting and sending out through a dedicated tool, other people's things
	// and a root command ask first (docs/SHELL-CARDS.md). It is given to an
	// owner's own tasks (and their helpers and
	// schedules) and to tasks an owner's full-access agent seat starts, unless
	// Sandboxed was asked for. Everybody else's work stays in the jail.
	Trusted bool `json:"trusted,omitempty"`
	// LockedProvider and LockedModel pin this task (and its helpers) to one
	// provider and model, because its person locked the chat to them with
	// /models. Set by the harness, never by a brief. While set, no call
	// falls through or escalates to another provider or model: a failure or
	// a budget block stops and says so, with /model auto as the way out.
	// The embedding role is exempt: it needs a model that turns text into
	// numbers, which a locked text model is not.
	LockedProvider string `json:"locked_provider,omitempty"`
	LockedModel    string `json:"locked_model,omitempty"`
	// LocalOnly: its person set /local on the chat, so only free (local)
	// steps may run, whatever tier the work is on. Set by the harness.
	LocalOnly bool `json:"local_only,omitempty"`
	// SwarmHelpers is how many helpers its person asked for with /swarm.
	// Set by the harness; the orchestrator is told the number.
	SwarmHelpers int `json:"swarm_helpers,omitempty"`
	// Lead: this orchestrator task only delegates and checks; it holds no
	// work tools and writes nothing itself. Set by the harness, never by
	// a brief. A pointer, so a spec stored before the tier rename (no
	// lead field, tier "orchestrator" meaning lead) can be told from a
	// new one; see MigrateSpec. Normalize always sets it.
	Lead *bool `json:"lead,omitempty"`
	// ToAgent names a configured agent seat this brief is delegated to
	// (delegate briefs and @mentions): it runs under that seat's rights,
	// folder and budget, and the timeline says so. A brief may name it;
	// the harness resolves it at admission and refuses an unknown seat.
	ToAgent string `json:"agent_name,omitempty"`
	// External: this task is for an agent that lives outside Zmora (an
	// external seat). No model here runs it: it waits in that seat's
	// inbox until the agent claims it with its key, reports progress,
	// and completes or fails it. Set by the harness from the seat's
	// mode at admission, never by a brief.
	External bool `json:"external,omitempty"`
}

// Locked says whether this spec is pinned to one provider and model.
func (sp Spec) Locked() bool { return sp.LockedProvider != "" && sp.LockedModel != "" }

// GivenDir is where a command finds the files that were attached.
const GivenDir = "/given"

// Attached is a file a person gave. Its bytes are kept by their hash, never in the log.
type Attached struct {
	Name  string `json:"name"` // in GivenDir; the harness made it safe
	Sum   string `json:"sum"`
	Size  int64  `json:"size"`
	Text  int64  `json:"text,omitempty"`  // bytes of text in it, 0 if none could be read
	Plain bool   `json:"plain,omitempty"` // it is text itself; otherwise its text is in Name.txt
	Note  string `json:"note,omitempty"`  // why there is no text, or not all
	Of    string `json:"of"`              // whose store it is in
}

// Outside: it reads what somebody else may have written, so nothing of it becomes what
// is known here.
func (sp Spec) Outside() bool { return len(sp.Attached) > 0 }

// SkillPin is exactly which text a task was given, and what it costs in context.
type SkillPin struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Hash    string `json:"hash"`
	Bytes   int    `json:"bytes"`
	Tokens  int    `json:"tokens"` // estimated
}

// Given is text the harness adds to a task's prompt. It is looked up for each
// call and never part of the task's state.
type Given struct {
	Skills    string // the text of its skills
	Catalogue string // skills it may name in briefs
	Persona   string // how the person wants to be worked for
	Zone      string // the person's time zone; "" is the machine's
	History   int    // bytes of earlier steps that fit; 0 is the usual
}

const (
	ActTool     = "tool"
	ActComplete = "complete"
	ActBlocked  = "blocked"
	ActInvalid  = "invalid" // the model's reply could not be parsed
	// ActRefused: the provider declined to answer, and Reason is what it said. Only
	// the harness sets it, from the provider's own signal; asking again would get
	// the same answer.
	ActRefused = "refused"
	// ActBudget: the harness/provider stopped the call at the task's cost
	// budget (Claude Code's error_max_budget_usd). Harness-made, never a
	// model's answer. It must not read as a refused/invalid reply: that
	// counted toward refusal_limit and escalated worker to deep, spending
	// more because of the cap (measured Dec 29, 88x a $0.001 cap).
	ActBudget = "budget"
)

// ToolAsk is one more tool call in the same step as an Action's first.
type ToolAsk struct {
	Tool  string          `json:"tool"`
	Input json.RawMessage `json:"input"`
}

// MaxBatch is the most tool calls one step may ask for. More than that is a
// reply that has stopped deciding; the model is told to split it.
const MaxBatch = 8

// Action is what a model asks for in one step: one thing, or — for tool —
// several independent calls at once. Tool and Input are the first call; Also
// holds the rest, in the order they were asked for. Calls that only read run
// together; anything that changes, sends, spends or deletes is a barrier and
// runs alone, in order (see ParallelSafe). delegate, complete and blocked
// are never part of a batch.
type Action struct {
	Kind      string          `json:"kind"`
	Tool      string          `json:"tool,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	Also      []ToolAsk       `json:"also,omitempty"`
	Summary   string          `json:"summary,omitempty"`
	Evidence  json.RawMessage `json:"evidence,omitempty"`
	Artifacts []string        `json:"artifacts,omitempty"`
	Reason    string          `json:"reason,omitempty"`
	Choices   Choices         `json:"choices,omitempty"` // with blocked
}

type Usage struct {
	TokensIn  int     `json:"tokens_in"`
	TokensOut int     `json:"tokens_out"`
	CostUSD   float64 `json:"cost_usd"`
	LatencyMS int64   `json:"latency_ms"`
	// Part of TokensIn, where the provider says so.
	CacheRead  int `json:"cache_read,omitempty"`
	CacheWrite int `json:"cache_write,omitempty"`
	// Estimated: the provider reported no usage (a hard failure with no
	// result), so these numbers are not measured — TokensIn is counted
	// from what was sent and a metered CostUSD is the amount set aside
	// for the call. Zero without this would read as "used nothing". An
	// aggregate (a task, a day, a total) is estimated when any part is.
	Estimated bool `json:"estimated,omitempty"`
}

type ModelRequested struct {
	Step    int    `json:"step"`
	Attempt int    `json:"attempt"`
	Tier    string `json:"tier"`
	Model   string `json:"model"`
	// Duplicate marks a re-request after an interruption: we may pay twice.
	Duplicate bool `json:"duplicate,omitempty"`
	Plan
}

// Plan is what a model call will really use, recorded before it is made.
type Plan struct {
	Provider    string   `json:"provider,omitempty"`
	Billing     string   `json:"billing,omitempty"` // free | subscription | metered
	MaxTokens   int      `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	// Metered calls only: dollars per million tokens, and the most this call can
	// cost. Until the real cost is known, that counts as spent.
	PriceIn     float64 `json:"price_in,omitempty"`
	PriceOut    float64 `json:"price_out,omitempty"`
	ReservedUSD float64 `json:"reserved_usd,omitempty"`
	// The provider that should have done it, and why it did not.
	FallbackFrom string `json:"fallback_from,omitempty"`
	FallbackWhy  string `json:"fallback_why,omitempty"`
}

type Dispatched struct {
	Tier   string `json:"tier"`
	Reason string `json:"reason"`
	// Tools beyond the built-in ones, as they were then. Ask lists classes that
	// need a yes in addition to those that always do.
	Tools []Tool   `json:"tools,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Judge bool     `json:"judge,omitempty"` // a model looks the result over
	// Small is how much a small tier may use. None if nothing bigger could take over.
	Small *HandOver `json:"small,omitempty"`
	// NoDeep: no model is set up for the deep tier, so work that fails on the worker
	// tier waits for its person with the reason it failed, not for a model.
	NoDeep bool `json:"no_deep,omitempty"`
}

// HandOver is what one attempt on a small tier may use before the work goes to the
// worker tier. Zero means the default.
type HandOver struct {
	Steps  int `json:"steps,omitempty"`
	Tokens int `json:"tokens,omitempty"` // written, with thinking
}

type Escalated struct {
	From   string `json:"from"`
	To     string `json:"to"`
	Reason string `json:"reason"`
}

// ByAgent is what holds for all work an agent from outside started, however far down.
type ByAgent struct {
	ID     string `json:"id"`               // of its key; the name can be given to another one later
	Name   string `json:"name,omitempty"`   // the seat's name when the task was made, for the timeline
	From   string `json:"from,omitempty"`   // who handed it this work: a person, or a task id
	Folder string `json:"folder,omitempty"` // inside its person's: all it can see and change
	Memory bool   `json:"memory,omitempty"` // whether it is told what is remembered, and adds to it
	Full   bool   `json:"full,omitempty"`   // an owner gave this seat full access when the task was made
	// External: the seat is an agent that lives elsewhere. Work handed
	// to it waits in its inbox for it to claim, instead of running on
	// a model here under its rights.
	External bool `json:"external,omitempty"`
}

// Claim is an external agent's lease on a task it took from its inbox.
// Until is when the lease runs out; progress and heartbeat renew it.
type Claim struct {
	By    string `json:"by"`             // seat id
	Name  string `json:"name,omitempty"` // seat name when claimed
	Until string `json:"until"`          // lease end, RFC 3339
}

// Progress is one word from the external agent working a claimed task.
type Progress struct {
	By   string `json:"by"` // seat id
	Name string `json:"name,omitempty"`
	Note string `json:"note"`
	At   string `json:"at,omitempty"` // filled from the event time on fold
}

// Released says a claim ended without the task ending: the lease ran
// out, or the agent gave it back. The task waits in the inbox again.
type Released struct {
	By   string `json:"by,omitempty"` // seat id, or "harness" for a lease that ran out
	Name string `json:"name,omitempty"`
	Why  string `json:"why"`
}

// Private: this was started by an agent that is not trusted with its person's memory.
func (sp Spec) Private() bool { return sp.Agent != nil && !sp.Agent.Memory }

// Child is one brief of a delegation: a task id, or why it was refused.
type Child struct {
	ID    string `json:"id,omitempty"`
	Goal  string `json:"goal"`
	Board bool   `json:"board,omitempty"`
	// Queued: admitted, but beyond the execution concurrency, so it starts
	// when a slot frees instead of being refused. Note says so in words.
	Queued  bool     `json:"queued,omitempty"`
	Note    string   `json:"note,omitempty"`
	Refused []string `json:"refused,omitempty"`
}

type Delegated struct {
	Step     int     `json:"step"`
	Children []Child `json:"children"`
}

// ChildResult is all a parent sees of a child: never its transcript.
type ChildResult struct {
	ID    string `json:"id,omitempty"`
	Goal  string `json:"goal"`
	State string `json:"state"`
	Tier  string `json:"tier,omitempty"`
	// Provider and Model that actually served the child (its last model
	// reply), so the parent can see e.g. the local model did the work
	// and weigh the result accordingly. Empty if no model ever replied.
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model,omitempty"`
	// ModelDisplay is Model as people read it (a display_name from the
	// chain step, or a known-model label such as "qwen4-caldera
	// (heretic)"); Model stays the routing id.
	ModelDisplay string          `json:"model_display,omitempty"`
	Reason       string          `json:"reason,omitempty"`
	Summary      string          `json:"summary,omitempty"`
	Evidence     json.RawMessage `json:"evidence,omitempty"`
	Artifacts    []string        `json:"artifacts,omitempty"`
	CostUSD      float64         `json:"cost_usd"`              // list price, for reporting
	MeteredUSD   float64         `json:"metered_usd,omitempty"` // money actually spent; the budget counts this
	// UsageEstimated: some of this child's usage was estimated, not measured.
	UsageEstimated bool     `json:"usage_estimated,omitempty"`
	Refused        []string `json:"refused,omitempty"`    // what it tried and was not allowed to do
	CheckedBy      string   `json:"checked_by,omitempty"` // see CheckedBy
	// Judge is the judge's verdict on this result when one was asked:
	// pass, fail, or could-not-check, with its reasons and the model
	// that judged. A fail is flagged here, never silently accepted:
	// the child is sent back, and if it still ends, the parent sees why.
	Judge      string `json:"judge,omitempty"`
	JudgeWhy   string `json:"judge_why,omitempty"`
	JudgeModel string `json:"judge_model,omitempty"`
	// Unconfirmed says what the harness's own record does not back up.
	Unconfirmed string `json:"unconfirmed,omitempty"`
}

// Serving is the provider and model of the task's last model reply:
// who actually did the work, fallbacks included.
func (t Task) Serving() (provider, model string) {
	for i := len(t.Steps) - 1; i >= 0; i-- {
		if r := t.Steps[i].Response; r != nil && r.Model != "" {
			return t.Steps[i].Provider, r.Model
		}
	}
	return "", ""
}

type Returned struct {
	Step    int           `json:"step"`
	Results []ChildResult `json:"results"`
}

type AttemptFailed struct {
	Step   int    `json:"step"`
	Detail string `json:"detail"`
}

type ModelResponded struct {
	Step    int    `json:"step"`
	Attempt int    `json:"attempt"`
	Model   string `json:"model"`
	Action  Action `json:"action"`
	Usage   Usage  `json:"usage"`
}

type ModelFailed struct {
	Step    int    `json:"step"`
	Attempt int    `json:"attempt"`
	Error   string `json:"error"`
	Usage   Usage  `json:"usage"`
	// ProviderGone: the provider was the problem, so this is no strike against the
	// step. It ends because each one takes a login out of the pool.
	ProviderGone bool `json:"provider_gone,omitempty"`
}

type ToolRequested struct {
	Step    int             `json:"step"`
	Index   int             `json:"index,omitempty"` // which call of the step; 0 is the first (and the verification)
	Attempt int             `json:"attempt"`
	CallID  string          `json:"call_id"`
	Tool    string          `json:"tool"`
	Input   json.RawMessage `json:"input"`
	Verify  bool            `json:"verify,omitempty"` // the harness checking a completion
	Class   string          `json:"class,omitempty"`
	Command []string        `json:"command,omitempty"` // of a hand's own tool
}

// Approval is exactly what a person is shown and says yes or no to. Hash covers
// tool, class, command, input and files; nothing with another hash can start.
type Approval struct {
	CallID  string          `json:"call_id"`
	Tool    string          `json:"tool"`
	Class   string          `json:"class"`
	Command []string        `json:"command,omitempty"`
	Input   json.RawMessage `json:"input"`
	Hash    string          `json:"hash"`
	// Why is the plain reason this call got a card, when the harness
	// classified it (a broad shell shape, ShellCardReason). Shown on the
	// card and the timeline; empty for a card its class alone asked for.
	// Not in the hash: it is derived from the input the hash covers.
	Why         string `json:"why,omitempty"`
	RequestedAt string `json:"requested_at"`
	ExpiresAt   string `json:"expires_at"`

	// Files are those in the workspace that a command with network access names.
	Files []File `json:"files,omitempty"`

	Decision string `json:"decision,omitempty"` // approve | deny; empty while pending
	By       string `json:"by,omitempty"`
	Edited   bool   `json:"edited,omitempty"`
	Grant    string `json:"grant,omitempty"` // the always-allow that said yes; "" when a person did
	Mode     string `json:"mode,omitempty"`  // or the approve-all or YOLO that did
}

// File is what was in a file when a person was asked.
type File struct {
	Path string `json:"path"` // relative to where the command runs
	Sum  string `json:"sum"`  // SHA-256, in hex
	Size int64  `json:"size,omitempty"`
	Text string `json:"text,omitempty"` // how it begins
}

const (
	Approve = "approve"
	Deny    = "deny"
)

type Decided struct {
	CallID   string `json:"call_id"`
	Decision string `json:"decision"`
	By       string `json:"by"`
	Reason   string `json:"reason,omitempty"`
	Shown    string `json:"shown"` // hash of what the person was looking at
	// Input replaces the original when the person edited it; Hash covers what may run.
	Input    json.RawMessage `json:"input,omitempty"`
	Hash     string          `json:"hash"`
	WaitedMS int64           `json:"waited_ms"`
	// Grant is set when no person was asked: an always-allow of By's said yes.
	Grant string `json:"grant,omitempty"`
	// Mode is set when no person was asked: By's approve-all or YOLO said yes.
	Mode string `json:"mode,omitempty"`
}

// Outran is why the harness ends the other attempts at a brief. Nothing went wrong.
const Outran = "another attempt at the same brief passed first"

type Killed struct {
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
}

type Halted struct {
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
	At     string `json:"at,omitempty"`
}

// Notice is derived from an event, never stored; see NoticeFor.
// ModelTried is how a model did on the cases for one kind of work. Accepted: a
// person uses it for that although it did badly.
type ModelTried struct {
	Tier     string   `json:"tier"`
	Provider string   `json:"provider"`
	Model    string   `json:"model"`
	Effort   string   `json:"effort,omitempty"`
	Right    int      `json:"right"`
	Of       int      `json:"of"`
	Untrue   int      `json:"untrue,omitempty"` // answers that are made up, not just missing
	Fit      bool     `json:"fit"`
	Passed   int      `json:"passed,omitempty"` // rounds in a row
	Rounds   int      `json:"rounds,omitempty"` // how many in a row it takes, if more than one
	Wrong    []string `json:"wrong,omitempty"`
	Error    string   `json:"error,omitempty"` // it could not be asked, which says nothing about the model
	TookMS   int64    `json:"took_ms,omitempty"`
	CostUSD  float64  `json:"cost_usd,omitempty"`
	Tokens   int      `json:"tokens,omitempty"`
	Accepted string   `json:"accepted,omitempty"` // by whom
	At       string   `json:"-"`
}

// ModelUsed accounts for a call that belongs to no task. It is written after the call,
// so a crash in between leaves one such call out of the day's sum.
type ModelUsed struct {
	Tier  string `json:"tier"`
	Model string `json:"model"`
	Plan
	Usage Usage  `json:"usage"`
	For   string `json:"for"`
	Error string `json:"error,omitempty"`
}

// Fallback says which step of its chain a tier uses from now on. To equals From
// when it is back on the first.
type Fallback struct {
	Tier    string `json:"tier"`
	From    string `json:"from"`
	To      string `json:"to"`
	Model   string `json:"model"`
	Billing string `json:"billing"`
	Why     string `json:"why,omitempty"`
	// Metered only: the most the first call can cost, and today's budget.
	CallUSD  float64 `json:"call_usd,omitempty"`
	SpentUSD float64 `json:"spent_usd,omitempty"`
	CapUSD   float64 `json:"cap_usd,omitempty"`
}

type Held struct {
	Why string `json:"why"`
}

type Unheld struct {
	WaitedMS int64 `json:"waited_ms"`
}

// AuthExpiring is sent once at each warning stage before an expiry date
// (a week, three days, a day, and once it has ended), and once for a
// sign-in that does not say when it ends. Stage is empty in records
// written before the ladder; those count as the three-day warning they
// were. Shared: the sign-in folder is not one Zmora made for this
// provider alone, so another program may be using the same sign-in and
// either copy can be invalidated when the sign-in is renewed.
type AuthExpiring struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Expires  string `json:"expires"`
	Fix      string `json:"fix"`
	Unknown  bool   `json:"unknown,omitempty"` // it does not say when it ends
	Stage    string `json:"stage,omitempty"`   // week, days, day, ended, unknown
	Shared   bool   `json:"shared,omitempty"`
}

type Notice struct {
	Profile string `json:"profile,omitempty"`
	Kind    string `json:"kind"`
	Text    string `json:"text"`
	TaskID  string `json:"task_id,omitempty"`
}

// AccountChanged is a line of the record of who can get in, and since when.
type AccountChanged struct {
	What   string `json:"what"`
	By     string `json:"by,omitempty"`
	Person string `json:"person,omitempty"` // whose account; none for an invite
	Device string `json:"device,omitempty"`
	From   string `json:"from,omitempty"`
	Alert  bool   `json:"alert,omitempty"` // the person is told, in case it was not them
}

type NoticeSent struct {
	Notice int64  `json:"notice"` // seq of the event it is about
	Error  string `json:"error,omitempty"`
	// Way is one place that has it, while another is still tried. Without it,
	// the notice is done with.
	Way string `json:"way,omitempty"`
}

// ToolStarted is persisted before the hand is asked to do anything. Ledger
// identifies the hand's durable call ledger: if that same ledger later says it
// has never seen the call, the call never ran.
type ToolStarted struct {
	CallID string `json:"call_id"`
	Hand   string `json:"hand"`
	Ledger string `json:"ledger"`
}

type ToolFinished struct {
	CallID string `json:"call_id"`
	// WaitedMS is how long it waited for a person to act on a card; it does not count
	// as working time.
	WaitedMS int64 `json:"waited_ms,omitempty"`
	// Tools are added to the task's own: the tools of an account a person connected on
	// a card. Only Zmora sets them.
	Tools      []Tool `json:"tools,omitempty"`
	State      string `json:"state"` // done | failed | stopped | interrupted | denied
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	OutputSize int64  `json:"output_size"`
	Artifact   string `json:"artifact,omitempty"` // full text when Output is truncated
	// Refused lists changes outside the task's scope, which the hand threw away.
	Refused []string `json:"refused,omitempty"`
	// Notes are plain facts about how the call ran (e.g. masking degraded).
	Notes []string `json:"notes,omitempty"`
	// Kept are files it would have deleted though the task does not name them.
	Kept []string `json:"kept,omitempty"`
}

const (
	Interrupted = "interrupted" // by the emergency stop or a kill
	DeniedState = "denied"
)

type ToolLost struct {
	CallID string `json:"call_id"`
	Reason string `json:"reason"`
}

type GateChecked struct {
	Step    int      `json:"step"`
	Missing []string `json:"missing,omitempty"`
	Read    string   `json:"read,omitempty"` // the start of the files, for the judge
}

type GateRefused struct {
	Step    int      `json:"step"`
	Reasons []string `json:"reasons"`
}

const (
	ResolveRerun = "rerun" // it did not run, or running again is safe
	ResolveRan   = "ran"   // it ran; continue with the note as its output
	ResolveFail  = "fail"
	ResolveRetry = "retry" // carry on; the note is passed to the model
	ResolveRaise = "raise" // start again one tier up
	// ResolveAccept: a person read the result and it is good, though no judge could.
	ResolveAccept = "accept"
	ResolveAllow  = "allow" // this task may use the next provider of its chain
)

type Adjusted struct {
	Priority *int   `json:"priority,omitempty"`
	Tier     string `json:"tier,omitempty"`
	By       string `json:"by"`
}

const (
	MarkRight = "right"
	MarkWrong = "wrong"
)

// Marked is what a person says about an answer. The last one counts.
type Marked struct {
	Mark  string `json:"mark"`            // "" takes it back
	Model string `json:"model,omitempty"` // that gave the answer; the harness fills it in
	By    string `json:"by"`
}

type Resolved struct {
	Decision string `json:"decision"`
	By       string `json:"by"`
	Note     string `json:"note,omitempty"`
	// Agent is the agent from outside that answered for By.
	Agent string `json:"agent,omitempty"`
	// Attached are the files the task has from now on, if some came with the answer.
	Attached []Attached `json:"attached,omitempty"`
}

type Blocked struct {
	Reason string `json:"reason"`
	Detail string `json:"detail,omitempty"`
	// Partial is what had been done by then.
	Partial []string `json:"partial,omitempty"`
	Choices Choices  `json:"choices,omitempty"`
}

type Completed struct {
	Summary   string          `json:"summary"`
	Evidence  json.RawMessage `json:"evidence"`
	Artifacts []string        `json:"artifacts,omitempty"`
}

type Failed struct {
	Reason string `json:"reason"`
}

// Call is one tool call and what is known about it.
type Call struct {
	ToolRequested
	State  string // requested | started | finished | lost
	Hand   string
	Ledger string
	Result *ToolFinished

	Approval *Approval
}

const (
	CallRequested = "requested"
	CallStarted   = "started"
	CallFinished  = "finished"
	CallLost      = "lost"
)

// Step is one model turn and its consequence.
type Step struct {
	N           int
	Attempts    int  // model requests issued
	Open        bool // a request is outstanding
	Errors      int
	CutOff      int // requests a restart interrupted
	Response    *ModelResponded
	Provider    string  // of the latest request, retained so a parent can be told who served a helper
	Billing     string  // of the latest request; metered spend is folded from it
	Call        *Call   // the first call of the step (or the verification)
	Also        []*Call // the step's other calls, in ask order; nil until requested
	GateChecked *GateChecked
	Refused     []string
	Failed      string // verification output
	Children    []Child
	Returned    []ChildResult
	// Stale: this step's summary was written before the task blocked and was
	// retried, so it may describe a world that has moved on (an update, a
	// route, a cost). The work it reports may stand; the words may not. The
	// gate and the verification still run on it, then the model writes the
	// final answer again from what is true now.
	Stale bool
}

// Task is the fold of a task's events.
type Task struct {
	Given Given `json:"-"`

	// Set by a person: higher goes first among this person's own tasks, and Raise
	// is a tier above the one it would get.
	Priority int    `json:"priority,omitempty"`
	Raise    string `json:"raise,omitempty"`

	ID        string
	Profile   string
	Spec      Spec
	State     string
	Reason    string
	Detail    string
	Partial   []string
	Choices   Choices `json:",omitempty"` // ready answers to the question in Detail
	Steps     []Step
	Usage     Usage
	ChildCost float64
	// ChildEstimated: some returned child's usage was estimated, so
	// ChildCost (and any total with it) is not exact.
	ChildEstimated bool
	// MeteredUSD is this task's own metered spend, ChildMeteredUSD its
	// returned children's. The dollar budget is spent against these, not
	// against list-price totals: free and subscription work never blocks.
	MeteredUSD      float64
	ChildMeteredUSD float64
	// StaleRetries counts retries out of a transient block (model or hand
	// unavailable, cut off), bounding the auto-retry policy in stale.go.
	StaleRetries int

	Tier       string // where it runs now; Spec.Tier is what was asked for
	TierReason string
	StartedAt  string

	// An attempt is a fresh conversation. Moving up a tier starts a new one.
	AttemptStart int      // index in Steps
	Prior        []string // why earlier attempts ended
	Refusals     int      // in this attempt
	Failures     int      // in this attempt
	Escalations  int

	Tools    []Tool
	Joined   []string // tools of an account its person connected on a card for this task: they may use it here
	Ask      []string
	Judged   bool
	Small    *HandOver        `json:",omitempty"`
	NoDeep   bool             `json:",omitempty"`
	Accepted bool             `json:",omitempty"` // by a person, in place of the judge
	Asides   map[string]Aside `json:",omitempty"`
	Denials  int
	Refused  []string // what the harness or hand did not let it do
	WaitedMS int64    // for approvals or a provider; does not count as working time

	Held       string // why nothing can run it just now
	HeldSince  string
	FallbackOK bool   // a person let it use the next provider of its chain
	StoodIn    string `json:",omitempty"` // why a provider further down its chain did some of it

	// Claim is the external agent's lease, while it holds one.
	// ProgressNotes are its words along the way, newest last, capped.
	Claim         *Claim     `json:",omitempty"`
	ProgressNotes []Progress `json:",omitempty"`

	Result    *Completed
	Marked    *Marked `json:",omitempty"` // whether its person found the answer right
	CreatedAt string
	UpdatedAt string

	// Set once the details were moved to an archive.
	Archive   *Archive `json:",omitempty"`
	PastSteps int      `json:",omitempty"`
	PastDoubt string   `json:",omitempty"` // what Unconfirmed said
}

// BackedUp reports one backup.
type BackedUp struct {
	File  string `json:"file,omitempty"`
	Bytes int64  `json:"bytes,omitempty"`
	Error string `json:"error,omitempty"`
}

// Build is one version of the program.
type Build struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
	Go      string `json:"go,omitempty"`
}

// Tidied reports one round of moving old details out of the log.
type Tidied struct {
	Tasks   int    `json:"tasks"`
	Events  int    `json:"events"`            // that left the log
	Small   int    `json:"small,omitempty"`   // of those, routine records of no task
	Before  int64  `json:"before"`            // bytes, log
	After   int64  `json:"after"`             // bytes, log
	File    string `json:"file,omitempty"`    // archive written
	Outputs int    `json:"outputs,omitempty"` // full command outputs moved along
	Error   string `json:"error,omitempty"`   // why it did not work
}

func (t Task) Terminal() bool {
	return t.State == StateDone || t.State == StateFailed || t.State == StateKilled
}
