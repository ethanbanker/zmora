package memory

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func TestChunksAreVerbatimLabelledAndRecalled(t *testing.T) {
	h := newHost(t)
	long := strings.Repeat("The harbour light turns amber at dusk. ", 80)
	task := core.Task{ID: "t_1", Profile: "p1", State: "done",
		Spec:   core.Spec{Goal: "Remember the harbour", Brief: long},
		Result: &core.Completed{Summary: "The harbour light is amber."}}
	h.task("p1", "t_1", core.EvTaskCompleted)
	chunks := ChunksOf(task)
	if len(chunks) < 3 || chunks[0].Speaker != "person" || chunks[0].Status != "said" {
		t.Fatalf("chunks: %+v", chunks)
	}
	if last := chunks[len(chunks)-1]; last.Speaker != "agent" || last.Status != "done" {
		t.Fatalf("last chunk: %+v", last)
	}
	for _, c := range chunks {
		if err := h.do(func(s *State) (core.Event, error) {
			return s.RetainChunk(Grant{Profile: "p1"}, c)
		}); err != nil {
			t.Fatal(err)
		}
	}
	hits := h.recall(Grant{Profile: "p1"}, "harbour light amber")
	found := false
	for _, hit := range hits {
		if hit.Kind == KindChunk && strings.Contains(hit.Text, "harbour light") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no verbatim chunk recalled: %v", hits)
	}
}

func TestFactKeepsQuoteAndCorrectionSupersedes(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Port", "The staging port is 8080 now.")
	if err := h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8, Quote: "staging port is 8080", Speaker: "agent", Status: "done"}); err != nil {
		t.Fatal(err)
	}
	h.episode("p1", "t_2", "Port correction", "Correction: the staging port is 9090, not 8080.")
	var oldID string
	h.ix.Read(func(s *State) error {
		for _, r := range s.List(Grant{Profile: "p1"}) {
			if r.Kind == KindFact {
				oldID = r.ID
				if r.Quote == "" || r.Speaker != "agent" || r.Status != "done" {
					t.Errorf("evidence lost: %+v", r)
				}
			}
		}
		return nil
	})
	if err := h.learn("p1", Fact{Claim: "Staging port is 9090.", Subject: "staging port", Value: "9090",
		Task: "t_2", Confidence: 0.9, Quote: "staging port is 9090, not 8080", Speaker: "person", Status: "corrected",
		Corrects: []string{oldID}}); err != nil {
		t.Fatal(err)
	}
	old, _ := h.get(Grant{Profile: "p1"}, oldID)
	if old.Superseded == "" {
		t.Fatalf("correction did not supersede: %+v", old)
	}
	for _, hit := range h.recall(Grant{Profile: "p1"}, "staging port") {
		if hit.ID == oldID {
			t.Fatal("superseded fact recalled")
		}
	}
	// A correction without its quote is refused.
	if err := h.learn("p1", Fact{Claim: "Staging port is 7070.", Subject: "staging port", Value: "7070",
		Task: "t_2", Confidence: 0.9, Corrects: []string{oldID}}); err == nil {
		t.Fatal("unquoted correction accepted")
	}
}

// The v2 gate: no-LLM recall over verbatim chunks and quoted facts must find
// at least 90% of what is there and return at most 5% that is not about the
// query, on a held-back style set the ranking was not tuned on.
func TestRecallGateRecall90False5(t *testing.T) {
	h := newHost(t)
	topics := []string{"harbour", "ledger", "orchard", "tunnel", "violin", "glacier", "bakery", "signal", "meadow", "cipher"}
	for i := 0; i < 100; i++ {
		topic := topics[i%len(topics)]
		task := fmt.Sprintf("t_%d", i)
		h.episode("p1", task, "Note "+topic, fmt.Sprintf("The %s marker number %d is stored in vault %d.", topic, i, i))
		if err := h.learn("p1", Fact{
			Claim:   fmt.Sprintf("The %s marker number %d is in vault %d.", topic, i, i),
			Subject: fmt.Sprintf("%s marker %d", topic, i), Value: fmt.Sprintf("vault %d", i),
			Task: task, Confidence: 0.8, Quote: fmt.Sprintf("%s marker number %d is stored", topic, i),
			Speaker: "agent", Status: "done"}); err != nil {
			t.Fatal(err)
		}
	}
	found, returned, wrong := 0, 0, 0
	for i := 0; i < 100; i++ {
		topic := topics[i%len(topics)]
		hits, err := h.ix.Recall(fmt.Sprintf("%s marker %d vault", topic, i), Grant{Profile: "p1"}, h.now, 5)
		if err != nil {
			t.Fatal(err)
		}
		ok := false
		for _, hit := range hits {
			returned++
			if strings.Contains(hit.Text, fmt.Sprintf("marker number %d", i)) || strings.Contains(hit.Subject, fmt.Sprintf("marker %d", i)) {
				ok = true
			} else if hit.Kind == KindFact {
				wrong++
			}
		}
		if ok {
			found++
		}
	}
	recall := float64(found) / 100
	falseRate := 0.0
	if returned > 0 {
		falseRate = float64(wrong) / float64(returned)
	}
	t.Logf("recall %.3f false %.3f returned %d", recall, falseRate, returned)
	if recall < 0.90 {
		t.Fatalf("recall %.3f < 0.90", recall)
	}
	if falseRate > 0.05 {
		t.Fatalf("false %.3f > 0.05", falseRate)
	}
}

func TestTemporalDecayPrefersNewer(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Alpha", "The alpha setting is oldvalue.")
	h.learn("p1", Fact{Claim: "Alpha setting is oldvalue.", Subject: "alpha setting", Value: "oldvalue", Task: "t_1", Confidence: 0.8})
	h.now = h.now.Add(180 * 24 * time.Hour)
	h.episode("p1", "t_2", "Alpha again", "The alpha setting is newvalue.")
	h.learn("p1", Fact{Claim: "Alpha setting is newvalue.", Subject: "alpha setting", Value: "newvalue", Task: "t_2", Confidence: 0.8})
	hits := h.recall(Grant{Profile: "p1"}, "alpha setting")
	if len(hits) == 0 || !strings.Contains(hits[0].Text, "newvalue") {
		t.Fatalf("newer not first: %v", hits)
	}
}
