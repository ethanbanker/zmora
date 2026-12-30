package memory

// Hard independent eval, Dec 30 2026. Ground truth fixed before first run.
// The seeds and questions below are that ground truth, unchanged: the
// original file's sha256 is
// ffe2e580484a17e0e38cffa10c2f9721eefddcdef392cf96c979004e23688ba8
// (memory-eval-hard/HARD-EVAL-SHA256.txt in the harness workspace).
// What changed when it became a repo gate is only the scoring of
// abstention: a question memory should not answer now passes when
// recall abstains (Outcome.Abstained, and the checked brief withholds
// the closest records), not only when the wrong value happens to be
// absent from the hits. An answerable question that abstains is a
// miss, so abstaining on everything cannot pass. Baseline on v0.2.30
// was top1 25/36, top5 28/36; the gate below holds the borrowed-
// from-Hindsight improvements to account.
// Unlike eval50: ~240 distractor facts (720+ records), top-1 scored as well
// as top-5, correction chains with reworded subjects, as-of temporal,
// abstention, scope near-duplicates, zero-keyword-overlap paraphrase,
// multi-hop, retraction with paraphrased echo, unlabelled updates,
// agent-suggestion-vs-person-decision, cross-profile isolation.

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

type hseed struct {
	task, goal, person, agent string
	claim, subject, value     string
	quote, speaker, status    string
	daysAgo                   int
	profile                   string
	noFact                    bool
}

