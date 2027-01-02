// Package daemon is the host: it executes the core's intents and records what
// happened. Every event is committed before the next intent runs.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"zmora/internal/core"
	"zmora/internal/embed"
	"zmora/internal/hand"
	"zmora/internal/learn"
	"zmora/internal/memory"
	"zmora/internal/model"
	"zmora/internal/refusal"
	"zmora/internal/skill"
	"zmora/internal/store"
)

type Config struct {
	DataDir string
	// HandGrace is how long an unreachable hand is waited for.
	HandGrace time.Duration
	// ApprovalWait and Notify, given on the command line, win over the settings.
	ApprovalWait time.Duration
	Notify       []string // command that gets each notice as JSON on stdin
	// Settings hold people, providers and budgets. Usually it is also what makes
	// the model calls.
	Settings *model.Router
	// Build is this program's version, recorded in the log when it changes.
	Build core.Build
}

const (
	callPoll     = 500 * time.Millisecond // backs off to this
	accountCheck = 10 * time.Minute
	serverCheck  = 10 * time.Second
)

type Engine struct {
	codes    codes     // to sign in on a phone
	pair     pairCodes // to pair a messaging channel conversation
	refusals channelRefusals
	knocks   knocks        // devices that ask to sign in
	access   *accountStore // passkeys, linked services, recovery codes, invites
	cfg      Config
	store    *store.Store
	model    model.Models
	hand     *hand.Client
	lock     *os.File

	// admission is held from checking a brief until its task exists. Always
	// taken before mu.
	admission sync.Mutex
	giving    sync.Mutex                        // over the store of attached files
	talk      sync.Mutex                        // one thing said at a time; always before admission
	agentAt   func(AgentAsk) (AgentMade, error) // set by Web, which holds the keys
	workAt    func(WorkAsk) (WorkMade, error)
	agentsAll func() []APIKey
	// probeOpen proves a no-key API reads without one; nil is tryAccount.
	// Tests stand in for the public internet, which a loopback server is not.
	probeOpen func(ctx context.Context, person string, c model.Connection, test string) (int, error)
	// probePIMFn signs in to a mail/calendar/contacts account once at
	// connect time; nil is the real sign-in. Tests stand in for servers
	// that are not on a public address.
	probePIMFn func(ctx context.Context, c model.Connection, key string) error
	// pendingPlugins are candidates waiting on an install card, by call id.
	pendingPlugins map[string]core.Plugin
	allowance      sync.Mutex // one brief of an agent at a time; always before admission
	accounts       sync.Mutex // one recordAccounts at a time, so a warning is given once
	renewing       sync.Mutex // one sign-in renewed at a time
	mu             sync.Mutex
	tasks          map[string]core.Task
	halted         *core.Halted
	recovered      atomic.Bool // this start has written its recovery report
	pauses         []pause
	notices        []NoticeItem
	calling        map[string]context.CancelFunc // model calls in flight, by task
	embedding      map[string]embedState         // people whose embedding model failed a moment ago
	localEmbed     *embed.Model                  // the built-in bge-small, once fetched and loaded
	localEmbedWhy  string                        // why it is not ready yet, for the Providers page
	localEmbedWait time.Time                     // fetch retry rests until
	tried          map[string]core.ModelTried    // how models did, by trialKey
	trying         map[string]bool
	routes         map[string]string            // person and tier -> provider it runs on, if not the first choice
	told           map[string]bool              // warnings that are given once
	busy           map[string]int               // provider -> tasks on it now
	busyModel      map[string]int               // provider/model -> tasks on it now (per-model slots)
	promptFirst    map[string]model.Composition // tier -> last first call's body composition
	driveErrs      map[string]driveErr          // task -> why driving it last failed, and when to retry
	born           time.Time
	seen           map[string]string    // person -> when they last signed in
	seenAgent      map[string]time.Time // seat id -> last inbox poll/heartbeat
	schedules      map[string]core.Schedule
	grants         map[string]*core.Grant    // always-allows, by id
	modes          map[string]core.ModeSet   // approve all and YOLO, by person
	chats          map[string]chatPrefs      // slash choices, by person and chat
	chatVis        map[string]string         // hidden/archived chats, by person and chat
	refusalLast    map[string]refusal.Report // last refusal test, by person
	refusalRunning map[string]bool
	yoloNoted      map[string]string // person -> the YOLO Until whose end is already in the record

	cardMu   sync.Mutex
	cards    map[string]*Card       // open in a chat, by call; not in the log: a restart shows them again
	waitedOn map[string]int64       // ms a call waited on its cards
	added    map[string][]core.Tool // tools a card brought to a call: an account connected on it
	cardTick atomic.Int64           // cards changed; the web UI watches it with seq
	pk       passkeyState           // who was asked for a passkey, and where the address leads
	shared   sharedWork             // what agents from outside share out among themselves

	read    map[string]int             // tasks that read an episode for facts, or are at it
	handed  map[string]int             // tasks that were given it
	readers map[string][]string        // what each of those tasks counts for in read
	answers map[string]bool            // finished jobs whose answer was not used yet
	applied map[string]core.JobApplied // and those whose was

	learned       *learn.State // the skill library and what was proposed for it
	libraryErr    error        // the log says something the library does not allow
	memory        *memory.Index
	unfolded      error  // why the index is behind the log
	IndexAside    string // says where an index that could not be used went, at start
	skillProblems []skill.Problem
	kbMu          sync.Mutex          // over kbClaims
	kbClaims      map[string][]string // stale-version claims by note fingerprint; platform asks often

	// booking is held from choosing a provider until the call is in the log, so
	// two calls cannot both take the last of a budget.
	booking sync.Mutex

	racing  sync.Mutex    // held while one of several attempts starts its last check
	tidying sync.Mutex    // one round of archiving at a time
	control sync.Mutex    // one emergency stop or resume at a time
	tell    chan struct{} // a notice is waiting
	seq     atomic.Int64  // last event; the web UI watches it
	hands   *handBook     // those on other machines; hand is the first
	live    liveReads     // of running commands' output, for who looks

	// killAfter is a crash-test hook: die like kill -9 after this many commits.
	killAfter int

	kick chan struct{}
	fail context.CancelCauseFunc
	life context.Context // ends with Run; set before recovered is
	wg   sync.WaitGroup
}

