package memory

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func factID(t *testing.T, h *host, profile, value string) string {
	t.Helper()
	var id string
	h.ix.Read(func(s *State) error {
		for _, r := range s.List(Grant{Profile: profile, ReadShared: true}) {
			if r.Kind == KindFact && r.Value == value {
				id = r.ID
			}
		}
		return nil
	})
	if id == "" {
		t.Fatalf("no fact with value %q", value)
	}
	return id
}

// The Dec 29 QA gap: a correction left both facts disputed. The extractor
// names no ids, so a quoted fact labelled corrected must supersede the other
// values of its subject by itself, clearing the dispute that was already open.
func TestQuotedCorrectionSupersedesAndClearsDispute(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8, Quote: "staging port is 8080", Status: "said"})
	h.episode("p1", "t_2", "Port again", "The staging port is 7070.")
	h.learn("p1", Fact{Claim: "Staging port is 7070.", Subject: "staging port", Value: "7070",
		Task: "t_2", Confidence: 0.8, Quote: "staging port is 7070", Status: "said"})
	if len(h.conflicts(g)) != 1 {
		t.Fatalf("want an open dispute first: %v", h.conflicts(g))
	}
	h.episode("p1", "t_3", "Port correction", "Correction: the staging port is 9090, not 8080 or 7070.")
	if err := h.learn("p1", Fact{Claim: "Staging port is 9090.", Subject: "staging port", Value: "9090",
		Task: "t_3", Confidence: 0.9, Quote: "staging port is 9090, not 8080", Speaker: "person",
		Status: "corrected"}); err != nil {
		t.Fatal(err)
	}
	if open := h.conflicts(g); len(open) != 0 {
		t.Fatalf("correction left a dispute: %+v", open)
	}
	newID := factID(t, h, "p1", "9090")
	for _, value := range []string{"8080", "7070"} {
		old, _ := h.get(g, factID(t, h, "p1", value))
		if old.Superseded != newID || len(old.Conflicts) != 0 {
			t.Fatalf("%s not superseded by the correction: %+v", value, old)
		}
	}
	for _, hit := range h.recall(g, "staging port") {
		if hit.Kind == KindFact && hit.ID != newID {
			t.Fatalf("superseded fact recalled: %+v", hit.Record)
		}
		if len(hit.Conflicts) != 0 {
			t.Fatalf("correction itself disputed: %+v", hit.Record)
		}
	}
	// An unquoted correction is refused, with or without ids.
	h.episode("p1", "t_4", "Port again", "The staging port is 6060.")
	if err := h.learn("p1", Fact{Claim: "Staging port is 6060.", Subject: "staging port", Value: "6060",
		Task: "t_4", Confidence: 0.9, Status: "corrected"}); err == nil {
		t.Fatal("unquoted corrected fact accepted")
	}
	// A later quoted correction can bring a superseded value back.
	h.episode("p1", "t_5", "Port correction", "Correction: the staging port is 8080 after all, not 9090.")
	if err := h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_5", Confidence: 0.9, Quote: "staging port is 8080 after all", Speaker: "person",
		Status: "corrected"}); err != nil {
		t.Fatal(err)
	}
	back, _ := h.get(g, factID(t, h, "p1", "8080"))
	was, _ := h.get(g, newID)
	if back.Superseded != "" || was.Superseded != back.ID || len(h.conflicts(g)) != 0 {
		t.Fatalf("correction back: %+v / %+v / %v", back, was, h.conflicts(g))
	}
}

// Naming the old fact in both corrects and contradicts is still a correction,
// not a dispute: marking the conflict must not wipe the supersede.
func TestCorrectsAndContradictsDoesNotDispute(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8})
	oldID := factID(t, h, "p1", "8080")
	h.episode("p1", "t_2", "Port correction", "Correction: the staging port is 9090, not 8080.")
	if err := h.learn("p1", Fact{Claim: "Staging port is 9090.", Subject: "staging port", Value: "9090",
		Task: "t_2", Confidence: 0.9, Quote: "staging port is 9090, not 8080", Status: "corrected",
		Corrects: []string{oldID}, Contradicts: []string{oldID}}); err != nil {
		t.Fatal(err)
	}
	old, _ := h.get(g, oldID)
	if old.Superseded == "" || len(h.conflicts(g)) != 0 {
		t.Fatalf("old fact disputed instead of superseded: %+v %v", old, h.conflicts(g))
	}
}

// One profile's correction must not supersede a shared fact for everybody.
func TestPersonalCorrectionCannotSupersedeShared(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	if err := h.do(func(s *State) (core.Event, error) {
		return s.Learn(Grant{Profile: "p1", ReadShared: true, WriteShared: true},
			Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
				Task: "t_1", Confidence: 0.8}, true)
	}); err != nil {
		t.Fatal(err)
	}
	sharedID := factID(t, h, "p1", "8080")
	h.episode("p1", "t_2", "Port correction", "Correction: the staging port is 9090, not 8080.")
	if err := h.learn("p1", Fact{Claim: "Staging port is 9090.", Subject: "staging port", Value: "9090",
		Task: "t_2", Confidence: 0.9, Quote: "staging port is 9090, not 8080", Status: "corrected",
		Corrects: []string{sharedID}}); err == nil {
		t.Fatal("personal correction superseded a shared fact")
	}
	shared, _ := h.get(Grant{Profile: "p2", ReadShared: true}, sharedID)
	if shared.Superseded != "" {
		t.Fatalf("shared fact superseded from one profile: %+v", shared)
	}
}

