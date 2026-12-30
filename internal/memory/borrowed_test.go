package memory

// Tests for the Hindsight-borrowed memory improvements: write-time
// subject resolution, recency auto-settle, abstention, entity-graph
// expansion, spelled-out retraction echoes, and as-of recall. The
// hard eval (hardeval_test.go) measures them together; these pin the
// guards that keep each one from overreaching.

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func learnAt(t *testing.T, h *host, daysAgo int, task, claim, subject, value, quote, speaker, status string) {
	t.Helper()
	h.now = t0.Add(-time.Duration(daysAgo) * 24 * time.Hour)
	ep := h.episode("p1", task, claim, claim)
	if err := h.learn("p1", Fact{Claim: claim, Subject: subject, Value: value, Source: ep,
		Confidence: 0.6, Quote: quote, Speaker: speaker, Status: status}); err != nil {
		t.Fatalf("%s: %v", task, err)
	}
	h.now = t0
}

func TestSubjectResolutionMergesRewordedCorrection(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	learnAt(t, h, 90, "t_1", "The invoicing service listen port is 7101.", "invoicing service listen port", "7101", "invoicing service listen port is 7101", "agent", "done")
	learnAt(t, h, 40, "t_2", "The port the invoicing daemon binds is 7102.", "port the invoicing daemon binds", "7102", "the port the invoicing daemon binds is now 7102", "agent", "corrected")
	learnAt(t, h, 5, "t_3", "The invoicing API socket is 7103.", "invoicing API socket", "7103", "the invoicing API socket is 7103 now", "agent", "corrected")
	hits := h.recall(g, "current invoicing port")
	if len(hits) == 0 || hits[0].Value != "7103" {
		t.Fatalf("current value not first: %+v", hits)
	}
	for _, hit := range hits {
		if hit.Kind == KindFact && hit.Value != "7103" {
			t.Fatalf("superseded value still standing: %+v", hit.Record)
		}
	}
	if len(h.conflicts(g)) != 0 {
		t.Fatalf("correction chain left a dispute: %v", h.conflicts(g))
	}
	// The rewording is kept as an alias of the canonical subject.
	newest, _ := h.get(g, factID(t, h, "p1", "7103"))
	if newest.Subject != "invoicing service listen port" || len(newest.Also) != 1 {
		t.Fatalf("resolved subject/alias: %+v", newest)
	}
}

func TestSubjectResolutionKeepsScopesAndIDsApart(t *testing.T) {
	for _, pair := range [][2]string{
		{"home backup time", "office backup time"},
		{"home wifi password", "cabin wifi password"},
		{"Priya report format", "Marco report format"},
		{"svc23 port", "svc24 port"},
		{"svc23 port", "svc23 owner"},
		{"employer until March 2025", "employer from April 2025"},
		{"harbour setting one", "harbour setting two"},
	} {
		if sim := subjectSimilarity(pair[0], pair[1]); sim >= 0.6 {
			t.Errorf("%q ~ %q = %.2f, must not merge", pair[0], pair[1], sim)
		}
	}
	for _, pair := range [][2]string{
		{"invoicing service listen port", "invoicing API socket"},
		{"staging database port", "port of the staging db"},
		{"deploy target", "deployment destination"},
	} {
		if sim := subjectSimilarity(pair[0], pair[1]); sim < 0.6 {
			t.Errorf("%q ~ %q = %.2f, should merge", pair[0], pair[1], sim)
		}
	}
}

