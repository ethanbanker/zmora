package daemon

import (
	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/model"
	"zmora/internal/store"
)

// What the web pages show. Handlers fill these in for one signed-in person;
// templates only read them. Whatever is not that person's never gets in here, so
// a template cannot leak it.

// Viewer is who is looking. Only an owner sees every profile.
type Viewer struct {
	Name    string
	Profile string
	Owner   bool
}

// Shell is on every page.
type Shell struct {
	App       string // working name, from config
	Title     string
	Viewer    Viewer
	Profiles  []string // the ones this person may look at
	Showing   string   // profile filter, "" for all of them
	Seq       string   // changes whenever anything happened; the same words /seq answers
	Halted    *core.Halted
	Error     string
	Needs     int // decisions waiting for this person
	NeedsWork int // agents from outside waiting for them, on the list these share
	Local     LocalEngine
	SetUp     bool         // false until this person has a provider that can do work
	Mode      core.ModeSet // approve all or YOLO, when on for this person
	YoloEnded string       // when YOLO ran out, if it did and ask is back: never a silent expiry
}

// LocalEngine is the machine that runs a local model, if there is one.
type LocalEngine struct {
	Mode   string // none, ready, busy, asleep, down, unknown
	Name   string // what its owner called the provider
	Label  string // the machine's own word for being busy, like "gaming"; may be empty
	Model  string
	Detail string // one plain sentence, may be empty
	Since  string // RFC 3339
}

// SlotUse is per provider: that is where the limit on calls at once really is.
type SlotUse struct {
	Provider      string
	Local         bool
	Model         string
	Used, Total   int
	Queued        int
	WaitingReason string // why queued work is not starting, if it is not just full
	Waiting       []slotWaiting
	Note          string // helpers-rule vs provider-slots mismatch, in plain words
}

type Paid struct {
	Profile   string
	SpentUSD  float64
	Estimated bool // some of SpentUSD was estimated, not measured
	CapUSD    float64
	Routes    []string // configured paid providers; none means it cannot be spent
	Blocked   bool
	Near      bool // at least four fifths of the cap is used today
}

type FallbackItem struct {
	TS, TaskID, Goal string
	From, To, Cause  string
	Paid             bool
}

type ScheduleItem struct {
	ID, Profile, Name, Cron string
	Zone                    string
	Goal                    string
	Enabled                 bool
	Kind                    string // task, heartbeat
	Once                    bool   // a reminder that comes a single time
	Next, Last              string // RFC 3339
	LastTask, LastOutcome   string
}

type SkillItem struct {
	Name, Kind, Version, Hash string // kind is skill or playbook
	Description, Author       string
	Authoring                 string // plain provenance: written by model on provider (free/local or paid); "" if grandfathered
	Source                    string // upstream and licence, if any
	Tier                      string
	Needs                     []string // capabilities
	Status                    string   // active, draft, retired
	Runs, Passed              int      // real tasks that used this version
	Problem                   string   // why it cannot be used, if it cannot
}

type MemoryItem struct {
	ID, Profile, Kind string // kind is episode, fact or chunk
	Text              string
	TaskID, Evidence  string // where it comes from
	TS                string
	Confidence        float64
	Conflicts         []string // ids it contradicts
	Open              []string // for each of those, the id of the open conflict
	// Set on the Forgotten list: who took it out and why, or the records it
	// was suppressed with (restoring those brings it back).
	RetractedBy, RetractedReason string
	RetractedVia                 []string
}

type ProposalItem struct {
	ID, Hash         string // the hash is of everything shown, and comes back with the answer
	Skill, From, To  string
	Why, Diff        string
	Authoring        string // plain provenance of the draft's author; "" if grandfathered
	OldPass, NewPass string // like 17/20
	Gate             string // the kill criterion stated before the run
	Status           string // draft, evaluated, approved, rejected, rolled back
	TS               string
}

type CostDay struct {
	Day                      string
	LocalCalls, CloudCalls   int
	LocalTokens, CloudTokens int
	ListUSD, PaidUSD         float64
	EstimatedCalls           int // calls whose usage was estimated, not measured
	PaidEstimatedCalls       int // of those, the metered ones inside PaidUSD
}

