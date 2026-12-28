package hand

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
)

// A bench with the scripted MCP server of fake, which is this test binary.
func mcpBench(t *testing.T, mode string, edit func(*MCPServer)) (*bench, Hello, string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := t.TempDir() + "/log"
	t.Setenv("HAND_OWN_SECRET", "not for servers")
	m := MCPServer{Name: "fake", Command: self, Env: map[string]string{fake.MCPEnv: mode, fake.MCPLog: log, "SHOWN": "yes"}}
	if edit != nil {
		edit(&m)
	}
	b := newBench(t, func(o *Options) { o.MCP = []MCPServer{m} })
	h, err := b.c.Hello(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return b, h, log
}

func (b *bench) use(h Hello, tool string, input string) Status {
	b.t.Helper()
	for _, x := range h.Tools {
		if x.Name == tool {
			return b.send(NewRequest(x.Name, x.Class, x.Command, json.RawMessage(input)))
		}
	}
	b.t.Fatalf("no tool %s", tool)
	return Status{}
}

func tool(h Hello, name string) (core.Tool, bool) {
	for _, x := range h.Tools {
		if x.Name == name {
			return x, true
		}
	}
	return core.Tool{}, false
}

func TestMCPToolsHaveTheClassTheOwnerGave(t *testing.T) {
	_, h, _ := mcpBench(t, "plain", func(m *MCPServer) { m.Classes = map[string]string{"echo": core.ClassRead, "nothere": core.ClassRead} })
	echo, ok := tool(h, "fake_echo")
	if !ok || echo.Class != core.ClassRead || echo.From != FromMCP+"fake" {
		t.Fatalf("%+v", echo)
	}
	// What the server claims about a tool lowers nothing.
	if peek, _ := tool(h, "fake_peek"); peek.Class != core.ClassExternalWrite {
		t.Fatalf("a tool that says it only reads is %s", peek.Class)
	}
	if !strings.HasPrefix(echo.Description, `Tool "echo" of the MCP server "fake". What the server says it does, not checked: Says back`) || strings.Contains(echo.Description, "\n") {
		t.Fatalf("%q", echo.Description)
	}
	if _, ok := tool(h, "fake_bad_name_here"); !ok {
		t.Error("a name that does not fit as it is was not made to")
	}
	if _, ok := tool(h, "fake_no_schema"); ok {
		t.Error("a tool that takes no object is offered")
	}
	got := strings.Join(h.Problems, "\n")
	for _, want := range []string{`"no_schema" cannot be offered`, "gives a class to nothere"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q not in %q", want, got)
		}
	}
	// The server as a whole can be given a class too.
	_, h, _ = mcpBench(t, "plain", func(m *MCPServer) { m.Class = core.ClassWork })
	if peek, _ := tool(h, "fake_peek"); peek.Class != core.ClassWork {
		t.Fatal(peek.Class)
	}
}

func TestMCPCalls(t *testing.T) {
	b, h, log := mcpBench(t, "plain", nil)
	if st := b.use(h, "fake_echo", `{"text":"hi"}`); st.State != Done || st.Output != "echo: hi\n" {
		t.Fatalf("%+v", st)
	}
	if st := b.use(h, "fake_fails", `{}`); st.State != FailedS || !strings.Contains(st.Output, "it did not work") {
		t.Fatalf("%+v", st)
	}
	if st := b.use(h, "fake_ask", `{}`); st.State != Done {
		t.Fatalf("a question from the server broke the call: %+v", st)
	}
	st := b.use(h, "fake_env", `{}`)
	if !strings.Contains(st.Output, "SHOWN=yes") || strings.Contains(st.Output, "HAND_OWN_SECRET") || strings.Contains(st.Output, "PATH=") {
		t.Fatalf("its environment: %s", st.Output)
	}
	if st := b.use(h, "fake_echo", `[1]`); st.State != FailedS || !strings.Contains(st.Error, "nothing was run") {
		t.Fatalf("%+v", st)
	}
	// A server that breaks off may have done something: a person decides, and
	// the next call has it started again.
	for _, x := range []struct{ tool, why string }{{"fake_die", "broke off"}, {"fake_garble", "not JSON-RPC"}, {"fake_big", "more than 4 MB"}} {
		if st := b.use(h, x.tool, `{}`); st.State != Lost || !strings.Contains(st.Error, x.why) {
			t.Errorf("%s: %+v", x.tool, st)
		}
		if st := b.use(h, "fake_echo", `{"text":"again"}`); st.State != Done {
			t.Fatalf("after %s: %+v", x.tool, st)
		}
	}
	text, _ := os.ReadFile(log)
	if n := strings.Count(string(text), "start\n"); n != 4 {
		t.Fatalf("started %d times:\n%s", n, text)
	}
	if n := strings.Count(string(text), "call die\n"); n != 1 {
		t.Fatal("a call was repeated")
	}
}

