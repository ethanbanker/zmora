package daemon

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"zmora/internal/core"
)

// settings(t) has ada the owner and ben not.
func TestTrustedStamping(t *testing.T) {
	r, _ := settings(t)
	e := &Engine{cfg: Config{Settings: r}}
	cases := []struct {
		profile string
		sp      core.Spec
		want    bool
	}{
		{"ada", core.Spec{}, true},                                           // owner's task
		{"ada", core.Spec{Chat: true}, true},                                 // owner's chat
		{"ada", core.Spec{Sandboxed: true}, false},                           // asked for the jail
		{"ben", core.Spec{}, false},                                          // non-owner
		{"ben", core.Spec{Chat: true}, false},                                //
		{"ada", core.Spec{Agent: &core.ByAgent{ID: "a", Full: true}}, true},  // owner's full seat
		{"ben", core.Spec{Agent: &core.ByAgent{ID: "a", Full: true}}, false}, // full seat of a non-owner
		{"ada", core.Spec{Agent: &core.ByAgent{ID: "a"}}, false},             // plain seat
		{"ada", core.Spec{Agent: &core.ByAgent{ID: "a", Full: true}, Sandboxed: true}, false},
		// External work runs elsewhere: never trusted here, however
		// full the seat. applySeat clears Trusted for it, and the
		// stamp in create (which runs after applySeat) must not
		// put it back.
		{"ada", core.Spec{External: true, Agent: &core.ByAgent{ID: "a", Full: true, External: true}}, false},
		{"ada", core.Spec{External: true}, false},
		{"ben", core.Spec{External: true, Agent: &core.ByAgent{ID: "a", Full: true, External: true}}, false},
	}
	for _, c := range cases {
		sp := c.sp
		e.stampTrusted(c.profile, &sp)
		if sp.Trusted != c.want {
			t.Errorf("%s %+v: trusted %v, want %v", c.profile, c.sp, sp.Trusted, c.want)
		}
	}
	// Revoking full access takes the host away from a running task too.
	seat := APIKey{ID: "a", Person: "ada", Agent: &Rights{Full: true}}
	e.agentsAll = func() []APIKey { return []APIKey{seat} }
	task := core.Task{Profile: "ada", Spec: core.Spec{Trusted: true, Agent: &core.ByAgent{ID: "a", Full: true}}}
	if !e.trustedNow(task) {
		t.Fatal("full seat task not trusted now")
	}
	seat.Agent = &Rights{Files: true}
	if e.trustedNow(task) {
		t.Fatal("revoked full seat kept the host")
	}
	// An external task stamped trusted by an older log is not
	// trusted now: it never runs here.
	seat.Agent = &Rights{Full: true, External: true}
	ext := core.Task{Profile: "ada", Spec: core.Spec{Trusted: true, External: true,
		Agent: &core.ByAgent{ID: "a", Full: true, External: true}}}
	if e.trustedNow(ext) {
		t.Fatal("external task trusted now")
	}
	// Trusted tasks get no made-up-address or work/web asks.
	task.Spec.Agent = nil
	task.Ask = []string{core.ClassWork, core.AskMadeUp}
	if got := e.asks(task); len(got) != 0 {
		t.Fatalf("trusted asks %v", got)
	}
}

// Unchecking Full in People revokes what Full implied: stored rights keep
// Full alone, checks use all().
func TestFullRevoke(t *testing.T) {
	form := url.Values{"files": {"1"}, "full": {"1"}, "task_usd": {"1"}, "day_usd": {"5"}}
	g, err := postedRights(form)
	if err != nil {
		t.Fatal(err)
	}
	if !g.Full || g.Web || g.Logs || g.Settings || g.Whole || g.Memory {
		t.Fatalf("stored rights expanded Full: %+v", g)
	}
	if a := g.all(); !a.Web || !a.Logs || !a.Settings || !a.Whole || !a.Memory || !a.Send {
		t.Fatalf("all() does not imply everything: %+v", a)
	}
	k := APIKey{ID: "agent1", Person: "ada", Agent: &g}
	if !k.mine(core.Task{Profile: "ada"}) || k.own() != "" {
		t.Fatal("full seat cannot see its person's tasks or whole folder")
	}
	// The same form with Full unchecked, as People posts it.
	form.Del("full")
	g2, err := postedRights(form)
	if err != nil {
		t.Fatal(err)
	}
	k.Agent = &g2
	if a := g2.all(); a.Web || a.Logs || a.Settings || a.Whole || a.Memory || a.Send {
		t.Fatalf("unchecking Full left implied rights: %+v", a)
	}
	if k.mine(core.Task{Profile: "ada"}) {
		t.Fatal("revoked seat still sees every task")
	}
	if k.own() == "" {
		t.Fatal("revoked seat still in the whole folder")
	}
	if !g2.Files {
		t.Fatal("revoking Full took the explicitly given files right")
	}
}