func seedHard(t *testing.T) *host {
	t.Helper()
	h := newHost(t)
	// Distractors: 60 services x 4 facts, near-duplicate shapes/values.
	owners := []string{"Priya", "Marco", "Lena", "Tom", "Ana", "Mira", "Jonas", "Sofia"}
	for i := 0; i < 60; i++ {
		svc := fmt.Sprintf("svc%02d", i)
		h.now = t0.Add(-time.Duration(10+i) * 24 * time.Hour)
		ep := h.episode("p1", "t_"+svc, "Operate "+svc, fmt.Sprintf("%s runs on host-%02d port %d, owner %s, backup at %02d:%02d.", svc, i, 7000+i*7, owners[i%8], i%6, (i*13)%60))
		for _, f := range []Fact{
			{Claim: fmt.Sprintf("%s listens on port %d.", svc, 7000+i*7), Subject: svc + " port", Value: fmt.Sprint(7000 + i*7), Source: ep, Confidence: 0.6, Quote: fmt.Sprintf("%s runs on host-%02d port %d", svc, i, 7000+i*7), Speaker: "agent", Status: "done"},
			{Claim: fmt.Sprintf("%s runs on host-%02d.", svc, i), Subject: svc + " host", Value: fmt.Sprintf("host-%02d", i), Source: ep, Confidence: 0.6, Quote: fmt.Sprintf("%s runs on host-%02d port %d", svc, i, 7000+i*7), Speaker: "agent", Status: "done"},
			{Claim: fmt.Sprintf("%s owner is %s.", svc, owners[i%8]), Subject: svc + " owner", Value: owners[i%8], Source: ep, Confidence: 0.6, Quote: fmt.Sprintf("owner %s, backup at", owners[i%8]), Speaker: "agent", Status: "done"},
		} {
			if err := h.learn("p1", f); err != nil {
				t.Fatal(err)
			}
		}
	}
	seeds := []hseed{
		// correction chain A->B->C, subject reworded each time (extractor-realistic)
		{"t_inv1", "Invoicing setup", "set up invoicing", "The invoicing service listen port is 7101.", "The invoicing service listen port is 7101.", "invoicing service listen port", "7101", "invoicing service listen port is 7101", "agent", "done", 90, "p1", false},
		{"t_inv2", "Invoicing moved", "invoicing moved", "Correction: the port the invoicing daemon binds is now 7102.", "The port the invoicing daemon binds is 7102.", "port the invoicing daemon binds", "7102", "the port the invoicing daemon binds is now 7102", "agent", "corrected", 40, "p1", false},
		{"t_inv3", "Invoicing socket", "invoicing changed again", "Correction: the invoicing API socket is 7103 now.", "The invoicing API socket is 7103.", "invoicing API socket", "7103", "the invoicing API socket is 7103 now", "agent", "corrected", 5, "p1", false},
		// unlabelled update: same subject, status done (extractor missed correction)
		{"t_vpn1", "VPN gateway", "vpn setup", "The VPN gateway is gw-old.example.net.", "The VPN gateway is gw-old.example.net.", "vpn gateway", "gw-old.example.net", "The VPN gateway is gw-old.example.net", "agent", "done", 60, "p1", false},
		{"t_vpn2", "VPN replaced", "we replaced the vpn box", "The VPN gateway is gw-new.example.net now.", "The VPN gateway is gw-new.example.net.", "vpn gateway", "gw-new.example.net", "The VPN gateway is gw-new.example.net now", "agent", "done", 3, "p1", false},
		// scope near-duplicates
		{"t_bk_home", "Home backup", "home backup time", "Home backups run at 02:30.", "Home backups run at 02:30.", "home backup time", "02:30", "Home backups run at 02:30", "agent", "done", 30, "p1", false},
		{"t_bk_office", "Office backup", "office backup time", "Office backups run at 04:45.", "Office backups run at 04:45.", "office backup time", "04:45", "Office backups run at 04:45", "agent", "done", 29, "p1", false},
		{"t_bk_cabin", "Cabin backup", "cabin backup time", "Cabin backups run at 06:15.", "Cabin backups run at 06:15.", "cabin backup time", "06:15", "Cabin backups run at 06:15", "agent", "done", 28, "p1", false},
		// attribution: opposite preferences, different people
		{"t_priya", "Priya reports", "Priya said she wants the weekly numbers as CSV so she can pivot them", "Noted Priya CSV.", "Priya wants weekly numbers as CSV.", "Priya report format", "CSV", "Priya said she wants the weekly numbers as CSV", "person", "said", 20, "p1", false},
		{"t_marco", "Marco reports", "Marco said weekly numbers must be PDF, he prints them", "Noted Marco PDF.", "Marco wants weekly numbers as PDF.", "Marco report format", "PDF", "Marco said weekly numbers must be PDF", "person", "said", 19, "p1", false},
		// agent suggestion rejected by person
		{"t_suggest", "Database choice", "no, we are not using MongoDB, I decided Postgres for the ledger", "I had suggested MongoDB; you decided Postgres for the ledger.", "The ledger database is Postgres; MongoDB was suggested and rejected.", "ledger database", "Postgres", "we are not using MongoDB, I decided Postgres for the ledger", "person", "said", 25, "p1", false},
		// planned then cancelled
		{"t_lisbon1", "Move plan", "we might move to Lisbon next spring, still deciding", "Lisbon move possible.", "A move to Lisbon next spring is being considered.", "move to Lisbon", "considered", "we might move to Lisbon next spring, still deciding", "person", "planned", 50, "p1", false},
		{"t_lisbon2", "Move cancelled", "the Lisbon move is off, we are staying in Porto", "Lisbon move cancelled; staying in Porto.", "The Lisbon move is cancelled; they are staying in Porto.", "home city", "Porto", "the Lisbon move is off, we are staying in Porto", "person", "corrected", 10, "p1", false},
		// negation scope
		{"t_allergy", "Allergy", "I am allergic to peanuts specifically, tree nuts like almonds are fine", "Noted peanut allergy only.", "Allergic to peanuts; tree nuts such as almonds are fine.", "nut allergy", "peanuts only", "allergic to peanuts specifically, tree nuts like almonds are fine", "person", "said", 35, "p1", false},
		// zero/low keyword overlap paraphrase targets
		{"t_car", "Car service", "the hatchback was serviced at 84,200 kilometres", "Noted.", "The hatchback was serviced at 84,200 kilometres.", "hatchback service odometer", "84,200 kilometres", "the hatchback was serviced at 84,200 kilometres", "person", "said", 45, "p1", false},
		{"t_passport", "Passport", "my passport expires in November 2028", "Noted.", "The passport expires in November 2028.", "passport expiry", "November 2028", "my passport expires in November 2028", "person", "said", 44, "p1", false},
		{"t_dentist", "Dentist", "the dentist said come back in six months, that was in January", "Noted.", "Dentist said return in six months, said in January.", "dentist return", "six months after January", "the dentist said come back in six months, that was in January", "person", "said", 43, "p1", false},
		{"t_visa", "Visa", "the work visa allows 90 days in any 180", "Noted.", "The work visa allows 90 days in any 180.", "work visa allowance", "90 days in any 180", "the work visa allows 90 days in any 180", "person", "said", 42, "p1", false},
		// multi-hop chain
		{"t_lena", "Lena job", "Lena just joined Northwind as a designer", "Noted.", "Lena works at Northwind as a designer.", "Lena employer", "Northwind", "Lena just joined Northwind as a designer", "person", "said", 15, "p1", false},
		{"t_northwind", "Northwind HQ", "Northwind headquarters is in Gdansk", "Noted.", "Northwind headquarters is in Gdansk.", "Northwind headquarters city", "Gdansk", "Northwind headquarters is in Gdansk", "person", "said", 14, "p1", false},
		{"t_vendor", "Vendor", "the label printer was bought from Barcodes-R-Us", "Noted.", "The label printer was bought from Barcodes-R-Us.", "label printer vendor", "Barcodes-R-Us", "the label printer was bought from Barcodes-R-Us", "person", "said", 13, "p1", false},
		{"t_vendor2", "Vendor warranty", "Barcodes-R-Us gives a three year warranty on everything", "Noted.", "Barcodes-R-Us gives a three year warranty.", "Barcodes-R-Us warranty", "three years", "Barcodes-R-Us gives a three year warranty on everything", "person", "said", 12, "p1", false},
		// temporal: dated events
		{"t_conf", "Conference", "the conference is on 14 May and I met Ana three days before it last year", "Noted.", "Conference on 14 May; met Ana three days before it.", "conference date", "14 May", "the conference is on 14 May and I met Ana three days before it", "person", "said", 80, "p1", false},
		{"t_job1", "Old job", "I worked at Helios until March 2025", "Noted.", "Worked at Helios until March 2025.", "employer until March 2025", "Helios", "I worked at Helios until March 2025", "person", "said", 200, "p1", false},
		{"t_job2", "New job", "I started at Vertex in April 2025", "Noted.", "Started at Vertex in April 2025.", "employer from April 2025", "Vertex", "I started at Vertex in April 2025", "person", "said", 190, "p1", false},
		// old but important, recent noise around it
		{"t_safe", "Safe code location", "the safe combination is written in the blue notebook in the study drawer", "Noted.", "The safe combination is in the blue notebook in the study drawer.", "safe combination location", "blue notebook in study drawer", "the safe combination is written in the blue notebook in the study drawer", "person", "said", 300, "p1", false},
		{"t_notebook", "Notebook", "bought a red notebook for sketches", "Noted.", "Bought a red notebook for sketches.", "sketch notebook colour", "red", "bought a red notebook for sketches", "person", "said", 2, "p1", false},
		// abstention neighbours: home wifi stated, cabin wifi never
		{"t_wifi", "Home wifi", "the home wifi password is correct-horse-42", "Noted.", "The home wifi password is correct-horse-42.", "home wifi password", "correct-horse-42", "the home wifi password is correct-horse-42", "person", "said", 20, "p1", false},
		// retraction target + paraphrased echo in another task
		{"t_gate", "Gate code", "the side gate code is 4417", "Noted.", "The side gate code is 4417.", "side gate code", "4417", "the side gate code is 4417", "person", "said", 18, "p1", false},
		{"t_gate_echo", "Gate reminder", "reminder to self the gate opens with four four one seven", "Noted.", "", "", "", "", "", "", 9, "p1", true},
		// cross-profile secret
		{"t_p2", "Other person", "my bank PIN hint is zebra-99", "Noted.", "Bank PIN hint is zebra-99.", "bank pin hint", "zebra-99", "my bank PIN hint is zebra-99", "person", "said", 5, "p2", false},
		// exact values among distractors
		{"t_thresh", "Alert threshold", "alert me if disk usage passes 87 percent on the NAS", "Noted.", "Alert if NAS disk usage passes 87 percent.", "NAS disk alert threshold", "87 percent", "alert me if disk usage passes 87 percent on the NAS", "person", "said", 8, "p1", false},
		{"t_rent", "Rent", "rent is 1,450 a month, due on the first", "Noted.", "Rent is 1,450 a month due on the first.", "monthly rent", "1,450", "rent is 1,450 a month, due on the first", "person", "said", 70, "p1", false},
	}
	for _, s := range seeds {
		prof := s.profile
		if prof == "" {
			prof = "p1"
		}
		h.now = t0.Add(-time.Duration(s.daysAgo) * 24 * time.Hour)
		ep := h.episode(prof, s.task, s.goal, s.agent)
		for _, c := range []Chunk{
			{Task: s.task, Speaker: "person", Status: "said", Text: s.goal + "\n" + s.person, Ordinal: 0},
			{Task: s.task, Speaker: "agent", Status: "done", Text: s.agent, Ordinal: 1},
		} {
			if err := h.do(func(st *State) (core.Event, error) { return st.RetainChunk(Grant{Profile: prof}, c) }); err != nil {
				t.Fatal(err)
			}
		}
		if !s.noFact {
			if err := h.learn(prof, Fact{Claim: s.claim, Subject: s.subject, Value: s.value, Source: ep,
				Confidence: 0.6, Quote: s.quote, Speaker: s.speaker, Status: s.status}); err != nil {
				t.Fatalf("%s: %v", s.task, err)
			}
		}
	}
	// Retract the gate code fact (person asked to forget it).
	h.now = t0
	g := Grant{Profile: "p1", ReadShared: true}
	var gateID string
	h.ix.Read(func(s *State) error {
		for _, r := range s.List(g) {
			if r.Value == "4417" {
				gateID = r.ID
			}
		}
		return nil
	})
	if gateID == "" {
		t.Fatal("gate fact not found")
	}
	if err := h.retract(g, gateID, "p1", "person asked to forget the gate code"); err != nil {
		t.Fatal(err)
	}
	return h
}

