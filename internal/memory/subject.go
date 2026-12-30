package memory

import (
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
)

// Write-time subject resolution, borrowed from Hindsight's entity
// canonicalisation at retain time. The extractor is told the subjects
// already in use and usually reuses one, but when it paraphrases anyway
// ("invoicing service listen port", then "port the invoicing daemon
// binds", then "invoicing API socket") string equality saw three
// unrelated subjects, so a correction superseded nothing and all three
// values stood. Here a new subject is matched against the subjects
// already standing by folded token similarity — no embedding model
// needed — and a clear match makes the new fact about the existing
// subject, with its own wording kept in Also. The match is a pure
// function of the state the log has folded so far, so replaying the log
// resolves every subject the same way.

// conceptOf folds subject words that name the same slot of a thing.
// Only slot words are folded, never the thing itself: "home backup
// time" and "office backup time" keep their different scope words and
// stay different subjects, as do "Priya report format" and "Marco
// report format".
var conceptOf = func() map[string]string {
	out := map[string]string{}
	for canon, words := range map[string][]string{
		"port":           {"port", "socket", "listen", "listening", "bind", "binds", "bound"},
		"service":        {"service", "daemon", "api", "app", "application"},
		"host":           {"host", "hostname", "machine", "box", "node"},
		"address":        {"address", "addr", "ip", "url", "endpoint", "gateway"},
		"database":       {"database", "db", "datastore"},
		"password":       {"password", "pw", "passphrase", "credential", "credentials"},
		"owner":          {"owner", "owns", "owned", "maintainer"},
		"employer":       {"employer", "job", "workplace"},
		"city":           {"city", "town", "location"},
		"expiry":         {"expiry", "expire", "expires", "expiration", "validity"},
		"vendor":         {"vendor", "supplier", "seller", "bought", "purchased"},
		"target":         {"target", "destination"},
		"schedule":       {"schedule", "scheduled", "runs", "running", "time"},
		"format":         {"format", "formatting"},
		"colour":         {"colour", "color"},
		"directory":      {"directory", "dir", "folder", "path"},
		"repository":     {"repository", "repo"},
		"configuration":  {"configuration", "config", "settings", "setting"},
		"environment":    {"environment", "env"},
		"authentication": {"authentication", "auth"},
		"user":           {"user", "usr", "username", "account"},
	} {
		for _, w := range words {
			out[w] = canon
		}
	}
	return out
}()

// subjectTokens is a subject as a set of folded tokens: abbreviations
// and slot synonyms folded, plurals trimmed, filler dropped. Numbers
// and identifiers (svc23, host-01) are kept as they are; they are what
// tells two otherwise identical subjects apart.
func subjectTokens(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range split(norm(s)) {
		switch w {
		case "the", "a", "an", "of", "for", "to", "is", "on", "in", "at":
			continue
		}
		if c, ok := conceptOf[w]; ok {
			w = c
		} else {
			// Morphology: deployment/deploy, listening/listen.
			for _, suf := range []string{"ingly", "ing", "ment", "edly", "ed", "es", "s"} {
				if len(w) > len(suf)+3 && strings.HasSuffix(w, suf) {
					w = strings.TrimSuffix(w, suf)
					break
				}
			}
			if c, ok := conceptOf[w]; ok {
				w = c
			}
		}
		out[w] = true
	}
	return out
}

// subjectSimilarity is the Jaccard share of folded tokens, or 0 when
// the two subjects must not be merged however alike they look: they
// differ by a number or identifier (svc23 port / svc24 port, marker 1
// colour / marker 2 colour), or they share only slot words and no word
// naming the thing itself (one service's port is not another's).
func subjectSimilarity(a, b string) float64 {
	return similarityOf(subjectTokens(a), subjectTokens(b))
}

// subjectSimilarity is subjectSimilarity with the token sets cached on
// the state: resolving one fact compares against every standing
// subject, and re-tokenising each of them per fact is the upkeep
// loop's whole cost at a few thousand records.
func (s *State) subjectSimilarity(a, b string) float64 {
	return similarityOf(s.tokensOf(a), s.tokensOf(b))
}

func (s *State) tokensOf(subject string) map[string]bool {
	if s.subjects == nil {
		s.subjects = map[string]map[string]bool{}
	}
	if tokens, ok := s.subjects[subject]; ok {
		return tokens
	}
	tokens := subjectTokens(subject)
	s.subjects[subject] = tokens
	return tokens
}

func similarityOf(ta, tb map[string]bool) float64 {
	if len(ta) == 0 || len(tb) == 0 {
		return 0
	}
	shared, thing := 0, false
	for w := range ta {
		if tb[w] {
			shared++
			if conceptOf[w] == "" && !hasDigit(w) {
				thing = true
			}
		}
	}
	if !thing {
		return 0
	}
	for w := range ta {
		if !tb[w] && hasDigit(w) {
			return 0 // a differing number or id is a different thing
		}
	}
	for w := range tb {
		if !ta[w] && hasDigit(w) {
			return 0
		}
	}
	return float64(shared) / float64(len(ta)+len(tb)-shared)
}

