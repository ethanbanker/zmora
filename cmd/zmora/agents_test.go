package main

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

// An agent from outside has an account of its own. It gets its key from a link that
// works once, and can do what its person ticked and nothing else.

var agentLinkRE = regexp.MustCompile(`https?://[^ <>"]+/api/v1/connect/za_[A-Za-z0-9_-]{43}`)

// agentLink makes an account and returns its link.
func (p *person) agentLink(name string, kv ...string) string {
	p.r.t.Helper()
	for _, d := range [][2]string{{"task_usd", "1"}, {"day_usd", "5"}, {"days", "0"}} {
		if !slices.Contains(kv, d[0]) {
			kv = append(kv, d[0], d[1])
		}
	}
	page := p.must("/agents", append([]string{"name", name}, kv...)...)
	link := agentLinkRE.FindString(page)
	if link == "" {
		p.r.t.Fatalf("no link shown: %s", words(page))
	}
	if strings.Contains(p.get("/people"), link) {
		p.r.t.Fatal("the link is shown again")
	}
	return link
}

type connected struct {
	Key     string
	Account daemon.AgentSelf
	MCP     string
	A2A     string
}

func (p *person) agent(name string, kv ...string) *program {
	p.r.t.Helper()
	link := p.agentLink(name, kv...)
	var c connected
	(&program{r: p.r}).must(200, "POST", link, nil, &c)
	if !keyRE.MatchString(c.Key) || c.Account.Name != name {
		p.r.t.Fatalf("%+v", c)
	}
	return &program{p.r, p.base, c.Key}
}

func ask(turns ...fake.Turn) daemon.Ask {
	return daemon.Ask{Request: turnsJSON(turns...), Title: "asked"}
}

func (g *program) asks(a daemon.Ask) (x daemon.APITask) {
	g.r.t.Helper()
	g.must(201, "POST", "/api/v1/ask", a, &x)
	return x
}

func (g *program) waits(id string) (x daemon.APITask) {
	g.r.t.Helper()
	g.must(200, "GET", "/api/v1/tasks/"+id+"?wait=15", nil, &x)
	return x
}

