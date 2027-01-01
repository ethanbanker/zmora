package memory

import (
	"encoding/binary"
	"math"
	"strings"
	"time"
)

// Vectors are what an embedding model made of a record. They only help to find it.
// Like the rest of the index they can be made again, and those of another model are
// not comparable, so each is kept with the model's name.

type vector []float32

func pack(v vector) []byte {
	b := make([]byte, 0, 4*len(v))
	for _, x := range v {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(x))
	}
	return b
}

func unpack(b []byte) vector {
	v := make(vector, len(b)/4)
	for i := range v {
		v[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return v
}

func unit(v []float32) vector {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 || math.IsNaN(sum) || math.IsInf(sum, 0) {
		return nil
	}
	out, n := make(vector, len(v)), float32(1/math.Sqrt(sum))
	for i, x := range v {
		out[i] = x * n
	}
	return out
}

func dot(a, b vector) (sum float64) {
	if len(a) != len(b) {
		return 0
	}
	for i := range a {
		sum += float64(a[i]) * float64(b[i])
	}
	return sum
}

// embedText is what an embedding model is given of a record: the
// subject, value and claim, without the quote (which repeats the
// claim), speaker and status (which say nothing about meaning).
// Shorter is also cheaper: every token is a forward pass.
func embedText(r Record) string {
	if r.Suppressed() {
		return ""
	}
	return strings.Join(append([]string{r.Subject, r.Value, r.Text}, r.Also...), "\n")
}

// Blank lists what the model has not seen yet, newest first, with the text to give it.
// Only a person's own records: what is shared is found by words, so that nobody's
// provider is sent what others wrote. BlankFor is for the model that
// runs on this machine, where shared records may be embedded too.
func (ix *Index) Blank(profile, model string, most int) (ids, texts []string, err error) {
	return ix.BlankFor(Grant{Profile: profile}, model, most)
}

func (ix *Index) BlankFor(g Grant, model string, most int) (ids, texts []string, err error) {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if ix.bad != nil {
		return nil, nil, ix.bad
	}
	have := map[string]bool{}
	rows, err := ix.db.Query(`SELECT id, text FROM vectors WHERE model=?`, model)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, nil, err
		}
		have[id+"\x00"+text] = true
	}
	for _, r := range ix.st.visible(g) {
		if len(ids) == most {
			break
		}
		if text := embedText(r); r.Superseded == "" && !have[r.ID+"\x00"+text] {
			ids, texts = append(ids, r.ID), append(texts, text)
		}
	}
	return ids, texts, rows.Err()
}

