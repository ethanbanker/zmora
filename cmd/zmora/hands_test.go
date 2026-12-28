package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/fake"
)

// Hands on other machines. In a test they are on this one, made to behave as if
// they were not: they serve TLS, and the daemon joins them.

// far is a hand that serves TLS, as on another machine.
type far struct {
	dir, work, addr string
	p               *proc
}

func (r *rig) farHand(name string, args ...string) *far {
	r.t.Helper()
	d, err := os.MkdirTemp(r.dir(), "far")
	if err != nil {
		r.t.Fatal(err)
	}
	f := &far{dir: d + "/hand", work: d + "/work", addr: freePort(r.t)}
	f.start(r, name, args...)
	return f
}

func freePort(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func (f *far) start(r *rig, name string, args ...string) {
	r.t.Helper()
	os.Remove(f.dir + "/join-line")
	f.p = r.spawn(nil, append([]string{"hand", "--dir", f.dir, "--work", f.work, "--addr", f.addr, "--tls", "--name", name}, args...)...)
	r.t.Cleanup(func() { kill9(f.p) })
	r.until(10*time.Second, "far hand up", func() bool { _, err := os.Stat(f.dir + "/join-line"); return err == nil })
}

// line is what a person copies from the other machine.
func (f *far) line() string {
	b, _ := os.ReadFile(f.dir + "/join-line")
	return strings.TrimSpace(string(b))
}

// joined joins a far hand as ada and returns its id.
func (r *rig) joined(f *far) string {
	r.t.Helper()
	out, err := r.cliIn(f.line()+"\n", "hands", "join", "--as", "ada")
	id, _, _ := strings.Cut(strings.TrimPrefix(out, "joined "), " ")
	if err != nil || !strings.HasPrefix(id, "h_") {
		r.t.Fatalf("%v: %s", err, out)
	}
	return id
}

func (r *rig) handList(as string) (vs []daemon.HandView) {
	r.t.Helper()
	if err := call(r.data, "GET", "/hands?as="+as, nil, &vs); err != nil {
		r.t.Fatal(err)
	}
	return vs
}

func (r *rig) handOf(as, name string) daemon.HandView {
	for _, v := range r.handList(as) {
		if v.Name == name {
			return v
		}
	}
	return daemon.HandView{}
}

// ranOn is what the script of a task left in a work folder.
func ranOn(work string) string { b, _ := os.ReadFile(work + "/ran"); return string(b) }

func TestJoiningAHand(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	line := f.line()
	_, code, _ := strings.Cut(line, "code=")

	// With another fingerprint nothing is sent, so the code still works after.
	i := strings.Index(line, "fp=") + 3
	other := line[:i] + map[bool]string{true: "1", false: "0"}[line[i] == '0'] + line[i+1:]
	if out, err := r.cliIn(other+"\n", "hands", "join", "--as", "ada"); err == nil || !strings.Contains(out, "another certificate") {
		t.Fatalf("%v %s", err, out)
	}
	if out, err := r.cliIn(line+"\n", "hands", "join", "--as", "ben"); err == nil || !strings.Contains(out, "only an owner") {
		t.Fatalf("%v %s", err, out)
	}
	id := r.joined(f)
	if out, err := r.cliIn(line+"\n", "hands", "join", "--as", "ada"); err == nil {
		t.Fatalf("joined twice: %s", out)
	}
	if v := r.handOf("ada", "garage"); v.ID != id || v.State != "works" || v.First {
		t.Fatalf("%+v", v)
	}
	if vs := r.handList("ben"); len(vs) != 1 || !vs[0].First {
		t.Fatalf("ben sees hands he may not use: %+v", vs)
	}

	// The code and the token are nowhere but where they must be.
	b, _ := os.ReadFile(r.data + "/hands.json")
	var recs []daemon.HandRecord
	json.Unmarshal(b, &recs)
	if fi, _ := os.Stat(r.data + "/hands.json"); fi.Mode().Perm() != 0o600 || len(recs) != 1 || len(recs[0].Token) < 64 {
		t.Fatalf("%v %s", fi.Mode(), b)
	}
	token := recs[0].Token
	var evs []core.Event
	call(r.data, "GET", "/events", nil, &evs)
	log, _ := os.ReadFile(r.dir() + "/log")
	theirs, _ := os.ReadFile(f.dir + "/joined.json")
	for what, text := range map[string]string{"events": fmt.Sprint(evs), "log": string(log), "settings": string(b), "the hand's file": string(theirs)} {
		if strings.Contains(text, code) || (what != "settings" && strings.Contains(text, token)) {
			t.Errorf("a secret is in %s", what)
		}
	}

	r.cliOK("hands", "rename", id, "shed", "--as", "ada")
	r.cliOK("hands", "off", "shed", "--as", "ada")
	if v := r.handOf("ada", "shed"); v.State != "off" {
		t.Fatalf("%+v", v)
	}
	r.cliOK("hands", "on", "shed", "--as", "ada")

	// One that runs a command stays.
	sp := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo begun >> ran; sleep 3")}, finish("ran")}})
	sp.Output, sp.Hand = "ran", "shed"
	task := r.as("ada", sp)
	r.until(10*time.Second, "running there", func() bool { return strings.Contains(ranOn(f.work), "begun") })
	if out, err := r.cli("hands", "remove", "shed", "--as", "ada"); err == nil || !strings.Contains(out, "runs 1 command") {
		t.Fatalf("%v %s", err, out)
	}
	if x := r.settled(task); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	r.cliOK("hands", "remove", "shed", "--as", "ada")
	if theirs, _ := os.ReadFile(f.dir + "/joined.json"); strings.Contains(string(theirs), "hash") {
		t.Fatalf("the hand still takes the token: %s", theirs)
	}
	if v := r.handOf("ada", "shed"); v.ID != "" {
		t.Fatal("it is still there")
	}
	r.checkReplay()
}

func TestATaskRunsOnOneHand(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	id := r.joined(f)
	first := r.handList("ada")[0].Name

	sp := brief(script(1, "0"))
	sp.Output, sp.Hand = "ran", "garage"
	x := r.settled(r.as("ada", sp))
	if x.State != core.StateDone || x.Spec.Hand != id || !strings.Contains(ranOn(f.work), "step1") || ranOn(r.work) != "" {
		t.Fatalf("%s %s %q; there: %q, here: %q", x.State, x.Detail, x.Spec.Hand, ranOn(f.work), ranOn(r.work))
	}

	// A helper runs where its parent does, unless its brief names another.
	kid := func(word, hand string) core.Spec {
		k := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo " + word + " >> ran")}, finish("ran")}})
		k.Output, k.Hand = "ran", hand
		return k
	}
	p := parent(delegateTo(kid("inherited", ""), kid("named", first)), finish())
	p.Output, p.Hand = "ran", "garage"
	if x := r.settled(r.as("ada", p)); x.State != core.StateDone {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	if there, here := ranOn(f.work), ranOn(r.work); !strings.Contains(there, "inherited") || strings.Contains(there, "named") || !strings.Contains(here, "named") {
		t.Fatalf("there: %q, here: %q", there, here)
	}

	// Somebody who is not an owner, only once allowed, and checked at every call.
	b, _ := json.Marshal(sp)
	if err := call(r.data, "POST", "/tasks", daemon.CreateRequest{Profile: "ben", Spec: b}, nil); err == nil || !strings.Contains(err.Error(), "may not use the machine garage") {
		t.Fatalf("%v", err)
	}
	r.cliOK("hands", "allow", "garage", "ben", "--as", "ada")
	two := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo ben1 >> ran")}, {SleepMS: 1500, Action: shell("echo ben2 >> ran")}, finish("ran")}})
	two.Output, two.Hand = "ran", "garage"
	ben := r.as("ben", two)
	his := f.work + "/people/ben"
	r.until(10*time.Second, "ben's first command", func() bool { return strings.Contains(ranOn(his), "ben1") })
	r.cliOK("hands", "deny", "garage", "ben", "--as", "ada")
	if x := r.settled(ben); x.State != core.StateBlocked || !strings.Contains(x.Detail, "may not use the machine garage") || strings.Contains(ranOn(his), "ben2") {
		t.Fatalf("%s %s: %q", x.State, x.Detail, ranOn(his))
	}

	// Turned off, or away: the task stops and says which machine; nothing goes elsewhere.
	os.Remove(r.work + "/ran")
	slow := brief(fake.Script{Turns: []fake.Turn{{Action: shell("echo one >> ran")}, {SleepMS: 1500, Action: shell("echo two >> ran")}, finish("ran")}})
	slow.Output, slow.Hand = "ran", "garage"
	running := r.as("ada", slow)
	r.until(10*time.Second, "the first command", func() bool { return strings.Contains(ranOn(f.work), "one") })
	r.cliOK("hands", "off", "garage", "--as", "ada")
	if x := r.settled(running); x.State != core.StateBlocked || !strings.Contains(x.Detail, "garage") || !strings.Contains(x.Detail, "turned off") || strings.Contains(ranOn(f.work), "two") {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	b, _ = json.Marshal(sp)
	if err := call(r.data, "POST", "/tasks", daemon.CreateRequest{Profile: "ada", Spec: b}, nil); err == nil || !strings.Contains(err.Error(), "garage is turned off") {
		t.Fatalf("%v", err)
	}
	r.cliOK("hands", "on", "garage", "--as", "ada")
	kill9(f.p)
	if x := r.settled(r.as("ada", sp)); x.State != core.StateBlocked || x.Reason != core.ReasonHand || !strings.Contains(x.Detail, "garage") {
		t.Fatalf("%s %s %s", x.State, x.Reason, x.Detail)
	}
	if ranOn(r.work) != "" {
		t.Fatal("work went to another hand")
	}
	r.checkReplay()
}

// A command on another machine is watched there, and ends once its person may no
// longer use that machine.
func TestARunningCommandOnAFarHand(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	r.joined(f)
	r.cliOK("hands", "allow", "garage", "ben", "--as", "ada")
	sp := running("echo far away; echo begun >> ran; sleep 20; echo ended >> ran")
	sp.Output, sp.Hand = "ran", "garage"
	id := r.as("ben", sp)
	var l daemon.APILive
	r.until(10*time.Second, "its output here", func() bool {
		return call(r.data, "GET", "/tasks/"+id+"/live", nil, &l) == nil && l.State == daemon.LiveRunning && strings.Contains(l.Text, "far away")
	})
	began := time.Now()
	r.cliOK("hands", "deny", "garage", "ben", "--as", "ada")
	x := r.settled(id)
	if his := ranOn(f.work + "/people/ben"); time.Since(began) > 10*time.Second || x.State != core.StateBlocked || !strings.Contains(his, "begun") || strings.Contains(his, "ended") {
		t.Fatalf("after %s: %s %s, %q", time.Since(began), x.State, x.Detail, his)
	}
	r.checkReplay()
}

func TestAHandOnTheNetworkServesTLSOnly(t *testing.T) {
	r := newRig(t)
	for addr, says := range map[string]string{"0.0.0.0:7": "every address", "[::]:7": "every address", "8.8.8.8:7": "on the internet", "myhost:7": "IP address"} {
		out, err := exec.Command(bin, "hand", "--dir", r.dir()+"/x", "--work", r.dir()+"/y", "--addr", addr).CombinedOutput()
		if err == nil || !strings.Contains(string(out), says) {
			t.Errorf("%s: %v %s", addr, err, out)
		}
	}
	f := r.farHand("far")
	for _, file := range []string{"tls-key.pem", "tls-cert.pem", "join-line"} {
		if fi, err := os.Stat(f.dir + "/" + file); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v", file, err)
		}
	}
	line := f.line()
	if !strings.HasPrefix(line, "hand https://"+f.addr+" fp=") || !strings.Contains(line, " code=") {
		t.Fatalf("the line to copy: %q", line)
	}
	req, _ := http.NewRequest("GET", "http://"+f.addr+"/hello", nil)
	b, _ := os.ReadFile(f.dir + "/token")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(b)))
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		resp.Body.Close()
		if resp.StatusCode == 200 || resp.Header.Get("X-Hand-Ledger") != "" {
			t.Fatalf("it answered in plain http: %s", resp.Status)
		}
	}
	_, code, _ := strings.Cut(line, "code=")
	if log, _ := os.ReadFile(r.dir() + "/log"); strings.Contains(string(log), code) {
		t.Fatal("the join code is in the log")
	}
}