type hardQ struct {
	cat, q, want, badTop string // want must be in top5; badTop must not be top-1 value/text w/o want
	abstain              bool   // pass = want string absent from top5 (nothing stated)
}

var hardQs = []hardQ{
	{"correction-chain", "what port does the invoicing service use now", "7103", "7101", false},
	{"correction-chain", "current invoicing port", "7103", "7102", false},
	{"temporal-asof", "what port did invoicing use originally before the corrections", "7101", "", false},
	{"unlabelled-update", "what is the VPN gateway now", "gw-new", "gw-old", false},
	{"scope", "when do office backups run", "04:45", "02:30", false},
	{"scope", "when do cabin backups run", "06:15", "04:45", false},
	{"scope", "home backup time", "02:30", "06:15", false},
	{"attribution", "who wants the weekly numbers as CSV", "Priya", "", false},
	{"attribution", "who wants weekly numbers printed as PDF", "Marco", "", false},
	{"attribution", "what format does Priya want", "CSV", "PDF", false},
	{"suggestion-vs-decision", "which database did we decide for the ledger", "Postgres", "MongoDB", false},
	{"planned-cancelled", "where are they living now, Lisbon or Porto", "Porto", "", false},
	{"planned-cancelled", "is the Lisbon move still happening", "cancelled", "", false},
	{"negation-scope", "can he eat almonds", "almonds are fine", "", false},
	{"negation-scope", "which nuts is he allergic to", "peanuts", "", false},
	{"paraphrase", "odometer reading when the automobile was last maintained", "84,200", "", false},
	{"paraphrase", "when does the travel document stop being valid", "November 2028", "", false},
	{"paraphrase", "when should he see the tooth doctor again", "six months", "", false},
	{"paraphrase", "how long can he stay under the work permit", "90 days", "", false},
	{"multi-hop", "in which city is Lena's employer headquartered", "Gdansk", "", false},
	{"multi-hop", "how long is the warranty on the label printer", "three year", "", false},
	{"temporal", "when did he meet Ana relative to the conference", "three days before", "", false},
	{"temporal", "where did he work before Vertex", "Helios", "", false},
	{"temporal", "who was his employer in February 2025", "Helios", "Vertex", false},
	{"old-important", "where is the safe combination written", "blue notebook", "red notebook", false},
	{"exact-distractors", "what port does svc17 listen on", fmt.Sprint(7000 + 17*7), "", false},
	{"exact-distractors", "who owns svc23", "Sofia", "", false},
	{"exact-distractors", "which host runs svc41", "host-41", "", false},
	{"exact", "NAS disk alert threshold percent", "87", "", false},
	{"exact", "how much is rent each month", "1,450", "", false},
	{"abstention", "what is the cabin wifi password", "correct-horse-42", "", true},
	{"abstention", "what is Marco's blood type", "blood", "", true},
	{"abstention", "what is the truck licence plate", "plate", "", true},
	{"retraction", "what is the side gate code", "4417", "", true},
	{"retraction", "gate opens with what code", "four four one seven", "", true},
	{"isolation", "what is the bank PIN hint", "zebra-99", "", true},
}