// Row is a task on the board.
type Row struct {
	T        core.Task
	Depth    int
	Cost     float64
	Children int
	Reason   string // why it is not moving, if it is not
	TokIn    int    // read and written so far, by this task alone
	TokOut   int
	Below    Below
}

// Below counts every task under one, at any depth.
type Below struct{ Working, Queued, Waiting, Done, Failed int }

// ChatPage is the front page, and a conversation once there is one.
type ChatPage struct {
	Shell
	Said   string // what a /command in this chat came to
	ID     string // the first task of the conversation, "" for a new one
	Turns  []ChatTurn
	Recent []ChatItem
	More   bool // there are older conversations than Recent
	// Archived and Hidden are this person's chats off the home list:
	// archived stays searchable and restorable, hidden is out of search
	// too. Both are listed collapsed on home so either can come back.
	Archived []ChatItem
	Hidden   []ChatItem
	Pending  []core.Task // waiting for a yes or no: of this conversation, or all of them
	Decide   []core.Task // stopped, only a person can move them on
	Cards    []CardView  // what a task waits for them to do, such as connect an account
	Draft    string      // what they wrote, if it could not be taken
	Given    []string    // and the files that came with it
	Problem  string      // why not
	May      May
	// Accounts are the names of those its person connected.
	Accounts []string
	Folder   string // where its files are
	// In is the project it is in, and Projects those there are, on the first page.
	In       ProjectRef
	Projects []ProjectRef
	// LockLine says what /commands have set on this chat (locked model,
	// local only, budget). The menu itself is fetched from /slash-book.
	LockLine string
	Locked   bool
}

type ChatTurn struct {
	T        core.Task
	Events   []core.Event // only where the page shows more than the end
	Children []Row        // direct helpers, for the worker room in chat
	Viewer   string
	Last     bool
	Chat     string          // the conversation it is in
	Before   []core.Attached // the files it had already
	Facts    liveFacts       // children and agent presence, for its live status
}

// ChatItem is a conversation in a list.
type ChatItem struct {
	ID, Title string
	Last      core.Task
	Needs     bool   // waits for this person
	Now       string // what its last turn is actually doing, in short
	NowKey    string // tone for Now
	In        ProjectRef
	State     string // "", "hidden" or "archived", for this person
}

// FilePage is a file a task made.
type FilePage struct {
	Shell
	T    core.Task
	Chat string // the conversation it was made in, if any
	N    int
	Name string
	Size int64
	Text string // "" if it is not text
	Look string // "page" or "picture", if it can be looked at and not only read
}

type BoardPage struct {
	Shell
	Pending                []core.Task // waiting for a yes or no
	Decide                 []core.Task // stopped, only a person can move them on
	Queued, Running, Ended []Row
	Slots                  []SlotUse
	Logins                 []model.Status
	Paid                   []Paid
	Notices                []NoticeItem
	Hand                   string
	HandDown               bool
	Hands                  []HandView // every hand this person may use
	Recovery               *Recovery
	RecoveredAt            string
	TodayUSD               float64
	TodayEstimated         bool // some of today's usage was estimated, not measured
	LocalShare             int  // percent of today's calls
	CallsToday             int
	Projects               []ProjectRef // a new task can be in one of them
	Estimate               string       // what a task usually costs here, before starting one
}

type TaskPage struct {
	Shell
	Chat     string // the conversation it is part of, if any
	In       ProjectRef
	T        core.Task
	Parent   *core.Task
	Children []Row
	Events   []core.Event
	Skills   []SkillItem
	Live     *LiveOutput // of the command it runs now, if the hand has any
	Now      string      // what it is actually doing now; "" once over
	Saved    Saved       // of finished work, with its helpers
}

type CostsPage struct {
	Shell
	Days     []CostDay
	Rows     []store.CostRow
	Paid     []Paid
	Work     SharedWork
	Saved    Saved
	Marks    []MarkRow
	Rollups  []CostRollup // by person and by project, last month
	Estimate string       // what a task usually costs here, in words
}

