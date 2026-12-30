// Package memory keeps what finished tasks taught: episodes (what happened) and
// facts (what was concluded from it). State is a fold of events and does no I/O;
// Index is a file derived from it that can be deleted at any time. Notes is the
// scoped way into a folder of notes.
package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
)

const (
	EvEpisode      = "memory.episode"
	EvChunk        = "memory.chunk" // verbatim raw text, indexed as-is
	EvFact         = "memory.fact"  // a new fact, or a known one seen again
	EvSettled      = "memory.settled"
	EvConsolidated = "memory.consolidated"
	EvNoteWritten  = "note.written"

	KindEpisode = "episode"
	KindFact    = "fact"
	KindChunk   = "chunk"

	// Shared is the namespace for everyone. A profile must not be able to have
	// this name.
	Shared = "@shared"

	Both = "both" // settling a conflict: the two facts do not exclude each other

	maxText = 2000
)

// ErrKnown means there is nothing new to record.
var ErrKnown = errors.New("already known from this task")

// Grant is what one caller may reach. The host builds it from the signed-in person
// or the brief, never from what a model asks for.
type Grant struct {
	Profile     string
	ReadShared  bool
	WriteShared bool
}

// sees is the only place that decides who can reach a record. Everything that
// returns records goes through State.visible or State.Get, which ask here.
func (g Grant) sees(profile string) bool {
	if g.Profile == "" || g.Profile == Shared || profile == "" {
		return false
	}
	return profile == g.Profile || (profile == Shared && g.ReadShared)
}

func (g Grant) writes(profile string) bool {
	return g.sees(profile) && (profile != Shared || g.WriteShared)
}

// Episode is the outcome of one finished task.
type Episode struct {
	Task      string   `json:"task"`
	Goal      string   `json:"goal"`
	Outcome   string   `json:"outcome"` // done | failed | killed
	Result    string   `json:"result,omitempty"`
	Evidence  string   `json:"evidence"` // where to look, not a copy
	Artifacts []string `json:"artifacts,omitempty"`
	CostUSD   float64  `json:"cost_usd"`
	Failures  []string `json:"failures,omitempty"`
}

// ProblemsMark starts the part of an episode that says what went wrong on the way.
const ProblemsMark = " Problems: "

// EpisodeOf makes the episode of a task that has ended.
func EpisodeOf(t core.Task) (Episode, bool) {
	if !t.Terminal() || t.Spec.Job != nil { // reading memory is not itself an experience
		return Episode{}, false
	}
	e := Episode{Task: t.ID, Goal: t.Spec.Goal, Outcome: t.State, Evidence: "task:" + t.ID, CostUSD: t.Usage.CostUSD + t.ChildCost}
	for _, why := range append(slices.Clone(t.Prior), t.Refused...) {
		e.Failures = append(e.Failures, clip(why, 300))
	}
	if t.Result != nil {
		e.Result, e.Artifacts = clip(t.Result.Summary, maxText), t.Result.Artifacts
	} else {
		e.Failures = append(e.Failures, clip(t.Reason+": "+t.Detail, 300))
	}
	return e, true
}

// Fact is a sourced claim. Subject and Value make contradictions detectable: two
// facts about one subject with different values cannot both be right. Without them
// only an explicit Contradicts is caught.
type Fact struct {
	Claim       string   `json:"claim"`
	Subject     string   `json:"subject,omitempty"` // like "deploy target"
	Value       string   `json:"value,omitempty"`
	Contradicts []string `json:"contradicts,omitempty"` // ids of known facts
	Source      string   `json:"source,omitempty"`      // episode id
	Task        string   `json:"task,omitempty"`        // source task, if there is no episode
	Confidence  float64  `json:"confidence"`            // above 0, at most 1
	By          string   `json:"by"`                    // profile that wrote it
	Quote       string   `json:"quote,omitempty"`       // verbatim evidence for the claim
	Speaker     string   `json:"speaker,omitempty"`     // person | agent | system
	Status      string   `json:"status,omitempty"`      // said | planned | done | failed | corrected | uncertain
	Corrects    []string `json:"corrects,omitempty"`    // fact ids this correction supersedes
}

type Settled struct {
	Conflict string `json:"conflict"`
	Keep     string `json:"keep"` // id of the fact that holds, or both
	By       string `json:"by"`
	Reason   string `json:"reason,omitempty"`
}

// Consolidated merges old episodes with the same goal and outcome. It names every
// one of them, and the originals stay in the event log.
type Consolidated struct {
	Groups [][]string `json:"groups"`
	Until  string     `json:"until"`
	Before int        `json:"before"`
	After  int        `json:"after"`
}

