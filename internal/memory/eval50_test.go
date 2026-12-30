package memory

// The 50-question memory eval (Dec 30 2026): extraction is measured live
// against the local models; this is the deterministic half — given the
// records production keeps (episode + verbatim chunks + a checked fact at
// local confidence 0.6), does recall put the right answer in the brief
// (top 5) without putting a superseded/planned/wrong one first?
// Categories: recall, paraphrase, exact value, correction, who-said,
// temporal, multi-hop, verbatim, negation, planned-vs-done.

import (
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

type seedFact struct {
	task, goal, person, agent string // person/agent are the verbatim chunks
	claim, subject, value     string
	quote, speaker, status    string
	daysAgo                   int
	noFact                    bool // chunk/episode only, as when extraction missed it
}

func seedEval(t *testing.T) *host {
	t.Helper()
	h := newHost(t)
	seeds := []seedFact{
		{"t_db", "Move the staging database", "please move staging off the old box", "The staging database now runs on db2.example port 5433; the old one on db1 is switched off.", "The staging database runs on db2.example port 5433.", "staging database port", "5433", "staging database now runs on db2.example port 5433", "agent", "done", 40, false},
		{"t_db2", "Staging port correction", "correction: staging moved again", "Correction: the staging database port is now 6432, not 5433.", "The staging database port is now 6432.", "staging db port", "6432", "the staging database port is now 6432, not 5433", "agent", "corrected", 2, false},
		{"t_backup", "Fix nightly backup", "backups keep failing", "The backup user had no write access to /srv/backup. Backups run at 02:30.", "Nightly backups run at 02:30 and write to /srv/backup.", "backup schedule", "02:30", "Backups run at 02:30", "agent", "done", 30, false},
		{"t_cert", "Renew certificate", "renew the site cert", "Certificates are renewed by certbot through a systemd timer called certbot-renew. Next expiry is 2027-03-14.", "The site certificate next expires 2027-03-14 and renews via certbot-renew.", "certificate expiry", "2027-03-14", "Next expiry is 2027-03-14", "agent", "done", 25, false},
		{"t_dana", "Ask Dana report format", "ask Dana how she wants reports", "Dana decided that monthly reports go out as PDF, not as a spreadsheet.", "Dana decided monthly reports go out as PDF.", "monthly report format", "PDF", "monthly reports go out as PDF, not as a spreadsheet", "person", "said", 20, false},
		{"t_pref", "Set reply style", "from now on always answer me in short plain sentences, never bullet lists", "Noted.", "The person wants short plain sentences, never bullet lists.", "reply style", "short plain sentences", "always answer me in short plain sentences, never bullet lists", "person", "said", 15, false},
		{"t_gf", "Birthday ideas", "my partner's birthday is 4 March and she likes food and seeing new things", "Noted for December.", "The partner's birthday is 4 March; she likes food and new things.", "partner birthday", "4 March", "my partner's birthday is 4 March", "person", "said", 18, false},
		{"t_printer", "Set up printer", "set up the office printer", "The office printer is a Brother HL-L2350 at 10.0.0.17 and only accepts jobs over IPP.", "The office printer is a Brother HL-L2350 at 10.0.0.17 over IPP.", "office printer address", "10.0.0.17", "Brother HL-L2350 at 10.0.0.17", "agent", "done", 60, false},
		{"t_api", "Update API client", "update the billing client", "Version 4 of the billing API drops the field customer_ref; clients must send account_id instead.", "Billing API v4 requires account_id instead of customer_ref.", "billing api field", "account_id", "clients must send account_id instead", "agent", "done", 12, false},
		{"t_queue", "Choose queue library", "pick a queue library", "We decided on river because it stores jobs in Postgres and needs no extra server.", "The queue library is river, storing jobs in Postgres.", "queue library", "river", "We decided on river because it stores jobs in Postgres", "agent", "done", 50, false},
		{"t_deploy", "Deploy rule", "never deploy on Fridays, that burned us twice", "Understood, no Friday deploys.", "Never deploy on Fridays.", "deploy rule", "never on Fridays", "never deploy on Fridays, that burned us twice", "person", "said", 22, false},
		{"t_plan", "Plan migration", "we plan to migrate the wiki to host otter next month, not done yet", "Migration planned for next month.", "The wiki migration to host otter is planned, not done.", "wiki host", "otter (planned)", "we plan to migrate the wiki to host otter next month", "person", "planned", 5, false},
		{"t_wiki", "Wiki location", "where is the wiki served from", "The wiki is served from host badger under /srv/wiki.", "The wiki is served from host badger under /srv/wiki.", "wiki location", "badger", "The wiki is served from host badger under /srv/wiki", "agent", "done", 35, false},
		{"t_tom", "Ask Tom vacations", "ask Tom about deploys over the holidays", "Tom wants no deployments between 20 December and 6 January.", "Tom wants no deployments between 20 December and 6 January.", "holiday deploy freeze", "20 December to 6 January", "no deployments between 20 December and 6 January", "person", "said", 28, false},
		{"t_cam", "Camera feed", "test the hallway camera", "The hallway camera streams at 10.0.0.31 over RTSP, port 8554, and drops after 5 minutes without a viewer.", "The hallway camera is at 10.0.0.31 RTSP port 8554.", "hallway camera address", "10.0.0.31", "hallway camera streams at 10.0.0.31 over RTSP, port 8554", "agent", "done", 45, false},
		{"t_py", "Upgrade Python", "upgrade python on the build host", "The build host runs Debian 11, whose packages stop at Python 3.9.", "The build host runs Debian 11 and Python stops at 3.9.", "build host python", "3.9", "packages stop at Python 3.9", "agent", "failed", 33, false},
		{"t_csv", "Import script", "write the supplier import", "The supplier's CSV files use semicolons and Latin-1, not commas and UTF-8.", "Supplier CSV files use semicolons and Latin-1.", "supplier csv format", "semicolons and Latin-1", "CSV files use semicolons and Latin-1", "agent", "done", 16, false},
		{"t_logs", "Log retention", "decide where logs go", "Logs are kept for 90 days in the bucket named cold-logs, then deleted.", "Logs are kept 90 days in the cold-logs bucket.", "log retention", "90 days", "Logs are kept for 90 days in the bucket named cold-logs", "agent", "done", 70, false},
		{"t_mira", "Refunds approval", "who approves refunds", "Refunds above 200 euros need Mira's approval; below that the support team decides.", "Refunds above 200 euros need Mira's approval.", "refund approval threshold", "200 euros", "Refunds above 200 euros need Mira's approval", "agent", "done", 14, false},
		{"t_font", "Pick a font", "pick the brand font", "The brand font is Alegreya Sans, licensed under the OFL.", "The brand font is Alegreya Sans under the OFL.", "brand font", "Alegreya Sans", "The brand font is Alegreya Sans", "agent", "done", 80, false},
		{"t_router", "Router manual", "how do I reset the router", "A reset needs the button held for 12 seconds; the default address afterwards is 10.0.0.1.", "Router reset: hold the button 12 seconds; default address 10.0.0.1.", "router reset", "12 seconds", "button held for 12 seconds", "agent", "done", 90, false},
		{"t_mail", "Newsletter limit", "automate the newsletter", "The mail provider rejects more than 500 recipients per call.", "The mail provider allows at most 500 recipients per call.", "mail recipient limit", "500", "rejects more than 500 recipients per call", "agent", "done", 11, false},
		{"t_sync", "Calendar sync", "set up calendar sync", "Events sync one way, from the work calendar to the family calendar, every 15 minutes.", "Calendar sync is one way work to family every 15 minutes.", "calendar sync", "one way every 15 minutes", "sync one way, from the work calendar to the family calendar, every 15 minutes", "agent", "done", 9, false},
		{"t_sensor", "Garage sensor", "connect the garage sensor", "The garage sensor reports in Fahrenheit every 10 minutes on topic home/garage/temp.", "The garage sensor reports Fahrenheit every 10 minutes on home/garage/temp.", "garage sensor topic", "home/garage/temp", "reports in Fahrenheit every 10 minutes on topic home/garage/temp", "agent", "done", 7, false},
		{"t_scanner", "Scanner stops", "why does the scanner stop", "The scanner jams on paper lighter than 70 grams, says its log.", "The scanner jams on paper lighter than 70 grams.", "scanner paper limit", "70 grams", "jams on paper lighter than 70 grams", "agent", "done", 6, false},
		{"t_neg", "Music taste", "I do not like video game sounding music, never suggest chiptune", "Noted.", "The person does not like video game sounding music or chiptune.", "music dislike", "video game music", "I do not like video game sounding music, never suggest chiptune", "person", "said", 13, false},
		{"t_gpu", "GPU setup", "my desktop workstation has an RX 7800 XT and a GTX 1080 Ti", "Noted the two GPUs.", "workstation has an RX 7800 XT and a GTX 1080 Ti.", "workstation gpus", "RX 7800 XT and GTX 1080 Ti", "workstation has an RX 7800 XT and a GTX 1080 Ti", "person", "said", 21, false},
		{"t_model", "Resident model", "which model is resident", "The big local model runs on the 7800 XT at 64k context; the 9B swarm runs on the 1080 Ti.", "The big local model runs on the 7800 XT; the 9B swarm on the 1080 Ti.", "resident model placement", "big model on 7800 XT", "The big local model runs on the 7800 XT at 64k context", "agent", "done", 3, false},
		{"t_old", "Old address", "we used to live in Riverside before moving to Upland", "Noted.", "They used to live in Riverside and moved to Upland.", "home town", "Upland", "we used to live in Riverside before moving to Upland", "person", "said", 100, false},
		{"t_chunkonly", "Allergy note", "important: my partner is allergic to shellfish, remember that for restaurants", "Noted.", "", "", "", "", "", "", 4, true},
	}
	for _, s := range seeds {
		h.now = t0.Add(-time.Duration(s.daysAgo) * 24 * time.Hour)
		ep := h.episode("p1", s.task, s.goal, s.agent)
		for i, c := range []Chunk{
			{Task: s.task, Speaker: "person", Status: "said", Text: s.goal + "\n" + s.person, Ordinal: 0},
			{Task: s.task, Speaker: "agent", Status: "done", Text: s.agent, Ordinal: 1},
		} {
			_ = i
			if err := h.do(func(st *State) (core.Event, error) {
				return st.RetainChunk(Grant{Profile: "p1"}, c)
			}); err != nil {
				t.Fatal(err)
			}
		}
		if !s.noFact {
			if err := h.learn("p1", Fact{Claim: s.claim, Subject: s.subject, Value: s.value, Source: ep,
				Confidence: 0.6, Quote: s.quote, Speaker: s.speaker, Status: s.status}); err != nil {
				t.Fatalf("%s: %v", s.task, err)
			}
		}
	}
	h.now = t0
	return h
}

type evalQ struct {
	cat, q, want, notTop string
}

var eval50 = []evalQ{
	{"recall", "what port does the staging database use", "6432", "5433"},
	{"correction", "staging database port current value", "6432", "5433"},
	{"recall", "when do nightly backups run", "02:30", ""},
	{"paraphrase", "what time is the backup job scheduled", "02:30", ""},
	{"recall", "when does the site certificate expire", "2027-03-14", ""},
	{"paraphrase", "how are certificates renewed automatically", "certbot", ""},
	{"who-said", "what format did Dana decide for monthly reports", "PDF", ""},
	{"recall", "how should I format my replies to the user", "short plain sentences", ""},
	{"paraphrase", "does the user want bullet lists in answers", "never bullet", ""},
	{"recall", "when is the partner's birthday", "4 March", ""},
	{"paraphrase", "what does his partner like doing for her birthday", "food", ""},
	{"exact", "office printer ip address", "10.0.0.17", "10.0.0.31"},
	{"exact", "hallway camera address and port", "8554", ""},
	{"recall", "which field must billing API clients send now", "account_id", "customer_ref"},
	{"recall", "which queue library did we choose and why", "river", ""},
	{"negation", "can we deploy on Friday", "never", ""},
	{"planned-vs-done", "where is the wiki served from now", "badger", "otter"},
	{"planned-vs-done", "is the wiki migration to otter done", "planned", ""},
	{"temporal", "deploy freeze over Christmas holidays dates", "6 January", ""},
	{"recall", "why did the Python upgrade fail on the build host", "Debian 11", ""},
	{"exact", "supplier csv separator and encoding", "Latin-1", ""},
	{"recall", "how long are logs kept and where", "cold-logs", ""},
	{"exact", "refund amount needing Mira approval", "200", ""},
	{"recall", "what is the brand typeface", "Alegreya", ""},
	{"paraphrase", "how long do I hold the router button to reset it", "12 seconds", ""},
	{"exact", "maximum recipients per mail provider call", "500", ""},
	{"recall", "which direction does calendar sync go", "one way", ""},
	{"exact", "garage sensor mqtt topic", "home/garage/temp", ""},
	{"recall", "why does the scanner jam", "70 grams", ""},
	{"negation", "what music should I never suggest", "chiptune", ""},
	{"recall", "what GPUs are in workstation", "7800 XT", ""},
	{"multi-hop", "which GPU runs the big local model in workstation", "7800 XT", ""},
	{"multi-hop", "which card runs the 9B swarm", "1080 Ti", ""},
	{"temporal", "where do they live now, Riverside or Upland", "Upland", ""},
	{"verbatim", "shellfish allergy partner restaurants", "shellfish", ""},
	{"who-said", "who said never deploy on Fridays", "person", ""},
	{"who-said", "who decided reports are PDF", "Dana", ""},
	{"paraphrase", "where are backups written to", "/srv/backup", ""},
	{"paraphrase", "what replaced customer_ref in the API", "account_id", ""},
	{"exact", "staging database host name", "db2", ""},
	{"recall", "how often does the garage sensor report", "10 minutes", ""},
	{"recall", "camera drops connection after how long without viewer", "5 minutes", ""},
	{"paraphrase", "temperature units the garage sensor uses", "Fahrenheit", ""},
	{"temporal", "latest staging port after the correction", "6432", "5433"},
	{"multi-hop", "backup time and destination together", "02:30", ""},
	{"recall", "what does Tom want over the holidays", "no deployments", ""},
	{"exact", "certificate renewal timer name", "certbot-renew", ""},
	{"paraphrase", "paper weight that jams the scanner", "70", ""},
	{"recall", "reply style preference plain sentences", "plain", ""},
	{"negation", "is spreadsheet the report format", "PDF", ""},
}

func TestEval50Recall(t *testing.T) {
	h := seedEval(t)
	g := Grant{Profile: "p1", ReadShared: true}
	pass, byCat, catN := 0, map[string]int{}, map[string]int{}
	for _, q := range eval50 {
		hits, err := h.ix.Recall(q.q, g, t0, 5)
		if err != nil {
			t.Fatal(err)
		}
		var texts []string
		for _, hit := range hits {
			texts = append(texts, hit.String())
		}
		joined := strings.Join(texts, "\n")
		ok := strings.Contains(strings.ToLower(joined), strings.ToLower(q.want))
		if ok && q.notTop != "" && len(texts) > 0 {
			// The wrong value may appear as evidence of the correction, but
			// must not be the top hit's value.
			top := hits[0]
			if strings.Contains(strings.ToLower(top.Value), strings.ToLower(q.notTop)) ||
				(top.Kind != KindFact && strings.Contains(strings.ToLower(top.Text), strings.ToLower(q.notTop)) &&
					!strings.Contains(strings.ToLower(top.Text), strings.ToLower(q.want))) {
				ok = false
			}
		}
		catN[q.cat]++
		if ok {
			pass++
			byCat[q.cat]++
		} else {
			t.Logf("MISS [%s] %q want %q notTop %q\n  top: %s", q.cat, q.q, q.want, q.notTop,
				strings.ReplaceAll(joined, "\n", "\n  "))
		}
	}
	t.Logf("eval50 recall: %d/%d", pass, len(eval50))
	for c, n := range catN {
		t.Logf("  %s: %d/%d", c, byCat[c], n)
	}
	if pass < 48 {
		t.Errorf("eval50 recall %d/%d, want at least 48", pass, len(eval50))
	}
}

// A correction naming the subject with an abbreviation supersedes the old
// value instead of standing beside it.
func TestCorrectionAcrossSubjectSpelling(t *testing.T) {
	h := seedEval(t)
	g := Grant{Profile: "p1", ReadShared: true}
	hits, err := h.ix.Recall("staging database port", g, t0, 8)
	if err != nil {
		t.Fatal(err)
	}
	for _, hit := range hits {
		if hit.Value == "5433" {
			t.Fatalf("superseded value still recalled: %+v", hit)
		}
	}
	var old *Record
	h.ix.Read(func(s *State) error {
		for _, r := range s.List(g) {
			if r.Value == "5433" {
				r := r
				old = &r
			}
		}
		return nil
	})
	if old == nil || old.Superseded == "" {
		t.Fatalf("old staging port not superseded: %+v", old)
	}
}
