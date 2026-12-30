package memory

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"zmora/internal/core"
)

// chunk keeps one verbatim chunk of a finished task, as retain does.
func (h *host) chunk(profile, task, text string) string {
	h.t.Helper()
	err := h.do(func(s *State) (core.Event, error) {
		return s.RetainChunk(Grant{Profile: profile}, Chunk{Task: task, Speaker: "person", Status: "said", Text: text, Ordinal: 0})
	})
	if err != nil {
		h.t.Fatal(err)
	}
	return id("ch_", profile, task, "0")
}

func (h *host) retract(g Grant, id, by, reason string) error {
	h.t.Helper()
	return h.do(func(s *State) (core.Event, error) { return s.Retract(g, id, by, reason) })
}

func (h *host) restore(g Grant, id, by, reason string) error {
	h.t.Helper()
	return h.do(func(s *State) (core.Event, error) { return s.Restore(g, id, by, reason) })
}

func (h *host) retracted(g Grant) (out []Record) {
	h.ix.Read(func(s *State) error { out = s.Retracted(g); return nil })
	return
}

// The Dec 29 QA gap: the fact was retracted but its verbatim chunk still
// answered. Retracting a fact must suppress its chunk and episode too, in
// recall, in a brief, and in listings — and restoring it brings them back.
func TestRetractSuppressesChunkAndEpisodeAndRestoreBringsBack(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	chunkID := h.chunk("p1", "t_1", "please remember the staging port is 8080 for the deploy")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8, Quote: "staging port is 8080", Speaker: "person", Status: "said"})
	factID := factID(t, h, "p1", "8080")

	if err := h.retract(g, factID, "agent:muse (full access for p1)", "the port moved"); err != nil {
		t.Fatal(err)
	}
	for _, hit := range h.recall(g, "staging port 8080") {
		if strings.Contains(hit.Text, "8080") {
			t.Fatalf("retracted claim still recalled via %s %s: %q", hit.Kind, hit.ID, hit.Text)
		}
	}
	if hits, err := h.ix.Relevant("what is the staging port 8080", g, h.now, 5); err != nil || len(hits) != 0 {
		t.Fatalf("retracted claim in a brief: %v %v", hits, err)
	}
	if _, ok := h.get(g, chunkID); ok {
		t.Fatal("source chunk still gettable")
	}
	// The chunk alone cannot be restored; the fact is the root.
	if err := h.restore(g, chunkID, "kim", ""); err == nil || !strings.Contains(err.Error(), factID) {
		t.Fatalf("restoring evidence alone: %v", err)
	}
	// Another profile cannot restore it.
	if err := h.restore(Grant{Profile: "p2"}, factID, "kim", ""); err == nil {
		t.Fatal("another profile restored it")
	}
	gone := h.retracted(g)
	if len(gone) != 3 { // fact, chunk, episode
		t.Fatalf("retracted list: %+v", gone)
	}
	for _, r := range gone {
		if r.ID == factID && (r.RetractedBy == "" || r.RetractedReason != "the port moved") {
			t.Fatalf("retraction not audited on the record: %+v", r)
		}
	}
	if err := h.restore(g, factID, "kim", "it was right after all"); err != nil {
		t.Fatal(err)
	}
	foundFact, foundChunk := false, false
	for _, hit := range h.recall(g, "staging port 8080") {
		foundFact = foundFact || hit.ID == factID
		foundChunk = foundChunk || hit.ID == chunkID
	}
	if !foundFact || !foundChunk {
		t.Fatalf("restore did not bring fact and chunk back: fact=%v chunk=%v", foundFact, foundChunk)
	}
	if err := h.restore(g, factID, "kim", ""); err == nil {
		t.Fatal("restoring a standing record accepted")
	}
	last := string(h.log[len(h.log)-1].Payload)
	if !strings.Contains(last, "kim") || !strings.Contains(last, "right after all") {
		t.Fatalf("restore not audited in the log: %s", last)
	}
	// A chunk retracted in its own right stays out when the fact is restored.
	if err := h.retract(g, chunkID, "kim", "not verbatim"); err != nil {
		t.Fatal(err)
	}
	if err := h.retract(g, factID, "kim", "wrong again"); err != nil {
		t.Fatal(err)
	}
	if err := h.restore(g, factID, "kim", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.get(g, chunkID); ok {
		t.Fatal("own-retracted chunk came back with the fact")
	}
	if err := h.restore(g, chunkID, "kim", ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.get(g, chunkID); !ok {
		t.Fatal("chunk not restored in its own right")
	}
}

// Evidence kept after the retraction — a task ending, a rebuild re-retaining
// it, an extractor learning from a retracted chunk — is born suppressed.
func TestEvidenceKeptAfterRetractIsBornSuppressed(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8, Quote: "staging port is 8080", Status: "said"})
	if err := h.retract(g, factID(t, h, "p1", "8080"), "kim", "wrong"); err != nil {
		t.Fatal(err)
	}
	// The chunk arrives only now.
	chunkID := h.chunk("p1", "t_1", "the staging port is 8080, remember it")
	if _, ok := h.get(g, chunkID); ok {
		t.Fatal("chunk kept after retract stands")
	}
	for _, hit := range h.recall(g, "staging port 8080") {
		if strings.Contains(hit.Text, "8080") {
			t.Fatalf("late chunk answers for the retracted fact: %+v", hit.Record)
		}
	}

	// A fact learned from a retracted chunk is kept but suppressed.
	h.episode("p1", "t_2", "Colour", "The harbour light is amber.")
	amber := h.chunk("p1", "t_2", "the harbour light is amber at dusk")
	if err := h.retract(g, amber, "kim", "misheard"); err != nil {
		t.Fatal(err)
	}
	h.learn("p1", Fact{Claim: "Harbour light is amber.", Subject: "harbour light", Value: "amber",
		Task: "t_2", Confidence: 0.8, Quote: "harbour light is amber", Status: "said"})
	for _, hit := range h.recall(g, "harbour light amber") {
		if hit.Kind == KindFact {
			t.Fatalf("fact from a retracted chunk stands: %+v", hit.Record)
		}
	}
	// But the same fact from a new task is news and stands.
	h.episode("p1", "t_3", "Colour again", "The harbour light is amber, confirmed.")
	h.learn("p1", Fact{Claim: "Harbour light is amber.", Subject: "harbour light", Value: "amber",
		Task: "t_3", Confidence: 0.8, Quote: "harbour light is amber", Status: "said"})
	found := false
	for _, hit := range h.recall(g, "harbour light amber") {
		found = found || hit.Kind == KindFact
	}
	if !found {
		t.Fatal("a new source did not bring the fact back")
	}
}