// Record is one thing remembered.
type Record struct {
	ID         string   `json:"id"`
	Profile    string   `json:"profile"`
	Kind       string   `json:"kind"`
	Text       string   `json:"text"`
	Subject    string   `json:"subject,omitempty"`
	Value      string   `json:"value,omitempty"`
	Task       string   `json:"task"`  // newest source
	Tasks      []string `json:"tasks"` // all sources
	Source     string   `json:"source,omitempty"`
	Evidence   string   `json:"evidence,omitempty"`
	Artifacts  []string `json:"artifacts,omitempty"`
	Confidence float64  `json:"confidence"`
	TS         string   `json:"ts"`
	Reinforced string   `json:"reinforced"` // last seen again; age counts from here
	Count      int      `json:"count"`
	Goal       string   `json:"goal,omitempty"`
	Outcome    string   `json:"outcome,omitempty"`
	CostUSD    float64  `json:"cost_usd,omitempty"`
	Failures   []string `json:"failures,omitempty"`
	Merged     []string `json:"merged,omitempty"`     // ids this one replaced
	Also       []string `json:"also,omitempty"`       // subjects of facts it replaced
	Conflicts  []string `json:"conflicts,omitempty"`  // facts it is in open conflict with
	Superseded string   `json:"superseded,omitempty"` // the fact a person kept instead
	Quote      string   `json:"quote,omitempty"`
	Speaker    string   `json:"speaker,omitempty"`
	Status     string   `json:"status,omitempty"`
	Ordinal    int      `json:"ordinal,omitempty"` // chunk order within its source
	// A retracted record is kept, flagged, so it can be restored and so its
	// linked evidence stays suppressed with it. It is never visible: List,
	// Get and Recall all leave suppressed records out. RetractedVia names
	// records whose own retraction suppresses this one (a fact's verbatim
	// chunk, say); restoring that record brings this one back unless it was
	// also retracted itself.
	RetractedBy     string   `json:"retracted_by,omitempty"`
	RetractedReason string   `json:"retracted_reason,omitempty"`
	RetractedAt     string   `json:"retracted_at,omitempty"`
	RetractedVia    []string `json:"retracted_via,omitempty"`
}

// Suppressed reports whether the record is out of memory: retracted itself,
// or suppressed because a record it is evidence for was retracted.
func (r Record) Suppressed() bool {
	return r.RetractedBy != "" || len(r.RetractedVia) > 0
}

type Conflict struct {
	ID        string `json:"id"`
	Profile   string `json:"profile"`
	A         string `json:"a"`
	B         string `json:"b"`
	Why       string `json:"why"`
	TS        string `json:"ts"`
	Keep      string `json:"keep,omitempty"` // empty while open
	By        string `json:"by,omitempty"`
	Reason    string `json:"reason,omitempty"`
	SettledAt string `json:"settled_at,omitempty"`
}

func (c Conflict) loser() string {
	switch c.Keep {
	case c.A:
		return c.B
	case c.B:
		return c.A
	}
	return ""
}

type task struct {
	Profile string `json:"profile"`
	Ended   bool   `json:"ended"`
}

// State is the fold. It is not safe for concurrent use; Index adds a lock.
type State struct {
	recs      map[string]Record
	conflicts map[string]Conflict
	tasks     map[string]task
	merged    map[string]string          // replaced episode -> its summary
	forgot    map[string]forgot          // by id, and by what it said
	subjects  map[string]map[string]bool // folded subject tokens, by subject wording
}

func NewState() *State {
	return &State{recs: map[string]Record{}, conflicts: map[string]Conflict{}, tasks: map[string]task{},
		merged: map[string]string{}, forgot: map[string]forgot{}, subjects: map[string]map[string]bool{}}
}

// changes names what an event touched, for the index.
type changes struct{ recs, gone, conflicts, settled, tasks, forgot []string }

func decode[T any](ev core.Event) (T, error) {
	var p T
	err := json.Unmarshal(ev.Payload, &p)
	return p, err
}

func event(profile, typ string, p any) core.Event {
	b, _ := json.Marshal(p)
	return core.Event{Profile: profile, Type: typ, Payload: b}
}

func id(prefix string, parts ...string) string {
	b, _ := json.Marshal(parts)
	h := sha256.Sum256(b)
	return prefix + hex.EncodeToString(h[:8])
}

func norm(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "..."
}

// Apply folds one event and rejects what the rules do not allow; the host must not
// persist an event Apply rejects. Events of other packages are ignored.
func (s *State) Apply(ev core.Event) error {
	_, err := s.apply(ev)
	return err
}

func (s *State) apply(ev core.Event) (changes, error) {
	do, err := s.step(ev)
	if err == nil && do != nil {
		if _, terr := time.Parse(time.RFC3339, ev.TS); terr != nil {
			err = errors.New("no usable time, so its age could not be told")
		}
	}
	if err != nil {
		return changes{}, fmt.Errorf("event %s: %w", ev.Type, err)
	}
	if do == nil {
		return changes{}, nil
	}
	return do(), nil
}