// Open takes the data directory's lock and rebuilds all state from the log.
func Open(cfg Config, m model.Models, h *hand.Client) (*Engine, error) {
	lock, err := Lock(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "zmora.db"))
	if err != nil {
		lock.Close()
		return nil, err
	}
	if cfg.HandGrace <= 0 {
		cfg.HandGrace = time.Minute
	}
	killAfter, _ := strconv.Atoi(os.Getenv("ZMORA_TEST_KILL_AFTER_COMMITS"))
	e := &Engine{cfg: cfg, store: st, model: m, hand: h, lock: lock, calling: map[string]context.CancelFunc{},
		routes: map[string]string{}, embedding: map[string]embedState{}, tried: map[string]core.ModelTried{}, trying: map[string]bool{}, born: time.Now(), told: map[string]bool{}, busy: map[string]int{}, busyModel: map[string]int{}, promptFirst: map[string]model.Composition{}, seen: map[string]string{}, schedules: map[string]core.Schedule{}, grants: map[string]*core.Grant{},
		cards: map[string]*Card{}, waitedOn: map[string]int64{}, added: map[string][]core.Tool{}, pendingPlugins: map[string]core.Plugin{},
		read: map[string]int{}, handed: map[string]int{}, readers: map[string][]string{}, answers: map[string]bool{}, applied: map[string]core.JobApplied{},
		killAfter: killAfter, kick: make(chan struct{}, 1), tell: make(chan struct{}, 1)}
	e.learned = learn.NewState()
	e.access = openAccounts(cfg.DataDir)
	if e.hands, err = openHands(cfg.DataDir); err == nil {
		err = CheckLog(st)
	}
	if err == nil {
		err = e.openIndex(false)
	}
	if err == nil {
		e.tasks, err = st.Rebuild(e.observe)
	}
	if err == nil {
		err = errors.Join(e.libraryErr, e.restoreLibrary())
	}
	if err == nil {
		err = e.syncSkills()
	}
	if err != nil {
		e.Close()
		return nil, err
	}
	return e, nil
}

// Lock makes sure one process at a time writes to a data directory. The kernel
// releases it when the process dies, however it dies.
func Lock(dir string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Join(dir, "artifacts"), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("another daemon is using %s", dir)
	}
	return f, nil
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000000Z") }

// seqWords is what a page carries and what /seq answers, in the same words:
// a page that has just loaded must not look out of date to itself.
func (e *Engine) seqWords() string { return fmt.Sprintf("%d.%d", e.seq.Load(), e.cardTick.Load()) }

func (e *Engine) commit(typ, profile, taskID string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ev := core.Event{TS: now(), Profile: profile, TaskID: taskID, Type: typ, Payload: b}
	e.mu.Lock()
	defer e.mu.Unlock()
	if taskID == "" {
		return e.append(ev)
	}
	if e.halted != nil && (typ == core.EvTaskDispatched || typ == core.EvModelRequested || typ == core.EvToolStarted) {
		return errHalted // checked here so that nothing slips in beside the stop
	}
	t, err := core.Apply(e.tasks[taskID], ev)
	if err != nil {
		return rejected{err}
	}
	if ev.Seq, err = e.store.Append(ev, &t); err != nil {
		return err
	}
	e.tasks[taskID] = t
	e.observe(ev, t)
	if t.Spec.External && (typ == core.EvTaskCreated ||
		typ == core.EvTaskResolved && t.State == core.StateQueued) {
		// New inbox work, or a question answered: tell the outside
		// agent work is in its inbox.
		go e.pingExternal(t)
	}
	e.testKill()
	if t.Terminal() && !t.Spec.Chat && usesBrowser(t) {
		go e.endBrowser(t)
	}
	return errors.Join(e.libraryErr, e.retain(t))
}

// append logs an event that belongs to no task. Needs mu.
func (e *Engine) append(ev core.Event) (err error) {
	if ev.Seq, err = e.store.Append(ev, nil); err != nil {
		return err
	}
	e.observe(ev, core.Task{})
	e.testKill()
	return e.libraryErr
}

func (e *Engine) testKill() {
	if e.killAfter > 0 {
		if e.killAfter--; e.killAfter == 0 {
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
			select {}
		}
	}
}

func (e *Engine) Task(id string) (core.Task, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, ok := e.tasks[id]
	return t, ok
}

// soFar is a task with what its helpers cost up to now. Its record has that only once
// they have ended. For showing; no limit is held against it.
func (e *Engine) soFar(t core.Task) core.Task {
	if n := len(t.Steps); n > 0 && !t.Terminal() && t.Steps[n-1].Returned == nil {
		for _, c := range t.Steps[n-1].Children {
			if k, ok := e.Task(c.ID); ok && !c.Board {
				k = e.soFar(k)
				t.ChildCost += k.Usage.CostUSD + k.ChildCost
				t.ChildEstimated = t.ChildEstimated || k.Usage.Estimated || k.ChildEstimated
			}
		}
	}
	return t
}

