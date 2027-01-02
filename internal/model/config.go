// Package model is the only place that talks to language models. Which provider
// and model a tier uses, whose it is and what it may cost is configuration, one
// set per person. Nothing is configured until somebody does it.
package model

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/name"
)

// MinTokens: reasoning counts toward the cap, and a low one returns an empty answer.
const (
	MinTokens     = 4096
	DefaultTokens = 8192
)

// A local model does small jobs from exact briefs, where a higher temperature
// only adds mistakes. At 0 a small model can say the same thing over and over,
// so a new setting below MinLocalTemperature is refused; one saved before still
// loads.
const defaultLocalTemperature, maxLocalTemperature = 0.1, 0.2

const MinLocalTemperature = 0.1

// LowTemperature says why a step's temperature is too low for its provider, or "".
func LowTemperature(p Provider, s Step) string {
	if t := s.Temperature; t != nil && p.Bills() == Free && *t < MinLocalTemperature {
		return fmt.Sprintf("For a model on your own machine or network the temperature is %g to %g. At %g a small model can repeat itself without end.",
			MinLocalTemperature, maxLocalTemperature, *t)
	}
	return ""
}

// What happens when a tier's first choice cannot be used. Saying nothing is not
// among the choices.
const (
	Tell = "tell" // go on with the next one, record it and notify
	Ask  = "ask"  // the task waits for a yes
	Stop = "stop" // the task stops
)

// Tiers in the order people are shown them.
var Tiers = []string{core.TierOrchestrator, core.TierHelpers, core.TierSmall, core.TierDeep}

type Person struct {
	Name  string `json:"name"`
	Owner bool   `json:"owner,omitempty"` // manages people, this machine, and sees everyone's work
	// TokenHash is the SHA-256 of what they sign in with.
	TokenHash string `json:"token_hash,omitempty"`
	Notes     *Notes `json:"notes,omitempty"`
	// Persona is how they want to be worked for: tone and judgment, never rights.
	Persona string `json:"persona,omitempty"`
	// Discord says notices go to their channel. The address is with the keys.
	Discord bool `json:"discord,omitempty"`
	// Webhook is set by an owner, since it sends data out. See webhook.go.
	Webhook *Hook `json:"webhook,omitempty"`
	// Tell is how they are told things when no page is open. See tell.go.
	Tell *Notices `json:"tell,omitempty"`
	// Channels are messaging apps they talk to Zmora from. See channel.go.
	Channels []Channel `json:"channels,omitempty"`
	// Rules are what differs for them from what holds for everyone.
	Rules *Rules `json:"rules,omitempty"`
	// Accounts are theirs elsewhere, which their tasks may use. See connect.go.
	Accounts []Connection `json:"accounts,omitempty"`
	// Plugins are code their agent built and installed. See plugin.go.
	Plugins []core.Plugin `json:"plugins,omitempty"`
	// Projects are their spaces. See project.go.
	Projects []Project `json:"projects,omitempty"`
}

// Rules are the limits and approvals for a person's tasks.
type Rules struct {
	Limits             Limits            `json:"limits,omitzero"`
	TaskBudget         core.Budget       `json:"task_budget,omitzero"`
	Approvals          map[string]string `json:"approvals,omitempty"`
	ApprovalWaitS      int               `json:"approval_wait_s,omitempty"`
	BoardApprovalWaitS int               `json:"board_approval_wait_s,omitempty"`
	HandOver           core.HandOver     `json:"hand_over,omitzero"`
}