// step checks an event without changing anything and returns the change, or nil if
// there is none. What makes events runs it too, so both follow one set of rules.
func (s *State) step(ev core.Event) (func() changes, error) {
	if ev.Profile == "" && strings.HasPrefix(ev.Type, "memory.") {
		return nil, errors.New("no profile")
	}
	switch ev.Type {
	case core.EvTaskCreated:
		return func() changes {
			s.tasks[ev.TaskID] = task{Profile: ev.Profile}
			return changes{tasks: []string{ev.TaskID}}
		}, nil
	case core.EvTaskCompacted:
		return func() changes {
			s.tasks[ev.TaskID] = task{Profile: ev.Profile, Ended: true}
			return changes{tasks: []string{ev.TaskID}}
		}, nil
	case core.EvTaskCompleted, core.EvTaskFailed, core.EvTaskKilled:
		return s.ended(ev)
	case core.EvTaskResolved: // a person can end a blocked task with this
		if p, err := decode[core.Resolved](ev); err != nil || p.Decision != core.ResolveFail {
			return nil, err
		}
		return s.ended(ev)
	case EvEpisode:
		return s.episode(ev)
	case EvChunk:
		return s.chunk(ev)
	case EvFact:
		return s.fact(ev)
	case EvSettled:
		return s.settled(ev)
	case EvConsolidated:
		return s.consolidated(ev)
	case EvJoined:
		return s.joined(ev)
	case EvForgotten:
		return s.forgotten(ev)
	case EvRestored:
		return s.restored(ev)
	}
	return nil, nil
}

func (s *State) ended(ev core.Event) (func() changes, error) {
	t, ok := s.tasks[ev.TaskID]
	if !ok {
		return nil, nil
	}
	t.Ended = true
	return func() changes {
		s.tasks[ev.TaskID] = t
		return changes{tasks: []string{ev.TaskID}}
	}, nil
}

func (s *State) episode(ev core.Event) (func() changes, error) {
	p, err := decode[Episode](ev)
	if err != nil {
		return nil, err
	}
	t := s.tasks[p.Task]
	switch {
	case t.Profile != ev.Profile || ev.Profile == Shared:
		return nil, fmt.Errorf("%s has no task %q", ev.Profile, p.Task)
	case !t.Ended:
		return nil, fmt.Errorf("task %s has not ended", p.Task)
	case p.Goal == "" || p.Outcome == "" || p.Evidence == "":
		return nil, errors.New("an episode needs a goal, an outcome and a pointer to its evidence")
	}
	r := Record{ID: id("ep_", ev.Profile, p.Task), Profile: ev.Profile, Kind: KindEpisode, Goal: p.Goal, Outcome: p.Outcome,
		Text: episodeText(p), Task: p.Task, Tasks: []string{p.Task}, Evidence: p.Evidence, Artifacts: p.Artifacts,
		Confidence: 1, TS: ev.TS, Reinforced: ev.TS, Count: 1, CostUSD: p.CostUSD, Failures: p.Failures}
	if _, ok := s.recs[s.resolve(r.ID)]; ok || s.wasForgotten(r, p.Task) {
		return nil, ErrKnown
	}
	// An episode kept after a fact from its task was retracted must not
	// bring the retracted claim back as a summary.
	r.RetractedVia = s.suppressors(r)
	return func() changes {
		s.recs[r.ID] = r
		return changes{recs: []string{r.ID}}
	}, nil
}

func episodeText(e Episode) string {
	out := e.Goal + ": " + e.Outcome
	if e.Result != "" {
		out += ". " + e.Result
	}
	if len(e.Failures) > 0 {
		out += ProblemsMark + strings.Join(e.Failures, "; ")
	}
	return clip(out, maxText)
}

// resolve follows an episode into the summary it was merged into.
func (s *State) resolve(id string) string {
	for s.merged[id] != "" {
		id = s.merged[id]
	}
	return id
}

