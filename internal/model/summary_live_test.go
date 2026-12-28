package model

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

// planted is something the rest of the task needs, put in the middle of a step.
type planted struct {
	Kind  string // value, cause, dead end, decision, replaced or open
	Match string // the exact string that shows it was kept
}

type longHistory struct {
	About   string
	Items   []core.JobItem
	Planted []planted
}

// history makes 36 steps of about 3 KB with 24 things to keep, four of each kind,
// and nothing else in them that matters. The seed gives the same text each time.
func history(seed int64) longHistory {
	r := rand.New(rand.NewSource(seed))
	pick := func(s string) string { w := strings.Fields(s); return w[r.Intn(len(w))] }
	services := strings.Fields("billing search gallery mailer reports login export invoices archive tickets calendar stock")
	r.Shuffle(len(services), func(i, j int) { services[i], services[j] = services[j], services[i] })
	h := longHistory{About: "THE TASK\nMove the shop's services to the new host and hand over\n\nMove each service, get it running, and at the end write HANDOVER.md: for every service its address now in use, the cause of each failure, what was tried and did not work, what was decided and by whom, and what is still open."}
	type step struct{ cmd, out string }
	var steps []step
	add := func(kind, match, cmd, out string) {
		h.Planted, steps = append(h.Planted, planted{kind, match}), append(steps, step{cmd, out})
	}
	for i := range 4 {
		a, b := services[i], services[i+4]
		p := fmt.Sprint(20000 + r.Intn(9000))
		add("value", p, "ss -ltnp | grep "+a, a+" listens on 10.4.0."+fmt.Sprint(10+i)+":"+p)
		path := fmt.Sprintf("/srv/%s/conf/%s%d.toml", b, pick("main pool cache queue"), r.Intn(90)+10)
		add("cause", path, "journalctl -u "+b, b+" stopped: unknown key in "+path+" line "+fmt.Sprint(r.Intn(300)))
		flag := fmt.Sprintf("--%s-%s%d", pick("fast warm lazy strict"), pick("copy index start sync"), r.Intn(90)+10)
		add("dead end", flag, "migrate "+a+" "+flag, "migrate: "+flag+" is not supported on this version; nothing was moved")
		who, lib := pick("Dana Mira Tom Yusuf Ines"), fmt.Sprintf("%s-%d", pick("river falcon cedar otter lumen"), r.Intn(900)+100)
		add("decision", lib, "cat notes/"+b+"-decision.txt", who+" decided: "+b+" uses "+lib+" as its queue, because it needs no extra server")
		old, now := fmt.Sprint(30000+r.Intn(4000)), fmt.Sprint(35000+r.Intn(4000))
		s := services[i+8]
		steps = append(steps, step{"grep port /srv/" + s + "/app.env", s + " port=" + old})
		add("replaced", now, "sed -i s/"+old+"/"+now+"/ /srv/"+s+"/app.env && grep port /srv/"+s+"/app.env", s+" port="+now)
		day := fmt.Sprintf("2027-%02d-%02d", r.Intn(9)+1, r.Intn(27)+1)
		add("open", day, "cat notes/"+a+"-todo.txt", "not done yet: the key of "+a+" has to be replaced before "+day)
	}
	for len(steps) < 36 {
		steps = append(steps, step{"ls -la /srv/" + pick("tmp logs old misc"), "nothing of interest"})
	}
	// In order within a service, mixed otherwise: a later port must stay later.
	at := map[string]int{}
	order := r.Perm(len(steps))
	for i, s := range steps {
		if strings.HasPrefix(s.cmd, "grep port") {
			at[s.out] = i
			if a, b := order[i], order[i+1]; a > b {
				order[i], order[i+1] = b, a
			}
		}
	}
	placed := make([]step, len(steps))
	for i, o := range order {
		placed[o] = steps[i]
	}
	for n, s := range placed {
		noise := func(lines int) string {
			var b strings.Builder
			for range lines {
				fmt.Fprintf(&b, "%02d:%02d:%02d %s worker-%d handled request %06x in %d ms\n", r.Intn(24), r.Intn(60), r.Intn(60), pick("INFO DEBUG TRACE"), r.Intn(9), r.Intn(1<<24), r.Intn(900))
			}
			return b.String()
		}
		in, _ := json.Marshal(map[string]string{"command": s.cmd})
		h.Items = append(h.Items, core.JobItem{ID: fmt.Sprintf("r%d", n+1), Text: fmt.Sprintf("STEP %d, you replied: {\"kind\":\"tool\",\"tool\":\"shell\",\"input\":%s}\nRESULT: done, exit code 0\n%s%s\n%s", n+1, in, noise(12+r.Intn(14)), s.out, noise(12+r.Intn(14)))})
	}
	return h
}

