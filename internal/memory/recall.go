package memory

import (
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Recall improvements borrowed from Hindsight's recall pipeline
// (semantic + BM25 + graph + temporal, fused): entity-graph expansion
// across tasks, temporal/as-of handling, and an abstention signal.
// Embeddings run locally by default (internal/embed); a reranker is
// the part not borrowed here, see docs/guide/memory.md.

// Outcome is what a recall came to, beyond the hits themselves: how
// much of the question the best record covers, which telling words no
// returned record covers, and whether memory should abstain — say
// nothing states this — instead of handing back its closest record as
// if it were the answer. "What is the cabin wifi password" used to
// answer with the home wifi password; the closest record is not an
// answer when the question's scope word is nowhere in it.
type Outcome struct {
	Abstained bool
	Coverage  float64  // weighted share of the question's telling words the best direct hit has
	Missing   []string // telling words no returned record covers
	History   bool     // the question asked about the past; superseded facts are included, labelled
}

// historyIntent says whether a short question asks about how things
// were: "originally", "before X", "used to", an as-of date. A long
// brief is not a question, so history is only read from short queries;
// a task brief that happens to say "before" must not pull superseded
// facts into what a worker is told.
func historyIntent(query string) bool {
	words := split(strings.ToLower(query))
	if len(words) == 0 || len(words) > 16 {
		return false
	}
	if _, ok := asOfDate(query); ok {
		return true
	}
	for i, w := range words {
		switch w {
		case "originally", "previously", "earlier", "formerly", "initially", "before", "history", "historical":
			return true
		case "used":
			if i+1 < len(words) && words[i+1] == "to" {
				return true
			}
		}
	}
	return false
}

// earliestIntent is "originally / first / initially": not just the
// past, but the first word on a thing.
func earliestIntent(query string) bool {
	for _, w := range split(strings.ToLower(query)) {
		if w == "originally" || w == "first" || w == "initially" || w == "earliest" {
			return true
		}
	}
	return false
}

var monthNames = map[string]time.Month{
	"january": time.January, "february": time.February, "march": time.March,
	"april": time.April, "may": time.May, "june": time.June,
	"july": time.July, "august": time.August, "september": time.September,
	"october": time.October, "november": time.November, "december": time.December,
	"jan": time.January, "feb": time.February, "mar": time.March,
	"apr": time.April, "jun": time.June, "jul": time.July,
	"aug": time.August, "sep": time.September, "sept": time.September,
	"oct": time.October, "nov": time.November, "dec": time.December,
}

// asOfDate reads a month-and-year date a question asks about: "who was
// his employer in February 2025". A bare month ("the conference on
// 14 May") is not an as-of date; the year is what makes it one.
func asOfDate(text string) (time.Time, bool) {
	words := split(strings.ToLower(text))
	for i, w := range words {
		month, ok := monthNames[w]
		if !ok {
			continue
		}
		for _, j := range []int{i + 1, i - 1} {
			if j < 0 || j >= len(words) {
				continue
			}
			if year, err := strconv.Atoi(words[j]); err == nil && year >= 1900 && year <= 2200 {
				return time.Date(year, month, 15, 0, 0, 0, 0, time.UTC), true
			}
		}
	}
	return time.Time{}, false
}

// validity reads when a record says a thing held: "worked at Helios
// until March 2025", "started at Vertex in April 2025". Either end may
// be unknown. It is read from the words, not from when the fact was
// learned: a fact learned today can be about 2025.
func validity(r Record) (from, until time.Time) {
	words := split(strings.ToLower(r.Subject + " " + r.Text + " " + r.Value))
	for i := range words {
		var at time.Time
		var ok bool
		if i+1 < len(words) {
			at, ok = asOfDate(words[i] + " " + words[i+1])
		}
		if !ok || i == 0 {
			continue
		}
		switch words[i-1] {
		case "until", "before", "to", "through", "ended", "ends":
			until = at
		case "from", "since", "starting", "started", "began", "in", "on":
			if from.IsZero() {
				from = at
			}
		}
	}
	return from, until
}

// anchorOf reads "before Vertex" / "after the move": the word after
// before/after, when it names a value some fact holds. That fact is
// the reference point of the question, not its answer.
func anchorOf(query string) (term string, before bool) {
	words := split(strings.ToLower(query))
	for i, w := range words {
		if (w == "before" || w == "after") && i+1 < len(words) {
			next := words[i+1]
			if next == "the" || next == "a" || next == "an" {
				if i+2 < len(words) {
					next = words[i+2]
				} else {
					continue
				}
			}
			return next, w == "before"
		}
	}
	return "", false
}

// entityTokens are the names a fact is about or points at: its value's
// words and the capitalised words of its claim. They are the edges of
// the entity graph — "label printer vendor = Barcodes-R-Us" points at
// Barcodes-R-Us, whose warranty fact is the second hop of "how long is
// the warranty on the label printer". Same-task neighbours never made
// that hop, because the two facts came from different tasks.
func entityTokens(r Record) map[string]bool {
	out := map[string]bool{}
	for _, w := range split(strings.ToLower(r.Value)) {
		if len([]rune(w)) >= 4 && !stop[w] {
			out[w] = true
		}
	}
	for _, w := range strings.FieldsFunc(r.Text, func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsNumber(c)
	}) {
		if rs := []rune(w); len(rs) >= 4 && unicode.IsUpper(rs[0]) && !stop[strings.ToLower(w)] {
			out[strings.ToLower(w)] = true
		}
	}
	return out
}