func TestAutoSettleUnlabelledUpdateByRecency(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	learnAt(t, h, 60, "t_1", "The VPN gateway is gw-old.example.net.", "vpn gateway", "gw-old.example.net", "The VPN gateway is gw-old.example.net", "agent", "done")
	learnAt(t, h, 3, "t_2", "The VPN gateway is gw-new.example.net.", "vpn gateway", "gw-new.example.net", "The VPN gateway is gw-new.example.net now", "agent", "done")
	if open := h.conflicts(g); len(open) != 0 {
		t.Fatalf("unlabelled update left open: %v", open)
	}
	old, _ := h.get(g, factID(t, h, "p1", "gw-old.example.net"))
	if old.Superseded == "" {
		t.Fatal("old value not superseded")
	}
	// The auto-settle is in the record and a person can reverse it.
	var settled []Conflict
	h.ix.Read(func(s *State) error { settled = s.Conflicts(g, true); return nil })
	if len(settled) != 1 || settled[0].By != "recency" {
		t.Fatalf("settled record: %+v", settled)
	}
	if err := h.do(func(s *State) (core.Event, error) {
		return s.Settle(g, settled[0].ID, old.ID, "kim", "the old gateway is back")
	}); err != nil {
		t.Fatal(err)
	}
	back, _ := h.get(g, old.ID)
	if back.Superseded != "" {
		t.Fatal("person could not reverse the recency settle")
	}
}

func TestFreshDisagreementStaysForAPerson(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1"}
	// Same moment, no update language: a dispute, not an update.
	learnAt(t, h, 0, "t_1", "Deploys go to alpha.", "deploy target", "alpha", "deploys go to alpha", "agent", "done")
	learnAt(t, h, 0, "t_2", "Deploys go to beta.", "deploy target", "beta", "deploys go to beta", "agent", "done")
	if len(h.conflicts(g)) != 1 {
		t.Fatalf("fresh disagreement auto-settled: %v", h.conflicts(g))
	}
	// An agent does not silently overrule a person, however new.
	h2 := newHost(t)
	learnAt(t, h2, 90, "t_1", "The ledger database is Postgres.", "ledger database", "Postgres", "I decided Postgres for the ledger", "person", "said")
	learnAt(t, h2, 1, "t_2", "The ledger database is MongoDB now.", "ledger database", "MongoDB", "the ledger database is MongoDB now", "agent", "done")
	if len(h2.conflicts(g)) != 1 {
		t.Fatalf("agent overruled a person by recency: %v", h2.conflicts(g))
	}
}

func TestAbstentionScopeSwapAndFloor(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	learnAt(t, h, 20, "t_1", "The home wifi password is correct-horse-42.", "home wifi password", "correct-horse-42", "the home wifi password is correct-horse-42", "person", "said")
	learnAt(t, h, 28, "t_2", "Cabin backups run at 06:15.", "cabin backup time", "06:15", "Cabin backups run at 06:15", "agent", "done")
	learnAt(t, h, 19, "t_3", "Marco wants weekly numbers as PDF.", "Marco report format", "PDF", "Marco said weekly numbers must be PDF", "person", "said")

	hits, out, err := h.ix.RecallChecked("what is the cabin wifi password", g, t0, 5)
	if err != nil || !out.Abstained {
		t.Fatalf("cabin wifi: abstained=%v err=%v hits=%v", out.Abstained, err, hits)
	}
	if brief := ForBriefChecked(hits, out); strings.Contains(brief, "correct-horse") {
		t.Fatalf("abstained brief handed over the home password: %s", brief)
	}
	if _, out, _ := h.ix.RecallChecked("what is Marco's blood type", g, t0, 5); !out.Abstained {
		t.Fatal("blood type did not abstain")
	}
	hits, out, err = h.ix.RecallChecked("what is the home wifi password", g, t0, 5)
	if err != nil || out.Abstained || len(hits) == 0 || hits[0].Value != "correct-horse-42" {
		t.Fatalf("home wifi: abstained=%v hits=%v err=%v", out.Abstained, hits, err)
	}
}

func TestEntityHopAcrossTasks(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	learnAt(t, h, 13, "t_1", "The label printer was bought from Barcodes-R-Us.", "label printer vendor", "Barcodes-R-Us", "the label printer was bought from Barcodes-R-Us", "person", "said")
	learnAt(t, h, 12, "t_2", "Barcodes-R-Us gives a three year warranty.", "Barcodes-R-Us warranty", "three years", "Barcodes-R-Us gives a three year warranty on everything", "person", "said")
	hits := h.recall(g, "how long is the warranty on the label printer")
	if len(hits) == 0 || !strings.Contains(hits[0].Text, "three year") {
		t.Fatalf("second hop not first: %+v", hits)
	}
}

