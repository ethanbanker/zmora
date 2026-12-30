package memory

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"zmora/internal/core"
)

// EvForgotten takes a record out of memory because a person, or an agent seat
// its owner gave full access, said so. By says which: a person's name, or
// "agent:..." naming the seat or task, so the log shows who retracted it.
// The record is kept flagged (see Record.RetractedBy), never deleted, so a
// retraction can be undone with EvRestored and its linked evidence — the
// verbatim chunks and episode a fact came from — stays suppressed with it
// instead of answering for the retracted claim. That was the Dec 29 QA gap:
// retracted facts were still answered from their source chunks.
const EvForgotten = "memory.forgotten"

// EvRestored undoes a retraction: the record stands again, and evidence that
// was suppressed only through it comes back with it.
const EvRestored = "memory.restored"

// Forgotten names the record. Its words stay in the event log, with the task they
// came from. Scope and Expected are set only by a bulk retract: the scope that
// was confirmed and the count that was confirmed for it.
type Forgotten struct {
	ID       string `json:"id"`
	By       string `json:"by"`
	Reason   string `json:"reason,omitempty"`
	Scope    string `json:"scope,omitempty"`
	Expected int    `json:"expected,omitempty"`
}

// Restored names the record brought back, and who brought it back.
type Restored struct {
	ID     string `json:"id"`
	By     string `json:"by"`
	Reason string `json:"reason,omitempty"`
}

// forgot is kept so that a record does not come back from the same tasks: every
// start remembers again what is not known yet.
type forgot struct {
	Tasks []string `json:"tasks"`
}

// said is what a fact claims, whatever its words.
func said(r Record) string {
	if norm(r.Subject) == "" {
		return r.ID
	}
	return id("v_", r.Profile, norm(r.Subject), norm(r.Value))
}

func (s *State) wasForgotten(r Record, from string) bool {
	return slices.Contains(s.forgot[r.ID].Tasks, from) || slices.Contains(s.forgot[said(r)].Tasks, from)
}

func checkByReason(by, reason string) error {
	if strings.TrimSpace(by) == "" {
		return errors.New("having something forgotten needs a who: a person, or an agent seat with full access")
	}
	if len(reason) > 500 {
		return errors.New("the reason is at most 500 characters")
	}
	return nil
}

func (s *State) forgotten(ev core.Event) (func() changes, error) {
	p, err := decode[Forgotten](ev)
	if err != nil {
		return nil, err
	}
	r, ok := s.recs[p.ID]
	if !ok || r.Profile != ev.Profile {
		return nil, fmt.Errorf("%s remembers no %q", ev.Profile, p.ID)
	}
	if err := checkByReason(p.By, p.Reason); err != nil {
		return nil, err
	}
	if r.RetractedBy != "" {
		// Already retracted itself: a bulk retract can name a record an
		// earlier event in the same bulk already took out (the loser of a
		// settled conflict, say). That is not an error in the log.
		return nil, nil
	}
	return func() changes {
		var ch changes
		s.forget(r, p.By, p.Reason, ev.TS, &ch)
		slices.Sort(ch.recs)
		ch.recs = slices.Compact(ch.recs)
		ch.forgot = slices.Compact(slices.Sorted(slices.Values(ch.forgot)))
		return ch
	}, nil
}

// forget flags r retracted and suppresses what is linked to it, so no part of
// the claim — fact, verbatim chunk or episode summary — can surface in recall.
func (s *State) forget(r Record, by, reason, ts string, ch *changes) {
	if r.RetractedBy != "" {
		return
	}
	r.RetractedBy, r.RetractedReason, r.RetractedAt = by, reason, ts
	s.recs[r.ID] = r
	ch.recs = append(ch.recs, r.ID)
	s.tombstone(r, ch)
	var about []Conflict
	for _, c := range s.conflicts {
		if c.A == r.ID || c.B == r.ID {
			about = append(about, c)
		}
	}
	slices.SortFunc(about, func(a, b Conflict) int { return strings.Compare(a.ID, b.ID) })
	for _, c := range about {
		delete(s.conflicts, c.ID)
		ch.settled = append(ch.settled, c.ID)
	}
	for _, c := range about {
		// What a person decided against must not come back because the better one went.
		if o, ok := s.recs[c.loser()]; ok && c.Keep == r.ID && o.Profile == c.Profile {
			s.forget(o, by, reason, ts, ch)
			continue
		}
		ch.recs = append(ch.recs, s.mark(c)...)
	}
	// Propagation: linked evidence is suppressed through r. It keeps its own
	// retraction state, so restoring r brings back exactly what r took away.
	for _, o := range s.recs {
		if o.ID == r.ID || o.RetractedBy != "" || slices.Contains(o.RetractedVia, r.ID) {
			continue
		}
		if linked(r, o) {
			o.RetractedVia = append(slices.Clone(o.RetractedVia), r.ID)
			s.recs[o.ID] = o
			ch.recs = append(ch.recs, o.ID)
			s.tombstone(o, ch)
		}
	}
}

