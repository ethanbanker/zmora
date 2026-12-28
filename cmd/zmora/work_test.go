package main

import (
	"fmt"
	"regexp"
	"strings"
	"sync"
	"testing"

	"zmora/internal/daemon"
	"zmora/internal/fake"
)

func (g *program) work(code int, path string, body any) (x daemon.WorkItem) {
	g.r.t.Helper()
	g.must(code, "POST", "/api/v1/work"+path, body, &x)
	return x
}

func (g *program) list() (l daemon.WorkList) {
	g.r.t.Helper()
	g.must(200, "GET", "/api/v1/work", nil, &l)
	return l
}

type m = map[string]any

func TestAgentsShareOneListOfWork(t *testing.T) {
	r, ada, ben := twoPeople(t)
	muse, duet, his := ada.agent("Muse", "files", "1"), ada.agent("Duet", "files", "1"), ben.agent("Helper")
	no := func(g *program, path string, body any, want string) {
		t.Helper()
		if code, b := g.send("POST", "/api/v1/work"+path, body); code < 400 || !strings.Contains(b, want) {
			t.Fatalf("%s: %d %s, not %q", path, code, b, want)
		}
	}

	ada.must("/work", "title", "Checkout page", "about", "Prices in euros", "areas", "site/shop\ndocs/shop.md", "look", "1", "size_usd", "5")
	ada.must("/work", "title", "Cart", "areas", "site/shop/cart")
	id := duet.list().Work[0].ID
	if x := duet.list().Work; len(x) != 2 || x[0].Title != "Checkout page" || x[0].Status != "free" || x[0].About != "" && x[0].Yours {
		t.Fatalf("%+v", x)
	}

	// Another person's agent neither sees it nor can take it.
	if n := len(his.list().Work); n != 0 {
		t.Fatalf("ben's agent sees %d", n)
	}
	no(his, "/take", m{"work_id": id}, "no such work")
	no(his, "/take", m{}, "nothing on the list")
	no(his, "/"+id, m{"state": "done", "note": "x"}, "no such work")
	if code, _ := ben.post("/work/"+id, map[string][]string{"do": {"dropped"}}); code < 400 {
		t.Fatal("ben dropped ada's work")
	}
	if strings.Contains(ben.get("/agents"), "Checkout page") {
		t.Fatal("ben sees ada's work")
	}

	// Of many that ask at once, one gets it.
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := map[*program]int{}
	for i := range 12 {
		g := []*program{muse, duet}[i%2]
		wg.Go(func() {
			if code, _ := g.send("POST", "/api/v1/work/take", m{"work_id": id}); code == 200 {
				mu.Lock()
				got[g]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if got[muse]+got[duet] != 1 {
		t.Fatalf("taken %d times", got[muse]+got[duet])
	}
	has, other, name := muse, duet, "Muse"
	if got[duet] == 1 {
		has, other, name = duet, muse, "Duet"
	}
	no(other, "/take", m{"work_id": id}, name+" has this one")
	no(other, "/"+id, m{"state": "done", "note": "mine now"}, "take it first")
	no(other, "/take", m{}, "site/shop/cart is being changed by "+name) // the only free one touches the same files
	no(has, "/"+id, m{"state": "done"}, "say what came of it")

	// What a task costs here is counted with the work, only for its holder.
	a := ask(finish())
	a.Work = id
	if code, b := other.send("POST", "/api/v1/ask", a); code < 400 || !strings.Contains(b, "take that work first") {
		t.Fatalf("%d %s", code, b)
	}
	if x := r.task(has.waits(has.asks(a).ID).ID); x.Spec.Work != id {
		t.Fatalf("it is not part of the work: %+v", x.Spec)
	}

	// It asks; its person answers; everything outlives a crash.
	has.work(200, "/"+id, m{"state": "needs_person", "note": "Which VAT rate?", "used_usd": 1.5})
	if s := words(ada.get("/agents")); !strings.Contains(s, "1 thing waits for you") || !strings.Contains(s, "Which VAT rate?") {
		t.Fatal(s)
	}
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	ada.base, ben.base = r.webBase(), r.webBase() // it has another port now
	muse.base, duet.base = ada.base, ada.base
	no(other, "/take", m{"work_id": id}, name+" has this one")
	ada.must("/work/"+id, "do", "answered", "note", "19 percent")
	var x daemon.WorkItem
	has.must(200, "GET", "/api/v1/work/"+id, nil, &x)
	if s := strings.Join(x.Said, "\n"); !x.Yours || x.Status != "taken" || !strings.Contains(s, "19 percent") {
		t.Fatalf("%+v", x)
	}

	// Done, it waits for a look, and no longer keeps others off its files.
	if x := has.work(200, "/"+id, m{"state": "done", "note": "In site/shop. 12 tests pass.", "used_usd": 2}); x.Status != "to_look_at" {
		t.Fatalf("%+v", x)
	}
	cart := other.work(200, "/take", m{})
	if cart.Title != "Cart" || !cart.Yours {
		t.Fatalf("%+v", cart)
	}
	// It cannot go back while another changes the same files, or the two would block each other.
	if code, b := ada.post("/work/"+id, map[string][]string{"do": {"answered"}, "note": {"wider"}}); code < 400 || !strings.Contains(b, "being changed by") {
		t.Fatalf("%d %s", code, words(b))
	}
	other.work(200, "/"+cart.ID, m{"state": "working", "note": "half way"})
	if s := words(ada.must("/work/"+id, "do", "done")); !strings.Contains(s, "1 piece of work finished") || !strings.Contains(s, "$3.50 of its own credit") {
		t.Fatal(s)
	}
	no(has, "/"+id, m{"state": "working"}, "finished")

	// Removed, an agent holds nothing any more.
	ada.must("/agents/" + r.agentID(ada, map[string]string{"Muse": "Duet", "Duet": "Muse"}[name]) + "/remove")
	if x := has.list().Work[0]; x.ID != cart.ID || x.Status != "free" {
		t.Fatalf("%+v", x)
	}
}

func (r *rig) agentID(p *person, name string) string {
	r.t.Helper()
	page := p.get("/agents")
	got := regexp.MustCompile(`id="a-([0-9a-f]+)"><h3>` + name).FindStringSubmatch(page)
	if got == nil {
		r.t.Fatalf("no agent %s in %s", name, words(page))
	}
	return got[1]
}

func TestAPlacedAgentSeesItsProjectsWorkOnly(t *testing.T) {
	r, ada, ben := twoPeople(t)
	shop := ada.project("Garden shop")
	muse, duet, his := ada.agent("Muse", "files", "1"), ada.agent("Duet", "files", "1"), ben.agent("Helper")
	ada.must("/projects/"+shop+"/agents", "agent", r.agentID(ada, "Muse"))
	ada.must("/work", "title", "In the shop", "project", shop)
	ada.must("/work", "title", "Elsewhere")
	ada.must("/work", "title", "For Duet", "for", r.agentID(ada, "Duet"))
	if l := muse.list().Work; len(l) != 1 || l[0].Title != "In the shop" || l[0].Project != "Garden shop" {
		t.Fatalf("%+v", l)
	}
	if l := duet.list().Work; len(l) != 2 || l[0].Title != "Elsewhere" {
		t.Fatalf("%+v", l)
	}
	if x := muse.work(200, "", m{"title": "A second page"}); x.Project != "Garden shop" || x.AddedBy != "Muse" {
		t.Fatalf("%+v", x)
	}
	if code, b := muse.send("POST", "/api/v1/work", m{"title": "a second PAGE"}); code != 409 || !strings.Contains(b, "on the list already") {
		t.Fatalf("%d %s", code, b)
	}
	if code, _ := ben.post("/work", map[string][]string{"title": {"x"}, "for": {r.agentID(ada, "Duet")}}); code < 400 {
		t.Fatal("ben gave ada's agent work")
	}

	// Three at once are the most, and what is too big for today's credit is passed over.
	ada.must("/agents/"+r.agentID(ada, "Duet")+"/credit", "day_usd", "75")
	if code, _ := ben.post("/agents/"+r.agentID(ada, "Duet")+"/credit", map[string][]string{"day_usd": {"9"}}); code < 400 {
		t.Fatal("ben set the credit of ada's agent")
	}
	x := duet.work(200, "/take", m{})
	duet.work(200, "/"+x.ID, m{"state": "working", "used_usd": 70})
	if c := duet.list().Credit; c == nil || c.LeftUSD != 5 {
		t.Fatalf("%+v", c)
	}
	ada.must("/work", "title", "Too big for today", "size_usd", "20")
	ada.must("/work", "title", "Fits", "size_usd", "4")
	if a, b := duet.work(200, "/take", m{}), duet.work(200, "/take", m{}); a.Title != "For Duet" || b.Title != "Fits" {
		t.Fatalf("%q %q", a.Title, b.Title)
	}
	if code, b := duet.send("POST", "/api/v1/work/take", m{}); code != 409 || !strings.Contains(b, "you hold 3 already") && !strings.Contains(b, "left today") {
		t.Fatalf("%d %s", code, b)
	}
	if muse.list().Credit != nil || his.list().Credit != nil {
		t.Fatal("credit of another")
	}
	if s := words(ada.get("/agents")); !strings.Contains(s, "$5.00 of $75.00") {
		t.Fatal(s)
	}
}

func TestTheListOverMCP(t *testing.T) {
	_, ada, _ := twoPeople(t)
	muse := ada.agent("Muse", "files", "1")
	call := func(tool string, args m) string {
		t.Helper()
		var out struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		muse.must(200, "POST", "/api/mcp", m{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": m{"name": tool, "arguments": args}}, &out)
		if len(out.Result.Content) == 0 {
			t.Fatalf("%s: nothing", tool)
		}
		return fmt.Sprint(out.Result.IsError, " ", out.Result.Content[0].Text)
	}
	if s := call("add_work", m{"title": "Sitemap", "about": "All pages"}); !strings.Contains(s, "false w_") {
		t.Fatal(s)
	}
	if s := call("take_work", m{"areas": []string{"site"}}); !strings.Contains(s, "taken, yours") || !strings.Contains(s, "All pages") {
		t.Fatal(s)
	}
	id := regexp.MustCompile(`w_\w+`).FindString(call("list_work", m{}))
	if s := call("start_task", m{"request": turnsJSON([]fake.Turn{finish()}...), "work_id": id}); !strings.HasPrefix(s, "false") {
		t.Fatal(s)
	}
	if s := call("update_work", m{"work_id": id, "state": "done", "note": "42 pages"}); !strings.Contains(s, "done") || !strings.Contains(s, "42 pages") {
		t.Fatal(s)
	}
	if s := call("take_work", m{"work_id": id}); !strings.Contains(s, "true ") || !strings.Contains(s, "finished") {
		t.Fatal(s)
	}
}

func TestTheListAndCreditFromATerminal(t *testing.T) {
	r, ada, _ := twoPeople(t)
	duet := ada.agent("Duet", "files", "1")
	muse := ada.agent("Muse", "files", "1")
	r.cliOK("agent", "credit", "duet", "75", "--until", "2099-01-08", "--for", "ada")
	id := strings.TrimSpace(r.cliOK("work", "add", "Big rewrite", "--as", "ada", "--size", "90"))
	small := strings.TrimSpace(r.cliOK("work", "add", "Fix the cart", "--as", "ada", "--agent", "Duet", "--about", "Tests pass", "--files", "site/cart,docs", "--size", "10", "--look"))
	if out := r.cliOK("work", "list", "--as", "ada"); !strings.Contains(out, id) || !strings.Contains(out, "Fix the cart") {
		t.Fatal(out)
	}
	if x := duet.work(200, "/take", m{}); x.ID != small { // the first is more than it has left
		t.Fatalf("%+v", x)
	}
	if x := muse.work(200, "/take", m{}); x.ID != id {
		t.Fatalf("%+v", x)
	}
	for _, bad := range [][]string{{"agent", "credit", "nobody", "5", "--for", "ada"}, {"agent", "credit", "Duet", "x", "--for", "ada"}, {"agent", "credit", "Duet", "5", "--until", "soon", "--for", "ada"},
		{"work", "add", "x", "--as", "nobody"}, {"work", "add", "x", "--as", "ada", "--agent", "Helper"}, {"work", "add", "x", "--as", "ada", "--files", "a*b"}, {"work"}} {
		if out, err := r.cli(bad...); err == nil {
			t.Errorf("%v: %s", bad, out)
		}
	}
	if s := words(ada.get("/agents")); !strings.Contains(s, "$75.00 of $75.00") {
		t.Fatal(s)
	}
}