func (s *State) fact(ev core.Event) (func() changes, error) {
	p, err := decode[Fact](ev)
	if err != nil {
		return nil, err
	}
	switch {
	case strings.TrimSpace(p.Claim) == "" || len(p.Claim) > maxText:
		return nil, fmt.Errorf("a claim has 1 to %d characters", maxText)
	case !(p.Confidence > 0 && p.Confidence <= 1):
		return nil, errors.New("confidence must be above 0 and at most 1")
	case (norm(p.Subject) == "") != (norm(p.Value) == ""):
		return nil, errors.New("subject and value go together")
	case p.By == "" || p.By == Shared || (ev.Profile != Shared && ev.Profile != p.By):
		return nil, errors.New("not written by the profile it belongs to")
	case p.Quote != "" && len(strings.TrimSpace(p.Quote)) < 12:
		return nil, errors.New("a quote is at least 12 characters of verbatim evidence")
	case p.Speaker != "" && !slices.Contains([]string{"person", "agent", "system"}, p.Speaker):
		return nil, errors.New("speaker is person, agent or system")
	case p.Status != "" && !slices.Contains([]string{"said", "planned", "done", "failed", "corrected", "uncertain"}, p.Status):
		return nil, errors.New("status is said, planned, done, failed, corrected or uncertain")
	case len(p.Corrects) > 0 && p.Quote == "":
		return nil, errors.New("a correction needs its verbatim quote")
	}
	src, from := s.recs[s.resolve(p.Source)], p.Task
	switch {
	case p.Source == "" && p.Task == "":
		return nil, errors.New("a fact needs its source: an episode or a task")
	case p.Source != "" && (src.Kind != KindEpisode || src.Profile != p.By):
		return nil, fmt.Errorf("%s has no episode %q", p.By, p.Source)
	case p.Source != "" && p.Task != "" && !slices.Contains(src.Tasks, p.Task):
		return nil, fmt.Errorf("episode %s is not about task %s", p.Source, p.Task)
	case p.Source != "" && p.Task == "":
		from = src.Task
	case p.Source == "" && s.tasks[p.Task].Profile != p.By:
		return nil, fmt.Errorf("%s has no task %q", p.By, p.Task)
	}

	r := Record{ID: id("f_", ev.Profile, norm(p.Subject), norm(p.Value), norm(p.Claim)), Profile: ev.Profile, Kind: KindFact, Text: p.Claim,
		Subject: p.Subject, Value: p.Value, Task: from, Tasks: []string{from}, Source: p.Source,
		Confidence: p.Confidence, TS: ev.TS, Reinforced: ev.TS, Count: 1, Quote: p.Quote, Speaker: p.Speaker, Status: p.Status}
	// Subject resolution: a reworded subject that clearly names a
	// subject already standing is filed under that subject, its own
	// wording kept in Also, so a correction supersedes and an update
	// settles against the facts it is really about (see subject.go).
	subject := p.Subject
	if norm(p.Subject) != "" && len(s.facts(ev.Profile, p.Subject)) == 0 {
		if canon := s.resolveSubject(ev.Profile, p.Subject); canon != "" {
			subject, r.Subject, r.Also = canon, canon, []string{p.Subject}
		}
	}
	if s.wasForgotten(r, from) || s.wasForgotten(Record{ID: r.ID, Profile: ev.Profile, Subject: p.Subject, Value: p.Value}, from) {
		return nil, ErrKnown
	}
	r.ID = s.resolve(r.ID) // it may have been joined to another
	about := s.factsAbout(ev.Profile, subject)
	for _, o := range about {
		if canonValue(o.Value) == canonValue(p.Value) {
			r.ID = o.ID // the same thing in other words
		}
	}
	// A correction with its verbatim quote supersedes what it corrects; it does
	// not merely dispute it. The extractor names no ids, so a fact it labels
	// corrected supersedes the other values of its subject. Without a quote a
	// correction is refused in Learn, and here it supersedes nothing.
	correcting := len(strings.TrimSpace(p.Quote)) >= 12 && (p.Status == "corrected" || len(p.Corrects) > 0)
	var supersede []string
	superseded := map[string]bool{}
	addSupersede := func(o Record) {
		if o.ID != r.ID && o.Profile == ev.Profile && !superseded[o.ID] {
			superseded[o.ID] = true
			supersede = append(supersede, o.ID)
		}
	}
	for _, x := range p.Corrects {
		o, ok := s.recs[x]
		if !ok || o.Kind != KindFact || o.ID == r.ID || o.Suppressed() || (o.Profile != ev.Profile && o.Profile != Shared) {
			return nil, fmt.Errorf("corrects: there is no other fact %q", x)
		}
		if o.Profile != ev.Profile {
			return nil, fmt.Errorf("corrects: %s is shared and cannot be overruled from one profile", x)
		}
		addSupersede(o)
	}
	if correcting && p.Status == "corrected" {
		for _, o := range about {
			if canonValue(o.Value) != canonValue(p.Value) {
				addSupersede(o)
			}
		}
	}
	var contradicts []Record
	for _, x := range p.Contradicts {
		o, ok := s.recs[x]
		if !ok || o.Kind != KindFact || o.ID == r.ID || o.Suppressed() || (o.Profile != ev.Profile && o.Profile != Shared) {
			return nil, fmt.Errorf("contradicts: there is no other fact %q", x)
		}
		contradicts = append(contradicts, o)
		if correcting {
			addSupersede(o) // a shared one stays a dispute: addSupersede skips it
		}
	}
	resurrect := false
	if old, ok := s.recs[r.ID]; ok {
		if old.Superseded != "" && !superseded[old.Superseded] {
			return nil, fmt.Errorf("a person already decided against this in favour of %s; settle that conflict again to change it", old.Superseded)
		}
		// Seen again from the same task is nothing new, unless this telling is
		// the correction that supersedes something still standing. A retracted
		// fact seen again from a task it was not retracted from is news: the
		// same task was already refused above as forgotten.
		fresh := old.Superseded != "" || old.Suppressed()
		for _, x := range supersede {
			fresh = fresh || s.recs[x].Superseded != r.ID
		}
		if slices.Contains(old.Tasks, from) && len(p.Contradicts) == 0 && !fresh {
			return nil, ErrKnown
		}
		if slices.Contains(old.Tasks, from) && old.Suppressed() && len(supersede) == 0 {
			return nil, ErrKnown // retracted from this very source
		}
		resurrect = old.Suppressed()
		r = old
		r.Superseded = "" // a quoted correction of what beat it brings it back
		r.Task, r.Source, r.Reinforced = from, p.Source, ev.TS
		if !slices.Contains(r.Tasks, from) {
			r.Tasks, r.Count = append(slices.Clone(r.Tasks), from), r.Count+1
		}
		r.Confidence = max(r.Confidence, p.Confidence)
		if p.Quote != "" {
			r.Quote, r.Speaker, r.Status = p.Quote, p.Speaker, p.Status
		}
		if subject != p.Subject && norm(p.Subject) != norm(r.Subject) &&
			!slices.ContainsFunc(r.Also, func(x string) bool { return norm(x) == norm(p.Subject) }) {
			r.Also = append(slices.Clone(r.Also), p.Subject) // the rewording it arrived under
		}
		if resurrect {
			// What the new source says is the record now, and it stands again;
			// evidence suppressed only through it comes back with it.
			r.Text, r.Subject, r.Value = p.Claim, subject, p.Value
			r.RetractedBy, r.RetractedReason, r.RetractedAt, r.RetractedVia = "", "", "", nil
		}
	} else {
		// A fact learned from a source whose verbatim words or episode were
		// retracted is kept but suppressed with them, never silently standing.
		// (Flagged, not refused, so replaying a log written before this rule
		// still folds.)
		r.RetractedVia = s.suppressors(r)
	}
	var against []Conflict
	clash := func(o Record, why string) {
		c := Conflict{ID: conflictID(ev.Profile, r.ID, o.ID), Profile: ev.Profile, A: o.ID, B: r.ID, Why: why, TS: ev.TS}
		if _, ok := s.conflicts[c.ID]; !ok && !slices.ContainsFunc(against, func(x Conflict) bool { return x.ID == c.ID }) {
			against = append(against, c)
		}
	}
	for _, o := range about {
		if o.Superseded == "" && canonValue(o.Value) != canonValue(p.Value) && !superseded[o.ID] {
			why := fmt.Sprintf("%s: %q or %q", subject, clip(o.Value, 200), clip(p.Value, 200))
			if s.autoSettles(ev, p, o, from) {
				// An unlabelled update, settled by recency and kept as a
				// settled conflict so the decision is in the record and a
				// person can take it up again (Settle reverses it). The
				// old value stays, superseded, for as-of recall.
				c := Conflict{ID: conflictID(ev.Profile, r.ID, o.ID), Profile: ev.Profile, A: o.ID, B: r.ID,
					Why: why, TS: ev.TS, Keep: r.ID, By: "recency",
					Reason: "newer telling of the same subject; settled by recency, not by a person", SettledAt: ev.TS}
				if _, ok := s.conflicts[c.ID]; !ok && !slices.ContainsFunc(against, func(x Conflict) bool { return x.ID == c.ID }) {
					against = append(against, c)
				}
			} else {
				clash(o, why)
			}
		}
	}
	for _, o := range contradicts {
		if o.Superseded == "" && !superseded[o.ID] {
			clash(o, "marked as contradicting by its extractor")
		}
	}
	return func() changes {
		s.recs[r.ID] = r
		ch := changes{recs: []string{r.ID}}
		if resurrect {
			ch.recs = append(ch.recs, s.unvia(r.ID)...)
		}
		for _, x := range supersede {
			o := s.recs[x]
			o.Superseded, o.Conflicts = r.ID, nil
			s.recs[x] = o
			ch.recs = append(ch.recs, x)
		}
		if len(supersede) > 0 {
			// Disputes about a superseded fact are moot, and the settled one
			// that beat this fact is undone by correcting its winner. The
			// other side of each is marked again from what is left; marking
			// a superseded side would wipe the supersede itself.
			var affected []string
			for _, c := range s.sorted(ev.Profile) {
				moot := c.Keep == "" && (superseded[c.A] || superseded[c.B]) ||
					c.loser() == r.ID && superseded[c.Keep] ||
					c.Keep != "" && superseded[c.loser()] && (c.Keep == r.ID || superseded[c.Keep])
				if !moot {
					continue
				}
				delete(s.conflicts, c.ID)
				ch.settled = append(ch.settled, c.ID)
				for _, x := range []string{c.A, c.B} {
					if !superseded[x] && !slices.Contains(affected, x) {
						affected = append(affected, x)
					}
				}
			}
			for _, x := range affected {
				if s.remark(ev.Profile, x) {
					ch.recs = append(ch.recs, x)
				}
			}
			for _, x := range supersede { // remarking must not resurrect them
				o := s.recs[x]
				o.Superseded, o.Conflicts = r.ID, nil
				s.recs[x] = o
			}
		}
		for _, c := range against {
			s.conflicts[c.ID] = c
			ch.conflicts = append(ch.conflicts, c.ID)
			ch.recs = append(ch.recs, s.mark(c)...)
		}
		slices.Sort(ch.recs)
		ch.recs = slices.Compact(ch.recs)
		return ch
	}, nil
}