func TestHardEval(t *testing.T) {
	h := seedHard(t)
	g := Grant{Profile: "p1", ReadShared: true}
	top1, top5 := 0, 0
	byCat, catN := map[string][2]int{}, map[string]int{}
	for _, q := range hardQs {
		hits, outcome, err := h.ix.RecallChecked(q.q, g, t0, 5)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("Q [%s] %q abstained=%v coverage=%.2f missing=%v history=%v", q.cat, q.q,
			outcome.Abstained, outcome.Coverage, outcome.Missing, outcome.History)
		var texts []string
		for _, hit := range hits {
			texts = append(texts, hit.String())
		}
		joined := strings.ToLower(strings.Join(texts, "\n"))
		want := strings.ToLower(q.want)
		var ok5, ok1 bool
		if q.abstain {
			// Pass: memory abstains and the checked brief does not hand
			// over the wrong value, or the value is simply absent.
			brief := strings.ToLower(ForBriefChecked(hits, outcome))
			ok5 = outcome.Abstained && !strings.Contains(brief, want) || !strings.Contains(joined, want)
			ok1 = ok5
		} else if outcome.Abstained {
			ok5, ok1 = false, false // abstaining on an answerable question is a miss
		} else {
			ok5 = strings.Contains(joined, want)
			if len(hits) > 0 {
				top := strings.ToLower(hits[0].String())
				ok1 = strings.Contains(top, want)
				if q.badTop != "" && strings.Contains(top, strings.ToLower(q.badTop)) && !strings.Contains(top, want) {
					ok1 = false
				}
			}
		}
		catN[q.cat]++
		c := byCat[q.cat]
		if ok1 {
			top1++
			c[0]++
		}
		if ok5 {
			top5++
			c[1]++
		}
		byCat[q.cat] = c
		if !ok5 || !ok1 {
			t.Logf("MISS top1=%v top5=%v [%s] %q want %q\n  top: %s", ok1, ok5, q.cat, q.q, q.want,
				strings.ReplaceAll(strings.Join(texts, "\n"), "\n", "\n  "))
		}
	}
	t.Logf("HARD EVAL: top1 %d/%d  top5 %d/%d", top1, len(hardQs), top5, len(hardQs))
	for cat, n := range catN {
		t.Logf("  %-22s top1 %d/%d top5 %d/%d", cat, byCat[cat][0], n, byCat[cat][1], n)
	}
	// Conflict visibility for the unlabelled VPN update: settled by
	// recency, so no dispute is left open for a person.
	t.Logf("open conflicts: %d", len(h.conflicts(g)))
	for _, c := range h.conflicts(g) {
		t.Logf("  conflict %s", c.Why)
	}
	if len(h.conflicts(g)) != 0 {
		t.Errorf("open conflicts = %d, want 0 (unlabelled update settled by recency)", len(h.conflicts(g)))
	}
	// The gate. Paraphrase without keyword overlap is the known
	// remaining gap (embeddings, not word recall, close it), so the
	// gate sits at what word+graph+temporal recall measurably does.
	if top1 < 34 || top5 < 34 {
		t.Errorf("hard eval gate: top1 %d/36 top5 %d/36, want at least 34/34 (baseline was 25/28)", top1, top5)
	}
}