// tombstone keeps a record from being made again from the same tasks.
func (s *State) tombstone(r Record, ch *changes) {
	keys := append([]string{r.ID, said(r)}, r.Merged...)
	for _, sub := range r.Also {
		keys = append(keys, said(Record{Profile: r.Profile, Subject: sub, Value: r.Value}))
	}
	for _, x := range keys {
		f := s.forgot[x]
		for _, t := range r.Tasks {
			if !slices.Contains(f.Tasks, t) {
				f.Tasks = append(slices.Clone(f.Tasks), t)
			}
		}
		s.forgot[x] = f
		ch.forgot = append(ch.forgot, x)
	}
}

// suppressors are the own-retracted records a new record is evidence for or
// derived from, so it is born suppressed with them. Used when a chunk,
// episode or fact is kept after its retraction already happened.
func (s *State) suppressors(r Record) []string {
	var out []string
	for _, o := range s.recs {
		if o.RetractedBy != "" && linked(o, r) {
			out = append(out, o.ID)
		}
	}
	slices.Sort(out)
	return out
}

// unvia removes root from every record's RetractedVia, bringing back what was
// suppressed only through it. It returns the records it changed.
func (s *State) unvia(root string) []string {
	var out []string
	for _, o := range s.recs {
		if !slices.Contains(o.RetractedVia, root) {
			continue
		}
		o.RetractedVia = slices.DeleteFunc(slices.Clone(o.RetractedVia), func(v string) bool { return v == root })
		s.recs[o.ID] = o
		out = append(out, o.ID)
	}
	slices.Sort(out)
	return out
}

// linked says whether cand is evidence for, or derived from, root, so that
// retracting root must suppress cand too. The link is provenance (same task,
// source episode) plus the words themselves: a chunk from the same task that
// does not carry the claim stays, and a fact also supported by other tasks
// stays when one source goes. Provenance is not the only link, though: a
// chunk or episode from a later, unlinked task that quotes the retracted
// value or words (a recall task reporting what it found, say) carries the
// claim just as surely, and stays suppressed by that match alone —
// measured live, retracted facts were gone but a later task's chunk still
// answered with their values.
func linked(root, cand Record) bool {
	if cand.ID == root.ID {
		return false
	}
	// A shared fact's evidence is the personal chunk it was learned from, so a
	// shared root propagates into that profile. The reverse does not hold:
	// one person's retraction does not suppress what is shared.
	if cand.Profile != root.Profile && root.Profile != Shared {
		return false
	}
	share := slices.ContainsFunc(cand.Tasks, func(t string) bool { return slices.Contains(root.Tasks, t) }) ||
		slices.Contains(root.Tasks, cand.Task) || slices.Contains(cand.Tasks, root.Task)
	subset := len(cand.Tasks) > 0 && !slices.ContainsFunc(cand.Tasks, func(t string) bool {
		return !slices.Contains(root.Tasks, t)
	})
	switch root.Kind {
	case KindFact:
		switch cand.Kind {
		case KindChunk, KindEpisode:
			return share && textLinked(root, cand.Text) || quotesRetracted(root, cand.Text)
		case KindFact:
			return subset && ((norm(root.Subject) != "" && canonValue(cand.Value) == canonValue(root.Value) &&
				(norm(cand.Subject) == norm(root.Subject) || subjectSimilarity(cand.Subject, root.Subject) >= 0.6)) ||
				norm(cand.Text) == norm(root.Text))
		}
	case KindChunk:
		switch cand.Kind {
		case KindFact:
			return subset && textLinked(cand, root.Text)
		case KindEpisode:
			return share && overlap(cand.Text, root.Text) >= 0.5
		}
	case KindEpisode:
		switch cand.Kind {
		case KindChunk:
			return share
		case KindFact:
			return cand.Source == root.ID || subset
		}
	}
	return false
}