func TestALinkGivesAnAgentItsKeyOnce(t *testing.T) {
	r, ada, ben := twoPeople(t)
	link := ada.agentLink("Muse", "files", "1")
	no := &program{r: r}

	// Reading it, as chat programs do to show a preview, uses nothing up.
	for range 2 {
		if code, b := no.send("GET", link, nil); code != 200 || !strings.Contains(b, "account for Muse") || strings.Contains(b, "zk_") {
			t.Fatalf("%d %s", code, b)
		}
	}
	// Of many at once one gets a key.
	var mu sync.Mutex
	var wg sync.WaitGroup
	keys := map[string]bool{}
	for range 6 {
		wg.Go(func() {
			resp, err := http.Post(link, "application/json", nil)
			if err != nil {
				return
			}
			defer resp.Body.Close()
			var c connected
			if resp.StatusCode == 200 && json.NewDecoder(resp.Body).Decode(&c) == nil {
				mu.Lock()
				keys[c.Key] = true
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if len(keys) != 1 {
		t.Fatalf("%d keys from one link", len(keys))
	}
	if code, _ := no.send("GET", link, nil); code != 404 {
		t.Fatalf("a used link: %d", code)
	}
	b, _ := os.ReadFile(r.data + "/api-keys.json")
	log, _ := os.ReadFile(r.dir() + "/log")
	for k := range keys {
		if s := string(b) + string(log); strings.Contains(s, k) || strings.Contains(s, link[strings.LastIndex(link, "/")+1:]) {
			t.Fatal("a secret was written down")
		}
		// A new link ends the old key, once it is used and not before.
		id := regexp.MustCompile(`/agents/([0-9a-f]+)/link`).FindStringSubmatch(ada.get("/people"))[1]
		if code, _ := ben.post("/agents/"+id+"/link", nil); code == 200 {
			t.Fatal("ben made a link for ada's agent")
		}
		if code, _ := ben.post("/agents/"+id+"/remove", nil); code == 200 {
			t.Fatal("ben removed ada's agent")
		}
		if strings.Contains(ben.get("/people"), "/agents/"+id) {
			t.Fatal("ben sees ada's agent")
		}
		next := agentLinkRE.FindString(ada.must("/agents/" + id + "/link"))
		old := &program{r, ada.base, k}
		old.must(200, "GET", "/api/v1/me", nil, nil)
		var c connected
		no.must(200, "POST", next, nil, &c)
		if code, _ := old.send("GET", "/api/v1/me", nil); code != 401 {
			t.Fatalf("the key from before: %d", code)
		}
	}
}

func TestAnAgentStaysInsideItsLimits(t *testing.T) {
	r, ada, _ := twoPeople(t)
	r.put("work/adas.txt", "ADA-PRIVATE\n")
	mine := r.settled(r.as("ada", brief(fake.Script{Turns: []fake.Turn{finish()}})))
	muse, other := ada.agent("Muse", "files", "1"), ada.agent("Muse 2")

	// It works in a folder of its own. The rest of ada's is not there for it.
	a := ask(fake.Turn{Action: shell("cat ../../adas.txt; cat /work/adas.txt; ls -a ../..; echo hello > out.txt; echo bad > ../../planted.txt")}, finish("out.txt"))
	a.Files = true
	x := muse.asks(a)
	x = muse.waits(x.ID)
	if x.Status != "done" || x.ByKey != "Muse" {
		t.Fatalf("%+v", x)
	}
	task := r.task(x.ID)
	if s := strings.Join(outputs(task), "\n"); strings.Contains(s, "ADA-PRIVATE") || strings.Contains(s, "adas.txt\n") {
		t.Errorf("it reads what is not its own: %q", s)
	}
	if _, err := os.Stat(r.work + "/planted.txt"); err == nil {
		t.Error("it wrote outside its folder")
	}
	if task.Spec.Agent == nil || !strings.HasPrefix(task.Spec.Agent.Folder, "agents/muse-") {
		t.Fatalf("%+v", task.Spec)
	}
	if b, _ := os.ReadFile(r.work + "/" + task.Spec.Agent.Folder + "/out.txt"); string(b) != "hello\n" {
		t.Errorf("out.txt: %q", b)
	}
	if code, b := muse.send("GET", "/api/v1/tasks/"+x.ID+"/files/0", nil); code != 200 || b != "hello\n" {
		t.Errorf("its file: %d %q", code, b)
	}

	// Neither its person's tasks nor another agent's exist for it, by any way in.
	for _, c := range []struct {
		who *program
		id  string
	}{{muse, mine.ID}, {other, x.ID}} {
		for _, p := range []string{"", "/events", "/files/0"} {
			if code, b := c.who.send("GET", "/api/v1/tasks/"+c.id+p, nil); code != 404 {
				t.Errorf("%s: %d %s", p, code, b)
			}
		}
		for _, p := range []string{"/stop", "/answer", "/follow"} {
			if code, b := c.who.send("POST", "/api/v1/tasks/"+c.id+p, `{"text":"x"}`); code != 404 {
				t.Errorf("%s: %d %s", p, code, b)
			}
		}
		if code, b := c.who.send("GET", "/api/v1/tasks", nil); code != 200 || strings.Contains(b, c.id) {
			t.Errorf("the list: %d %s", code, b)
		}
	}
	if code, _ := muse.send("GET", "/metrics", nil); code != 403 {
		t.Errorf("metrics: %d", code)
	}

	// What it was not given is refused with the reason, and no task is made.
	full := func(change func(*core.Spec)) core.Spec {
		sp := brief(fake.Script{Turns: []fake.Turn{finish()}})
		change(&sp)
		return sp
	}
	for want, c := range map[string]struct {
		who *program
		sp  core.Spec
	}{
		"not given web-read":                   {muse, full(func(s *core.Spec) { s.Capabilities = []string{"read", "web-read"} })},
		"not given accounts":                   {muse, full(func(s *core.Spec) { s.Capabilities = []string{"read", core.CapAccounts} })},
		"not given memory":                     {muse, full(func(s *core.Spec) { s.Capabilities = []string{"read", "memory"} })},
		"not given " + core.ClassExternalWrite: {muse, full(func(s *core.Spec) { s.Capabilities = []string{"read", core.ClassExternalWrite} })},
		"may not change files":                 {other, full(func(s *core.Spec) { s.Output = "." })},
		"at most $1.00 for one task":           {muse, full(func(s *core.Spec) { s.Budget.MaxCostUSD = 3 })},
	} {
		if code, b := c.who.send("POST", "/api/v1/tasks", c.sp); code != 400 || !strings.Contains(b, want) {
			t.Errorf("%s: %d %s", want, code, b)
		}
	}
	// It cannot say that somebody else sent it.
	if code, b := muse.send("POST", "/api/v1/tasks", `{"goal":"x","brief":"y","scope":["."],"agent":{"id":"0","memory":true},"by_key":"nightly","verification":"by eye"}`); code == 201 {
		var y daemon.APITask
		json.Unmarshal([]byte(b), &y)
		if sp := r.task(y.ID).Spec; sp.ByKey != "Muse" || sp.Agent.ID != task.Spec.Agent.ID || sp.Agent.Memory {
			t.Fatalf("%+v", sp)
		}
	}
	// Neither can it use the pages of a person with its key.
	if code, _ := muse.send("GET", "/people", nil); code == 200 {
		t.Error("the key opens the web pages")
	}
}

func TestAnAgentsPartsHaveItsLimitsToo(t *testing.T) {
	r, ada, _ := twoPeople(t)
	r.put("work/adas.txt", "ADA-PRIVATE\n")
	muse := ada.agent("Muse", "files", "1")
	kid := brief(fake.Script{Turns: []fake.Turn{{Action: shell("ls -a; cat /work/adas.txt ../../adas.txt")}, finish()}})
	wants := kid
	wants.Capabilities = []string{"read", "memory"}
	up := parent(delegateTo(kid), delegateTo(wants), finish())
	up.Lifetime = core.Board
	var x daemon.APITask
	muse.must(201, "POST", "/api/v1/tasks", up, &x)
	r.settled(x.ID)
	var all []core.Task
	if err := call(r.data, "GET", "/tasks", nil, &all); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range all {
		if c.Spec.ParentID != x.ID {
			continue
		}
		n++
		c = r.settled(c.ID)
		if c.Spec.Agent == nil || c.Spec.Agent.ID != r.task(x.ID).Spec.Agent.ID || slices.Contains(c.Spec.Capabilities, "memory") {
			t.Errorf("%+v", c.Spec)
		}
		if s := strings.Join(outputs(c), "\n"); strings.Contains(s, "ADA-PRIVATE") {
			t.Errorf("a part reads what is not its own: %q", s)
		}
	}
	if n != 1 {
		t.Errorf("%d parts, want the one that asked for nothing more", n)
	}
}

func TestAnAgentsBudgetHoldsForManyAtOnce(t *testing.T) {
	r, ada, _ := twoPeople(t)
	muse := ada.agent("Muse", "task_usd", "1", "day_usd", "3")
	long := ask(fake.Turn{SleepMS: 15000, Action: shell("true")}, finish())
	var mu sync.Mutex
	var wg sync.WaitGroup
	ids := []string{}
	for range 8 {
		wg.Go(func() {
			code, b := muse.send("POST", "/api/v1/ask", long)
			mu.Lock()
			defer mu.Unlock()
			var x daemon.APITask
			if code == 201 && json.Unmarshal([]byte(b), &x) == nil {
				ids = append(ids, x.ID)
			} else if code != 400 || !strings.Contains(b, "$3.00 for today") {
				t.Errorf("%d %s", code, b)
			}
		})
	}
	wg.Wait()
	if len(ids) != 3 {
		t.Fatalf("%d tasks of $1 started with $3", len(ids))
	}
	var me daemon.AgentSelf
	muse.must(200, "GET", "/api/v1/me", nil, &me)
	if me.HeldUSD != 3 || me.LeftUSD != 0 || me.Running != 3 {
		t.Errorf("%+v", me)
	}
	// Stopping one gives its share back.
	muse.must(200, "POST", "/api/v1/tasks/"+ids[0]+"/stop", `{"reason":"changed my mind"}`, nil)
	ids[0] = muse.asks(long).ID

	// Removing the agent turns it away and stops what it has running.
	id := regexp.MustCompile(`/agents/([0-9a-f]+)/remove`).FindStringSubmatch(ada.get("/people"))[1]
	ada.must("/agents/" + id + "/remove")
	if code, _ := muse.send("GET", "/api/v1/me", nil); code != 401 {
		t.Errorf("a removed agent: %d", code)
	}
	for _, id := range ids {
		if x := r.settled(id); x.State != core.StateKilled {
			t.Errorf("%s is %s", id, x.State)
		}
	}
}

func TestAnAgentAnswersAndGoesOnButNeverSaysYes(t *testing.T) {
	r, ada, _ := twoPeople(t)
	muse := ada.agent("Muse", "files", "1", "send", "1")

	// The same request sent twice is one task.
	b := ask(finish())
	var one, two daemon.APITask
	for _, to := range []*daemon.APITask{&one, &two} {
		code, s := muse.send("POST", "/api/v1/ask", b, "Idempotency-Key", "k1")
		if code != 201 || json.Unmarshal([]byte(s), to) != nil {
			t.Fatalf("%d %s", code, s)
		}
	}
	if one.ID != two.ID {
		t.Error("a request sent twice started two tasks")
	}

	script, _ := json.Marshal(fake.Script{Tries: map[int][]fake.Turn{1: {{Action: core.Action{Kind: core.ActBlocked, Reason: "Which colour?"}}}, 2: {finish()}}, Turns: []fake.Turn{{Action: core.Action{Kind: core.ActBlocked, Reason: "Which colour?"}}}})
	x := muse.waits(muse.asks(daemon.Ask{Request: string(script)}).ID)
	if x.Status != "needs_answer" || !strings.Contains(x.Note, "Which colour?") {
		t.Fatalf("%+v", x)
	}
	muse.must(200, "POST", "/api/v1/tasks/"+x.ID+"/answer", `{"text":"green"}`, nil)
	if n := r.count(x.ID, core.EvTaskResolved); n != 1 {
		t.Errorf("%d answers in the log", n)
	}
	// The model reads that its requester answered; people read which agent it was.
	if done := r.settled(x.ID); len(done.Prior) != 1 || !strings.HasSuffix(done.Prior[0], "whoever gave you this task answered: green") {
		t.Errorf("the model was told %q", done.Prior)
	}
	if p := words(ada.get("/tasks/" + x.ID)); !strings.Contains(p, "The agent Muse answered") {
		t.Errorf("nothing says who answered: %s", p)
	}

	// Sending something out waits for a person, whatever the agent does.
	sp := asks(message{"anna@example.com", "hi"})
	var y daemon.APITask
	muse.must(201, "POST", "/api/v1/tasks", sp, &y)
	y = muse.waits(y.ID)
	if y.Status != "needs_person" {
		t.Fatalf("%+v", y)
	}
	if code, b := muse.send("POST", "/api/v1/tasks/"+y.ID+"/answer", `{"text":"yes, send it"}`); code != 409 {
		t.Errorf("%d %s", code, b)
	}
	if now := muse.waits(y.ID); now.Status != "needs_person" {
		t.Errorf("%+v", now)
	}

	var z daemon.APITask
	muse.waits(one.ID)
	muse.must(201, "POST", "/api/v1/tasks/"+one.ID+"/follow", `{"text":"and now the rest"}`, &z)
	if f := r.task(z.ID).Spec; f.Follows != one.ID || f.Agent == nil {
		t.Errorf("%+v", f)
	}
	// Whoever takes a right away takes it from what goes on, too.
	if code, b := muse.send("POST", "/api/v1/ask", `{"request":"x","fles":true}`); code != 400 {
		t.Errorf("a wrong field: %d %s", code, b)
	}
}

// From the internet a key is worth nothing until the owner says agents may come that way,
// and until then a link names the address at home.
func TestAgentsComeFromTheInternetOnlyWhenTheOwnerSaysSo(t *testing.T) {
	r, f, ada, _, _ := openSite(t)
	link := ada.agentLink("Muse")
	if strings.Contains(link, siteName) || !strings.HasPrefix(link, "http://127.0.0.1:") {
		t.Fatalf("a link to where agents cannot come in: %s", link)
	}
	var c connected
	(&program{r: r}).must(200, "POST", link, nil, &c)
	out := f.visitor("203.0.113.77")
	for _, path := range []string{"/api/v1/me", "/api/mcp", "/.well-known/agent-card.json", "/metrics"} {
		if code, b := out.send("GET", path, "Authorization", "Bearer "+c.Key); code != 403 || strings.Contains(b, "Muse") {
			t.Errorf("%s: %d %s", path, code, b)
		}
	}
	if err := call(r.data, "POST", "/site", map[string]any{"address": "https://" + siteName, "open": true, "agents": true}, nil); err != nil {
		t.Fatal(err)
	}
	if code, b := out.send("GET", "/api/v1/me", "Authorization", "Bearer "+c.Key); code != 200 || !strings.Contains(b, "Muse") {
		t.Errorf("%d %s", code, b)
	}
	if code, _ := out.send("GET", "/api/v1/me", "Authorization", "Bearer zk_wrong"); code != 401 {
		t.Errorf("a wrong key: %d", code)
	}
	if link := ada.agentLink("Another"); !strings.HasPrefix(link, "https://"+siteName) {
		t.Errorf("now the link is %s", link)
	}
}

func TestAnAgentIsConnectedFromTheTerminal(t *testing.T) {
	r, ada, _ := twoPeople(t)
	if out, err := r.cli("agent", "Muse"); err == nil || !strings.Contains(out, "--for") {
		t.Fatalf("with two people it has to say whose: %s", out)
	}
	link := agentLinkRE.FindString(r.cliOK("agent", "Muse", "--for", "ada", "--files", "--task-usd", "0.5"))
	var c connected
	(&program{r: r}).must(200, "POST", link, nil, &c)
	if !c.Account.Files || c.Account.Web || c.Account.TaskUSD != 0.5 || c.Account.WorksFor != "ada" {
		t.Fatalf("%+v", c.Account)
	}
	(&program{r, ada.base, c.Key}).must(200, "GET", "/api/v1/me", nil, nil)
	if next := agentLinkRE.FindString(r.cliOK("agent", "link", "muse", "--for", "ada")); next == "" || next == link {
		t.Fatalf("a new link: %q", next)
	}
	r.cliOK("agent", "remove", "Muse", "--for", "ada")
	if code, _ := (&program{r, ada.base, c.Key}).send("GET", "/api/v1/me", nil); code != 401 {
		t.Fatalf("a removed agent: %d", code)
	}
}

func TestAnAgentIsListedFromTheTerminal(t *testing.T) {
	r, _, _ := twoPeople(t)
	if out := r.cliOK("agent", "list"); !strings.Contains(out, "There are no agents.") {
		t.Fatalf("%s", out)
	}
	made := r.cliOK("agent", "Muse", "--for", "ada", "--files", "--task-usd", "0.5")
	link := agentLinkRE.FindString(made)
	if out := r.cliOK("agent", "list"); !strings.Contains(out, "Muse") || !strings.Contains(out, "waiting") || !strings.Contains(out, "never used") {
		t.Fatalf("%s", out)
	}
	var c connected
	(&program{r: r}).must(200, "POST", link, nil, &c)
	out := r.cliOK("agent", "list")
	if !strings.Contains(out, "connected") || strings.Contains(out, "waiting") {
		t.Fatalf("%s", out)
	}
	r.cliOK("agent", "Kit", "--for", "ben")
	if out := r.cliOK("agent", "list", "--for", "ben"); strings.Contains(out, "Muse") || !strings.Contains(out, "Kit") {
		t.Fatalf("%s", out)
	}
	js := r.cliOK("agent", "list", "--json")
	var all []map[string]any
	if err := json.Unmarshal([]byte(js), &all); err != nil || len(all) != 2 {
		t.Fatalf("%v %s", err, js)
	}
	for _, s := range []string{out, js} {
		if strings.Contains(s, c.Key) || strings.Contains(s, "za_") || strings.Contains(s, "zk_") || strings.Contains(s, "/connect/") {
			t.Fatalf("a secret is shown: %s", s)
		}
	}
	if out, err := r.cli("agent", "list", "Muse"); err == nil || !strings.Contains(out, "agent list") {
		t.Fatalf("%s", out)
	}
	r.cliOK("agent", "remove", "Muse", "--for", "ada")
	if out := r.cliOK("agent", "list"); strings.Contains(out, "Muse") {
		t.Fatalf("%s", out)
	}
}

// The endpoints with the clients the two protocols publish, as an agent would.
func TestOfficialClients(t *testing.T) {
	py := os.Getenv("ZMORA_AGENT_PYTHON")
	if py == "" {
		t.Skip("ZMORA_AGENT_PYTHON names a Python with mcp and a2a-sdk")
	}
	r, ada, _ := twoPeople(t)
	link := ada.agentLink("Muse", "files", "1")
	r.settled(r.as("ada", brief(fake.Script{Turns: []fake.Turn{finish()}})))
	done, _ := json.Marshal(fake.Script{Turns: []fake.Turn{{Action: shell("echo hello > out.txt")}, finish("out.txt")}})
	question, _ := json.Marshal(fake.Script{Turns: []fake.Turn{{Action: core.Action{Kind: core.ActBlocked, Reason: "Which colour?"}}}})
	slow, _ := json.Marshal(fake.Script{Turns: []fake.Turn{{SleepMS: 20000, Action: shell("true")}, finish()}})
	cmd := exec.Command(py, "-I", "../../accept/agent_clients.py", link, string(done), string(question), string(slow))
	b, err := cmd.CombinedOutput()
	t.Logf("%s", b)
	if err != nil {
		t.Fatal(err)
	}
}
