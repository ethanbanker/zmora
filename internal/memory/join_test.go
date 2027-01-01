package memory

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"zmora/internal/core"
)

func TestJoinedFactsKeepTheirSourcesAndSubjects(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "ada"}
	var eps []string
	for i := range 4 {
		eps = append(eps, h.episode("ada", fmt.Sprintf("t_%d", i), fmt.Sprintf("Goal %d", i), "done"))
	}
	learn := func(i int, claim, subject, value string) error {
		return h.learn("ada", Fact{Claim: claim, Subject: subject, Value: value, Source: eps[i], Confidence: 0.6})
	}
	for i, x := range [][3]string{{"The staging port is 5433.", "staging port", "5433"}, {"Staging listens on 5433.", "database listener", "5433"}, {"Backups run at 0300.", "backup hour", "0300"}} {
		if err := learn(i, x[0], x[1], x[2]); err != nil {
			t.Fatal(err)
		}
	}
	ids := func() (out []string) {
		h.ix.Read(func(s *State) error {
			for _, r := range s.Alike(g, 40) {
				out = append(out, r.ID)
			}
			return nil
		})
		return out
	}
	pair := ids()
	if len(pair) != 2 {
		t.Fatalf("worth asking about: %v", pair)
	}
	var backup string
	for _, x := range h.recall(g, "backup hour") {
		if x.Kind == KindFact {
			backup = x.ID
		}
	}
	join := func(ids ...string) error {
		return h.do(func(s *State) (core.Event, error) { return s.Join(g, ids, "t_x") })
	}
	if join(pair[0], backup) == nil || join(pair[0]) == nil || join(pair[0], pair[0]) == nil || join(pair[0], eps[0]) == nil {
		t.Fatal("joined what does not have the same value")
	}
	if h.do(func(s *State) (core.Event, error) { return s.Join(Grant{Profile: "bob"}, pair, "t_x") }) == nil {
		t.Fatal("joined somebody else's facts")
	}
	if err := join(pair...); err != nil {
		t.Fatal(err)
	}
	if left := ids(); len(left) != 0 {
		t.Fatal(left)
	}
	for _, x := range pair {
		r, ok := h.get(g, x)
		if !ok || len(r.Tasks) != 2 || r.Count != 2 || len(r.Also) != 1 {
			t.Fatalf("%+v", r)
		}
	}
	// What went is known again, not new; and each subject still finds a contradiction.
	if err := learn(0, "Staging listens on 5433.", "database listener", "5433"); !errors.Is(err, ErrKnown) {
		t.Fatal(err)
	}
	for i, subject := range []string{"staging port", "database listener"} {
		if err := learn(3, fmt.Sprintf("It is now %d.", 6000+i), subject, fmt.Sprint(6000+i)); err != nil {
			t.Fatal(err)
		}
	}
	if c := h.conflicts(g); len(c) < 2 {
		t.Fatalf("contradictions missed: %+v", c)
	}
	if join(pair...) == nil {
		t.Fatal("joined a disputed fact")
	}
}

func TestFoundByMeaning(t *testing.T) {
	h := newHost(t)
	g, now := Grant{Profile: "ada"}, time.Now()
	for i := range 20 {
		h.episode("ada", fmt.Sprintf("t_%d", i), fmt.Sprintf("Topic number%d", i), "ok")
	}
	h.episode("bob", "t_b", "Secret of bob", "ok")
	want := h.episode("ada", "t_car", "Fix the automobile", "ok")
	ids, texts, err := h.ix.Blank("ada", "m1", 100)
	if err != nil || len(ids) != 21 {
		t.Fatal(len(ids), err)
	}
	vec := func(i int) []float32 { // unrelated texts are somewhat alike, as with real models
		v := make([]float32, 30)
		v[0], v[1+i%29] = 1, 0.8
		return v
	}
	var vs [][]float32
	for i := range ids {
		if ids[i] == want {
			vs = append(vs, vec(28))
		} else {
			vs = append(vs, vec(i%25))
		}
	}
	if err := h.ix.SetVectors("m1", ids, texts, vs); err != nil {
		t.Fatal(err)
	}
	if ids, _, _ := h.ix.Blank("ada", "m1", 100); len(ids) != 0 {
		t.Fatal(ids)
	}
	if ids, _, _ := h.ix.Blank("ada", "m2", 100); len(ids) != 21 {
		t.Fatal("another model's numbers were taken for its own")
	}
	hits, err := h.ix.Find("vehicle", Meaning{Model: "m1", Vector: vec(28)}, g, now, 5, true)
	if err != nil || len(hits) != 1 || hits[0].ID != want {
		t.Fatalf("%v %+v", err, hits)
	}
	if hits, _ := h.ix.Find("vehicle", Meaning{Model: "m2", Vector: vec(28)}, g, now, 5, true); len(hits) != 0 {
		t.Fatal(hits)
	}
	if hits, _ := h.ix.Find("vehicle", Meaning{Model: "m1", Vector: vec(28)}, Grant{Profile: "bob"}, now, 5, false); len(hits) != 0 {
		t.Fatal("found somebody else's record")
	}
	hits, _ = h.ix.Find("number3 automobile", Meaning{Model: "m1", Vector: vec(28)}, g, now, 5, false)
	if len(hits) != 2 || hits[0].ID != want || !slices.ContainsFunc(hits, func(x Hit) bool { return x.Goal == "Topic number3" }) {
		t.Fatalf("%+v", hits)
	}
}