func TestMCPCallsHaveATimeLimit(t *testing.T) {
	b, h, log := mcpBench(t, "plain", func(m *MCPServer) { m.TimeoutS = 1 })
	start := time.Now()
	if st := b.use(h, "fake_slow", `{"seconds": 30}`); st.State != Stopped || !strings.Contains(st.Error, "timed out") || time.Since(start) > 10*time.Second {
		t.Fatalf("%+v", st)
	}
	if st := b.use(h, "fake_echo", `{"text":"x"}`); st.State != Done {
		t.Fatalf("%+v", st)
	}
	time.Sleep(time.Second)
	if text, _ := os.ReadFile(log); strings.Contains(string(text), "slow done") {
		t.Fatal("the server went on after the time was up")
	}
}

func TestMCPToolsThatChangeAreRefused(t *testing.T) {
	b, h, _ := mcpBench(t, "plain", nil)
	b.use(h, "fake_announce", `{}`)
	if st := b.use(h, "fake_echo", `{"text":"x"}`); st.State != FailedS || !strings.Contains(st.Error, "nothing was run") || !strings.Contains(st.Error, "Restart the hand") {
		t.Fatalf("%+v", st)
	}
	// One that offers others after it started again.
	b, h, _ = mcpBench(t, "changing", nil)
	if st := b.use(h, "fake_die", `{}`); st.State != Lost {
		t.Fatalf("%+v", st)
	}
	if st := b.use(h, "fake_echo", `{"text":"x"}`); st.State != FailedS || !strings.Contains(st.Error, "offers other tools") {
		t.Fatalf("%+v", st)
	}
	if st := b.use(h, "fake_echo", `{"text":"x"}`); st.State != FailedS {
		t.Fatal("it was used again")
	}
}

func TestAnMCPServerThatCannotBeAskedOffersNothing(t *testing.T) {
	was := mcpStart
	mcpStart = time.Second
	t.Cleanup(func() { mcpStart = was })
	for mode, why := range map[string]string{"hang": "did not answer within", "garbage": "not JSON-RPC"} {
		_, h, _ := mcpBench(t, mode, nil)
		if _, ok := tool(h, "fake_echo"); ok || !strings.Contains(strings.Join(h.Problems, " "), why) {
			t.Errorf("%s: %v", mode, h.Problems)
		}
	}
	d := t.TempDir()
	for _, m := range []MCPServer{{Name: "x", Command: "fake"}, {Name: "X", Command: "/bin/true"}, {Name: "x", Command: "/bin/true", Class: "harmless"},
		{Name: "x", Command: "/bin/true", Classes: map[string]string{"a": "safe"}}, {Name: "x", Command: "/no/such"}} {
		if _, err := NewServer(Options{Name: "h", State: d + "/s", Work: d + "/w", Token: "t", MCP: []MCPServer{m}}); err == nil {
			t.Errorf("%+v was taken", m)
		}
	}
}

// A server that stopped reading cannot hold a call past its time.
func TestAnMCPServerThatStoppedReading(t *testing.T) {
	self, _ := os.Executable()
	c, err := startConn(MCPServer{Name: "fake", Command: self, Env: map[string]string{fake.MCPEnv: "hang"}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.kill()
	go c.request(context.Background(), "initialize", nil) // it reads this one and then sleeps
	ended := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		_, err := c.request(ctx, "tools/call", strings.Repeat("x", 4<<20))
		ended <- err
	}()
	select {
	case err := <-ended:
		if err == nil {
			t.Fatal("answered")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still writing")
	}
}
