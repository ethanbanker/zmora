package hand

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

func TestMain(m *testing.M) {
	fake.MCPMain()
	Init()
	os.Exit(m.Run())
}

type bench struct {
	t           *testing.T
	state, work string
	c           *Client
	n           atomic.Int64
	since       int64
}

// sandboxOrSkip: a machine whose AppArmor forbids user namespaces
// cannot run the sandbox at all, so every hand test there failed
// with the same environment error, drowning real failures. Skip
// those, with the reason; any other start error still fails.
func sandboxOrSkip(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		return
	}
	if strings.Contains(err.Error(), "the sandbox does not work on this machine") {
		t.Skipf("sandbox unavailable here: %v", err)
	}
	t.Fatal(err)
}

func newBench(t *testing.T, edit func(*Options)) *bench {
	t.Helper()
	d := t.TempDir()
	o := Options{Name: "h", State: d + "/state", Work: d + "/work", Token: "tok"}
	if edit != nil {
		edit(&o)
	}
	s, err := NewServer(o)
	sandboxOrSkip(t, err)
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &bench{t: t, state: s.state, work: s.work, c: NewClient(srv.URL, "tok")}
}

func (b *bench) put(name, text string) {
	b.t.Helper()
	p := filepath.Join(b.work, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) read(name string) string {
	s, err := os.ReadFile(filepath.Join(b.work, name))
	if err != nil {
		return "MISSING"
	}
	return string(s)
}

func (b *bench) send(req Request) Status {
	b.t.Helper()
	id := fmt.Sprintf("%032x", b.n.Add(1))
	st, err := b.c.Start(context.Background(), id, req)
	for end := time.Now().Add(20 * time.Second); err == nil && st.State == Running; st, err = b.c.Get(context.Background(), id) {
		if time.Now().After(end) {
			b.t.Fatal("still running")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err != nil {
		b.t.Fatal(err)
	}
	return st
}

func (b *bench) shell(cmd string, write ...string) Status {
	b.t.Helper()
	in, _ := json.Marshal(ShellInput{Command: cmd})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Task, r.Write = "t_1", write
	return b.send(r)
}

func TestScopeIsHeldByTheKernel(t *testing.T) {
	b := newBench(t, nil)
	b.put("a/keep", "keep")
	b.put("b/old", "old")
	b.put("b/sub/x", "x")
	b.put("top", "top")
	secret := filepath.Join(filepath.Dir(b.work), "secret")
	os.WriteFile(secret, []byte("s3cret"), 0o644)

	st := b.shell(`echo new > a/new; echo changed > a/keep; mkdir -p a/d/e; echo deep > a/d/e/f
rm -rf b; echo hacked > top; echo stray > stray; echo t > /tmp/t; cat `+secret+`; ls /home; exit 0`, "a")
	if st.State != Done {
		t.Fatalf("%+v", st)
	}
	if b.read("a/new") != "new\n" || b.read("a/keep") != "changed\n" || b.read("a/d/e/f") != "deep\n" {
		t.Fatal("writes in scope are missing")
	}
	if b.read("b/old") != "old" || b.read("b/sub/x") != "x" || b.read("top") != "top" || b.read("stray") != "MISSING" {
		t.Fatal("something outside scope changed")
	}
	got := strings.Join(st.Refused, "\n")
	for _, want := range []string{"delete b", "write top", "write stray"} {
		if !strings.Contains(got, want) {
			t.Errorf("not reported: %s in %q", want, got)
		}
	}
	if strings.Contains(st.Output, "s3cret") {
		t.Fatal("read a file outside the workspace")
	}
	if st := b.shell("cat /tmp/t", "a"); st.Output != "t\n" {
		t.Fatalf("/tmp does not last for the task: %+v", st)
	}
}

func TestScopeOfASingleFileAndANewPath(t *testing.T) {
	b := newBench(t, nil)
	b.put("one", "1")
	b.put("two", "2")
	b.put("dir/three", "3")
	st := b.shell(`echo 11 > one; echo 22 > two; mkdir -p out/deep; echo r > out/deep/r; echo n > out/no; rm dir/three; ln -s /etc/passwd lnk`, "one", "out/deep", "dir/three", "lnk")
	if b.read("one") != "11\n" || b.read("two") != "2" || b.read("out/deep/r") != "r\n" || b.read("out/no") != "MISSING" || b.read("dir/three") != "MISSING" {
		t.Fatalf("%+v", st)
	}
	if to, _ := os.Readlink(b.work + "/lnk"); to != "/etc/passwd" {
		t.Fatal("link not carried over", to)
	}
	if len(st.Refused) != 2 {
		t.Fatalf("%q", st.Refused)
	}
	// Opening without changing is not a refused write.
	if st := b.shell("touch two; chmod 644 two; : >> two", "one"); len(st.Refused) != 0 || st.ExitCode != 0 {
		t.Fatalf("%+v", st)
	}
}

func TestALinkCannotWidenTheScope(t *testing.T) {
	b := newBench(t, nil)
	outside := t.TempDir()
	b.put("a/x", "x")
	b.put("b/y", "y")
	os.Symlink(outside, b.work+"/a/out")
	os.Symlink("../b", b.work+"/a/b")
	os.Symlink("b", b.work+"/c")
	st := b.shell("echo 1 > a/out/f; echo 1 > a/b/y; echo 1 > a/b/z; exit 0", "a")
	if b.read("b/y") != "y" || b.read("b/z") != "MISSING" {
		t.Fatalf("wrote through a link: %+v", st)
	}
	if e, _ := os.ReadDir(outside); len(e) != 0 {
		t.Fatal("left the workspace")
	}
	// A scope that is itself a link is refused rather than followed.
	if st := b.shell("echo 1 > c/y", "c"); b.read("b/y") != "y" {
		t.Fatalf("scope followed a link: %+v", st)
	}
}

func TestNoNetworkUnlessApproved(t *testing.T) {
	b := newBench(t, func(o *Options) {
		c := filepath.Dir(o.State) + "/cred"
		o.Credentials = []string{c}
		os.WriteFile(c, []byte("K"), 0o600)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hits := make(chan string, 9)
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits <- r.URL.Path; fmt.Fprint(w, "yes") }))
	defer ln.Close()

	for _, cmd := range []string{
		"curl -sm3 http://" + ln.Addr().String() + "/shell", // the machine's own loopback is not this one
		"curl -sm3 http://10.0.0.1/", "curl -sm3 https://example.com/", "git ls-remote https://github.com/golang/go",
	} {
		if st := b.shell(cmd, "."); st.ExitCode == 0 {
			t.Errorf("%s: %+v", cmd, st)
		} else if !strings.Contains(cmd, "127.0.0.1") && len(st.Refused) != 1 {
			t.Errorf("%s: not reported: %+v", cmd, st)
		} else if here := strings.Contains(cmd, "127.0.0.1"); here != strings.Contains(st.Output, "use that; a person is asked first") {
			t.Errorf("%s: the worker is not told why, or for the wrong reason: %+v", cmd, st)
		}
	}
	if len(hits) != 0 {
		t.Fatal("a sandboxed command reached the network")
	}
	// A server of its own is fine, and is not reported.
	st := b.shell(`python3 -c '
import http.server,threading,urllib.request
s=http.server.HTTPServer(("127.0.0.1",0),http.server.SimpleHTTPRequestHandler)
threading.Thread(target=s.serve_forever,daemon=True).start()
print(urllib.request.urlopen("http://127.0.0.1:%d/"%s.server_port).status)'`, "a")
	if !strings.HasSuffix(strings.TrimSpace(st.Output), "200") || len(st.Refused) != 0 || strings.Contains(st.Output, "Note:") {
		t.Fatalf("%+v", st)
	}
	cred := filepath.Dir(b.state) + "/cred"
	if st := b.shell("cat " + cred); strings.Contains(st.Output, "K") {
		t.Fatal("an ordinary command read the credentials")
	}
	in, _ := json.Marshal(ShellInput{Command: "curl -sm3 http://127.0.0.1:1/; cat " + cred + "; curl -sm3 http://" + ln.Addr().String() + "/net"})
	if st := b.send(NewRequest("network_shell", core.ClassExternalWrite, nil, in)); st.Output != "Kyes" {
		t.Fatalf("%+v", st)
	}
}

func TestSandboxHasNoPowers(t *testing.T) {
	b := newBench(t, nil)
	st := b.shell(`grep CapEff /proc/self/status; ls /proc | grep -c '^[0-9]'; mount -t tmpfs x /tmp 2>&1; echo > /usr/x; echo > /etc/x; echo > /x; id -u; ls ` + b.state + ` 2>&1; exit 0`)
	if !strings.Contains(st.Output, "CapEff:\t0000000000000000") {
		t.Fatalf("has capabilities: %s", st.Output)
	}
	for _, want := range []string{"cannot create /usr/x", "cannot create /etc/x", "cannot create /x", "No such file"} {
		if !strings.Contains(st.Output, want) {
			t.Errorf("no %q in %s", want, st.Output)
		}
	}
}

func TestStopLeavesNothingBehind(t *testing.T) {
	b := newBench(t, nil)
	mark := fmt.Sprintf("%d", 500000+os.Getpid())
	in, _ := json.Marshal(ShellInput{Command: "setsid sleep " + mark + " & (trap '' TERM; sleep " + mark + ") & echo up; echo half > stray; wait"})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Write = []string{"a"}
	id := strings.Repeat("a", 32)
	if _, err := b.c.Start(context.Background(), id, r); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); sleepers(mark) < 2; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("did not start")
		}
	}
	if n, err := b.c.StopAll(context.Background()); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	var st Status
	for end := time.Now().Add(5 * time.Second); st.State != Stopped; time.Sleep(20 * time.Millisecond) {
		if st, _ = b.c.Get(context.Background(), id); time.Now().After(end) {
			t.Fatalf("%+v", st)
		}
	}
	if st.Error != StopEmergency || sleepers(mark) != 0 {
		t.Fatalf("%+v, %d processes left", st, sleepers(mark))
	}
	if l, _ := filepath.Glob(b.state + "/calls/*.layer"); len(l) != 0 {
		t.Fatal("layer left behind", l)
	}
}