// RulesFor is what holds for a person's tasks; "" is everyone. Their own rules can
// only be stricter than the common ones, which are the owner's: they ask more
// often, split less, and allow less of every limit. A looser value, such as one
// stored by an older version, counts as the common one.
//
// Less is stricter for hand-over limits too: a small model is the one most
// likely to go wrong, and it holds a slot of a server others may share. What the
// worker spends after it is still within the task's budget and the person's own.
func (c Config) RulesFor(name string) Rules {
	r := Rules{c.Limits, c.TaskBudget, c.Approvals, c.ApprovalWaitS, c.BoardApprovalWaitS, c.HandOver}
	p, _ := c.Person(name)
	own := p.Rules
	if own == nil {
		return r
	}
	r.Limits = Limits{min(r.Limits.Depth(), cmp.Or(own.Limits.MaxDepth, MostDepth)), min(r.Limits.Children(), cmp.Or(own.Limits.MaxChildren, MostChildren))}
	all, mine := r.InForce(), *own
	r.TaskBudget.MaxTokens = stricter(mine.TaskBudget.MaxTokens, r.TaskBudget.MaxTokens, all.TaskBudget.MaxTokens)
	r.TaskBudget.MaxWallSeconds = stricter(mine.TaskBudget.MaxWallSeconds, r.TaskBudget.MaxWallSeconds, all.TaskBudget.MaxWallSeconds)
	r.TaskBudget.MaxCostUSD = stricter(mine.TaskBudget.MaxCostUSD, r.TaskBudget.MaxCostUSD, all.TaskBudget.MaxCostUSD)
	r.ApprovalWaitS = stricter(mine.ApprovalWaitS, r.ApprovalWaitS, all.ApprovalWaitS)
	r.BoardApprovalWaitS = stricter(mine.BoardApprovalWaitS, r.BoardApprovalWaitS, all.BoardApprovalWaitS)
	r.HandOver = core.HandOver{Steps: stricter(mine.HandOver.Steps, r.HandOver.Steps, all.HandOver.Steps),
		Tokens: stricter(mine.HandOver.Tokens, r.HandOver.Tokens, all.HandOver.Tokens)}
	r.Approvals = map[string]string{}
	for _, class := range core.AskClasses {
		r.Approvals[class] = "auto"
		if asks(c.Approvals, class) || own.Approvals[class] == "ask" {
			r.Approvals[class] = "ask"
		}
	}
	return r
}

// asks reports whether a class needs a yes. A made-up web address does unless it
// was set to auto; the others only if set to ask.
func asks(approvals map[string]string, class string) bool {
	if class == core.AskMadeUp {
		return approvals[class] != "auto"
	}
	return approvals[class] == "ask"
}

// stricter is a person's own value if it is set and below the common one, which
// holds as set; in force is the common one with its default filled in.
func stricter[T int | float64](own, set, inForce T) T {
	if own > 0 && own < inForce {
		return own
	}
	return set
}

// InForce is r with every default filled in: the numbers a person's own rules
// are compared with.
func (r Rules) InForce() Rules {
	b, h := r.TaskBudget, r.HandOver
	r.TaskBudget = core.Budget{MaxTokens: cmp.Or(b.MaxTokens, core.DefaultTokens), MaxWallSeconds: cmp.Or(b.MaxWallSeconds, core.DefaultWallS),
		MaxCostUSD: cmp.Or(b.MaxCostUSD, core.DefaultCostUSD)}
	r.ApprovalWaitS, r.BoardApprovalWaitS = cmp.Or(r.ApprovalWaitS, DefaultWaitS), cmp.Or(r.BoardApprovalWaitS, DefaultBoardWaitS)
	r.HandOver = core.HandOver{Steps: cmp.Or(h.Steps, DefaultSmallSteps), Tokens: cmp.Or(h.Tokens, DefaultSmallTokens)}
	r.Limits = Limits{r.Limits.Depth(), r.Limits.Children()}
	return r
}

// SmallFor is what a small tier may use on a person's task, or nil if they have no
// models a worker could take over with: then a slow answer is better than none.
func (c Config) SmallFor(person string) *core.HandOver {
	if len(c.Chain(person, core.TierOrchestrator).Steps) == 0 {
		return nil
	}
	h := c.RulesFor(person).HandOver
	return &core.HandOver{Steps: cmp.Or(h.Steps, DefaultSmallSteps), Tokens: cmp.Or(h.Tokens, DefaultSmallTokens)}
}

// MaxPersona is in bytes. It goes into every call above the helpers tier.
const MaxPersona = 4000

// Webhook is what a Discord webhook address looks like. Nothing else is accepted,
// so a notice cannot be aimed at another server.
var Webhook = regexp.MustCompile(`^https://(ptb\.|canary\.)?discord(app)?\.com/api/(v\d+/)?webhooks/\d+/[\w-]+$`)

const discordKey = "discord:" // and the person; no provider id has a colon

// Folder is the part of the workspace a person's tasks live in. For them the
// rest does not exist; an owner has all of it.
func (p Person) Folder() string {
	if p.Owner {
		return ""
	}
	return "people/" + p.Name
}