// The OAuth door must not let a non-owner mint a Full/Logs/Settings agent.
func TestOAuthNonOwnerCannotMintFull(t *testing.T) {
	r, d := settings(t)
	s := &web{e: &Engine{cfg: Config{Settings: r}}, keys: openKeys(d)}
	post := func(me string, form url.Values) error {
		req := &http.Request{PostForm: form}
		_, _, err := s.letIn(req, me, "new", allowAsk{id: "zc_x", back: "https://a.example/x"})
		return err
	}
	for _, right := range []string{"full", "logs", "settings"} {
		form := url.Values{"name": {"app"}, "files": {"1"}, right: {"1"}, "task_usd": {"1"}, "day_usd": {"5"}}
		if err := post("ben", form); err == nil {
			t.Fatalf("non-owner minted an agent with %s", right)
		}
	}
	if n := len(s.keys.list(func(APIKey) bool { return true })); n != 0 {
		t.Fatalf("refused mints left %d agents", n)
	}
	// A plain agent for ben, and a full one for ada, both work.
	if err := post("ben", url.Values{"name": {"app"}, "files": {"1"}, "task_usd": {"1"}, "day_usd": {"5"}}); err != nil {
		t.Fatalf("non-owner plain agent: %v", err)
	}
	if err := post("ada", url.Values{"name": {"app"}, "full": {"1"}, "task_usd": {"1"}, "day_usd": {"5"}}); err != nil {
		t.Fatalf("owner full agent: %v", err)
	}
}

// The tool step of the page timeline keeps the route and cost of the model
// turn that chose it, with the duration appended.
func TestStoryToolStepKeepsRouteAndCost(t *testing.T) {
	evs := logOf(
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierOrchestrator, Model: "mid",
			Plan: core.Plan{Provider: "prov", Billing: "metered"}},
		core.EvModelResponded, core.ModelResponded{Step: 1, Model: "mid-1",
			Action: core.Action{Kind: core.ActTool, Tool: "shell"}, Usage: core.Usage{CostUSD: 0.25}},
		core.EvToolRequested, core.ToolRequested{CallID: "c", Tool: "shell", Class: core.ClassWork,
			Input: mustMarshal(map[string]string{"command": "ls"})},
		core.EvToolStarted, core.ToolStarted{CallID: "c", Hand: "h"},
		core.EvToolFinished, core.ToolFinished{CallID: "c", State: "done", Output: "ok"},
	)
	entries := uiTimeline(evs)
	var tool *uiEntry
	for i := range entries {
		if entries[i].CallID == "c" {
			tool = &entries[i]
		}
	}
	if tool == nil {
		t.Fatalf("no tool step in %+v", entries)
	}
	meta := strings.Join(tool.Meta, " · ")
	if !strings.Contains(meta, "prov/mid") || !strings.Contains(meta, "shell") {
		t.Fatalf("tool step meta lacks route/tool: %q", meta)
	}
	if !strings.Contains(meta, uiUSD(0.25)) {
		t.Fatalf("tool step meta lacks cost: %q", meta)
	}
}

// Timeline costs: own model steps and helpers apart, detail in words,
// approval steps paired by call id.
func TestTimelineCostsAndDetail(t *testing.T) {
	evs := logOf(
		core.EvModelRequested, core.ModelRequested{Step: 1, Tier: core.TierOrchestrator, Model: "mid"},
		core.EvModelResponded, core.ModelResponded{Step: 1, Model: "mid",
			Action: core.Action{Kind: core.ActTool}, Usage: core.Usage{CostUSD: 1}},
		core.EvTaskReturned, core.Returned{Results: []core.ChildResult{
			{Goal: "part", State: core.StateDone, CostUSD: 2, Evidence: json.RawMessage(`{"command":"go test"}`)}}},
		core.EvApprovalRequested, core.Approval{CallID: "c1", Tool: core.RootCommand, Class: core.ClassHost},
		core.EvApprovalDecided, core.Decided{CallID: "c1", Decision: core.Approve, By: "ada"},
		core.EvTaskBlocked, core.Blocked{Reason: "needs_answer", Detail: "which folder?"},
		core.EvTaskFailed, core.Failed{Reason: "the provider is down"},
	)
	steps := routeOf(evs)
	var own, children float64
	for _, st := range steps {
		switch st.Kind {
		case "model":
			own += st.CostUSD
		case "returned":
			children += st.CostUSD
		case "approval":
			if st.CallID != "c1" {
				t.Fatalf("approval step without call id: %+v", st)
			}
		case "blocked", "failed":
			if strings.HasPrefix(st.Detail, "{") {
				t.Fatalf("%s detail is raw JSON: %q", st.Kind, st.Detail)
			}
		}
	}
	if own != 1 || children != 2 {
		t.Fatalf("own %v children %v, want 1 and 2 (no double count)", own, children)
	}
}