// Tasks returns all tasks, oldest first.
func (e *Engine) Tasks() []core.Task {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]core.Task, 0, len(e.tasks))
	for _, t := range e.tasks {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt < out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (e *Engine) wake() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

type RecoveryItem struct {
	TaskID string `json:"task_id"`
	Goal   string `json:"goal"`
	Found  string `json:"found"`
	Action string `json:"action"`
	CallID string `json:"call_id,omitempty"`
}

type Recovery struct {
	CleanStop bool           `json:"clean_stop"`
	Halted    *core.Halted   `json:"halted,omitempty"` // the emergency stop is still on
	Queued    int            `json:"queued"`
	Items     []RecoveryItem `json:"items"`
}

// lastRecovery is the report of this start, or nil while it is being made. The one
// of an earlier start would say what is no longer true, such as a clean stop.
func (e *Engine) lastRecovery() (*core.Event, error) {
	if !e.recovered.Load() {
		return nil, nil
	}
	return e.store.LastOf(core.EvSystemRecovered)
}

func (e *Engine) recover(ctx context.Context) (Recovery, error) {
	r := Recovery{Items: []RecoveryItem{}, Halted: e.Halted()}
	started, err := e.store.LastOf(core.EvSystemStarted)
	if err != nil {
		return r, err
	}
	stopped, err := e.store.LastOf(core.EvSystemStopped)
	if err != nil {
		return r, err
	}
	r.CleanStop = started == nil || (stopped != nil && stopped.Seq > started.Seq)
	for _, t := range e.Tasks() {
		it := RecoveryItem{TaskID: t.ID, Goal: t.Spec.Goal}
		switch {
		case t.State == core.StateQueued:
			r.Queued++
			continue
		case t.State == core.StateBlocked && t.Reason == core.ReasonMayHaveRun:
			it.Found, it.Action = "command may have run", "waiting for your decision"
			it.CallID = slotCallID(t, core.CallLost)
		case t.State == core.StateWaiting:
			it.Found, it.Action = "waiting for your approval", "still waiting"
			if in, ok := core.Next(t).(core.AwaitDecision); ok {
				it.CallID = in.Approval.CallID
			}
		case t.State != core.StateRunning && !core.Active(t):
			continue
		default:
			switch in := core.Next(t).(type) {
			case core.CallModel:
				if in.Request.Duplicate {
					it.Found, it.Action = "model call cut off", "asking again; the first call may also be charged"
				} else {
					it.Found, it.Action = "between steps", "continuing"
				}
			case core.StartTool:
				it.Found, it.Action, it.CallID = "command not started", "starting it", in.Call.CallID
			case core.AwaitTool:
				it.CallID = in.Call.CallID
				it.Found, it.Action = e.probe(ctx, t, in.Call)
			case core.StopTool:
				it.Found, it.Action, it.CallID = "killed while a command ran", "stopping it", in.Call.CallID
			case core.AwaitChildren:
				it.Found, it.Action = "waiting for delegated tasks", "still waiting"
			default:
				it.Found, it.Action = "between steps", "continuing"
			}
		}
		r.Items = append(r.Items, it)
	}
	return r, nil
}

func (e *Engine) probe(ctx context.Context, t core.Task, c core.Call) (found, action string) {
	if core.IsHostTool(c.Tool) {
		return "a step on this machine, such as an update or a restart", "asking the helper how it went, without doing it again"
	}
	if core.IsInside(c.Tool) {
		return "looking something up or writing a note", "finishing it"
	}
	h, err := e.handByID(t.Spec.Hand)
	if err != nil {
		return "the machine it ran on was removed; the command may have run", "asking you"
	}
	st, err := h.Client.Get(ctx, c.CallID)
	var never hand.ErrNeverSeen
	switch {
	case errors.As(err, &never) && never.Ledger == c.Ledger:
		return "command never reached the hand", "starting it"
	case errors.As(err, &never):
		return "the hand's records were replaced; command may have run", "asking you"
	case err != nil && !h.First:
		return "the machine " + h.Name + " is unreachable", "waiting for it, then asking you"
	case err != nil:
		return "hand unreachable", "waiting for it, then asking you"
	case st.State == hand.Running:
		return "command still running", "reattached"
	case st.State == hand.Lost:
		return "the command runner restarted; the command may have run", "asking you"
	}
	return "command finished while the daemon was down", "collecting its result"
}

// Run drives tasks until ctx ends or an event cannot be persisted.
func (e *Engine) Run(parent context.Context) error {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	e.fail, e.life = cancel, ctx

	rec, err := e.recover(ctx)
	if err != nil {
		return err
	}
	if err := e.recordBuild(); err != nil {
		return err
	}
	e.leadsSeen() // where its address leads, before the first page sends anybody there
	if err := e.commit(core.EvSystemStarted, "system", "", map[string]int{"pid": os.Getpid()}); err != nil {
		return err
	}
	if err := e.commit(core.EvSystemRecovered, "system", "", rec); err != nil {
		return err
	}
	if err := e.endRaces(); err != nil {
		return err
	}
	if err := e.endOrphans(); err != nil { // helpers left asking after their parent ended, incl. before an update
		return err
	}
	e.recovered.Store(true)
	debug.FreeOSMemory() // reading the log needs more than keeping its result

	if err := e.restoreProviders(ctx); err != nil {
		return err
	}
	e.tryFreeAll() // an untested free memory reader tests itself, as its card promises
	for _, work := range []func(context.Context) error{e.notify, e.watchAccounts, e.watchServers, e.runSchedules, e.tidyDaily, e.backUpDaily, e.sampleHourly, e.useAnswers, e.embedMemory, e.watchHands, e.nudges, e.resumeHostJob, e.watchModes, e.watchStale, e.watchClaims, e.watchChannels} {
		e.wg.Go(func() {
			if err := work(ctx); err != nil && ctx.Err() == nil {
				cancel(err)
			}
		})
	}

	driving := map[string]seat{}
	caps := func(provider, model string) (int, int) {
		mc, _ := e.model.ModelCap(provider, model)
		return e.model.Slots(provider), mc
	}
	fair := newShare()
	finished := make(chan string, 64)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		var could []candidate
		for _, t := range byPriority(e.Tasks()) {
			if _, on := driving[t.ID]; on || !e.ready(t) {
				continue
			}
			x, next := candidate{t: t, tier: t.Tier, provider: "-"}, core.Next(t)
			_, asks := next.(core.CallModel)
			if _, role := e.question(t, next); role != "" && t.State == core.StateRunning {
				x.tier, asks = role, true
			}
			if t.State == core.StateQueued {
				x.tier, x.why = e.startsOn(t)
			}
			if t.State == core.StateQueued || (asks && e.limit(t, next) == nil) {
				// A queued task whose first model is saturated spills
				// to a sibling model of the same provider with room
				// (per-model slots); a running task keeps its seat.
				c, note, err := e.model.ChooseSpill(t, x.tier, e.store.Spent,
					t.State == core.StateQueued,
					func(provider, model string) bool {
						return fair.full(provider, model, caps)
					})
				var no *model.Unavailable
				if errors.As(err, &no) && no.Hold && !passing(x.tier) {
					if err := e.hold(t, no.Why); err != nil {
						e.noteDriveErr(t.ID, err)
					}
					continue
				}
				if err == nil {
					x.provider, x.model, x.note = c.Provider, c.Model, note
					if note != "" && !strings.HasPrefix(note, "waiting ") {
						x.why += "; " + note
					}
				} // else the task will say why it cannot go on
			}
			could = append(could, x)
		}
		tools := map[string][]core.Tool{} // of each hand, asked once each time round
		for ctx.Err() == nil {
			x, ok := fair.next(&could, caps)
			if !ok {
				break
			}
			t := x.t
			err := e.unhold(t)
			if err == nil && t.State == core.StateQueued {
				if _, ok := tools[t.Spec.Hand]; !ok {
					tools[t.Spec.Hand] = e.toolsOf(ctx, t)
				}
				err = e.commit(core.EvTaskDispatched, t.Profile, t.ID, core.Dispatched{Tier: x.tier, Reason: x.why, Tools: e.pluginTools(t, e.accountTools(t, tools[t.Spec.Hand])), Ask: e.asks(withTier(t, x.tier)),
					Small: e.cfg.Settings.Config().SmallFor(t.Profile), NoDeep: e.cfg.Settings.Config().StandIn(t.Profile, core.TierDeep) != "",
					Judge: e.judges(t, x.tier)})
			}
			var late rejected
			if err == errHalted || errors.As(err, &late) { // stopped or killed just now
				continue
			} else if err != nil {
				e.noteDriveErr(t.ID, err)
				continue
			}
			at := seat{x.provider, x.model, t.Profile}
			driving[t.ID] = at
			fair.take(at)
			e.setBusy(at, fair)
			e.wg.Add(1)
			go func() {
				defer e.wg.Done()
				if err := e.drive(ctx, t.ID, at); err != nil && ctx.Err() == nil {
					e.noteDriveErr(t.ID, err)
				} else {
					e.clearDriveErr(t.ID)
				}
				select {
				case finished <- t.ID:
				case <-ctx.Done():
				}
			}()
		}
		// Whatever could not start is waiting for a model slot, not
		// running: mark it held so the board, the timeline and platform
		// say queued, and unhold records how long the queue wait was.
		// Without this, eight admitted helpers with four slots looked
		// like eight running.
		for _, x := range could {
			if x.provider == "-" || x.t.Held != "" {
				continue
			}
			why := fmt.Sprintf("waiting for a free model slot: %d of %d in use", fair.used[x.provider], max(1, e.model.Slots(x.provider)))
			if mc, ok := e.model.ModelCap(x.provider, x.model); ok {
				why = fmt.Sprintf("waiting for a free %s slot: %d of %d in use", x.model, fair.usedM[modelKey(x.provider, x.model)], mc)
			}
			if x.note != "" {
				why = x.note // the gate's reason beats the slot count
			}
			if err := e.hold(x.t, why); err != nil {
				e.noteDriveErr(x.t.ID, err)
			}
		}
		select {
		case id := <-finished:
			at := driving[id]
			fair.leave(at)
			e.setBusy(at, fair)
			delete(driving, id)
		case <-e.kick:
		case <-tick.C:
		case <-ctx.Done():
		}
	}
	e.wg.Wait()
	cause := context.Cause(ctx)
	if parent.Err() != nil { // asked to stop
		return e.commit(core.EvSystemStopped, "system", "", struct{}{})
	}
	return cause
}