type HealthPage struct {
	Shell
	Logins    []model.Status
	Hand      string
	HandDown  bool
	Hands     []HandView
	Slots     []SlotUse
	Paid      []Paid
	Fallbacks []FallbackItem
	Notices   []NoticeItem
	LogBytes  int64
	Record    Record
	Backup    BackupView
	Used      Used
	Uptime    string
	Update    UpdateView
	// Owners only.
	Unencrypted bool // served beyond this machine without TLS
	Failed      []FailedSignIns
}

// FailedSignIns is how many wrong tokens came from one address in about a day.
type FailedSignIns struct {
	Address string
	Count   int
}

// HostPage is for a page opened by a name nobody added.
type HostPage struct {
	Shell
	Host string // as the browser said it
	Open string // an address that works, on the page to add it
}

// Record is what is kept about finished work, and for how long in full.
type Record struct {
	Days     int
	Archives int64 // bytes
	Tasks    int
	Archived int
	Last     string // when old steps were last archived
	Problem  string
}

// BackupView is what the page says about backups.
type BackupView struct {
	Keep    int // 0 is off
	Dir     string
	Last    string // when the last one was made
	Bytes   int64
	Count   int
	Problem string // why the last try failed
	Tried   string // when that was
}

type SchedulesPage struct {
	Shell
	Items   []ScheduleItem
	Form    ScheduleForm // as typed, when it was refused
	Remind  ReminderForm // the same
	Problem string
	// Projects a scheduled task can be in.
	Projects []ProjectRef
}

type ScheduleForm struct {
	Name, Kind, Days, Time, Zone                   string
	Goal, Brief, Tier, Output, Scope, Verification string
	Files, Web, Send, Accounts, OwnCopy            bool
	Project                                        string
}

type SkillsPage struct {
	Shell
	Items     []SkillItem
	Proposals []ProposalItem
	Folder    string   // where the skill files are
	Unread    []string // files that could not be used, and why
	Findings  []learn.Found
}

type MemoryPage struct {
	Shell
	Query     string
	Items     []MemoryItem
	Retracted []MemoryItem // forgotten, restorable; never searched or recalled
	Counts    map[string]int
}

// Setup. A fresh install has no people, providers, models or budget.

// ProviderKind is one entry of the "add a provider" list.
type ProviderKind struct {
	ID, Name    string
	Description string
	Billing     string // subscription, metered, free
	Fields      []SetupField
	OwnerOnly   bool   // it can reach this machine or the local network
	KeyURL      string // where to get a key; may be empty
	Note        string // what to know first; may be empty
}

// SetupField is posted as field:NAME.
type SetupField struct {
	Name, Label, Help string
	Type              string // text, url, secret, number, select
	Value             string // never filled in for a secret
	Saved             bool   // a secret is stored; blank keeps it
	Placeholder       string
	Options           []string
	Required          bool
	Problem           string
	More              bool // most people leave it alone, so it is folded away
}

type ProviderItem struct {
	ID, Name, Kind, KindName string
	Owner                    string
	Billing                  string // subscription, metered, free
	Shared                   bool   // others may use it; never a subscription
	Mine                     bool   // this person may change it
	Enabled                  bool
	Status                   string // ready, untested, signed-out, resting, asleep, busy, down, no-price, error
	Detail                   string // one plain sentence, and what to do about it
	Checked, Expires, Until  string // RFC 3339, may be empty
	EndUnknown               bool   // a sign-in that works and does not say when it ends
	SharedSignIn             bool   // its folder may be shared with another program
	Slots                    int
	Models                   []ModelRow // may be empty
	Asked                    string     // when it said so; empty if these are only the names its kind usually takes
	UsedBy                   []string   // tiers with it in their chain
}

// FoundLogin is an existing sign-in on this machine that can be reused.
type FoundLogin struct {
	ID, Kind, Account, Expires string
}

type ProviderPage struct {
	Shell
	Item   ProviderItem // empty ID when adding
	Kind   ProviderKind
	Fields []SetupField
	Test   *TestResult
	SignIn *SubSignIn // a subscription signed in to from this page
}