func subjectWordSet(r Record) map[string]bool {
	out := map[string]bool{}
	for _, w := range split(strings.ToLower(r.Subject + " " + strings.Join(r.Also, " "))) {
		if len([]rune(w)) >= 3 && !stop[w] {
			out[w] = true
		}
	}
	return out
}

// assess decides abstention from the question's telling words, what
// the returned records cover between them, and the subjects standing
// in memory. It abstains when nothing was found, when the best record
// covers little of the question, or when the question swaps a scope
// word of the best fact's subject for one memory knows in another
// subject ("cabin wifi password" against "home wifi password": the
// head matches, the scope does not, and cabin is a scope memory uses
// elsewhere — so the home password is not the answer).
func assess(query string, terms []string, hits []Hit, visible []Record) Outcome {
	out := Outcome{}
	if len(terms) == 0 {
		out.Coverage = 1
		return out
	}
	union := map[string]bool{}
	for _, h := range hits {
		hay := hayOf(h.Record)
		cov := h.cov
		if cov == 0 {
			// A hit recall did not score (this task's own save, put
			// first by the caller) is judged by the words it covers.
			covered := 0
			for _, term := range terms {
				if termHit(hay, term) {
					covered++
				}
			}
			cov = float64(covered) / float64(len(terms))
		}
		out.Coverage = max(out.Coverage, cov)
		for w := range hay {
			union[w] = true
		}
	}
	for _, term := range terms {
		if !termHit(union, term) {
			out.Missing = append(out.Missing, term)
		}
	}
	// strongMeaning: a hit meaning found, standing well out from the
	// rest. It answers the paraphrase question word coverage cannot
	// judge, so the floor and subject-head rules below let it pass;
	// the scope rules still apply, because cabin is not home however
	// close in meaning.
	strongMeaning := false
	for _, h := range hits {
		if h.meaning >= 0.4 {
			strongMeaning = true
		}
	}
	// The floor is low on purpose: weighted coverage punishes a
	// question for its generic words ("odometer reading when the
	// automobile was last maintained" covers a fifth of its weight
	// and is still the answer), while a question memory cannot answer
	// at all ("Marco's blood type", a tenth) sits below it. The scope
	// rule below catches the near-duplicate case coverage cannot.
	if len(hits) == 0 || (out.Coverage < 0.15 && !strongMeaning) {
		out.Abstained = true
		return out
	}
	// Scope swap against the best fact.
	var best *Hit
	for i := range hits {
		if hits[i].Kind == KindFact {
			best = &hits[i]
			break
		}
	}
	if best != nil {
		subject := subjectWordSet(best.Record)
		shared := 0
		for _, term := range terms {
			if subject[term] || subject[stemOf(term)] {
				shared++
			}
		}
		// Scope words are subject modifiers, not heads: cabin in
		// "cabin backup time", home in "home wifi password". A head
		// ("warranty" in "Barcodes-R-Us warranty") is what a
		// question asks for, never a scope it swaps.
		knownScope := map[string]bool{}
		for _, r := range visible {
			if r.Kind == KindFact && r.ID != best.ID {
				words := split(strings.ToLower(r.Subject))
				for _, w := range words[:max(len(words)-1, 0)] {
					if len([]rune(w)) >= 3 && !stop[w] {
						knownScope[w] = true
					}
				}
			}
		}
		for _, term := range out.Missing {
			if shared >= 2 && knownScope[term] {
				out.Abstained = true
			}
		}
		// One telling word missing from a question the records
		// otherwise cover well is a scope swap memory has no word
		// for elsewhere: "the neighbour's phone number" against the
		// plumber's, "motorbike insurance" against the car's, "his
		// blood type" against his blood pressure medication. A
		// paraphrase misses most of its words, not exactly one, and
		// a month name is a date the question asks about, not a
		// scope. Meaning closeness does not rescue these: a near
		// neighbour is exactly what meaning finds.
		if out.Coverage >= 0.4 && len(out.Missing) == 1 {
			// "how long is the warranty" misses only "long", which
			// asks the shape of the answer, not its scope.
			_, isMonth := monthNames[out.Missing[0]]
			generic := slices.Contains([]string{"long", "much", "many", "far", "old", "often"}, out.Missing[0])
			if !isMonth && !generic {
				out.Abstained = true
			}
		}
		// Scope word before the shared head, covered only by some
		// other record in the hits: "cabin wifi password" brings
		// cabin-backup records along, so cabin is not missing from
		// the union, but it is missing from the best fact and sits
		// where a scope sits, right before the head it scopes.
		bestHay := hayOf(best.Record)
		for i, term := range terms {
			if i+1 < len(terms) && shared >= 2 && knownScope[term] &&
				!termHit(bestHay, term) && subject[terms[i+1]] {
				out.Abstained = true
			}
		}
		// Subject-head rule: the question asks about something the
		// best fact is not about. "Marco's blood type" finds Marco's
		// report format — the modifier matches, the head (format)
		// does not, and most of the question is missing. A question
		// word can cover a head slot ("when" asks for a date).
		if len(out.Missing) >= 2 && len(out.Missing)*2 >= len(terms) {
			if words := split(strings.ToLower(best.Subject)); len(words) > 0 {
				head := words[len(words)-1]
				covered := false
				for _, term := range terms {
					if termHit(map[string]bool{head: true, stemOf(head): true}, term) {
						covered = true
					}
				}
				q := " " + strings.ToLower(query) + " "
				switch {
				case strings.Contains(q, " when ") && slices.Contains([]string{"date", "time", "day", "expiry", "deadline", "schedule"}, head):
					covered = true
				case strings.Contains(q, " where ") && slices.Contains([]string{"city", "location", "address", "place", "host"}, head):
					covered = true
				case (strings.Contains(q, " how much ") || strings.Contains(q, " how long ") || strings.Contains(q, " how many ")) &&
					slices.Contains([]string{"amount", "price", "cost", "threshold", "allowance", "duration", "rent", "warranty"}, head):
					covered = true
				}
				// A record found by meaning, standing well out from the
				// rest, is not withheld for sharing no words with the
				// question — that is the paraphrase case embeddings
				// exist for ("tooth doctor" for the dentist). The scope
				// rule above still applies: cabin is not home, however
				// close in meaning.
				if !covered && best.meaning < 0.4 {
					out.Abstained = true
				}
			}
		}
	}
	return out
}