// Retraction and restore survive the index being made again from the log,
// which is how retractions from before restore existed become restorable.
func TestRetractSurvivesIndexRebuild(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	h.chunk("p1", "t_1", "the staging port is 8080")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8, Quote: "staging port is 8080", Status: "said"})
	factID := factID(t, h, "p1", "8080")
	if err := h.retract(g, factID, "kim", "wrong"); err != nil {
		t.Fatal(err)
	}
	h.ix.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		os.Remove(h.path + suffix)
	}
	h.open() // replays the whole log into a fresh index
	for _, hit := range h.recall(g, "staging port 8080") {
		if strings.Contains(hit.Text, "8080") {
			t.Fatalf("after rebuild the retracted claim answers: %+v", hit.Record)
		}
	}
	if err := h.restore(g, factID, "kim", "undo"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, hit := range h.recall(g, "staging port 8080") {
		found = found || hit.ID == factID
	}
	if !found {
		t.Fatal("restore after rebuild did not bring the fact back")
	}
}

// The false-rate gate for forgetting: a QA-style set of facts with verbatim
// chunks and episodes, half retracted. Asking after a retracted fact must
// not surface its value (target at most 5%, the Dec 29 QA measured 11%),
// and asking after a standing fact must still find it.
func TestRetractedFalseRateGate(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	const n = 40
	for i := 0; i < n; i++ {
		task := fmt.Sprintf("t_%d", i)
		value := fmt.Sprintf("zephyr%d", i)
		h.episode("p1", task, fmt.Sprintf("Marker %d", i),
			fmt.Sprintf("The marker%d colour is %s.", i, value))
		h.chunk("p1", task, fmt.Sprintf("please remember the marker%d colour is %s for later", i, value))
		h.learn("p1", Fact{Claim: fmt.Sprintf("Marker%d colour is %s.", i, value),
			Subject: fmt.Sprintf("marker%d colour", i), Value: value,
			Task: task, Confidence: 0.8, Quote: fmt.Sprintf("marker%d colour is %s", i, value),
			Speaker: "person", Status: "said"})
	}
	retracted := 0
	for i := 0; i < n; i += 2 {
		if err := h.retract(g, factID(t, h, "p1", fmt.Sprintf("zephyr%d", i)),
			"agent:qa (full access for p1)", "qa cleanup"); err != nil {
			t.Fatal(err)
		}
		retracted++
	}
	falseAnswers, falseHits, returned := 0, 0, 0
	for i := 0; i < n; i += 2 {
		hits, err := h.ix.Recall(fmt.Sprintf("marker%d colour", i), g, h.now, 5)
		if err != nil {
			t.Fatal(err)
		}
		answered := false
		for _, hit := range hits {
			returned++
			// Whole token: zephyr2 is not inside zephyr20.
			for _, w := range split(strings.ToLower(hit.Text + " " + hit.Quote)) {
				if w == fmt.Sprintf("zephyr%d", i) {
					answered = true
					falseHits++
					break
				}
			}
		}
		if answered {
			falseAnswers++
		}
	}
	found := 0
	for i := 1; i < n; i += 2 {
		hits, err := h.ix.Recall(fmt.Sprintf("marker%d colour", i), g, h.now, 5)
		if err != nil {
			t.Fatal(err)
		}
		for _, hit := range hits {
			if hit.Kind == KindFact && hit.Value == fmt.Sprintf("zephyr%d", i) {
				found++
				break
			}
		}
	}
	answerRate := float64(falseAnswers) / float64(retracted)
	hitRate := 0.0
	if returned > 0 {
		hitRate = float64(falseHits) / float64(returned)
	}
	t.Logf("retracted %d: false answers %d (%.3f), false hits %d/%d (%.3f), standing found %d/%d",
		retracted, falseAnswers, answerRate, falseHits, returned, hitRate, found, n-retracted)
	if answerRate > 0.05 || hitRate > 0.05 {
		t.Fatalf("false rate above 5%%: answers %.3f hits %.3f", answerRate, hitRate)
	}
	if float64(found)/float64(n-retracted) < 0.9 {
		t.Fatalf("standing facts found %d/%d", found, n-retracted)
	}
}