// Retract is Forget with a who and a reason in the log, for a full-access seat.
func TestRetractWithReasonStaysInLog(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8})
	id := factID(t, h, "p1", "8080")
	if err := h.do(func(s *State) (core.Event, error) {
		return s.Retract(Grant{Profile: "p2", ReadShared: true}, id, "agent:muse", "wrong")
	}); err == nil {
		t.Fatal("another profile retracted it")
	}
	if err := h.do(func(s *State) (core.Event, error) {
		return s.Retract(Grant{Profile: "p1"}, id, "agent:muse (full access for p1)", "the port moved")
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := h.get(Grant{Profile: "p1"}, id); ok {
		t.Fatal("retracted fact still there")
	}
	last := string(h.log[len(h.log)-1].Payload)
	if !strings.Contains(last, "agent:muse") || !strings.Contains(last, "the port moved") {
		t.Fatalf("retract not audited in the log: %s", last)
	}
	if err := h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8}); !errors.Is(err, ErrKnown) {
		t.Fatalf("retracted fact learned again from the same task: %v", err)
	}
}

// In a small memory bm25 goes negative for common words; newer and surer must
// still rank first, not last.
func TestRecallCommonWordsPreferNewer(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Setting", "The harbour setting is alpha.")
	h.learn("p1", Fact{Claim: "The harbour setting is alpha.", Subject: "harbour setting one", Value: "alpha",
		Task: "t_1", Confidence: 1})
	h.now = h.now.Add(180 * 24 * time.Hour)
	h.episode("p1", "t_2", "Setting", "The harbour setting is beta.")
	h.learn("p1", Fact{Claim: "The harbour setting is beta.", Subject: "harbour setting two", Value: "beta",
		Task: "t_2", Confidence: 0.5})
	hits := h.recall(Grant{Profile: "p1"}, "harbour setting")
	var facts []Hit
	for _, hit := range hits {
		if hit.Kind == KindFact {
			facts = append(facts, hit)
		}
	}
	if len(facts) != 2 || facts[0].Value != "beta" {
		t.Fatalf("newer fact not first: %+v", facts)
	}
}

// Relevant must search past a long brief's boilerplate and match on a fact's
// value and quote, and on short exact tokens like GPU and 443.
func TestRelevantLongBriefValueAndShortTokens(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Light", "The harbour light is amber at dusk.")
	h.learn("p1", Fact{Claim: "It turns amber at dusk.", Subject: "harbour light", Value: "amber",
		Task: "t_1", Confidence: 0.8, Quote: "harbour light is amber at dusk", Status: "said"})
	h.episode("p1", "t_2", "Card", "The GPU listens on 443.")
	h.learn("p1", Fact{Claim: "The card listens there.", Subject: "GPU port", Value: "443",
		Task: "t_2", Confidence: 0.8})
	var filler []string
	for i := 0; i < 100; i++ {
		filler = append(filler, fmt.Sprintf("filler%03d", i))
	}
	hits, err := h.ix.Relevant(strings.Join(filler, " ")+" harbour light amber dusk",
		Grant{Profile: "p1"}, h.now, 5)
	found := false
	for _, hit := range hits {
		found = found || hit.Value == "amber"
	}
	if err != nil || !found {
		t.Fatalf("relevant past the boilerplate: %v %v", hits, err)
	}
	hits, err = h.ix.Relevant("GPU 443 check", Grant{Profile: "p1"}, h.now, 5)
	found = false
	for _, hit := range hits {
		found = found || hit.Value == "443"
	}
	if err != nil || !found {
		t.Fatalf("relevant by short tokens: %v %v", hits, err)
	}
}

func TestRecallByRecordAndTaskID(t *testing.T) {
	h := newHost(t)
	h.episode("p1", "t_1", "Port", "The staging port is 8080.")
	h.learn("p1", Fact{Claim: "Staging port is 8080.", Subject: "staging port", Value: "8080",
		Task: "t_1", Confidence: 0.8})
	id := factID(t, h, "p1", "8080")
	if hits := h.recall(Grant{Profile: "p1"}, id); len(hits) != 1 || hits[0].ID != id {
		t.Fatalf("recall by record id: %v", hits)
	}
	found := false
	for _, hit := range h.recall(Grant{Profile: "p1"}, "t_1") {
		found = found || hit.ID == id
	}
	if !found {
		t.Fatal("recall by task id missed the fact")
	}
	if hits := h.recall(Grant{Profile: "p2"}, id); len(hits) != 0 {
		t.Fatalf("another profile recalled by id: %v", hits)
	}
}

func TestHitStringDoesNotRepeatQuote(t *testing.T) {
	hit := Hit{Record: Record{Kind: KindFact, ID: "f_x", Text: "The staging port is 9090.",
		Quote: "staging port is 9090", Task: "t_1", Confidence: 0.9}}
	if strings.Contains(hit.String(), "quote:") {
		t.Fatalf("quote repeated: %s", hit.String())
	}
}