func conflictID(profile, a, b string) string {
	if a > b {
		a, b = b, a
	}
	return id("c_", profile, a, b)
}

// canonSubject is a subject with its spelling differences removed, so a
// correction naming "staging db port" supersedes "staging database port"
// instead of standing beside it as a second, contradictory fact. Only
// abbreviations and plurals are folded; different words stay different.
func canonSubject(s string) string {
	abbr := map[string]string{"db": "database", "config": "configuration", "addr": "address",
		"ip": "address", "dir": "directory", "repo": "repository", "env": "environment",
		"auth": "authentication", "pw": "password", "usr": "user", "svc": "service"}
	var words []string
	for _, w := range strings.Fields(norm(s)) {
		if w == "the" || w == "a" || w == "an" {
			continue
		}
		if full, ok := abbr[w]; ok {
			w = full
		}
		words = append(words, strings.TrimSuffix(w, "s"))
	}
	return strings.Join(words, " ")
}

// canonValue folds value spellings that mean the same: case, a trailing
// full stop, thousands commas, and spelled-out numbers ("three years"
// is "3 years"; a code read aloud, "four four one seven", is "4417").
func canonValue(s string) string {
	v := norm(s)
	if tokens := split(v); slices.ContainsFunc(tokens, isNumberWord) {
		v = strings.Join(foldNumbers(tokens), " ")
	}
	v = strings.TrimRight(v, ".")
	for strings.Contains(v, ",") {
		next := v
		for i := 1; i+1 < len(v); i++ {
			if v[i] == ',' && v[i-1] >= '0' && v[i-1] <= '9' && v[i+1] >= '0' && v[i+1] <= '9' {
				next = v[:i] + v[i+1:]
				break
			}
		}
		if next == v {
			break
		}
		v = next
	}
	return v
}

