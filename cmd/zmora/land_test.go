package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/daemon"
)

// What an agent hands in goes live without anybody carrying it: what is wrong goes back
// to the agent in so many words, what is right is built in, tested, put on dev and live
// and the person is told, and what breaks there is put back and the person is asked.
func TestHandedInWorkGoesLiveByItself(t *testing.T) {
	r := newPhase2(t)
	ada := r.signIn()
	duet := ada.agent("Duet", "files", "1")
	d := r.dir()
	sh := func(at, script string) string {
		t.Helper()
		c := exec.Command("sh", "-c", script)
		c.Dir = at
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", script, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	add := func(title string) string {
		t.Helper()
		return strings.TrimSpace(r.cliOK("work", "add", title, "--agent", "Duet", "--lands", "--files", "night"))
	}
	night, broken := add("A night behind the home page"), add("Another night")

	repo := d + "/repo"
	os.MkdirAll(repo+"/ui", 0o755)
	os.MkdirAll(repo+"/land", 0o755)
	os.WriteFile(repo+"/ui/night.css", []byte("old\n"), 0o644)
	recipe := func(file, work, to, smoke string) {
		b, _ := json.Marshal(m{"work": work, "from": "night", "files": m{"night.css": to}, "kind": "look",
			"check": []m{{"say": "the night check", "theirs": true, "run": []string{"sh", "-c", "if grep -n BAD {in}/night.css; then echo 'night.css: BAD is not allowed, in the line above'; exit 1; fi"}}},
			"tests": []m{{"say": "the look test", "theirs": true, "run": []string{"sh", "-c", "grep -q good " + to + " && echo picture > {shots}/home.png"}}},
			"smoke": []m{{"say": "the page has it", "run": []string{"sh", "-c", smoke}}}})
		os.WriteFile(repo+"/land/"+file, b, 0o644)
	}
	recipe("night.json", night, "ui/night.css", "test -n {url}")
	recipe("broken.json", broken, "ui/other.css", "echo the page does not have it; false")
	// One that wants to change a program by itself is not used, and holds up no other.
	b, _ := json.Marshal(m{"work": "w_other", "files": m{"x.go": "cmd/x.go"}, "kind": "look"})
	os.WriteFile(repo+"/land/greedy.json", b, 0o644)
	sh(repo, "git init -q && git add -A && git -c user.name=t -c user.email=t@t commit -qm start")
	os.WriteFile(d+"/live-runs", []byte("commit "+sh(repo, "git rev-parse HEAD")+"\n"), 0o644)

	state := d + "/landing"
	os.MkdirAll(state, 0o700)
	put := func(name string) []string {
		return []string{"sh", "-c", "echo commit $(git rev-parse HEAD) > " + d + "/" + name + "-runs; echo 'back: echo undone > " + d + "/" + name + "-undone'"}
	}
	conf, _ := json.Marshal(landConfig{Repo: repo, Board: r.data, Work: r.work, Base: "live", LookPaths: []string{"ui/"}, Pictures: d + "/pictures",
		Full: []string{"sh", "-c", `echo "$(git rev-parse HEAD): all passed" > {result}`},
		Targets: []landTarget{
			{Name: "dev", URL: "http://dev.here", Version: []string{"cat", d + "/dev-runs"}, Put: put("dev")},
			{Name: "live", URL: "https://live.here", Version: []string{"cat", d + "/live-runs"}, Put: put("live")}}})
	os.WriteFile(state+"/land.json", conf, 0o600)
	land := func() string {
		t.Helper()
		out, err := exec.Command(bin, "land", "--config", state+"/land.json", "--once").CombinedOutput()
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return string(out)
	}
	board := func() map[string]daemon.WorkLine {
		var ls []daemon.WorkLine
		json.Unmarshal([]byte(r.cliOK("work", "list", "--json")), &ls)
		at := map[string]daemon.WorkLine{}
		for _, l := range ls {
			at[l.ID] = l
		}
		return at
	}
	told := func(want string) string {
		t.Helper()
		for range 100 {
			if b, _ := os.ReadFile(d + "/notes"); strings.Contains(string(b), want) {
				return string(b)
			}
			time.Sleep(100 * time.Millisecond)
		}
		b, _ := os.ReadFile(d + "/notes")
		t.Fatalf("not told %q:\n%s", want, b)
		return ""
	}
	handIn := func(id, css string) {
		t.Helper()
		if board()[id].State == "open" {
			duet.work(200, "/take", m{"work_id": id})
		}
		r.put("work/"+board()[id].Folder+"/night/night.css", css)
		if x := duet.work(200, "/"+id, m{"state": "done", "note": "Saved night/night.css"}); x.Status != "to_look_at" {
			t.Fatalf("%+v", x)
		}
	}

	// Wrong: it goes back to the agent, with what the check said.
	handIn(night, "fine\nBAD\n")
	if out := land(); !strings.Contains(out, "greedy.json is not used") || !strings.Contains(out, "not a place a look may change") {
		t.Fatalf("a recipe that changes a program went unnoticed: %s", out)
	}
	var x daemon.WorkItem
	duet.must(200, "GET", "/api/v1/work/"+night, nil, &x)
	said := strings.Join(x.Said, "\n")
	if x.Status != "taken" || !x.Yours || !strings.Contains(said, "BAD is not allowed") || !strings.Contains(said, "night/night.css") {
		t.Fatalf("not sent back to the agent: %+v", x)
	}
	if _, err := os.Stat(d + "/dev-runs"); err == nil {
		t.Fatal("what failed its check was put on dev")
	}
	// The same hand-in is not looked at twice.
	land()

	// Right: built in, tested, on dev, then live, and the person is told once, with the way back.
	handIn(night, "good\n")
	land()
	if s := board()[night].State; s != "done" {
		t.Fatalf("it is %s", s)
	}
	notes := told("Live now: A night behind the home page")
	commit := sh(repo, "git rev-parse land/"+night+"-2")
	for _, f := range []string{"dev-runs", "live-runs"} {
		if b, _ := os.ReadFile(d + "/" + f); !strings.Contains(string(b), commit) {
			t.Fatalf("%s: %s, not %s", f, b, commit)
		}
	}
	for _, want := range []string{"https://live.here", commit[:7], "To undo it: echo undone", d + "/pictures/" + night + "-2"} {
		if !strings.Contains(notes, want) {
			t.Fatalf("told %q without %q", notes, want)
		}
	}
	if strings.Contains(notes, "please look") {
		t.Fatalf("told to look before it was live: %s", notes)
	}
	if got := sh(repo, "git show "+commit+":ui/night.css"); got != "good" {
		t.Fatalf("committed %q", got)
	}
	if got := sh(repo, "git diff --name-only "+commit+"^ "+commit); got != "ui/night.css" {
		t.Fatalf("it changed %s", got)
	}
	if _, err := os.Stat(d + "/pictures/" + night + "-2/home.png"); err != nil {
		t.Fatal("no pictures:", err)
	}

	// Broken where it runs: put back, and the person is asked, with what failed.
	handIn(broken, "good too\n")
	land()
	notes = told("Needs you, it did not go live: Another night")
	if !strings.Contains(notes, "the page does not have it") || !strings.Contains(notes, "put back as it was") {
		t.Fatalf("%s", notes)
	}
	if _, err := os.Stat(d + "/dev-undone"); err != nil {
		t.Fatal("dev was not put back:", err)
	}
	if b, _ := os.ReadFile(d + "/live-runs"); !strings.Contains(string(b), commit) {
		t.Fatalf("live changed although dev failed: %s", b)
	}
	if s := board()[broken].State; s != "look" {
		t.Fatalf("it is %s", s)
	}
	land() // and it does not try again by itself
	if b, _ := os.ReadFile(d + "/notes"); strings.Count(string(b), "Needs you") != 1 {
		t.Fatalf("asked more than once:\n%s", b)
	}
	if es, _ := filepath.Glob(state + "/runs/" + broken + "-*"); len(es) != 1 {
		t.Fatalf("%d rounds", len(es))
	}
}