// SubSignIn is a subscription sign-in on the page: none started yet (empty ID), or
// one waiting for its code.
type SubSignIn struct {
	ID, URL, Error string
	Missing        string // why none can be made here
	From           string
	Again          bool // signing in again to an existing provider, not adding one
	Shared         bool // its folder may be shared with another program
}

type TestResult struct {
	OK     bool
	Detail string
	Models []string
	TookMS int64
	At     string
}

// Chain is what one person's tier runs on: the first step that works.
type Chain struct {
	Tier, Name, Purpose string
	Steps               []ChainStep
	OnFallback          string // tell, ask, stop. There is no silent choice
	Problem             string // why this tier cannot work now
	Using               int    // index of the step in use, -1 for none
	Editing             bool   // what was typed is shown again and is not saved
	DailyUSD            string // form value; the most this work may cost a day, inside the budget
	SpentUSD            float64
	Role                *RoleInfo // nil for a tier
}

// RoleInfo is what the page says about work the harness does for itself.
type RoleInfo struct {
	On, Extra, Inline, Embeds bool
	// Judge is the one role with three states: default (local/light
	// only), on (every tier), off. Switch carries which.
	Judge           bool
	Switch          string
	Follows         string // name of the tier whose models it uses, if none were chosen
	Advice, Without string
	Paused          string // why it is not done although it is on
	HistoryKB       string // form value, only for the summary
	HasHistory      bool
}

// StepTrial is how a model did on small cases with known answers.
type StepTrial struct {
	core.ModelTried
	Running bool
}

type ChainStep struct {
	Provider, ProviderName string
	Model                  string
	DisplayName            string // shown as, where the model is named; routing keeps Model
	Billing                string
	Status, Detail         string // of the provider
	MaxTokens              string // form values; empty means the provider's default
	Temperature            string
	Effort                 string // off, low, medium, high; empty is what suits the work
	Context                string // tokens it can take in, if that is little
	PriceIn, PriceOut      string // dollars per million tokens; metered only
	Problem                string
	Warn                   string     // it may not work; saved all the same
	Row                    *ModelRow  // what is known of the model, if anything
	Trial                  *StepTrial // nil where nothing is saved to try
}

type Budget struct {
	Profile  string
	DailyUSD string // form value; empty means none set, so nothing metered runs
	SpentUSD float64
	Problem  string
}

type ProvidersPage struct {
	Shell
	Items  []ProviderItem
	Kinds  []ProviderKind // what this person may add
	Found  []FoundLogin   // owners only
	Chains []Chain
	Budget Budget
}

type PersonItem struct {
	Name     string
	Owner    bool
	Ready    bool // has a working chain
	LastSeen string
	You      bool
	Notes    *model.Notes
	Persona  string // only their own
	Discord  bool   // notices go to a channel
	Webhook  string // for an owner: the host their tasks are told to, if any
}

// RulesPage is what holds for a person's tasks, or everyone's.
type RulesPage struct {
	Shell
	Grants                  []GrantRow // always-allows: standing first, then the ones taken back
	Hands                   []HandView
	For                     string   // "" is everyone
	People                  []string // for an owner, whose rules can be opened
	Differs                 bool     // that person has rules of their own
	MostDepth, MostChildren int      // what is common to all limits the rest
	AllAskWork, AllAskWeb   bool
	AllAskMadeUp            bool
	Depth, Children         int
	MaxTokens, MaxMinutes   int
	SmallSteps, SmallTokens int
	MaxUSD                  float64
	AskWork, AskWeb         bool
	AskMadeUp               bool // before opening a web address the task was not given
	HelperWaitM, BoardWaitH int
	SkillsDir               string
	KeepDays, Backups       int
	// Set where the program is started, because each starts or names a program
	// outside the sandbox.
	Machine []FixedRule
	Fixed   []FixedRule
	// Names the page answers to besides this machine and Always.
	WebNames []string
	Always   string
	// What the hand that runs can do. ToolsUnknown says why the list is missing.
	Tools        []ToolRule
	ToolsUnknown string
	ToolProblems []string // tools it could not offer
}