func (e *Engine) Close() {
	if e.memory != nil {
		e.memory.Close()
	}
	e.store.Close()
	e.lock.Close()
}

// ready reports whether driving the task would do anything. A task waiting for
// children or a person holds no slot, or it could starve others.
// driveErr is a task whose driving failed: the error, and when it may be
// tried again. Driving used to cancel the whole run on any error — one
// task's failed commit took the daemon down, systemd restarted it, and
// clients saw connection refused for seconds after a task started, then
// the parent completed as if nothing had happened (measured live). A
// task's error is that task's: it is logged, shown on platform, and the
// task retries after a pause instead of hot-looping or killing the host.
type driveErr struct {
	Task  string `json:"task"`
	Why   string `json:"why"`
	Since string `json:"since"`
	until time.Time
}

func (e *Engine) noteDriveErr(id string, err error) {
	log.Printf("zmora: driving task %s failed, will retry: %v", id, err)
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.driveErrs == nil {
		e.driveErrs = map[string]driveErr{}
	}
	e.driveErrs[id] = driveErr{Task: id, Why: err.Error(), Since: stamp(time.Now()),
		until: time.Now().Add(5 * time.Second)}
}

func (e *Engine) clearDriveErr(id string) {
	e.mu.Lock()
	delete(e.driveErrs, id)
	e.mu.Unlock()
}

// driveErrors lists tasks currently backed off after a driving failure.
func (e *Engine) driveErrors() []driveErr {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []driveErr
	for _, d := range e.driveErrs {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b driveErr) int { return strings.Compare(a.Task, b.Task) })
	return out
}