// Notes is a folder of Markdown notes a person lets tasks use, each task only
// what its brief names.
type Notes struct {
	Folder    string   `json:"folder"`
	Private   []string `json:"private,omitempty"`   // no brief can name these
	Changelog string   `json:"changelog,omitempty"` // note that gets a line per change; without it nothing is written
}

// Provider is one account or server. Its key, if any, is in the secrets file.
type Provider struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Owner string `json:"owner"`
	Off   bool   `json:"off,omitempty"`
	// Shared lets others put it in their chains. Sharing is explicit owner
	// opt-in and off by default, including for a team subscription. If it is
	// metered, each of them may spend SharedDailyUSD a day on it; for a shared
	// subscription that amount, when set, caps each other person at list price.
	Shared         bool    `json:"shared,omitempty"`
	SharedDailyUSD float64 `json:"shared_daily_usd,omitempty"`
	Billing        string  `json:"billing,omitempty"` // only where the kind leaves it open
	URL            string  `json:"url,omitempty"`
	Slots          int     `json:"slots"` // tasks at a time, across all its models
	// ModelSlots caps one model of this provider, by model name. A
	// server holding two models (a big one and a small one on another
	// card) admits each up to its own cap instead of one shared pool:
	// when the first model in a chain is full, a queued task spills to
	// the next model of the same provider rather than queueing beside
	// idle hardware. Slots stays the overall cap across models.
	ModelSlots map[string]int `json:"model_slots,omitempty"`
	TimeoutS   int            `json:"timeout_s,omitempty"`

	// For a subscription: where that person's own Claude Code keeps its sign-in,
	// and as whom. A sign-in that turns out to be someone else's is not used.
	LoginDir string `json:"login_dir,omitempty"`
	Account  string `json:"account,omitempty"`

	// For a local server that sleeps when idle or is lent out to something else.
	// Sleeps: asking it anything wakes it, so it is never asked just to see. If
	// StatusURL answers with JSON, StatusField in it says what is going on.
	Sleeps      bool     `json:"sleeps,omitempty"`
	StatusURL   string   `json:"status_url,omitempty"`
	StatusField string   `json:"status_field,omitempty"` // such as "engine.mode"
	BusyWhen    []string `json:"busy_when,omitempty"`
	AsleepWhen  []string `json:"asleep_when,omitempty"`
}