// Facts outrank their raw chunks: both match, the fact comes first even
// though the chunk's words match the query more exactly.
func TestFactOutranksItsChunk(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "Port", "done")
	h.chunk("p1", "t_1", "staging port staging port staging port is 8080 staging port")
	h.learn("p1", Fact{Claim: "It listens on 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.5, Quote: "staging port is 8080", Status: "said"})
	hits := h.recall(g, "staging port")
	if len(hits) < 2 || hits[0].Kind != KindFact {
		t.Fatalf("fact not first over its chunk: %+v", hits)
	}
	chunkAt := -1
	for i, hit := range hits {
		if hit.Kind == KindChunk {
			chunkAt = i
		}
	}
	if chunkAt < 1 {
		t.Fatalf("chunk missing or first: %+v", hits)
	}
}

// Bulk retract: the Dec 29 cleanup shape. A broad query with an unconfirmed
// count refuses and takes nothing; the confirmed count goes through, with
// the scope in the log. Ids are checked the same way.
func TestBulkRetractNeedsConfirmedScopeAndCount(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	// A superseded QA fact: already not answering, so a query scope does not
	// count it — the confirmed count is what a search would show.
	h.episode("p1", "t_old", "QA note", "QA marker 0 is zephyr9.")
	h.learn("p1", Fact{Claim: "QA marker 0 is zephyr9.", Subject: "qa marker 0", Value: "zephyr9",
		Task: "t_old", Confidence: 0.8, Status: "said"})
	for i := 0; i < 6; i++ {
		task := fmt.Sprintf("t_%d", i)
		h.episode("p1", task, "QA note", fmt.Sprintf("QA marker %d is zephyr%d.", i, i))
		f := Fact{Claim: fmt.Sprintf("QA marker %d is zephyr%d.", i, i),
			Subject: fmt.Sprintf("qa marker %d", i), Value: fmt.Sprintf("zephyr%d", i),
			Task: task, Confidence: 0.8, Status: "said"}
		if i == 0 {
			f.Quote, f.Status = "QA marker 0 is zephyr0, not zephyr9", "corrected"
		}
		h.learn("p1", f)
	}
	h.episode("p1", "t_keep", "Real", "The harbour light is amber.")
	h.learn("p1", Fact{Claim: "Harbour light is amber.", Subject: "harbour light", Value: "amber",
		Task: "t_keep", Confidence: 0.8, Status: "said"})

	bulk := func(sc BulkScope, expected int, reason string) ([]string, error) {
		var evs []core.Event
		var ids []string
		err := h.ix.Read(func(s *State) (err error) {
			evs, ids, err = s.RetractBulk(g, sc, expected, "agent:qa (full access for p1)", reason)
			return err
		})
		if err != nil {
			return nil, err
		}
		for _, ev := range evs {
			h.put(ev)
		}
		return ids, nil
	}
	standing := func() int {
		n := 0
		h.ix.Read(func(s *State) error {
			for _, r := range s.List(g) {
				if r.Kind == KindFact && r.Superseded == "" {
					n++
				}
			}
			return nil
		})
		return n
	}
	// "qa" matches 6 facts and 7 episodes (the superseded fact is not
	// counted). Guessing 6 refuses.
	if _, err := bulk(BulkScope{Query: "qa"}, 6, "cleanup"); err == nil ||
		!strings.Contains(err.Error(), "matches 13 records, not the expected 6") {
		t.Fatalf("mismatched bulk: %v", err)
	}
	if standing() != 7 {
		t.Fatalf("refused bulk took something: %d facts stand", standing())
	}
	if _, err := bulk(BulkScope{Query: "qa"}, 0, "cleanup"); err == nil {
		t.Fatal("bulk without an expected count accepted")
	}
	if _, err := bulk(BulkScope{Query: "qa"}, 13, ""); err == nil {
		t.Fatal("bulk without a reason accepted")
	}
	if _, err := bulk(BulkScope{}, 1, "cleanup"); err == nil {
		t.Fatal("bulk without a scope accepted")
	}
	if _, err := bulk(BulkScope{Query: "qa", IDs: []string{"f_x"}}, 1, "cleanup"); err == nil {
		t.Fatal("bulk with two scopes accepted")
	}
	ids, err := bulk(BulkScope{Query: "qa"}, 13, "qa cleanup")
	if err != nil || len(ids) != 13 {
		t.Fatalf("confirmed bulk: %v %v", ids, err)
	}
	if standing() != 1 {
		t.Fatalf("bulk left %d facts, want the harbour light only", standing())
	}
	if last := string(h.log[len(h.log)-1].Payload); !strings.Contains(last, "qa") ||
		!strings.Contains(last, `"expected":13`) {
		t.Fatalf("bulk scope not audited: %s", last)
	}
	// Ids: duplicates, unknown ids and a wrong count all refuse whole.
	keep := factID(t, h, "p1", "amber")
	if _, err := bulk(BulkScope{IDs: []string{keep, keep}}, 2, "x"); err == nil {
		t.Fatal("duplicate ids accepted")
	}
	if _, err := bulk(BulkScope{IDs: []string{keep, "f_nope"}}, 2, "x"); err == nil {
		t.Fatal("unknown id accepted")
	}
	if _, err := bulk(BulkScope{IDs: []string{keep}}, 2, "x"); err == nil {
		t.Fatal("wrong expected count for ids accepted")
	}
	if standing() != 1 {
		t.Fatal("refused id bulk took something")
	}
	if _, err := bulk(BulkScope{IDs: []string{keep}}, 1, "done with it"); err != nil {
		t.Fatal(err)
	}
	if standing() != 0 {
		t.Fatal("id bulk did not take the record")
	}
	// Everything bulk-retracted is restorable one by one.
	if err := h.restore(g, keep, "kim", "undo"); err != nil {
		t.Fatal(err)
	}
	if standing() != 1 {
		t.Fatal("bulk-retracted fact not restored")
	}
}

// Crack 4: retracted facts were gone, but an unlinked chunk/episode from
// a later recall task still quoted their values. Suppression follows the
// value/quote match across tasks, and recall filters echoes even when a
// stored record was never flagged (an index from before propagation
// reached unlinked records). A common-word value without its subject
// does not suppress unrelated text.
func TestRetractSuppressesUnlinkedEchoes(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "QA", "The qa code is qa-weather-2339.")
	if err := h.learn("p1", Fact{Claim: "The qa code is qa-weather-2339.", Subject: "qa code",
		Value: "qa-weather-2339", Task: "t_1", Confidence: 0.9,
		Quote: "qa code is qa-weather-2339", Speaker: "person", Status: "said"}); err != nil {
		t.Fatal(err)
	}
	qaID := factID(t, h, "p1", "qa-weather-2339")
	// Later, unlinked tasks quoting the value back.
	h.episode("p1", "t_2", "Recall", "Recall reported the qa code.")
	chunkID := h.chunk("p1", "t_2", "recall says the qa code is qa-weather-2339, confirmed")
	h.episode("p1", "t_3", "QA check", "The qa code qa-weather-2339 was reported by recall.")
	// A common-word value, and unrelated text mentioning the word.
	h.learn("p1", Fact{Claim: "The door colour is blue.", Subject: "door colour",
		Value: "blue", Task: "t_1", Confidence: 0.9, Speaker: "person", Status: "said"})
	blueID := factID(t, h, "p1", "blue")
	h.episode("p1", "t_4", "Weather", "A fine day.")
	skyID := h.chunk("p1", "t_4", "the sky is blue today over the harbour")

	if err := h.retract(g, qaID, "kim", "qa value, not a fact"); err != nil {
		t.Fatal(err)
	}
	if err := h.retract(g, blueID, "kim", "repainted"); err != nil {
		t.Fatal(err)
	}
	for _, hit := range h.recall(g, "qa code qa-weather-2339") {
		if strings.Contains(hit.Text, "qa-weather-2339") {
			t.Fatalf("unlinked echo still recalled via %s %s: %q", hit.Kind, hit.ID, hit.Text)
		}
	}
	if _, ok := h.get(g, chunkID); ok {
		t.Fatal("unlinked echo chunk still gettable")
	}
	if _, ok := h.get(g, skyID); !ok {
		t.Fatal("unrelated blue chunk suppressed by a common-word value")
	}
	// Recall-time filter: unflag the echo as a pre-v3 index would have
	// stored it; recall must still not answer with it.
	h.ix.Read(func(s *State) error {
		for id, r := range s.recs {
			if id == chunkID {
				r.RetractedVia = nil
				s.recs[id] = r
			}
		}
		return nil
	})
	for _, hit := range h.recall(g, "qa code qa-weather-2339") {
		if strings.Contains(hit.Text, "qa-weather-2339") {
			t.Fatalf("recall-time filter missed unflagged echo %s: %q", hit.ID, hit.Text)
		}
	}
	// Restore brings the fact back; the echo is no longer an echo.
	if err := h.restore(g, qaID, "kim", "it was right"); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, hit := range h.recall(g, "qa code") {
		found = found || hit.ID == qaID
	}
	if !found {
		t.Fatal("restored fact not recalled")
	}
}
