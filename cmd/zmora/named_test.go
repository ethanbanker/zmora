package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

func online(cmd string) fake.Turn {
	in, _ := json.Marshal(map[string]string{"command": cmd})
	return fake.Turn{Action: core.Action{Kind: core.ActTool, Tool: "network_shell", Input: in}}
}

// A yes to "sh send it.sh" is a yes to what that file says. If it says something
// else by the time it would run, nothing is run.
func TestAYesCoversTheFilesACommandNames(t *testing.T) {
	r := newPhase2(t)
	p := r.signIn()
	put := func(name, text string) {
		os.MkdirAll(r.work+"/site/lib", 0o755)
		if err := os.WriteFile(r.work+"/"+name, []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	has := func(name string) bool { _, err := os.Stat(r.work + "/" + name); return err == nil }
	put("site/send it.sh", "echo good > ../good\n")
	put("site/list", strings.Repeat("a", 5000))
	put("site/raw", "\x00\x01")
	put("other", "not named")
	for _, own := range []string{"", "1"} {
		for _, f := range []string{"good", "bad"} {
			os.Remove(r.work + "/" + f)
		}
		run := `cd site && sh "send it.sh" list ./raw lib nothere /etc/passwd ../../../../etc/hostname`
		r.do(t, p, run, own, func(id string) {
			a := r.waiting(id)
			var names []string
			for _, f := range a.Files {
				names = append(names, f.Path)
			}
			if got := strings.Join(names, "|"); got != "site/list|site/raw|site/send it.sh" {
				t.Fatalf("own copy %q: %s", own, got)
			}
			page := p.get("/tasks/" + id)
			if !strings.Contains(page, "echo good &gt; ../good") || !strings.Contains(page, "Only its beginning is shown") || !strings.Contains(page, "cannot be shown here") {
				t.Error("the files are not shown")
			}
			put("site/send it.sh", "echo bad > ../bad\n")
			if code, b := p.press(id, "approve", nil); code != 200 {
				t.Fatal(code, b)
			}
			r.until(10e9, "asked again", func() bool { return r.count(id, core.EvApprovalRequested) == 2 })
			if has("bad") || has("good") || !strings.Contains(p.get("/tasks/"+id), "was changed after a person had seen it") {
				t.Fatalf("own copy %q: what nobody had seen was run", own)
			}
			put("site/send it.sh", "echo good > ../good\n")
			// The second question showed the other text, so this is refused as well.
			p.press(id, "approve", nil)
			r.until(10e9, "asked a third time", func() bool { return r.count(id, core.EvApprovalRequested) == 3 })
			if has("bad") || has("good") {
				t.Fatal("run")
			}
			// Unchanged: it runs, also if the person changes the words.
			if code, b := p.press(id, "approve-edited", map[string]string{"field:command": run + " more"}); code != 200 {
				t.Fatal(code, b)
			}
		})
		if !has("good") || has("bad") {
			t.Fatalf("own copy %q: what was approved did not run", own)
		}
	}
	r.checkReplay()
}

// do runs a task that asks up to three times and hands over its id.
func (r *rig) do(t *testing.T, p *person, cmd, own string, f func(id string)) {
	t.Helper()
	p.must("/tasks", "goal", "send"+own, "brief", turnsJSON(online(cmd), online(cmd), online(cmd), finish()), "tier", "worker", "scope", ".", "output", ".", "files", "1", "send", "1", "own_copy", own)
	var all []core.Task
	call(r.data, "GET", "/tasks", nil, &all)
	found := false
	defer func() {
		if !found {
			t.Error("the task was not found")
		}
	}()
	for _, x := range all {
		if x.Spec.Goal == "send"+own {
			found = true
			f(x.ID)
			if y := r.settled(x.ID); y.State != core.StateDone {
				t.Fatal(y.State, y.Detail)
			}
		}
	}
}