// textLinked says whether text carries the fact's claim: its verbatim quote,
// the claim itself, its value beside its subject (or a distinctive value on
// its own, from the same task), or most of the claim's telling words.
func textLinked(f Record, text string) bool {
	nt := norm(text)
	if q := norm(f.Quote); len(q) >= 12 && strings.Contains(nt, q) {
		return true
	}
	if c := norm(f.Text); len(c) >= 12 && strings.Contains(nt, c) {
		return true
	}
	tokens := map[string]bool{}
	for _, w := range foldNumbers(split(nt)) { // "four four one seven" carries 4417
		tokens[w] = true
	}
	if v := norm(f.Value); v != "" {
		words := foldNumbers(split(v))
		all := len(words) > 0
		for _, w := range words {
			all = all && tokens[w]
		}
		if all {
			for _, w := range split(norm(f.Subject)) {
				if len([]rune(w)) >= 3 && tokens[w] {
					return true
				}
			}
			// A distinctive value in the same task's own words is the
			// evidence, subject paraphrased or not: 8080, amber, vault 12.
			// A short common value (yes, blue) needs its subject beside it.
			if len(words) > 1 || strings.ContainsAny(v, "0123456789") || len([]rune(v)) >= 5 {
				return true
			}
		}
	}
	claim := stems(f.Text)
	if len(claim) >= 3 {
		here := stems(text)
		shared := 0
		for w := range claim {
			if here[w] {
				shared++
			}
		}
		return shared >= 3 && float64(shared) >= 0.7*float64(len(claim))
	}
	return false
}

// quotesRetracted says whether text carries a retracted fact's value or
// words strongly enough to suppress it without any provenance link: the
// verbatim quote, the claim itself, the value beside its subject, or a
// distinctive value (a code with letters and digits, a phrase) on its
// own. A single plain word value (amber, blue) or a bare number needs
// its subject beside it, so unrelated text mentioning the word stays.
func quotesRetracted(f Record, text string) bool {
	return newRetractedMatcher([]Record{f}).matches(text)
}

// retractedMatcher checks many texts against many retracted facts
// without re-normalising the facts for each text: recall runs it over
// every candidate hit.
type retractedMatcher struct {
	facts []struct {
		quote, claim   string
		value, subject []string
		digits         string // the value as digits, however it was spelt
		claimStems     map[string]bool
		distinctive    bool
	}
}

func newRetractedMatcher(facts []Record) *retractedMatcher {
	m := &retractedMatcher{}
	for _, f := range facts {
		if f.Kind != KindFact {
			continue
		}
		var x struct {
			quote, claim   string
			value, subject []string
			digits         string
			claimStems     map[string]bool
			distinctive    bool
		}
		if q := norm(f.Quote); len(q) >= 12 {
			x.quote = q
		}
		if c := norm(f.Text); len(c) >= 12 {
			x.claim = c
		}
		v := norm(f.Value)
		x.value = foldNumbers(split(v))
		x.subject = split(norm(f.Subject))
		x.digits = digitsOf(f.Value)
		x.claimStems = stems(f.Text)
		letter, digit := false, false
		for _, r := range v {
			letter = letter || r >= 'a' && r <= 'z'
			digit = digit || r >= '0' && r <= '9'
		}
		x.distinctive = len(x.value) > 1 || letter && digit || len([]rune(v)) >= 8 && len(x.value) == 1
		if x.quote != "" || x.claim != "" || len(x.value) > 0 {
			m.facts = append(m.facts, x)
		}
	}
	return m
}

func (m *retractedMatcher) matches(text string) bool {
	if m == nil || len(m.facts) == 0 {
		return false
	}
	nt := norm(text)
	tokens := map[string]bool{}
	for _, w := range foldNumbers(split(nt)) {
		tokens[w] = true
	}
	for _, f := range m.facts {
		if f.quote != "" && strings.Contains(nt, f.quote) {
			return true
		}
		if f.claim != "" && strings.Contains(nt, f.claim) {
			return true
		}
		if len(f.value) == 0 {
			continue
		}
		all := true
		for _, w := range f.value {
			all = all && tokens[w]
		}
		// A code read aloud is the value too: "four four one seven"
		// echoes 4417 however the subject around it is reworded.
		if !all && f.digits != "" && tokens[f.digits] {
			all = true
		}
		if !all {
			continue
		}
		if f.distinctive {
			return true
		}
		for _, w := range f.subject {
			if len([]rune(w)) >= 3 && tokens[w] {
				return true
			}
		}
		// Paraphrase sweep, value-guarded: most of the claim's telling
		// words with the value itself present is the same claim in
		// other words. Without the value it could be a correction,
		// which must stay.
		if len(f.claimStems) >= 3 {
			here := stems(text)
			for w := range tokens {
				here[stemOf(w)] = true
			}
			shared := 0
			for w := range f.claimStems {
				if here[w] {
					shared++
				}
			}
			if shared >= 3 && float64(shared) >= 0.6*float64(len(f.claimStems)) {
				return true
			}
		}
	}
	return false
}