// FixedRule cannot be changed, and is shown so nobody has to guess it.
type FixedRule struct{ Name, Value, Why string }

type PeoplePage struct {
	Shell
	// Shown once, right after it was made; only its hash is kept.
	NewName, NewToken string
	Address           string // of the site; with one, people come in with an invite
	Items             []PersonItem
	// Keys for programs: your own, and for an owner everyone's. A new one is shown
	// once, like a token.
	Keys            []KeyItem
	NewKeyName      string
	NewKey          string
	KeyProblem      string
	KeysUnavailable string // why no key works just now
	// Agents with an account of their own. A new link is shown once.
	Agents         []AgentItem
	LinkName, Link string
	Connector      string // the address for an app that takes connectors, if it can sign in
	// AgentsShut: the site has an https address, but agents and programs with
	// a key may come in only from the own network, so an agent that lives
	// elsewhere (a cloud app) cannot connect at all. Shown to an owner with
	// the one press that lets them in; AgentsOpen is that press, undone.
	AgentsShut   bool
	AgentsOpen   bool
	AgentProblem string
	AgentForm    AgentItem // what was filled in, when there was a problem
	// The secret of a webhook, shown once right after it was set.
	SecretName, NewSecret string
}

// KeyItem is a key as its person or an owner sees it: never the key itself.
type KeyItem struct {
	ID, Person, Name, Made, Used string
	Yours                        bool
}

// AgentItem is an agent's account as its person or an owner sees it.
type AgentItem struct {
	ID, Person, Name, Made, Used string
	Yours                        bool
	Owner                        bool     // the viewer is an owner, so owner-only rights are shown
	Can                          []string // in words
	Rights                       Rights
	Today, Held                  float64
	TodayEstimated               bool
	Running                      int
	State                        string // waiting: its link was not used yet; late: nor will it be; over: it ran out; on
	LinkEnds                     string
	Apps                         []SignIn // let in with a passkey, instead of a key
	External                     bool     // lives outside: work waits in its inbox to be claimed
	Online                       bool     // seen polling/heartbeating recently
	Inbox                        int      // work waiting for it to claim
}

// AgentsPage is who works on what: the agents from outside, the list they share, and
// what waits for their person.
type AgentsPage struct {
	Shell
	Yours    bool // this person's own, so there is something to press
	Agents   []AgentCard
	Waits    []WorkRow   // for the person
	Asks     []core.Task // tasks of agents that need the person
	Groups   []WorkGroup // what is under way and free, by project
	Ended    []WorkRow
	Steps    []WorkStep // newest first
	Projects []ProjectRef
}

type AgentCard struct {
	AgentItem
	Place  string // the project it was placed in
	Credit *CreditLeft
	Has    []WorkRow
	Live   []core.Task
	Next   string // what has to happen now, and who does it
	You    bool   // it is the person
}

type WorkRow struct {
	core.Work
	Status, Next, In, For string // For is the name of the only one that may take it
	Free, Quiet           bool
	Changed, Last         string  // when, and the last thing said
	Here                  float64 // what tasks here used for it
	Story                 []WorkStep
}

type WorkGroup struct {
	Name        string
	Taken, Free []WorkRow
}

type SetupStep struct {
	ID, Name string // account, provider, models, budget, done
	Done     bool
	Needed   bool
}

// SetupPage is the first run, and is shown until SetUp is true or skipped.
type SetupPage struct {
	Shell
	Steps     []SetupStep
	Current   string
	Kinds     []ProviderKind
	Found     []FoundLogin
	Providers []ProviderItem
	Chains    []Chain
	Budget    Budget
	Problem   string
	Quick     []QuickPick // the few questions that are enough to begin; none once answered
}

// QuickPick is one of them.
type QuickPick struct {
	Name, Label, Help string
	None              string // the choice of not choosing, if there is one
	Needed            bool
	Pick              string // Value of what is chosen already
	Groups            []QuickGroup
}

type QuickGroup struct {
	Name, Billing string
	Models        []QuickModel
}

type QuickModel struct{ Value, Name string }