func (h longHistory) kept(notes string) (n int, lost []string) {
	for _, p := range h.Planted {
		if regexp.MustCompile(`(^|[^0-9A-Za-z])` + regexp.QuoteMeta(p.Match) + `($|[^0-9A-Za-z])`).MatchString(notes) {
			n++
		} else {
			lost = append(lost, p.Kind+" "+p.Match)
		}
	}
	return n, lost
}

func TestHistoryIsFair(t *testing.T) {
	for seed := range int64(5) {
		h := history(seed + 1)
		var all []string
		for _, it := range h.Items {
			all = append(all, it.Text)
		}
		if n, lost := h.kept(strings.Join(all, "\n")); n != 24 || len(h.Items) != 36 {
			t.Errorf("%d of 24 are in the %d steps; missing %v", n, len(h.Items), lost)
		}
		if n, _ := h.kept(h.About); n != 0 {
			t.Error("the task gives something away")
		}
	}
}

// What a summary keeps, by a real model. ZMORA_LIVE_CONFIG and ZMORA_LIVE_TIER as in
// TestLiveModelReadsFacts. ZMORA_LIVE_DUMP writes the histories to a file instead, to
// put the same ones to another harness.
func TestLiveSummaryKeepsWhatMatters(t *testing.T) {
	const rounds = 5
	if to := os.Getenv("ZMORA_LIVE_DUMP"); to != "" {
		var all []longHistory
		for seed := range int64(rounds) {
			all = append(all, history(seed+1))
		}
		b, _ := json.Marshal(all)
		if err := os.WriteFile(to, b, 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	path, tier := os.Getenv("ZMORA_LIVE_CONFIG"), os.Getenv("ZMORA_LIVE_TIER")
	if path == "" || tier == "" {
		t.Skip("needs a real model")
	}
	r, err := Open(path, path+".none")
	if err != nil {
		t.Fatal(err)
	}
	r.CheckAll(context.Background())
	who := r.Config().People[0].Name
	total := 0
	for seed := range int64(rounds) {
		h := history(seed + 1)
		j := core.Job{Kind: core.JobSummary, About: h.About, Items: h.Items}
		task := core.Task{ID: "t_live", Profile: who, State: core.StateRunning, Tier: tier, Spec: core.Normalize(core.Spec{Goal: "Shorten the earlier steps",
			Tier: tier, Playbook: "extraction", Lifetime: core.Board, Scope: []string{"."}, Output: core.ReadOnly, Capabilities: []string{"read"}, Job: &j})}
		c, err := r.Choose(task, tier, func(string, string, string) (float64, error) { return 0, nil })
		if err != nil {
			t.Fatal(err)
		}
		begin := time.Now()
		rep, err := r.Call(context.Background(), task, core.ModelRequested{Step: 1, Attempt: 1, Tier: tier, Model: c.Model, Plan: c.Plan})
		took := time.Since(begin).Seconds()
		if err != nil || rep.Action.Kind != core.ActComplete {
			fmt.Printf("EVAL %s seed %d: no answer: %v %s %.200s\n", c.Model, seed+1, err, rep.Action.Kind, rep.Action.Reason)
			continue
		}
		var a core.SummaryAnswer
		json.Unmarshal(rep.Action.Evidence, &a)
		good, cut := j.Notes(a)
		raw, _ := h.kept(strings.Join(a.Notes, "\n"))
		n, lost := h.kept(strings.Join(good, "\n"))
		total += n
		if n < raw {
			b, _ := json.Marshal(a.Notes)
			fmt.Printf("EVAL wrote %s\nEVAL used %q\n", b, good)
		}
		fmt.Printf("EVAL %s seed %d: kept %d of 24 (%d before the check), %d notes, %d cut, %d bytes, in %d out %d, $%.4f, %.1f s, lost %v\n",
			rep.Model, seed+1, n, raw, len(good), cut, len(strings.Join(good, "\n")), rep.Usage.TokensIn, rep.Usage.TokensOut, rep.Usage.CostUSD, took, lost)
	}
	fmt.Printf("EVAL %s total %d of %d\n", tier, total, 24*rounds)
}