// quotesAnyRetracted is the recall-time filter: a chunk or episode that
// quotes a retracted fact's value or words does not answer, even when it
// was kept before the retraction and never got flagged (an index made
// before propagation reached unlinked records). Facts are not filtered
// here: a standing fact with the same value is a new telling, not an echo.
func (s *State) retractedMatcherFor(g Grant) *retractedMatcher {
	var facts []Record
	for _, r := range s.recs {
		if r.Kind == KindFact && r.RetractedBy != "" && g.sees(r.Profile) {
			facts = append(facts, r)
		}
	}
	return newRetractedMatcher(facts)
}

func quotesAnyRetracted(m *retractedMatcher, r Record) bool {
	return (r.Kind == KindChunk || r.Kind == KindEpisode) && m.matches(r.Text)
}

// overlap is the share of a's telling words that b also has.
func overlap(a, b string) float64 {
	wa, wb := stems(a), stems(b)
	if len(wa) == 0 {
		return 0
	}
	shared := 0
	for w := range wa {
		if wb[w] {
			shared++
		}
	}
	return float64(shared) / float64(len(wa))
}

func (s *State) restored(ev core.Event) (func() changes, error) {
	p, err := decode[Restored](ev)
	if err != nil {
		return nil, err
	}
	r, ok := s.recs[p.ID]
	if !ok || r.Profile != ev.Profile {
		return nil, fmt.Errorf("%s remembers no %q", ev.Profile, p.ID)
	}
	if err := checkByReason(p.By, p.Reason); err != nil {
		return nil, err
	}
	if r.RetractedBy == "" {
		return nil, fmt.Errorf("%s is not retracted", p.ID)
	}
	return func() changes {
		r.RetractedBy, r.RetractedReason, r.RetractedAt = "", "", ""
		s.recs[r.ID] = r
		ch := changes{recs: append([]string{r.ID}, s.unvia(r.ID)...)}
		slices.Sort(ch.recs)
		ch.recs = slices.Compact(ch.recs)
		return ch
	}, nil
}

// Forget records that a person wants a record gone. by comes from the sign-in, never
// from a model.
func (s *State) Forget(g Grant, id, by string) (core.Event, error) {
	return s.Retract(g, id, by, "")
}

// Retract is Forget with a reason in the log. The caller decides who may: a
// person, or an owner's full-access seat or trusted task, named in by as
// "agent:...". A shared record needs a grant that may write shared. Linked
// evidence is suppressed with it; Restore undoes it.
func (s *State) Retract(g Grant, id, by, reason string) (core.Event, error) {
	r, ok := s.recs[s.resolve(id)]
	if !ok || !g.sees(r.Profile) || r.RetractedBy != "" {
		return core.Event{}, errors.New("that is not remembered, or not yours")
	}
	// A record suppressed only through another may still be retracted in its
	// own right, so restoring the other does not bring it back.
	return s.propose(g, r.Profile, EvForgotten, Forgotten{ID: r.ID, By: by, Reason: strings.TrimSpace(reason)})
}

// Restore undoes a retraction. The caller decides who may, as for Retract:
// trusted owner or full access only, audited in the log with by and reason.
// A record suppressed only through another record cannot be restored on its
// own; restoring that record is what brings it back.
func (s *State) Restore(g Grant, id, by, reason string) (core.Event, error) {
	r, ok := s.recs[s.resolve(id)]
	if !ok || !g.sees(r.Profile) {
		return core.Event{}, errors.New("that is not remembered, or not yours")
	}
	switch {
	case r.RetractedBy == "" && len(r.RetractedVia) > 0:
		return core.Event{}, fmt.Errorf("%s was taken out with %s; restore that instead", r.ID, strings.Join(r.RetractedVia, ", "))
	case r.RetractedBy == "":
		return core.Event{}, fmt.Errorf("%s is not retracted; there is nothing to restore", r.ID)
	}
	return s.propose(g, r.Profile, EvRestored, Restored{ID: r.ID, By: by, Reason: strings.TrimSpace(reason)})
}

