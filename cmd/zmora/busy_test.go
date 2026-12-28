package main

import (
	"os"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// A brief that may change the whole folder still cannot change what another task is
// writing at that moment, nor move it out of the way. Once that one is done, it can.
func TestWhatOthersWriteIsReadOnly(t *testing.T) {
	r := up(t)
	read := func(name string) string { b, _ := os.ReadFile(r.work + "/" + name); return string(b) }
	first := brief(fake.Script{Turns: []fake.Turn{{Action: shell("mkdir -p site/lib; echo mine > site/lib/a; echo mine > page; sleep 0.1")},
		{Action: shell("until [ -e go ]; do sleep 0.05; done; echo more >> site/lib/a; mv page p2; mv p2 page")}, finish("site/lib/a")}})
	first.Scope, first.Output = []string{"."}, "site/lib"
	a := r.must(first)
	r.until(10e9, "started", func() bool { return read("page") != "" })

	try := `echo x > site/lib/a; rm -f site/lib/a; mv site gone; mv site/lib gone; rm -rf site; echo x > site/other; echo x > page; echo tried > out`
	second := brief(fake.Script{Turns: []fake.Turn{{Action: shell(try)}, finish("out")}})
	second.Scope, second.Output = []string{"."}, "out"
	b := r.settled(r.must(second))
	if b.State != core.StateDone || read("out") != "tried\n" {
		t.Fatal(b.State, b.Detail)
	}
	if got := read("site/lib/a"); got != "mine\n" {
		t.Fatalf("changed under the task that writes it: %q", got)
	}
	if out := b.Steps[0].Call.Result.Output; !strings.Contains(out, "Read-only file system") {
		t.Errorf("not told why: %s", out)
	}
	if read("page") != "x\n" { // not that task's output, so its scope alone does not hold it
		t.Error(read("page"))
	}

	// The writer itself is not in its own way, and its helpers would not be.
	os.WriteFile(r.work+"/go", nil, 0o644)
	if x := r.settled(a); x.State != core.StateDone || read("site/lib/a") != "mine\nmore\n" {
		t.Fatal(x.State, x.Detail, read("site/lib/a"))
	}
	third := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo later > site/lib/a; echo done > out")}, finish("out")}})
	third.Scope, third.Output = []string{"."}, "out"
	if x := r.settled(r.must(third)); x.State != core.StateDone || read("site/lib/a") != "later\n" {
		t.Fatal(x.State, x.Detail, read("site/lib/a"))
	}
	r.checkReplay()
}
