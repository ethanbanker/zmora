package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/hand"
)

// The tools of an MCP server, which is this test binary, reach a task through
// the hand, need a yes, and a daemon killed during a call runs nothing twice.
func TestAnMCPServersTools(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	self, _ := os.Executable()
	log := r.dir() + "/mcp-log"
	file, _ := json.Marshal(map[string]any{"mcp": []hand.MCPServer{{Name: "fake", Command: self,
		Env: map[string]string{fake.MCPEnv: "plain", fake.MCPLog: log}, Classes: map[string]string{"echo": core.ClassRead}}}})
	os.WriteFile(r.dir()+"/tools.json", file, 0o600)
	r.handArgs = []string{"--tools", r.dir() + "/tools.json"}
	r.daemonArgs = []string{"--web", webAddr}
	r.startHand()
	r.startDaemon()
	r.waitUp()
	p := r.signIn()
	page := words(p.get("/rules"))
	for _, want := range []string{"fake_echo", "MCP server fake", "What the server says it does, not checked", "Not offered:", "no_schema"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q is not on the Rules page", want)
		}
	}

	sp := brief(fake.Script{Turns: []fake.Turn{use("fake_echo", map[string]string{"text": "hi"}), use("fake_peek", map[string]string{}),
		use("fake_slow", map[string]float64{"seconds": 3}), finish()}})
	sp.Capabilities = []string{core.ClassRead, core.ClassWork, core.ClassExternalWrite}
	id := r.must(sp)
	// The one it says only looks asks first all the same.
	if a := r.waiting(id); a.Tool != "fake_peek" {
		t.Fatalf("asked about %s first", a.Tool)
	}
	if x := r.task(id); len(x.Steps) == 0 || x.Steps[0].Call == nil || x.Steps[0].Call.Result == nil || !strings.Contains(x.Steps[0].Call.Result.Output, "echo: hi") {
		t.Fatalf("the read one did not run by itself: %+v", x.Steps)
	}
	if code, b := p.press(id, "approve", nil); code != 200 {
		t.Fatal(code, words(b))
	}
	if a := r.waiting(id); a.Tool != "fake_slow" {
		t.Fatalf("asked about %s", a.Tool)
	}
	p.press(id, "approve", nil)
	r.until(10*time.Second, "the slow call under way", func() bool { b, _ := os.ReadFile(log); return strings.Contains(string(b), "call slow") })
	kill9(r.daemon)
	r.startDaemon()
	r.waitUp()
	if x := r.settled(id); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	b, _ := os.ReadFile(log)
	if strings.Count(string(b), "call slow\n") != 1 || strings.Count(string(b), "slow done\n") != 1 || strings.Count(string(b), "start\n") != 1 {
		t.Fatalf("the server saw:\n%s", b)
	}
}

// Tools of one's own, and what people bring from elsewhere.

const mailTool = `[{"name": "send_mail", "class": "external-write", "description": "Send one plain-text mail.",
  "input": {"type": "object", "properties": {"to": {"type": "string"}}, "required": ["to"]}, "command": ["/bin/cat"]}]`

// up with its hand stopped by hand, as a crashed daemon leaves it.
func (r *rig) upWith(args ...string) *proc {
	r.t.Helper()
	p := r.spawn(nil, append([]string{"up", "--data", r.data, "--work", r.work, "--web", "127.0.0.1:0", "--hand", r.ad}, args...)...)
	r.waitUp()
	return p
}

func (r *rig) handPID() int {
	b, _ := os.ReadFile(r.hdir + "/token")
	h, err := hand.NewClient("http://"+r.ad, strings.TrimSpace(string(b))).Hello(context.Background())
	if err != nil {
		return 0
	}
	return h.PID
}

func TestUpGivesTheHandItsTools(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	r.hand, r.hdir = nil, r.data+"/hand"
	os.WriteFile(r.dir()+"/tools.json", []byte(mailTool), 0o600)
	// Relative to where it is started, as a person types it.
	c := exec.Command(bin, "up", "--data", r.data, "--work", r.work, "--web", "127.0.0.1:0", "--hand", r.ad, "--tools", "tools.json")
	c.Dir, c.Stdout, c.Stderr = r.dir(), r.log, r.log
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	p := &proc{cmd: c, died: make(chan struct{})}
	go func() { p.err = c.Wait(); close(p.died) }()
	r.daemon = p
	r.waitUp()
	pid := r.handPID()
	t.Cleanup(func() { syscall.Kill(pid, syscall.SIGKILL) })

	page := words(r.signIn().get("/rules"))
	for _, want := range []string{"send_mail", "Sends something out or changes something elsewhere. Asks you every time", "tools file", "Send one plain-text mail.",
		"shell", "Changes files in the task", "Built in"} {
		if !strings.Contains(page, want) {
			t.Errorf("%q is not on the Rules page: %s", want, page)
		}
	}

	// A hand left over with these tools is not taken for one without them.
	kill9(p)
	out, err := exec.Command(bin, "up", "--data", r.data, "--work", r.work, "--web", "127.0.0.1:0", "--hand", r.ad).CombinedOutput()
	if err == nil || !strings.Contains(string(out), "other tools") {
		t.Fatalf("%v %s", err, out)
	}
	if r.handPID() != pid {
		t.Fatal("the hand did not stay")
	}
	// With the same file it is used again.
	r.daemon = r.upWith("--tools", r.dir()+"/tools.json")
	if r.handPID() != pid {
		t.Fatal("a second hand was started")
	}
}

func TestUpRefusesABadToolsFile(t *testing.T) {
	d := t.TempDir()
	for name, text := range map[string]string{
		"typo":     strings.Replace(mailTool, `"class"`, `"clas"`, 1),
		"relative": strings.Replace(mailTool, "/bin/cat", "cat", 1),
		"no json":  "[{",
	} {
		os.WriteFile(d+"/tools.json", []byte(text), 0o600)
		out, err := exec.Command(bin, "up", "--data", d+"/data", "--work", d+"/work", "--hand", "127.0.0.1:1", "--tools", d+"/tools.json").CombinedOutput()
		if err == nil || !strings.Contains(string(out), "tools.json") && !strings.Contains(string(out), "absolute") {
			t.Errorf("%s: %v %s", name, err, out)
		}
		if _, err := os.Stat(d + "/data/hand/token"); err == nil {
			t.Errorf("%s: it started anyway", name)
		}
	}
}

// The service file names the tools file in full, wherever install was run.
func TestServiceKeepsTheToolsFile(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(d+"/tools.json", []byte(mailTool), 0o600)
	t.Chdir(d)
	for _, args := range [][]string{{"--tools", "tools.json"}, {"--tools=tools.json"}} {
		got, err := absTools(append([]string{"--work", "w"}, args...))
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(d, "tools.json"); !strings.Contains(strings.Join(got, " "), want) {
			t.Fatalf("%v", got)
		}
	}
	os.WriteFile(d+"/bad.json", []byte("{"), 0o600)
	if _, err := absTools([]string{"--tools", "bad.json"}); err == nil {
		t.Fatal("a broken file went into the service")
	}
}