// SetVectors keeps what the model made of records, and drops those of records and
// models that are gone.
func (ix *Index) SetVectors(model string, ids, texts []string, vs [][]float32) error {
	ix.mu.Lock()
	defer ix.mu.Unlock()
	tx, err := ix.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, v := range vs {
		if _, err := tx.Exec(`INSERT INTO vectors(id,model,text,body) VALUES(?,?,?,?) ON CONFLICT(id) DO UPDATE SET model=excluded.model, text=excluded.text, body=excluded.body`,
			ids[i], model, texts[i], pack(unit(v))); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM vectors WHERE id NOT IN (SELECT id FROM records)`); err != nil {
		return err
	}
	return tx.Commit()
}

// Meaning is a question as an embedding model sees it. Floor, when
// set, is the least cosine at which meaning alone may bring a record
// into recall: standing out from the rest is not enough when every
// record is unlike the question ("truck licence plate" against a
// memory of services and passwords). The local model sets it from
// its measured cosine scale; a provider model leaves it unset and
// keeps the standing-out rule alone, as before.
type Meaning struct {
	Model  string
	Vector []float32
	Floor  float64
}

// minRecords is how many there must be before one can stand out.
const minRecords = 12

// near finds the records closest in meaning. How alike two unrelated texts look differs
// from model to model, so there is no fixed limit: a record has to stand out from the
// rest by two standard deviations. Needs mu.
func (ix *Index) near(m Meaning, visible []Record) (map[string]float64, error) {
	want := unit(m.Vector)
	if want == nil {
		return nil, nil
	}
	rows, err := ix.db.Query(`SELECT id, body FROM vectors WHERE model=?`, m.Model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	mine := map[string]bool{}
	for _, r := range visible {
		mine[r.ID] = true
	}
	all := map[string]float64{}
	for rows.Next() {
		var id string
		var b []byte
		if err := rows.Scan(&id, &b); err != nil {
			return nil, err
		}
		if mine[id] {
			all[id] = dot(want, unpack(b))
		}
	}
	if err := rows.Err(); err != nil || len(all) < minRecords {
		return nil, err
	}
	var sum, sq float64
	for _, x := range all {
		sum += x
	}
	mean := sum / float64(len(all))
	for _, x := range all {
		sq += (x - mean) * (x - mean)
	}
	dev := math.Sqrt(sq / float64(len(all)))
	for id, x := range all {
		if dev < 1e-6 || (x-mean)/dev < 2 || x < m.Floor {
			delete(all, id)
		} else {
			all[id] = min((x-mean)/dev, 5) / 5
		}
	}
	return all, nil
}

// Find is Recall by words and by meaning together. With brief set it is as strict as
// Relevant: sharing one word is not enough.
func (ix *Index) Find(query string, m Meaning, g Grant, now time.Time, limit int, brief bool) ([]Hit, error) {
	var byWords []Hit
	var err error
	if brief {
		byWords, err = ix.Relevant(query, g, now, 0)
	} else {
		byWords, err = ix.Recall(query, g, now, 0)
	}
	if err != nil || len(m.Vector) == 0 {
		if limit > 0 && len(byWords) > limit {
			byWords = byWords[:limit]
		}
		return byWords, err
	}
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if ix.bad != nil {
		return nil, ix.bad
	}
	visible := ix.st.visible(g)
	near, err := ix.near(m, visible)
	if err != nil {
		return nil, err
	}
	best := 0.0
	for _, h := range byWords {
		best = max(best, h.Score)
	}
	// Each kind of search gives up to 1, so a record both find comes first.
	score := map[string]float64{}
	for _, h := range byWords {
		if best > 0 {
			score[h.ID] = h.Score / best
		}
	}
	matcher := ix.st.retractedMatcherFor(g)
	history := historyIntent(query) && !brief
	covOf := map[string]float64{}
	entityOf := map[string]bool{}
	for _, h := range byWords {
		covOf[h.ID] = h.cov
		entityOf[h.ID] = h.entity
	}
	var out []Hit
	for _, r := range visible {
		age := now.Sub(when(r.Reinforced))
		w, words := score[r.ID]
		n, close := near[r.ID]
		if (r.Superseded == "" || history) && (words || close) && !quotesAnyRetracted(matcher, r) {
			// cov stays the real word coverage (0 for meaning-only):
			// abstention reads it to tell a paraphrase (low coverage,
			// strong meaning) from a scope swap (high coverage, one
			// telling word missing).
			// The word part is scaled by coverage: the best word hit
			// is normalised to 1 however weak its match ("stay"
			// finding the Lisbon move for a work-permit question),
			// and unscaled it drowns the meaning score that found
			// the answer. A record covering the question keeps its
			// full word score.
			wordScore := w * (0.3 + 0.7*covOf[r.ID])
			// And meaning counts less where words already cover the
			// question: it must not demote the entity hop or history
			// record word recall ranked first ("warranty on the
			// label printer", "worked before Vertex").
			meaningScore := n * decay(age) * r.Confidence * (1 - 0.7*covOf[r.ID])
			if entityOf[r.ID] {
				// An entity hop is the second half of a two-hop
				// answer word recall already ranked first; meaning
				// closeness to the first hop must not demote it.
				wordScore *= 1.35
			}
			out = append(out, Hit{Record: r, Age: age, Score: wordScore + meaningScore, History: r.Superseded != "", direct: words || close, entity: entityOf[r.ID], cov: covOf[r.ID], meaning: n})
		}
	}
	sortHits(out)
	if limit > 0 && len(out) > limit {
		// At most two records of one task, as in word recall: the
		// fact and its evidence, not a third copy in a slot another
		// answer needed. Backfilled if short.
		var picked, held []Hit
		perTask := map[string]int{}
		for _, h := range out {
			if len(picked) == limit {
				break
			}
			if perTask[h.Task] >= 2 {
				held = append(held, h)
				continue
			}
			perTask[h.Task]++
			picked = append(picked, h)
		}
		for _, h := range held {
			if len(picked) == limit {
				break
			}
			picked = append(picked, h)
		}
		out = picked
	}
	return out, nil
}