func (e *Engine) ready(t core.Task) bool {
	if t.Spec.External {
		return false // waits in an external seat's inbox; no model here runs it
	}
	e.mu.Lock()
	backoff := e.driveErrs[t.ID].until
	e.mu.Unlock()
	if time.Now().Before(backoff) {
		return false // driving it just failed; see noteDriveErr
	}
	in := core.Next(t)
	if e.Halted() != nil && !settles(in) {
		return false
	}
	switch in := in.(type) {
	case core.StartTool:
		if wait, lost := e.outrun(t); in.Call.Verify && wait && !lost {
			return false
		}
	case core.AwaitDecision:
		return !time.Now().Before(at(in.Approval.ExpiresAt)) || e.orphaned(t)
	case core.Wait:
		return t.State == core.StateQueued
	case core.AwaitChildren:
		return e.childrenSettled(in.Children) || time.Now().After(e.deadline(t)) || e.orphaned(t)
	}
	return true
}

// settles reports whether an intent only records how something ended. Those go
// on under the emergency stop.
func settles(in core.Intent) bool {
	switch in.(type) {
	case core.AwaitTool, core.StopTool, core.AwaitDecision:
		return true
	}
	return false
}

// limit says why a task must not start anything more. An answer that is already
// in still goes through the gate.
func (e *Engine) limit(t core.Task, in core.Intent) *core.Emit {
	switch in := in.(type) {
	case core.CallModel, core.Delegate, core.AwaitChildren, core.RequestApproval, core.AskJudge:
	case core.StartTool:
		if in.Call.Verify {
			return nil
		}
		// A single call that a model just asked for still starts, as it
		// always has; the next model call is where the budget stops it.
		// A batch is several calls for one reply, so its starts are
		// checked against the deadline like a model call is.
		if s := t.Steps[len(t.Steps)-1]; len(s.Also) == 0 {
			return nil
		}
	default:
		return nil
	}
	b := core.Blocked{Partial: core.Partial(t)}
	switch {
	case e.orphaned(t):
		b.Reason, b.Detail = core.ReasonParentEnded, "the task that asked for this has stopped"
		return &core.Emit{Type: core.EvTaskBlocked, Payload: b}
	case time.Now().After(e.deadline(t)):
		b.Reason, b.Detail = core.ReasonBudget, fmt.Sprintf("ran for more than %d s", t.Spec.Budget.MaxWallSeconds)
		return &core.Emit{Type: core.EvBudgetExceeded, Payload: b}
	}
	return nil
}

// finishWords settles the words a task ends with. A task that blocked and was
// retried gets the record's own line (version, routes, cost) under its
// summary, so nothing in the final report rests on what the model remembered
// from before the block. And when rewriting a stale summary is what failed —
// the model, its provider, or the budget for one more call — the task
// completes with the deterministic record instead of blocking on words, or
// worse, keeping the stale ones. The work already passed its gate and
// verification; core checks that, and that the evidence and files are the
// stale step's own.
func (e *Engine) finishWords(t core.Task, in core.Emit) core.Emit {
	switch in.Type {
	case core.EvTaskCompleted:
		if p, ok := in.Payload.(core.Completed); ok {
			if line := e.recordLine(t); line != "" && !strings.HasSuffix(p.Summary, line) {
				p.Summary += line
				in.Payload = p
			}
		}
	case core.EvTaskBlocked, core.EvBudgetExceeded:
		b, ok := in.Payload.(core.Blocked)
		if !ok || (b.Reason != core.ReasonModel && b.Reason != core.ReasonProvider && in.Type != core.EvBudgetExceeded) {
			return in
		}
		if old, ok := core.StaleProven(t); ok {
			return core.Emit{Type: core.EvTaskCompleted, Payload: core.Completed{
				Summary: e.deterministicSummary(t), Evidence: old.Evidence, Artifacts: old.Artifacts}}
		}
	}
	return in
}

// withTier is t as it will be once dispatched on tier, for decisions
// (asks) that depend on the tier before the dispatch event lands.
func withTier(t core.Task, tier string) core.Task { t.Tier = tier; return t }