// facts returns a namespace's facts about a subject, in a fixed order.
func (s *State) facts(profile, subject string) []Record {
	if subject == "" {
		return nil
	}
	want := canonSubject(subject)
	var out []Record
	for _, r := range s.recs {
		if r.Kind == KindFact && r.Profile == profile && !r.Suppressed() && (canonSubject(r.Subject) == want || slices.ContainsFunc(r.Also, func(x string) bool { return canonSubject(x) == want })) {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// mark brings the two records of a conflict in line with every conflict they are
// in. A shared record is not touched by one profile's private dispute.
func (s *State) mark(c Conflict) []string {
	var out []string
	for _, x := range []string{c.A, c.B} {
		if s.remark(c.Profile, x) {
			out = append(out, x)
		}
	}
	return out
}

// remark recomputes one record's conflicts and superseded-by from the conflicts
// of a profile. A record superseded by a correction is not remarked: that
// supersede is not a conflict, and recomputing would wipe it.
func (s *State) remark(profile, x string) bool {
	r, ok := s.recs[x]
	if !ok || r.Profile != profile {
		return false
	}
	r.Conflicts, r.Superseded = nil, ""
	for _, o := range s.sorted(profile) {
		if o.A != x && o.B != x {
			continue
		}
		if o.Keep == "" {
			r.Conflicts = append(r.Conflicts, o.other(x))
		} else if o.loser() == x {
			r.Superseded = o.Keep
		}
	}
	s.recs[x] = r
	return true
}

func (c Conflict) other(x string) string {
	if c.A == x {
		return c.B
	}
	return c.A
}

func (s *State) sorted(profile string) []Conflict {
	var out []Conflict
	for _, c := range s.conflicts {
		if c.Profile == profile {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b Conflict) int { return strings.Compare(a.TS+a.ID, b.TS+b.ID) })
	return out
}

func (s *State) settled(ev core.Event) (func() changes, error) {
	p, err := decode[Settled](ev)
	if err != nil {
		return nil, err
	}
	c, ok := s.conflicts[p.Conflict]
	if !ok || c.Profile != ev.Profile {
		return nil, fmt.Errorf("%s has no conflict %q", ev.Profile, p.Conflict)
	}
	if by := strings.ToLower(strings.TrimSpace(p.By)); by == "" || strings.HasPrefix(by, "agent:") {
		return nil, errors.New("only a person can settle a conflict")
	}
	if p.Keep != Both && p.Keep != c.A && p.Keep != c.B {
		return nil, fmt.Errorf("keep must be %s, %s or %s", c.A, c.B, Both)
	}
	c.Keep, c.By, c.Reason, c.SettledAt = p.Keep, p.By, p.Reason, ev.TS
	if l := c.loser(); l != "" && s.recs[l].Profile != ev.Profile {
		return nil, fmt.Errorf("%s is shared and cannot be overruled from one profile", l)
	}
	return func() changes {
		s.conflicts[c.ID] = c
		return changes{conflicts: []string{c.ID}, recs: s.mark(c)}
	}, nil
}

func (s *State) consolidated(ev core.Event) (func() changes, error) {
	p, err := decode[Consolidated](ev)
	if err != nil {
		return nil, err
	}
	until, err := time.Parse(time.RFC3339, p.Until)
	if err != nil {
		return nil, errors.New("until: not a time")
	}
	seen := map[string]bool{}
	var sums []Record
	fewer := 0
	for _, g := range p.Groups {
		if len(g) < 2 {
			return nil, errors.New("a group has at least two episodes")
		}
		var rs []Record
		for _, x := range g {
			r, ok := s.recs[x]
			if !ok || r.Kind != KindEpisode || r.Profile != ev.Profile || r.Suppressed() || seen[x] || !when(r.Reinforced).Before(until) || group(r) != group(s.recs[g[0]]) {
				return nil, fmt.Errorf("episode %q cannot be merged here", x)
			}
			seen[x] = true
			rs = append(rs, r)
		}
		sums, fewer = append(sums, summary(rs)), fewer+len(g)-1
	}
	if n := s.count(ev.Profile); p.Before != n || p.After != n-fewer {
		return nil, fmt.Errorf("counts do not add up: %d records, %d after", n, n-fewer)
	}
	return func() changes {
		var ch changes
		for _, sum := range sums {
			for _, x := range sum.Merged {
				s.merged[x] = sum.ID
				delete(s.recs, x)
				ch.gone = append(ch.gone, x)
			}
			s.recs[sum.ID] = sum
			ch.recs = append(ch.recs, sum.ID)
		}
		return ch
	}, nil
}

func group(r Record) string { return norm(r.Goal) + "\x00" + r.Outcome }

func when(ts string) time.Time {
	t, _ := time.Parse(time.RFC3339, ts)
	return t
}

// summary merges episodes, given oldest first. The words are the newest one's.
func summary(rs []Record) Record {
	out := rs[len(rs)-1]
	out.TS, out.Merged, out.Tasks, out.Failures, out.Count, out.CostUSD = rs[0].TS, nil, nil, nil, 0, 0
	for _, r := range rs {
		out.Merged = append(append(out.Merged, r.Merged...), r.ID)
		out.Tasks = append(out.Tasks, r.Tasks...)
		out.Count += r.Count
		out.CostUSD += r.CostUSD
		for _, f := range r.Failures {
			if len(out.Failures) < 20 && !slices.Contains(out.Failures, f) {
				out.Failures = append(out.Failures, f)
			}
		}
	}
	out.ID = id("ep_", append([]string{out.Profile}, out.Merged...)...)
	return out
}

func (s *State) count(profile string) int {
	n := 0
	for _, r := range s.recs {
		if r.Profile == profile && !r.Suppressed() {
			n++
		}
	}
	return n
}

// propose runs an event past the rules without applying it.
func (s *State) propose(g Grant, profile, typ string, p any) (core.Event, error) {
	if !g.writes(profile) {
		return core.Event{}, errors.New("this grant does not allow writing there")
	}
	ev := event(profile, typ, p)
	if _, err := s.step(ev); err != nil {
		return core.Event{}, err
	}
	return ev, nil
}

// Retain makes the event that remembers a finished task.
func (s *State) Retain(g Grant, e Episode) (core.Event, error) {
	return s.propose(g, g.Profile, EvEpisode, e)
}

// Learn makes the event for a fact, new or seen again. If it contradicts what is
// known, both stay and a conflict appears once the event is applied. A quoted
// correction instead supersedes what it corrects (see fact); an unquoted one is
// refused here, before it reaches the log, so replaying an old log never breaks.
func (s *State) Learn(g Grant, f Fact, shared bool) (core.Event, error) {
	to := g.Profile
	if shared {
		to = Shared
	}
	if (f.Status == "corrected" || len(f.Corrects) > 0) && len(strings.TrimSpace(f.Quote)) < 12 {
		return core.Event{}, errors.New("a correction needs its verbatim quote")
	}
	if len(f.Quote) > 600 { // evidence, not a second copy of the record
		f.Quote = strings.ToValidUTF8(f.Quote[:600], "")
	}
	for _, x := range f.Contradicts {
		if _, ok := s.Get(g, x); !ok {
			return core.Event{}, fmt.Errorf("contradicts: there is no other fact %q", x)
		}
	}
	for _, x := range f.Corrects {
		r, ok := s.Get(g, x)
		if !ok || r.Kind != KindFact {
			return core.Event{}, fmt.Errorf("corrects: there is no other fact %q", x)
		}
		if r.Profile != to {
			return core.Event{}, fmt.Errorf("corrects: %s is shared and cannot be overruled from one profile", x)
		}
	}
	f.By = g.Profile
	return s.propose(g, to, EvFact, f)
}

// Settle records a person's decision. by comes from the sign-in, never from a
// model. Settling again changes the decision.
func (s *State) Settle(g Grant, conflict, keep, by, reason string) (core.Event, error) {
	return s.propose(g, s.conflicts[conflict].Profile, EvSettled, Settled{conflict, keep, by, reason})
}

// Consolidate merges episodes last seen before until that have the same goal and
// outcome. The counts say what it would do; nothing changes before Apply.
func (s *State) Consolidate(g Grant, until time.Time) (core.Event, Consolidated, error) {
	by := map[string][]string{}
	var keys []string
	list := s.visible(g)
	slices.Reverse(list) // oldest first
	for _, r := range list {
		if r.Kind != KindEpisode || r.Profile != g.Profile || !when(r.Reinforced).Before(until) {
			continue
		}
		if by[group(r)] == nil {
			keys = append(keys, group(r))
		}
		by[group(r)] = append(by[group(r)], r.ID)
	}
	p := Consolidated{Groups: [][]string{}, Until: until.UTC().Format(time.RFC3339Nano), Before: s.count(g.Profile)}
	p.After = p.Before
	for _, k := range keys {
		if len(by[k]) > 1 {
			p.Groups = append(p.Groups, by[k])
			p.After -= len(by[k]) - 1
		}
	}
	ev, err := s.propose(g, g.Profile, EvConsolidated, p)
	return ev, p, err
}

// visible lists what a grant reaches, newest first. Suppressed records are
// never visible: this and Get are the only doors, so recall, search, briefs
// and listings cannot surface a retracted fact or its evidence.
func (s *State) visible(g Grant) []Record {
	var out []Record
	for _, r := range s.recs {
		if g.sees(r.Profile) && !r.Suppressed() {
			out = append(out, s.disputed(g, r))
		}
	}
	slices.SortFunc(out, func(a, b Record) int {
		if c := when(b.Reinforced).Compare(when(a.Reinforced)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// List is everything a grant reaches, also what a person decided against.
func (s *State) List(g Grant) []Record { return s.visible(g) }

// Get finds one record; the id of a merged episode leads to its summary.
// A suppressed record is not found here; Retracted lists those.
func (s *State) Get(g Grant, id string) (Record, bool) {
	r, ok := s.recs[s.resolve(id)]
	if !ok || !g.sees(r.Profile) || r.Suppressed() {
		return Record{}, false
	}
	return s.disputed(g, r), true
}

// disputed adds a profile's own open conflicts to a shared record, which does not
// carry them itself.
func (s *State) disputed(g Grant, r Record) Record {
	if r.Profile != Shared {
		return r
	}
	r.Conflicts = slices.Clone(r.Conflicts)
	for _, c := range s.sorted(g.Profile) {
		if c.Keep == "" && (c.A == r.ID || c.B == r.ID) {
			r.Conflicts = append(r.Conflicts, c.other(r.ID))
		}
	}
	return r
}

// Conflicts lists the open ones, or all of them.
func (s *State) Conflicts(g Grant, all bool) []Conflict {
	var out []Conflict
	for _, p := range []string{g.Profile, Shared} {
		if !g.sees(p) {
			continue
		}
		for _, c := range s.sorted(p) {
			if all || c.Keep == "" {
				out = append(out, c)
			}
		}
	}
	return out
}