func TestRetractionSpelledOutEcho(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	learnAt(t, h, 18, "t_1", "The side gate code is 4417.", "side gate code", "4417", "the side gate code is 4417", "person", "said")
	// A later, unlinked chunk spelling the code out, and an unrelated
	// chunk with a different spelled number that must stay.
	h.now = t0.Add(-9 * 24 * time.Hour)
	h.episode("p1", "t_2", "Gate reminder", "Noted.")
	h.chunk("p1", "t_2", "reminder to self the gate opens with four four one seven")
	h.episode("p1", "t_3", "Bus", "Noted.")
	h.chunk("p1", "t_3", "the bus to the gate leaves at nine nine five")
	h.now = t0
	if err := h.retract(g, factID(t, h, "p1", "4417"), "p1", "person asked to forget the gate code"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"what is the side gate code", "gate opens with what code"} {
		for _, hit := range h.recall(g, q) {
			if strings.Contains(hit.Text, "4417") || strings.Contains(hit.Text, "four four one seven") {
				t.Fatalf("%q still answers from echo: %s", q, hit.String())
			}
		}
	}
	found := false
	for _, hit := range h.recall(g, "bus gate leaves") {
		if strings.Contains(hit.Text, "nine nine five") {
			found = true
		}
	}
	if !found {
		t.Fatal("unrelated spelled number was suppressed")
	}
}

func TestAsOfRecallLabelsHistory(t *testing.T) {
	h := newHost(t)
	g := Grant{Profile: "p1", ReadShared: true}
	learnAt(t, h, 90, "t_1", "The invoicing service listen port is 7101.", "invoicing service listen port", "7101", "invoicing service listen port is 7101", "agent", "done")
	learnAt(t, h, 5, "t_2", "The invoicing API socket is 7103.", "invoicing API socket", "7103", "the invoicing API socket is 7103 now", "agent", "corrected")
	learnAt(t, h, 200, "t_3", "Worked at Helios until March 2025.", "employer until March 2025", "Helios", "I worked at Helios until March 2025", "person", "said")
	learnAt(t, h, 190, "t_4", "Started at Vertex in April 2025.", "employer from April 2025", "Vertex", "I started at Vertex in April 2025", "person", "said")

	hits, out, err := h.ix.RecallChecked("what port did invoicing use originally", g, t0, 5)
	if err != nil || !out.History || len(hits) == 0 || hits[0].Value != "7101" || !hits[0].History {
		t.Fatalf("originally: out=%+v hits=%+v err=%v", out, hits, err)
	}
	if !strings.Contains(hits[0].String(), "history") {
		t.Fatalf("history not labelled: %s", hits[0].String())
	}
	// Present-tense recall still excludes the superseded value.
	for _, hit := range h.recall(g, "current invoicing port") {
		if hit.Kind == KindFact && hit.Value == "7101" {
			t.Fatal("superseded value in present recall")
		}
	}
	if hits := h.recall(g, "who was his employer in February 2025"); len(hits) == 0 || hits[0].Value != "Helios" {
		t.Fatalf("as-of date: %+v", hits)
	}
	if hits := h.recall(g, "where did he work before Vertex"); len(hits) == 0 || hits[0].Value != "Helios" {
		t.Fatalf("before anchor: %+v", hits)
	}
}

func TestFoldNumbers(t *testing.T) {
	for in, want := range map[string]string{
		"four four one seven":       "4417",
		"eighty seven":              "87",
		"three years":               "3 years",
		"3 years":                   "3 years",
		"two thousand twenty eight": "2028",
		"peanuts only":              "peanuts only",
	} {
		if got := canonValue(in); got != want {
			t.Errorf("canonValue(%q) = %q, want %q", in, got, want)
		}
	}
	if digitsOf("4,417") != "4417" {
		t.Fatal("digitsOf comma form")
	}
	if digitsOf("four four one seven") != "4417" || digitsOf("amber") != "" {
		t.Fatal("digitsOf spelled/plain")
	}
}