// Retracted lists suppressed records a grant reaches, most recently retracted
// first. It is the only listing that shows them, for restore; recall and
// search never do.
func (s *State) Retracted(g Grant) []Record {
	var out []Record
	for _, r := range s.recs {
		if g.sees(r.Profile) && r.Suppressed() {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Record) int {
		if c := strings.Compare(b.RetractedAt, a.RetractedAt); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// BulkScope is what a bulk retract would take out: exactly one of Query (every
// word a whole word of the record) or IDs, within the grant's own profile.
// Shared records are never bulk-retracted.
type BulkScope struct {
	Query string
	IDs   []string
}

func (sc BulkScope) describe(profile string) string {
	if len(sc.IDs) > 0 {
		return fmt.Sprintf("%d named records of %s", len(sc.IDs), profile)
	}
	return fmt.Sprintf("records of %s matching %q", profile, sc.Query)
}

// bulkMost caps one bulk retract; a broader sweep is split into confirmed
// scopes instead of confirmed once and regretted.
const bulkMost = 1000

// RetractBulk makes the events for a bulk retract, or refuses. Bulk is where
// the Dec 29 cleanup went wrong — a broad "QA" search retracted about 186
// records with no count ever confirmed — so the scope and the expected count
// are both required, the count is checked against what the scope matches
// right now, and a mismatch retracts nothing. A reason is required too.
// Single Retract is unchanged.
func (s *State) RetractBulk(g Grant, sc BulkScope, expected int, by, reason string) ([]core.Event, []string, error) {
	if err := checkByReason(by, reason); err != nil {
		return nil, nil, err
	}
	if strings.TrimSpace(reason) == "" {
		return nil, nil, errors.New("a bulk retract needs a reason")
	}
	if expected < 1 {
		return nil, nil, errors.New("a bulk retract needs the expected count confirmed: say how many records the scope should match")
	}
	if (strings.TrimSpace(sc.Query) == "") == (len(sc.IDs) == 0) {
		return nil, nil, errors.New("a bulk retract needs exactly one scope: a query, or a list of ids")
	}
	var matched []Record
	if len(sc.IDs) > 0 {
		seen := map[string]bool{}
		for _, x := range sc.IDs {
			x = strings.TrimSpace(x)
			if x == "" || seen[x] {
				return nil, nil, fmt.Errorf("bulk retract refused: %q is empty or named twice; nothing was retracted", x)
			}
			seen[x] = true
			r, ok := s.Get(g, x)
			if !ok || r.Profile != g.Profile {
				return nil, nil, fmt.Errorf("bulk retract refused: %s is not a standing record of %s; nothing was retracted", x, g.Profile)
			}
			matched = append(matched, r)
		}
	} else {
		terms := split(strings.ToLower(sc.Query))
		if len(terms) == 0 {
			return nil, nil, errors.New("a bulk retract query needs at least one word")
		}
		for _, r := range s.visible(g) {
			// Superseded records already do not answer; a query scope counts
			// what search would show, so the confirmed count can be checked
			// against a search first. Naming one by id still works.
			if r.Profile != g.Profile || r.Superseded != "" {
				continue
			}
			tokens := map[string]bool{}
			for _, w := range split(strings.ToLower(strings.Join(
				append([]string{r.Subject, r.Value, r.Text, r.Quote}, r.Also...), " "))) {
				tokens[w] = true
			}
			if !slices.ContainsFunc(terms, func(t string) bool { return !tokens[t] }) {
				matched = append(matched, r)
			}
		}
		slices.SortFunc(matched, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	}
	if len(matched) != expected {
		return nil, nil, fmt.Errorf("bulk retract refused: %s matches %d records, not the expected %d; nothing was retracted. Confirm the count and retry",
			sc.describe(g.Profile), len(matched), expected)
	}
	if len(matched) > bulkMost {
		return nil, nil, fmt.Errorf("bulk retract refused: %s matches %d records, more than the %d one bulk may take; split the scope; nothing was retracted",
			sc.describe(g.Profile), len(matched), bulkMost)
	}
	var evs []core.Event
	var ids []string
	for _, r := range matched {
		ev, err := s.propose(g, r.Profile, EvForgotten, Forgotten{ID: r.ID, By: by,
			Reason: strings.TrimSpace(reason), Scope: sc.describe(g.Profile), Expected: expected})
		if err != nil {
			return nil, nil, err
		}
		evs, ids = append(evs, ev), append(ids, r.ID)
	}
	return evs, ids, nil
}