type Step struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	// DisplayName is what people read where this step's model is named
	// (timelines, platform, helper results), when the routing id alone
	// does not say what the build is — "qwen4-caldera (heretic)" for
	// the abliterated local build. Display only: routing, locks and
	// the record keep Model. Empty falls back to a known-model label
	// (core.ModelDisplayName), then to Model itself.
	DisplayName string   `json:"display_name,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
	Temperature *float64 `json:"temperature,omitempty"`
	Effort      string   `json:"effort,omitempty"`
	// Context is how many tokens the model can take in, if that is less than the
	// history of a long task needs. 0 is not known.
	Context int `json:"context,omitempty"`
	// Dollars per million tokens. Without them a metered step is never used.
	PriceIn  *float64 `json:"price_in,omitempty"`
	PriceOut *float64 `json:"price_out,omitempty"`
}

// Chain is what one person's tier runs on: the first step that can be used.
type Chain struct {
	Steps      []Step `json:"steps"`
	OnFallback string `json:"on_fallback"`
	// DailyUSD limits what this work alone may spend a day, inside the person's budget.
	DailyUSD float64 `json:"daily_usd,omitempty"`
	Switch   string  `json:"switch,omitempty"` // roles only: on, off, or "" for what the role comes with
	// HistoryKB is, for the summary role, how long the steps of a task may get
	// before earlier ones are shortened. 0 is DefaultHistoryKB.
	HistoryKB int `json:"history_kb,omitempty"`
}

const (
	On  = "on"
	Off = "off"

	// DefaultHistoryKB is how much step history a task carries into every
	// model call before earlier steps are shortened into notes. At 200 a
	// long task carried ~150KB (~40k tokens) of steps per call before
	// anything was shortened; 96 shortens earlier and still keeps a third
	// of it verbatim. A person can set 20 to 2000 on the summary role.
	DefaultHistoryKB = 96
	MinHistoryKB     = 20
	MaxHistoryKB     = 2000
)

// Efforts are how hard a model may think. Empty is what suits the work.
var Efforts = []string{"off", "low", "medium", "high"}

// Limits on delegation. Zero means the default.
type Limits struct {
	MaxDepth    int `json:"max_depth,omitempty"`
	MaxChildren int `json:"max_children,omitempty"`
}

const (
	DefaultDepth, MostDepth       = 2, 5
	DefaultChildren, MostChildren = 8, 32

	DefaultWaitS      = 30 * 60
	DefaultBoardWaitS = 12 * 3600
	MostWaitS         = 30 * 24 * 3600
	DefaultTimeoutS   = 600

	DefaultSmallSteps, DefaultSmallTokens = 20, 4096
	LeastSmallSteps, LeastSmallTokens     = 3, 500
	MostSmallTokens                       = 1_000_000
	MostTimeoutS                          = 3600
)

func (l Limits) Depth() int    { return cmp.Or(l.MaxDepth, DefaultDepth) }
func (l Limits) Children() int { return cmp.Or(l.MaxChildren, DefaultChildren) }

// ConfigFormat is the format of config.json this version writes. A file without
// a number is of the first one. Format 2 renamed the tiers (worker to
// orchestrator, local to helpers, light to small): a file of format 1 is
// migrated as it loads (see migrateChains), and once saved in format 2 an
// older version refuses it and points at the backup instead of reading
// tier names it does not know as broken.
const ConfigFormat = 2

type Config struct {
	Format    int                         `json:"format,omitempty"`
	People    []Person                    `json:"people"`
	Providers []Provider                  `json:"providers"`
	Chains    map[string]map[string]Chain `json:"chains"`           // person, tier
	DailyUSD  map[string]float64          `json:"daily_usd"`        // person; none means nothing metered runs
	SetUp     map[string]bool             `json:"set_up,omitempty"` // person: done with or skipped the first-run page
	Limits    Limits                      `json:"limits,omitzero"`
	// HandOver is what a small model may use before the orchestrator tier takes over.
	HandOver core.HandOver `json:"hand_over,omitzero"`
	// TaskBudget is what a task may use if its brief does not say.
	TaskBudget core.Budget `json:"task_budget,omitzero"`
	Claude     string      `json:"claude_bin,omitempty"`
	// Approvals says "auto" or "ask" per risk class. What always asks cannot be
	// set to auto; such a file is rejected.
	Approvals map[string]string `json:"approvals,omitempty"`
	// ApprovalWaitS is for tasks another task waits for, BoardApprovalWaitS for the rest.
	ApprovalWaitS      int `json:"approval_wait_s,omitempty"`
	BoardApprovalWaitS int `json:"board_approval_wait_s,omitempty"`
	// SkillsDir holds the skill files; none means "skills" in the data directory.
	SkillsDir string `json:"skills_dir,omitempty"`
	// Notify is a command that gets each notice as JSON on stdin.
	Notify []string `json:"notify,omitempty"`
	// KeepDays is how long every step of a finished task stays in the log before
	// it is summed up and archived; 0 means DefaultKeepDays.
	KeepDays int `json:"keep_days,omitempty"`
	// BackupKeep is how many daily backups to keep; 0 means DefaultBackups, below 0
	// none are made. BackupDir is where; none means beside the data directory.
	BackupKeep int    `json:"backup_keep,omitempty"`
	BackupDir  string `json:"backup_dir,omitempty"`
	// WebNames are what the web page may be opened as, besides this machine and
	// the address it listens on: such as the machine's name on the network.
	WebNames []string `json:"web_names,omitempty"`
	// Site is the address for people outside. See site.go.
	Site *Site `json:"site,omitempty"`
}

// MostWebNames is how many names the web page can have.
const MostWebNames = 20

var webName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)

// WebName reports whether s is a host name, in lower case, without port.
func WebName(s string) bool { return len(s) <= 253 && webName.MatchString(s) }

const (
	DefaultKeepDays = 30
	DefaultBackups  = 7
	MinKeepDays     = 2 // today's budget is counted from single calls
)

func (c Config) Keep() int {
	if c.KeepDays == 0 {
		return DefaultKeepDays
	}
	return max(MinKeepDays, c.KeepDays)
}

func (c Config) Backups() int {
	if c.BackupKeep == 0 {
		return DefaultBackups
	}
	return max(0, c.BackupKeep)
}

// Ask returns the classes configured to need a yes on top of those that always do.
func (c Rules) Ask() (out []string) {
	for _, class := range core.AskClasses {
		if asks(c.Approvals, class) {
			out = append(out, class)
		}
	}
	return out
}

func (c Config) Person(name string) (Person, bool) {
	i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == name })
	if i < 0 {
		return Person{}, false
	}
	return c.People[i], true
}

func (c Config) Provider(id string) (Provider, bool) {
	i := slices.IndexFunc(c.Providers, func(p Provider) bool { return p.ID == id })
	if i < 0 {
		return Provider{}, false
	}
	return c.Providers[i], true
}

// Bills is how using p is paid for.
func (p Provider) Bills() string {
	if k, _ := KindOf(p.Kind); k.Billing != "" {
		return k.Billing
	}
	return p.Billing
}

// address is where p is asked. A custom OpenAI address with no path at all
// (http://host:8080) almost always means its /v1 API: listing models may answer
// at the root while chat only answers under /v1, which looks like the model is
// missing. An address with a path is taken as written.
func (p Provider) address() string {
	k, _ := KindOf(p.Kind)
	if p.URL != "" {
		u := strings.TrimRight(p.URL, "/")
		if k.Speaks == speakOpenAI && k.URL == "" {
			if parsed, err := url.Parse(u); err == nil && strings.Trim(parsed.Path, "/") == "" {
				return u + "/v1"
			}
		}
		return u
	}
	return k.URL
}

// MayUse reports whether the person's work may run on p.
func (p Provider) MayUse(person string) bool {
	return p.Owner == person || p.Shared
}

// Load reads the configuration. A missing file is a fresh install.
func Load(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return c.fill(), nil
	} else if err != nil {
		return c, err
	}
	var head struct{ Format int }
	json.Unmarshal(b, &head) // a file that is no JSON is told so below
	if head.Format > ConfigFormat {
		return c, &Newer{What: fmt.Sprintf("%s is of format %d, and this version reads up to %d", path, head.Format, ConfigFormat)}
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		// The decoder has no error type of its own for this.
		if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			return c, &Newer{What: fmt.Sprintf("%s has a setting this version does not know: %s", path, field), Typo: true}
		}
		return c, fmt.Errorf("%s: %w", path, err)
	}
	c.migrateChains()
	if err := c.check(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c.fill(), nil
}

func (c Config) fill() Config {
	if c.Chains == nil {
		c.Chains = map[string]map[string]Chain{}
	}
	if c.DailyUSD == nil {
		c.DailyUSD = map[string]float64{}
	}
	if c.SetUp == nil {
		c.SetUp = map[string]bool{}
	}
	return c
}

// migrateChains folds chain keys written before the tier rename to the
// new names, in memory; the file itself is rewritten, in the new format,
// the next time settings are saved, and the daily backup keeps the old
// one. The worker chain becomes the orchestrator chain — that is the
// chain chat always ran on. A separate old orchestrator chain (the lead
// chain, which in practice ran no calls) is dropped when a worker chain
// exists to take its place; where there is no worker chain, the old
// orchestrator chain simply keeps its name and becomes the chat chain,
// so nobody loses their only models. Local becomes helpers (a "swarm"
// key, if one was ever written, only where no local chain exists) and
// light becomes small. Where both old and new keys exist, the new key
// wins and the old is dropped. No chain's steps, order or limits change.
func (c *Config) migrateChains() {
	for person, chains := range c.Chains {
		move := func(from, to string, overwrite bool) {
			ch, ok := chains[from]
			if !ok {
				return
			}
			delete(chains, from)
			if _, taken := chains[to]; !taken || overwrite {
				chains[to] = ch
			}
		}
		// Worker first, overwriting the old orchestrator chain; then the
		// rest, never overwriting a chain already under its new name.
		move("worker", core.TierOrchestrator, true)
		move("local", core.TierHelpers, false)
		move("swarm", core.TierHelpers, false)
		move("light", core.TierSmall, false)
		c.Chains[person] = chains
	}
}

func (c Config) clone() Config {
	b, _ := json.Marshal(c)
	var out Config
	json.Unmarshal(b, &out)
	return out.fill()
}

// Newer says that a newer version wrote something this one cannot read.
type Newer struct {
	What    string
	Typo    bool   // it may also be a person's typing mistake
	Backups string // the folder they are in, if known
}

func (n *Newer) Error() string {
	s := n.What + ". A newer version of " + name.App + " wrote it."
	if n.Typo {
		s = n.What + ". Unless that is a typing mistake, a newer version of " + name.App + " wrote it."
	}
	s += " To go back to this version, use the backup made when the newer one first started: " + name.Command + " restore FILE."
	if n.Backups != "" {
		s += " The backups are in " + n.Backups + "."
	}
	return s + " Or start the newer version again."
}

func saveConfig(path string, c Config) error {
	c.Format = ConfigFormat
	return writeFile(path, c)
}

// writeFile replaces a file so that a crash leaves the old or the new one.
func writeFile(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(append(b, '\n'))
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var plainName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func webAddress(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
}

// check refuses what must never be in force. What is merely unfinished, such as
// a chain with no price yet, is allowed and explained where it is used.
func (c Config) check() error {
	var errs []error
	bad := func(f string, a ...any) { errs = append(errs, fmt.Errorf(f, a...)) }
	people, owners := map[string]bool{}, 0
	for _, p := range c.People {
		if !plainName.MatchString(p.Name) || p.Name == "system" || people[p.Name] {
			bad("person %q: names are unique, 1 to 32 lower-case letters, digits, - and _", p.Name)
		}
		if people[p.Name] = true; p.Owner {
			owners++
		}
		accounts := map[string]bool{}
		for _, a := range p.Accounts {
			if err := a.check(); err != nil {
				bad("%s: %v", p.Name, err)
			} else if accounts[a.ID] {
				bad("%s: account %s is there twice", p.Name, a.ID)
			}
			accounts[a.ID] = true
		}
		plugins := map[string]bool{}
		for _, x := range p.Plugins {
			if why := core.PluginProblem(x); why != "" {
				bad("%s: plugin %s %s: %s", p.Name, x.Name, x.Version, why)
			} else if plugins[x.Name+"@"+x.Version] {
				bad("%s: plugin %s %s is there twice", p.Name, x.Name, x.Version)
			}
			plugins[x.Name+"@"+x.Version] = true
		}
		if err := checkProjects(p.Projects); err != nil {
			bad("%s: %v", p.Name, err)
		}
		if err := p.Tell.check(); err != nil {
			bad("%s: %v", p.Name, err)
		}
		channelKinds := map[string]bool{}
		for _, ch := range p.Channels {
			if err := ch.check(); err != nil {
				bad("%s: %v", p.Name, err)
			} else if channelKinds[ch.Kind] {
				bad("%s: channel %s is there twice", p.Name, ch.Kind)
			}
			channelKinds[ch.Kind] = true
		}
		if len(p.Persona) > MaxPersona {
			bad("%s: at most %d characters about how to work", p.Name, MaxPersona)
		}
		if n := p.Notes; n != nil && !filepath.IsAbs(n.Folder) {
			bad("%s: the notes folder needs an absolute path", p.Name)
		}
	}
	if len(c.People) > 0 && owners == 0 {
		bad("somebody has to be an owner")
	}
	if c.KeepDays != 0 && (c.KeepDays < MinKeepDays || c.KeepDays > 3650) {
		bad("steps of finished tasks can be kept %d to 3650 days", MinKeepDays)
	}
	if c.BackupKeep < -1 || c.BackupKeep > 365 {
		bad("up to 365 backups can be kept")
	}
	if c.BackupDir != "" && !filepath.IsAbs(c.BackupDir) {
		bad("the backup folder needs an absolute path")
	}
	if err := c.Site.check(); err != nil {
		bad("%v", err)
	}
	if len(c.WebNames) > MostWebNames {
		bad("the web page can have up to %d names", MostWebNames)
	}
	for _, n := range c.WebNames {
		if !WebName(n) {
			bad("web name %q: a name such as mybox or mybox.example.ts.net, in lower case, without http:// or a port", n)
		}
	}
	seen, dirs := map[string]bool{}, map[string]string{}
	for _, p := range c.Providers {
		at := func(f string, a ...any) { bad("%s: "+f, append([]any{p.Name}, a...)...) }
		k, ok := KindOf(p.Kind)
		if !ok {
			at("unknown kind %q", p.Kind)
			continue
		}
		if !plainName.MatchString(p.ID) || seen[p.ID] {
			at("id %q is not usable", p.ID)
		}
		seen[p.ID] = true
		if strings.TrimSpace(p.Name) == "" || len(p.Name) > 60 {
			bad("a provider needs a name of at most 60 characters")
		}
		if owner, ok := c.Person(p.Owner); !ok {
			at("its owner %q does not exist", p.Owner)
		} else if k.Local && !owner.Owner {
			at("only an owner can add a server by address, because it reaches into the network")
		}
		if p.Slots < 1 || p.Slots > 64 {
			at("tasks at a time must be 1 to 64")
		}
		for m, n := range p.ModelSlots {
			if strings.TrimSpace(m) == "" || n < 1 || n > 64 {
				at("model slots: %q must admit 1 to 64 tasks at a time", m)
			}
		}
		if p.TimeoutS > MostTimeoutS {
			at("one answer can take up to an hour")
		}
		if p.TimeoutS < 0 || p.SharedDailyUSD < 0 {
			at("negative numbers make no sense here")
		}
		if k.Local && !webAddress(p.URL) {
			at("needs an address such as http://127.0.0.1:8080/v1")
		} else if !k.Local && p.URL != "" {
			at("the address of this kind is fixed")
		}
		if p.StatusURL != "" && (!k.Local || !webAddress(p.StatusURL) || p.StatusField == "") {
			at("a status address needs http(s) and the name of the field to read")
		}
		switch b := p.Bills(); {
		case b != Free && b != Subscription && b != Metered || (k.Billing == "" && b == Subscription):
			at("say whether it is free or charges by use")
		case b == Metered && p.Shared && p.SharedDailyUSD == 0:
			at("to share it, say how much each person may spend on it a day")
		}
		if k.Speaks == speakClaudeCode {
			dir := filepath.Clean(p.LoginDir)
			if !filepath.IsAbs(p.LoginDir) {
				at("needs an absolute sign-in directory")
			} else if other := dirs[dir]; other != "" {
				at("uses the same sign-in as %s", other)
			}
			dirs[dir] = p.Name
		}
	}
	for person, chains := range c.Chains {
		if !people[person] {
			bad("chains: there is no %q", person)
		}
		for tier, ch := range chains {
			at := func(f string, a ...any) { bad("%s, %s tier: "+f, append([]any{person, tier}, a...)...) }
			_, role := RoleOf(tier)
			if !slices.Contains(Tiers, tier) && !role {
				at("there is no such tier")
			}
			if ch.Switch != "" && (!role || ch.Switch != On && ch.Switch != Off) {
				at("only the harness's own work can be turned on or off")
			}
			for _, st := range ch.Steps {
				if tier == core.RoleEmbed && st.Model != ch.Steps[0].Model {
					at("every step has to use the same model: numbers from different ones cannot be compared")
					break
				}
			}
			if r, _ := RoleOf(tier); r.Inline && ch.OnFallback == Ask {
				at("a task waits for this work, so it can go on to the next provider or stop, not ask")
			}
			if ch.HistoryKB != 0 && (tier != core.RoleSummary || ch.HistoryKB < MinHistoryKB || ch.HistoryKB > MaxHistoryKB) {
				at("a history can have %d to %d KB", MinHistoryKB, MaxHistoryKB)
			}
			if ch.DailyUSD < 0 || ch.DailyUSD > 100000 {
				at("the daily limit is not usable")
			}
			if !slices.Contains([]string{Tell, Ask, Stop}, ch.OnFallback) {
				at("on_fallback must be tell, ask or stop")
			}
			for i, s := range ch.Steps {
				p, ok := c.Provider(s.Provider)
				if !ok || !p.MayUse(person) {
					at("step %d uses a provider that is not theirs", i+1)
					continue
				}
				if strings.TrimSpace(s.Model) == "" {
					at("step %d has no model", i+1)
				}
				if len(s.DisplayName) > 80 || strings.ContainsAny(s.DisplayName, "\n\r") {
					at("step %d: a display name is one line of at most 80 characters", i+1)
				}
				k, _ := KindOf(p.Kind)
				if s.MaxTokens != 0 && s.MaxTokens < MinTokens {
					at("step %d: max tokens must be at least %d; thinking counts too, and a low cap gives empty answers", i+1, MinTokens)
				}
				if s.Context != 0 && (s.Context < 2*MinTokens || s.Context > 10_000_000) {
					at("step %d: a context of %d tokens is not usable; at least %d", i+1, s.Context, 2*MinTokens)
				}
				if s.Effort != "" && !slices.Contains(Efforts, s.Effort) {
					at("step %d: thinking must be one of %s", i+1, strings.Join(Efforts, ", "))
				}
				if t := s.Temperature; t != nil {
					switch {
					case k.Speaks == speakClaudeCode:
						at("step %d: Claude Code has no temperature setting", i+1)
					case *t < 0 || *t > 2:
						at("step %d: temperature must be 0 to 2", i+1)
					case p.Bills() == Free && *t > maxLocalTemperature:
						at("step %d: temperature must be at most %g for a local model", i+1, maxLocalTemperature)
					}
				}
				for _, x := range []*float64{s.PriceIn, s.PriceOut} {
					if x != nil && (*x < 0 || *x > 10000) {
						at("step %d: a price is in dollars per million tokens", i+1)
					}
				}
			}
		}
	}
	for person, usd := range c.DailyUSD {
		if !people[person] || usd < 0 || usd > 100000 {
			bad("daily budget of %q: not usable", person)
		}
	}
	c.RulesFor("").check("", bad)
	for _, p := range c.People {
		if p.Rules != nil {
			p.Rules.check("rules of "+p.Name+": ", bad)
		}
	}
	if c.SkillsDir != "" && !filepath.IsAbs(c.SkillsDir) {
		bad("skills_dir: use an absolute path")
	}
	if len(c.Notify) > 0 && !filepath.IsAbs(c.Notify[0]) {
		bad("notify: use an absolute path")
	}
	return errors.Join(errs...)
}

func (c Rules) check(whose string, say func(string, ...any)) {
	bad := func(f string, args ...any) { say("%s%s", whose, fmt.Sprintf(f, args...)) }
	for class, how := range c.Approvals {
		switch class {
		case core.ClassRead, core.ClassWork, core.ClassExternalRead, core.AskMadeUp:
			if how != "auto" && (how != "ask" || class == core.ClassRead) {
				bad("approvals.%s: %q is not possible here", class, how)
			}
		case core.ClassExternalWrite, core.ClassDestructive, core.ClassSpend:
			if how != "ask" {
				bad("approvals.%s: a person approves every one of these; it cannot be set to %q", class, how)
			}
		default:
			bad("approvals.%s: no such class", class)
		}
	}
	if l := c.Limits; l.MaxDepth < 0 || l.MaxDepth > MostDepth || l.MaxChildren < 0 || l.MaxChildren > MostChildren {
		bad("tasks can be split 1 to %d levels deep, into 1 to %d helpers at a time", MostDepth, MostChildren)
	}
	if b := c.TaskBudget; b.MaxTokens != 0 && (b.MaxTokens < MinTokens || b.MaxTokens > 10_000_000) {
		bad("a task needs %d to 10,000,000 tokens", MinTokens)
	} else if b.MaxWallSeconds != 0 && (b.MaxWallSeconds < 60 || b.MaxWallSeconds > 7*24*3600) {
		bad("a task can take a minute to a week")
	} else if !(b.MaxCostUSD >= 0 && b.MaxCostUSD <= 1000) {
		bad("a task can use up to 1000 dollars at list price")
	}
	if h := c.HandOver; h.Steps != 0 && (h.Steps < LeastSmallSteps || h.Steps > core.MaxSteps) || h.Tokens != 0 && (h.Tokens < LeastSmallTokens || h.Tokens > MostSmallTokens) {
		bad("a small model gets %d to %d steps and %d to %d tokens", LeastSmallSteps, core.MaxSteps, LeastSmallTokens, MostSmallTokens)
	}
	if c.ApprovalWaitS < 0 || c.BoardApprovalWaitS < 0 || c.ApprovalWaitS > MostWaitS || c.BoardApprovalWaitS > MostWaitS {
		bad("an approval can stay open for up to 30 days")
	}
}

// Display is the step's model as people read it.
func (s Step) Display() string {
	if strings.TrimSpace(s.DisplayName) != "" {
		return strings.TrimSpace(s.DisplayName)
	}
	return core.ModelDisplayName(s.Model)
}

// ModelDisplay is provider/model as people read it, from the config:
// a display_name on any chain step naming that provider and model
// wins, then a known-model label, then the id. Routing never reads
// this; it is for timelines, platform and results.
func (c Config) ModelDisplay(provider, model string) string {
	for _, chains := range c.Chains {
		for _, ch := range chains {
			for _, st := range ch.Steps {
				if st.Provider == provider && st.Model == model && strings.TrimSpace(st.DisplayName) != "" {
					return strings.TrimSpace(st.DisplayName)
				}
			}
		}
	}
	return core.ModelDisplayName(model)
}