func hasDigit(s string) bool {
	return strings.ContainsAny(s, "0123456789")
}

// resolveSubject finds the standing subject a new subject is a
// rewording of, or "". A match must be strong (at least three fifths
// of the folded tokens shared — "home backup time" against "office
// backup time" is one half and does not merge) and clearly the best:
// two different subjects matching about equally is ambiguity a person
// or a later correction settles, not a guess made at write time.
// Exact canonSubject equality is the caller's fast path and is not
// repeated here.
func (s *State) resolveSubject(profile, subject string) string {
	if norm(subject) == "" {
		return ""
	}
	seen := map[string]bool{}
	best, bestScore, second := "", 0.0, 0.0
	for _, r := range s.recs {
		if r.Kind != KindFact || r.Profile != profile || r.Suppressed() || norm(r.Subject) == "" {
			continue
		}
		for _, cand := range append([]string{r.Subject}, r.Also...) {
			// An alias of the best subject is not a competing subject:
			// ambiguity is between different standing subjects.
			key := canonSubject(r.Subject) + "\x00" + canonSubject(cand)
			if seen[key] {
				continue
			}
			seen[key] = true
			score := s.subjectSimilarity(subject, cand)
			switch {
			case canonSubject(r.Subject) == canonSubject(best):
				bestScore = max(bestScore, score)
			case score > bestScore:
				best, bestScore, second = r.Subject, score, bestScore
			case score > second:
				second = score
			}
		}
	}
	if bestScore >= 0.6 && bestScore > second+0.1 {
		return best
	}
	return ""
}

// factsAbout is every standing fact about a subject, including ones
// filed under a rewording that resolves to it or that it resolves to.
// It is what a correction supersedes and what an update settles
// against, so the chain holds even for facts written before resolution
// existed (an old log replayed, say).
func (s *State) factsAbout(profile, subject string) []Record {
	out := s.facts(profile, subject)
	if norm(subject) == "" {
		return out
	}
	have := map[string]bool{}
	for _, r := range out {
		have[r.ID] = true
	}
	for _, r := range s.recs {
		if r.Kind != KindFact || r.Profile != profile || r.Suppressed() || have[r.ID] || norm(r.Subject) == "" {
			continue
		}
		if s.subjectSimilarity(subject, r.Subject) >= 0.6 ||
			slices.ContainsFunc(r.Also, func(x string) bool { return s.subjectSimilarity(subject, x) >= 0.6 }) {
			out = append(out, r)
			have[r.ID] = true
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// updateWords say a telling replaces what came before, even when the
// extractor did not label it corrected.
var updateWords = map[string]bool{
	"now": true, "replaced": true, "replaces": true, "changed": true,
	"changes": true, "moved": true, "updated": true, "updates": true,
	"instead": true, "switched": true, "switches": true,
	"migrated": true, "renamed": true, "new": true,
}

// autoSettles says whether a new telling of a subject settles against
// the old value by recency instead of opening a dispute for a person.
// Hindsight refines observations with newer evidence; Zmora's rule
// that only a person settles a dispute stays for genuine disagreement:
// near-simultaneous tellings with no update language, a weaker speaker
// overruling a person, a plan or a guess, anything already argued
// about (a person may have decided), and anything without its verbatim
// quote all stay disputes. What settles is a quoted, newer telling
// from another task, by a speaker at least as strong, that either says
// it is an update or arrives long after the old value was last seen.
func (s *State) autoSettles(ev core.Event, p Fact, o Record, from string) bool {
	if len(p.Contradicts) > 0 || len(strings.TrimSpace(p.Quote)) < 12 {
		return false
	}
	switch p.Status {
	case "", "said", "done":
	default:
		return false // planned, uncertain, failed, corrected: not a plain update
	}
	if speakerRank(p.Speaker) < speakerRank(o.Speaker) {
		return false // an agent does not silently overrule a person
	}
	if slices.Contains(o.Tasks, from) || s.argued(o.ID) {
		return false
	}
	if p.Confidence < o.Confidence-0.25 {
		return false
	}
	now, seen := when(ev.TS), when(o.Reinforced)
	if !now.After(seen) {
		return false
	}
	if now.Sub(seen) >= 30*24*time.Hour {
		return true
	}
	for _, w := range split(norm(p.Claim + " " + p.Quote)) {
		if updateWords[w] {
			return true
		}
	}
	return strings.Contains(norm(p.Claim+" "+p.Quote), "no longer")
}

func speakerRank(speaker string) int {
	switch speaker {
	case "person":
		return 2
	case "agent", "system":
		return 1
	}
	return 1
}