// RecallChecked is Recall with its Outcome: whether memory abstains,
// what the question's words were not covered by, and whether history
// was asked for. Callers answering a question should use it (or
// ForBriefChecked) so a closest record is never passed off as an
// answer memory does not hold.
func (ix *Index) RecallChecked(query string, g Grant, now time.Time, limit int) ([]Hit, Outcome, error) {
	return ix.recall(query, g, now, limit, historyIntent(query))
}

// Assess is the Outcome for hits found another way (Find, with
// embeddings merged): the same abstention rules over the final hits.
func (ix *Index) Assess(query string, g Grant, hits []Hit) Outcome {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	_, terms := queryTerms(query)
	out := assess(query, terms, hits, ix.st.visible(g))
	out.History = historyIntent(query)
	return out
}

// ForBriefChecked is ForBrief for a checked recall. When memory
// abstains it says so and withholds the closest records: handing them
// over with a warning still puts the wrong password in front of a
// model that asked for the cabin one.
func ForBriefChecked(hits []Hit, out Outcome) string {
	if out.Abstained {
		missing := ""
		if len(out.Missing) > 0 {
			missing = " Nothing remembered covers: " + strings.Join(out.Missing, ", ") + "."
		}
		return "Nothing in memory states this." + missing +
			" The closest records do not answer it; do not answer from them.\n"
	}
	return ForBrief(hits)
}

// queryTerms is a query's telling words and the FTS words they expand
// to (synonyms included), as search has always cut them.
func queryTerms(query string) (words, terms []string) {
	seen := map[string]bool{}
	for _, w := range split(query) {
		lower := strings.ToLower(w)
		if seen[lower] || stop[lower] || (len([]rune(w)) < 2 && !unicode.IsDigit([]rune(w)[0])) {
			continue
		}
		seen[lower] = true
		terms = append(terms, lower)
		words = append(words, w)
		for _, syn := range synonyms[lower] {
			if !seen[syn] {
				seen[syn] = true
				words = append(words, syn)
			}
		}
		if len(terms) == 128 {
			break
		}
	}
	return words, terms
}