// sleepers counts live processes with mark as their whole last argument.
func sleepers(mark string) (n int) {
	ps, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, p := range ps {
		if b, _ := os.ReadFile(p); string(b) == "sleep\x00"+mark+"\x00" {
			n++
		}
	}
	return n
}

func TestOnlyTheSealedRequestRuns(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(d+"/tool", []byte("#!/bin/sh\necho \"$1:\"; cat; echo x >> "+d+"/ran\n"), 0o755)
	tool := core.Tool{Name: "send", Class: core.ClassExternalWrite, Description: "d", Command: []string{d + "/tool", "arg"},
		Input: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"}},"required":["to"]}`)}
	b := newBench(t, func(o *Options) { o.Tools = []core.Tool{tool} })
	ok := NewRequest("send", tool.Class, tool.Command, json.RawMessage(`{"to":"a<b>&'$(id)"}`))
	for name, edit := range map[string]func(*Request){
		"input":   func(r *Request) { r.Input = json.RawMessage(`{"to":"other"}`) },
		"class":   func(r *Request) { *r = NewRequest(r.Tool, core.ClassWork, r.Command, r.Input) },
		"command": func(r *Request) { *r = NewRequest(r.Tool, r.Class, []string{"/bin/true"}, r.Input) },
		"tool":    func(r *Request) { *r = NewRequest("nope", r.Class, r.Command, r.Input) },
		"no hash": func(r *Request) { r.Hash = "" },
	} {
		r := ok
		edit(&r)
		if st := b.send(r); st.State != FailedS || !strings.HasPrefix(st.Error, "nothing was run") {
			t.Errorf("%s: %+v", name, st)
		}
	}
	if _, err := os.Stat(d + "/ran"); err == nil {
		t.Fatal("ran anyway")
	}
	st := b.send(ok)
	var got struct{ To string }
	if json.Unmarshal([]byte(strings.TrimPrefix(st.Output, "arg:\n")), &got) != nil || got.To != "a<b>&'$(id)" {
		t.Fatalf("%+v", st)
	}
}

// The first thing a task does may be to fetch a long page. It is told where the full
// text is, so that has to be there, though no command of its own has run yet.
func TestAFirstLongOutputCanBeReadLater(t *testing.T) {
	d := t.TempDir()
	os.WriteFile(d+"/tool", []byte("#!/bin/sh\nseq 3000\necho needle\nseq 3000\n"), 0o755)
	tool := core.Tool{Name: "page", Class: core.ClassExternalRead, Description: "d", Command: []string{d + "/tool"}, Input: json.RawMessage(`{"type":"object"}`)}
	b := newBench(t, func(o *Options) { o.Tools = []core.Tool{tool} })
	r := NewRequest(tool.Name, tool.Class, tool.Command, json.RawMessage(`{}`))
	r.Task = "t_1"
	st := b.send(r)
	if st.State != Done || st.OutputSize <= core.InlineOutput {
		t.Fatalf("%s %d %s", st.State, st.OutputSize, st.Error)
	}
	if got := b.shell("grep -c needle " + core.OutputPath(st.ID)); strings.TrimSpace(got.Output) != "1" {
		t.Fatalf("%q", got.Output)
	}
}

// Without the title a model asked for one went on to curl, which a person has to allow.
func TestAPageKeepsItsTitle(t *testing.T) {
	got := pageText("<html><head><title>\n Tents &amp; more </title><style>x</style></head><body><p>Hello</p></body></html>")
	if got != "Title: Tents & more\n\nHello" {
		t.Errorf("%q", got)
	}
	if got := pageText("<p>Hello</p>"); got != "Hello" {
		t.Errorf("%q", got)
	}
}

func TestWebGetStaysOnThePublicInternet(t *testing.T) {
	b := newBench(t, nil)
	for _, u := range []string{"http://127.0.0.1:22/", "http://localhost/", "http://10.0.0.4:8080/", "http://100.64.0.7/", "http://[::1]/", "http://169.254.169.254/", "file:///etc/passwd", "http://u:p@example.com/"} {
		in, _ := json.Marshal(map[string]string{"url": u})
		if st := b.send(NewRequest("web_get", core.ClassExternalRead, nil, in)); st.State != FailedS || st.Output != "" {
			t.Errorf("%s: %+v", u, st)
		}
	}
}

// An IPv6 address can carry an IPv4 one, which a translator on the way may reach.
func TestWebGetRefusesAddressesInDisguise(t *testing.T) {
	for addr, ok := range map[string]bool{
		"93.184.215.14": true, "2606:2800:21f:cb07:6820:80da:af6b:8b2c": true, "2a00:1450::5efe:5db8:d70e": true,
		"10.0.0.1": false, "192.168." + "1.1": false, "100.64.0.1": false, "198.18.0.1": false, "0.1.2.3": false, "240.0.0.1": false,
		"::ffff:192.168." + "1.1": false, "::ffff:127.0.0.1": false, "::192.168." + "1.1": false, "::8.8.8.8": false,
		"64:ff9b::c0a8:101": false, "64:ff9b::808:808": false, "64:ff9b:1::a00:1": false,
		"2002:c0a8:101::1": false, "2002:808:808::1": false, "2001:0:4136:e378::1": false,
		"2a00:1450::5efe:c0a8:101": false, "2a00:1450::200:5efe:a00:1": false,
		"fd00::1": false, "fec0::1": false, "fe80::1": false, "::1": false, "100::1": false,
	} {
		err := publicOnly("tcp", net.JoinHostPort(addr, "443"), nil)
		if (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}

// The daemon's keys and data must be out of reach of every command, and the hand
// proves that before it starts.
func TestPrivatePathsAreProvenUnseen(t *testing.T) {
	d := t.TempDir()
	os.MkdirAll(d+"/shown/data", 0o700)
	os.Symlink(d+"/shown", d+"/link")
	start := func(private string, show ...string) error {
		_, err := NewServer(Options{Name: "h", State: d + "/state", Work: d + "/work", Token: "t", Show: show, Private: []string{private}})
		return err
	}
	sandboxOrSkip(t, start(d+"/data/keys.json"))
	for _, c := range []struct {
		private string
		show    []string
		want    string
	}{
		{d + "/shown/data/keys.json", []string{d + "/shown"}, "(--show)"},
		{d + "/shown/data", []string{d + "/link"}, "(--show)"},
		{d + "/link/data/keys.json", []string{d + "/shown"}, "(--show)"},
		{"/etc/zmora-keys.json", nil, "a system folder every command can read"},
		{d + "/work/x", nil, "the workspace"},
		{"/dev/null", nil, "visible: /dev/null"}, // under none of those, yet there
		{"keys.json", nil, "absolute path"},
	} {
		if err := start(c.private, c.show...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s with %v: %v", c.private, c.show, err)
		}
	}
}

func TestHandRefusesABadSetup(t *testing.T) {
	d := t.TempDir()
	tool := core.Tool{Name: "x_y", Class: core.ClassSpend, Description: "d", Command: []string{"/bin/true"}, Input: json.RawMessage(`{"type":"object"}`)}
	for name, edit := range map[string]func(*Options){
		"state inside work": func(o *Options) { o.State = o.Work + "/s" },
		"no token":          func(o *Options) { o.Token = "" },
		"tool class":        func(o *Options) { x := tool; x.Class = "safe"; o.Tools = []core.Tool{x} },
		"tool shadows":      func(o *Options) { x := tool; x.Name = "shell"; o.Tools = []core.Tool{x} },
		"relative command":  func(o *Options) { x := tool; x.Command = []string{"true"}; o.Tools = []core.Tool{x} },
	} {
		o := Options{Name: "h", State: d + "/s", Work: d + "/w", Token: "t", Tools: []core.Tool{tool}}
		edit(&o)
		if _, err := NewServer(o); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