// drive runs one task until it waits, ends, or needs a slot of another provider.
func (e *Engine) drive(ctx context.Context, id string, seatAt seat) error {
	provider := seatAt.provider
	for ctx.Err() == nil {
		t, _ := e.Task(id)
		emit := func(typ string, p any) error { return e.commit(typ, t.Profile, id, p) }
		var err error
		next := core.Next(t)
		if e.Halted() != nil && !settles(next) {
			return nil
		}
		if stop := e.limit(t, next); stop != nil {
			next = *stop
		}
		if key, role := e.question(t, next); key != "" {
			if err = e.ask(ctx, id, provider, key, role, emit); err == errElsewhere {
				return nil
			}
			next = nil // look again
		}
		if in, ok := next.(core.Emit); ok {
			next = e.finishWords(t, in)
		}
		switch in := next.(type) {
		case core.Wait:
			return nil
		case core.Emit:
			if err = emit(in.Type, in.Payload); err == nil && in.Type == core.EvTaskEscalated {
				return nil // it needs a slot of the new tier
			} else if err == nil && in.Type == core.EvTaskCompleted {
				if err = e.endRace(t); err == nil {
					err = e.endOrphans()
				}
			} else if err == nil && in.Type == core.EvBudgetExceeded {
				// Mid-task budget block: fall through to the free tier
				// instead of stopping, when core and the router allow.
				var moved bool
				if moved, err = e.budgetDown(id, emit); err == nil && moved {
					return nil // it needs a slot of the new tier
				} else if err == nil {
					err = e.endOrphans()
				}
			} else if err == nil && in.Type == core.EvTaskBlocked {
				err = e.endOrphans() // blocked after its parent moved on: do not leave it asking
			}
		case core.Delegate:
			err = e.delegate(t, in, emit)
		case core.AwaitChildren:
			if !e.childrenSettled(in.Children) {
				return nil
			}
			err = emit(core.EvTaskReturned, core.Returned{Step: in.Step, Results: e.results(in.Children)})
		case core.CallModel:
			if e.passkeyFirst(ctx, t) {
				continue // it waited for a card: look at the task again
			}
			if err = e.callModel(ctx, id, seatAt, in.Request, emit); err == errElsewhere {
				return nil
			}
		case core.StartTool:
			if core.IsInside(in.Call.Tool) {
				err = emit(core.EvToolStarted, core.ToolStarted{CallID: in.Call.CallID, Hand: "zmora", Ledger: "-"})
				break
			}
			at, err := e.handFor(t)
			if err != nil {
				err = emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonHand, Detail: "nothing was started: " + err.Error()})
				break
			}
			var h hand.Hello
			err = e.reach(ctx, func() (err error) { h, err = at.Client.Hello(ctx); return err })
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				err = emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonHand, Detail: "nothing was started: " + e.onHand(at, err)})
				break
			}
			if why := e.exposed(at.Client, h.Dir); why != nil {
				err = emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonHand, Detail: "nothing was started: " + why.Error()})
				break
			}
			start := func() error {
				return emit(core.EvToolStarted, core.ToolStarted{CallID: in.Call.CallID, Hand: h.Name, Ledger: h.Ledger})
			}
			if t.Spec.Race == "" || !in.Call.Verify {
				err = start()
				break
			}
			var went bool
			if went, err = e.startCheck(t, start); !went && err == nil {
				return nil
			}
		case core.AwaitTool:
			err = e.awaitBatch(ctx, t, in.Call, emit)
		case core.StopTool:
			err = e.awaitBatch(ctx, t, in.Call, emit)
		case core.RequestApproval:
			err = e.requestApproval(ctx, t, in.Call, emit)
		case core.AwaitDecision:
			if time.Now().Before(at(in.Approval.ExpiresAt)) && !e.orphaned(t) {
				return nil
			}
			err = e.expire(t, in.Approval, emit)
		case core.CheckArtifacts:
			err = e.checkArtifacts(ctx, id, in, emit)
		}
		if err != nil {
			// A person was faster: the task was killed, or the approval that was
			// about to expire was answered. Look again.
			var late rejected
			now, _ := e.Task(id)
			if err == errHalted || (errors.As(err, &late) && (now.State == core.StateKilled || t.State == core.StateWaiting)) {
				continue
			}
			return err
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-time.After(d):
	case <-ctx.Done():
	}
}

// reach retries f until it works or the hand has been away for the grace period.
func (e *Engine) reach(ctx context.Context, f func() error) error {
	deadline := time.Now().Add(e.cfg.HandGrace)
	for {
		err := f()
		if err == nil || ctx.Err() != nil || time.Now().After(deadline) {
			return err
		}
		sleep(ctx, callPoll)
	}
}

// settle hands over a call if the ledger has never seen it, then waits for it to
// end, stopping it once stop gives a reason. It returns why the outcome is unknown
// when it cannot be known.
func (e *Engine) settle(ctx context.Context, at handRef, callID, ledger string, req hand.Request, stop func() string) (hand.Status, string) {
	lastSeen := time.Now()
	poll := 20 * time.Millisecond
	h := at.Client
	for ctx.Err() == nil {
		st, err := h.Get(ctx, callID)
		var never hand.ErrNeverSeen
		if errors.As(err, &never) {
			if never.Ledger != ledger {
				return st, "the hand's call records were replaced"
			}
			// Same ledger, no record: the command has not run. Starting is
			// idempotent by id, so a lost reply is harmless.
			// Stopping it instead makes the hand refuse a late copy of it.
			if why := stop(); why != "" {
				st, err = h.Stop(ctx, callID, why)
			} else {
				st, err = h.Start(ctx, callID, req)
			}
		}
		if err != nil {
			if time.Since(lastSeen) > e.cfg.HandGrace {
				return st, fmt.Sprintf("%s for %s: %v", e.unreachable(at), e.cfg.HandGrace, err)
			}
		} else {
			lastSeen = time.Now()
			switch st.State {
			case hand.Running:
				if why := stop(); why != "" {
					h.Stop(ctx, callID, why) // the next poll sees how it ended
				}
			case hand.Lost:
				return st, st.Error
			default:
				return st, ""
			}
		}
		sleep(ctx, poll)
		poll = min(2*poll, callPoll)
	}
	return hand.Status{}, ""
}

// slotCallID is the id of the last step's call in a state, any slot of a batch.
func slotCallID(t core.Task, state string) string {
	if len(t.Steps) == 0 {
		return ""
	}
	for _, c := range t.Steps[len(t.Steps)-1].Calls() {
		if c != nil && c.State == state {
			return c.CallID
		}
	}
	return ""
}

// awaitBatch waits for a call, and for the read-only calls of its batch that
// started with it, all at once: that is where a batch actually runs in
// parallel. Each call still gets its own finished event as it ends (commit
// serializes them); the results reach the model in ask order whatever order
// they finished in. A barrier call is never in a started batch with others
// (core.StartedBatch), and a killed task's started calls are all stopped
// together rather than one being left running while another is waited on.
func (e *Engine) awaitBatch(ctx context.Context, t core.Task, c core.Call, emit func(string, any) error) error {
	batch := core.StartedBatch(t)
	if len(batch) < 2 {
		return e.await(ctx, t, c, emit)
	}
	errs := make([]error, len(batch))
	var wg sync.WaitGroup
	for i, call := range batch {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = e.await(ctx, t, call, emit)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) await(ctx context.Context, t core.Task, c core.Call, emit func(string, any) error) error {
	if why := e.revokedRefusal(t, c); why != "" {
		return emit(core.EvToolFinished, core.ToolFinished{CallID: c.CallID, State: "failed", ExitCode: -1,
			Output: why, OutputSize: int64(len(why)), Refused: []string{c.Tool + ": full access revoked mid-task"}})
	}
	if core.IsInside(c.Tool) {
		if now, _ := e.Task(t.ID); now.State == core.StateKilled {
			return emit(core.EvToolFinished, core.ToolFinished{CallID: c.CallID, State: core.Interrupted, Output: "the task was killed"})
		}
		fin := e.inside(ctx, t, c)
		if ctx.Err() != nil {
			// Zmora is stopping (an update stops it, too): what was cut short is no
			// answer. The call runs again after the restart and finds its own work.
			return nil
		}
		return e.finished(fin, emit)
	}
	if out, own := e.answerOwnWebGet(ctx, t, c); own {
		// Zmora's own address: answered from the record, never fetched (ownurl.go).
		fin := core.ToolFinished{CallID: c.CallID, State: "done", Output: out, OutputSize: int64(len(out))}
		return e.finished(fin, emit)
	}
	var files []core.File
	if c.Approval != nil {
		files = c.Approval.Files
	}
	req := hand.NewRequest(c.Tool, c.Class, c.Command, c.Input, files...)
	req.Task, req.Write, req.Dir = t.ID, core.Writable(t.Spec), t.Spec.Folder
	req.Trusted, req.Sandboxed = e.trustedNow(t), !e.trustedNow(t)
	req.Copy, req.Land = t.Spec.OwnCopy, t.Spec.OwnCopy && c.Verify
	e.withKey(ctx, t, c, &req)
	e.withPlugin(t, c, &req)
	if core.IsBrowser(c.Command) {
		req.Browser = e.browserKey(t)
	}
	e.keepOut(t, &req)
	req.Busy = e.othersWrite(t)
	if core.Small(t.Tier) {
		req.Spare = &hand.Spare{Asked: t.Spec.Goal + "\n" + t.Spec.Brief}
		if at, err := time.Parse(time.RFC3339Nano, t.CreatedAt); err == nil {
			req.Spare.Since = at.UnixNano()
		}
	}
	began := time.Now()
	at, err := e.handByID(t.Spec.Hand)
	if err != nil {
		return emit(core.EvToolLost, core.ToolLost{CallID: c.CallID, Reason: "the machine it was given to was removed"})
	}
	if !core.IsBrowser(c.Command) {
		req.Given = e.bring(ctx, at, t)
	}
	st, unknown := e.settle(ctx, at, c.CallID, c.Ledger, req, func() string {
		if why := e.stopReason(t.ID, c.Verify, began); why != "" {
			return why
		}
		if e.revokedRefusal(t, c) != "" {
			return "full access was taken away while this was running"
		}
		now, err := e.handByID(t.Spec.Hand) // who may use it can change while it runs
		if err != nil {
			return err.Error()
		}
		if err := e.mayUse(t.Profile, now); err != nil {
			return err.Error()
		}
		return ""
	})
	if ctx.Err() != nil {
		return nil
	}
	if unknown != "" {
		return emit(core.EvToolLost, core.ToolLost{CallID: c.CallID, Reason: unknown})
	}
	if hand.NotTaken(st.Error) {
		id, base, _ := core.AccountOf(c.Command)
		e.keyRefused(t.Profile, id, base)
	}
	fin := core.ToolFinished{CallID: c.CallID, State: st.State, ExitCode: st.ExitCode, Output: st.Output, OutputSize: st.OutputSize, Refused: st.Refused, Notes: st.Notes, Kept: st.Kept}
	if interrupted(st) {
		fin.State = core.Interrupted
	}
	if err := e.shorten(&fin, core.InlineOutput, core.OutputPath(c.CallID)); err != nil {
		return err
	}
	if st.Error != "" {
		fin.Output += "\n[" + st.Error + "]"
	}
	return emit(core.EvToolFinished, fin)
}

// finished logs the result of a tool the harness ran. A task cannot open the
// full text of those afterwards, so it gets more of it at once.
func (e *Engine) finished(fin core.ToolFinished, emit func(string, any) error) error {
	if err := e.shorten(&fin, 6*core.InlineOutput, ""); err != nil {
		return err
	}
	return emit(core.EvToolFinished, fin)
}

// shorten keeps the ends. file is where the task finds the full text, and the note on it
// comes last, with the command to use. Told in the middle and only by name, a local
// model searched the file in 76 of 96 tries; this way in 94.
func (e *Engine) shorten(fin *core.ToolFinished, limit int, file string) error {
	if len(fin.Output) <= limit {
		return nil
	}
	path := filepath.Join(e.cfg.DataDir, "artifacts", fin.CallID+".out")
	if err := os.WriteFile(path, []byte(fin.Output), 0o600); err != nil {
		return err
	}
	fin.Artifact = path
	fin.Output = ends(fin.Output, limit, fin.OutputSize) + whereAll(file, fin.OutputSize)
	return nil
}

func ends(out string, limit int, size int64) string {
	return strings.ToValidUTF8(out[:limit/2], "") +
		fmt.Sprintf("\n[... %d bytes in total; the middle is left out ...]\n", size) +
		strings.ToValidUTF8(out[len(out)-limit/2:], "")
}

func whereAll(file string, size int64) string {
	if file == "" {
		return ""
	}
	return fmt.Sprintf("\n[These are only the first and last lines of %d bytes. All of it is in the file %s. To find something in it, use shell: grep -n \"WORD\" %s]", size, file, file)
}

// shownOutput is how much of an output a model above the helpers tier sees. The log
// keeps core.InlineOutput; the rest is read from the full copy. Shown only 4 KB, a
// large model read two files of 10 KB in five steps.
const shownOutput = 4 * core.InlineOutput

// asShown is the task with its outputs as its model gets to see them.
func (e *Engine) asShown(t core.Task) core.Task {
	if t.Tier == core.TierHelpers {
		return t
	}
	t.Steps = slices.Clone(t.Steps)
	for i, s := range t.Steps {
		t.Steps[i].Also = slices.Clone(s.Also)
		for j, call := range s.Calls() {
			if call == nil || call.Result == nil || call.Result.Artifact == "" {
				continue
			}
			r := *call.Result
			note := whereAll(core.OutputPath(call.CallID), r.OutputSize)
			_, after, ok := strings.Cut(r.Output, note)
			all, err := os.ReadFile(filepath.Join(e.cfg.DataDir, "artifacts", filepath.Base(r.Artifact)))
			if !ok || err != nil {
				continue // what the log has is enough to go on
			}
			if len(all) <= shownOutput {
				r.Output = string(all) + after
			} else {
				r.Output = ends(string(all), shownOutput, r.OutputSize) + note + after
			}
			c := *call
			c.Result = &r
			if j == 0 {
				t.Steps[i].Call = &c
			} else {
				t.Steps[i].Also[j-1] = &c
			}
		}
	}
	return t
}

// interrupted: a person ended it, so it says nothing about the command.
func interrupted(st hand.Status) bool {
	return st.State == hand.Stopped && (st.Error == hand.StopEmergency || st.Error == hand.StopKilled)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var errStopped = errors.New("stopped")

// look runs a script of the harness where a task's commands run. It only reads, so
// it is safe to repeat under a fresh id after a restart.
func (e *Engine) look(ctx context.Context, t core.Task, step int, script string) (string, error) {
	input, err := json.Marshal(hand.ShellInput{Command: script, TimeoutS: 30})
	if err != nil {
		return "", err
	}
	nonce := strconv.FormatInt(time.Now().UnixNano(), 36)
	callID := core.CallID(t.ID, step, 0, "gate-"+nonce, input)
	req := hand.NewRequest("shell", core.ClassWork, nil, input)
	req.Dir = t.Spec.Folder
	req.Trusted, req.Sandboxed = e.trustedNow(t), !e.trustedNow(t)
	if t.Spec.OwnCopy {
		req.Task, req.Write, req.Copy = t.ID, core.Writable(t.Spec), true
	}
	e.keepOut(t, &req)
	at, err := e.handFor(t)
	if err != nil {
		return "", err
	}
	var h hand.Hello
	if err := e.reach(ctx, func() (err error) { h, err = at.Client.Hello(ctx); return err }); err != nil {
		return "", errors.New(e.onHand(at, err))
	}
	req.Given = e.bring(ctx, at, t)
	st, unknown := e.settle(ctx, at, callID, h.Ledger, req, e.checkStop(t.ID))
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case interrupted(st):
		return "", errStopped
	case unknown != "":
		return "", errors.New(unknown)
	case st.State != hand.Done:
		return "", errors.New("artifact check " + st.State + ": " + st.Error)
	}
	return st.Output, nil
}

// checkArtifacts asks the hand, because the files are on its machine.
func (e *Engine) checkArtifacts(ctx context.Context, id string, in core.CheckArtifacts, emit func(string, any) error) error {
	res := core.GateChecked{Step: in.Step}
	if len(in.Paths) == 0 {
		return emit(core.EvGateChecked, res)
	}
	var b strings.Builder
	for i, p := range in.Paths {
		fmt.Fprintf(&b, "[ -e %s ] || echo %d\n", quote(p), i)
	}
	t, _ := e.Task(id)
	if t.Judged { // it is about to be read
		b.WriteString("echo " + readMark + "\n")
		for _, p := range in.Paths[:min(len(in.Paths), judgeFiles)] {
			fmt.Fprintf(&b, "if [ -f %[1]s ]; then echo \"FILE %[2]s, $(wc -c < %[1]s) bytes\"; head -c %[3]d %[1]s; echo; elif [ -d %[1]s ]; then echo \"FOLDER %[2]s\"; ls -l %[1]s | head -50; fi\n",
				quote(p), strings.Map(plainName, p), judgeRead/min(len(in.Paths), judgeFiles))
		}
	}
	b.WriteString("exit 0\n")
	out, err := e.look(ctx, t, in.Step, b.String())
	if ctx.Err() != nil || errors.Is(err, errStopped) {
		return nil // looked at again after the stop
	} else if err != nil {
		return emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonGate, Detail: err.Error()})
	}
	found, read, _ := strings.Cut(out, readMark+"\n")
	res.Read = strings.ToValidUTF8(read, "?")
	for _, f := range strings.Fields(found) {
		i, err := strconv.Atoi(f)
		if err != nil || i < 0 || i >= len(in.Paths) {
			return emit(core.EvTaskBlocked, core.Blocked{Reason: core.ReasonGate, Detail: "unexpected check output: " + out})
		}
		res.Missing = append(res.Missing, in.Paths[i])
	}
	return emit(core.EvGateChecked, res)
}

const (
	readMark   = "zmora-reads"
	judgeFiles = 6
	judgeRead  = 24_000 // bytes of files a judge sees
)

// plainName keeps a path harmless inside double quotes.
func plainName(r rune) rune {
	if strings.ContainsRune("\"$`\\", r) || r < ' ' {
		return '_'
	}
	return r
}

// passing: work a task does without if it cannot be done now.
func passing(tier string) bool { r, _ := model.RoleOf(tier); return r.Optional() }

func (e *Engine) checkStop(id string) func() string {
	began := time.Now()
	return func() string {
		if t, _ := e.Task(id); e.Halted() != nil {
			return hand.StopEmergency
		} else if t.State == core.StateKilled {
			return hand.StopKilled
		} else if time.Since(began) > time.Minute {
			return "the check took more than a minute"
		}
		return ""
	}
}
