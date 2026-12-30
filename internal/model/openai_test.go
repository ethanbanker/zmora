package model

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"encoding/json"
	"reflect"
	"zmora/internal/core"
)

func callTo(url string, tokens int) (Reply, error) {
	k, _ := KindOf("local")
	r := &Router{now: time.Now, http: http.DefaultClient, state: map[string]*state{}}
	return r.callOpenAI(context.Background(), Provider{ID: "box", Kind: "local", URL: url}, k, "", core.Task{}, core.ModelRequested{Plan: core.Plan{MaxTokens: tokens}})
}

func TestOpenAIStream(t *testing.T) {
	call := func(name, args string) string {
		return fmt.Sprintf(`{"model":"m","choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":%q,"arguments":%q}}]}}]}`, name, args)
	}
	end := func(why string) string {
		return `{"choices":[{"delta":{},"finish_reason":"` + why + `"}]}` + "\n\ndata: " + `{"choices":[],"usage":{"prompt_tokens":7,"completion_tokens":9}}` + "\n\ndata: [DONE]"
	}
	for name, c := range map[string]struct {
		send []string
		kind string
		why  string
		err  string
	}{
		"in pieces":      {send: []string{call("shell", `{"comm`), call("", `and":"ls"}`), end("tool_calls")}, kind: core.ActTool},
		"complete":       {send: []string{call("complete", `{"summary":"s","evidence":{"a":"b"}}`), end("tool_calls")}, kind: core.ActComplete},
		"cap":            {send: []string{call("shell", `{"comm`), end("length")}, kind: core.ActInvalid, why: "cut off"},
		"text only":      {send: []string{`{"choices":[{"delta":{"content":"hi"}}]}`, end("stop")}, kind: core.ActInvalid, why: "instead of calling a tool"},
		"refusal":        {send: []string{`{"choices":[{"delta":{"refusal":"I can't help "}}]}`, `{"choices":[{"delta":{"refusal":"with that."}}]}`, end("stop")}, kind: core.ActRefused, why: "I can't help with that."},
		"content filter": {send: []string{call("shell", `{"comm`), end("content_filter")}, kind: core.ActRefused, why: "content filter"},
		"broke off":      {send: []string{call("shell", `{"command":"rm`)}, err: "broke off"},
		"error":          {send: []string{`{"error":{"message":"no memory"}}`}, err: "no memory"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, s := range c.send {
				fmt.Fprintf(w, "data: %s\n\n", s)
			}
		}))
		rep, err := callTo(srv.URL, 9)
		srv.Close()
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err != nil || rep.Action.Kind != c.kind || !strings.Contains(rep.Action.Reason, c.why) || rep.Usage.TokensOut != 9 {
			t.Errorf("%s: %+v %v", name, rep, err)
		}
	}
}

func TestAnthropicRefusal(t *testing.T) {
	for name, c := range map[string]struct{ body, kind, why string }{
		"with a reason": {`{"model":"m","stop_reason":"refusal","content":[{"type":"text","text":"I can't help with that."}]}`, core.ActRefused, "I can't help with that."},
		"without":       {`{"model":"m","stop_reason":"refusal","content":[]}`, core.ActRefused, "gave no reason"},
		"a tool call":   {`{"model":"m","stop_reason":"tool_use","content":[{"type":"tool_use","name":"shell","input":{"command":"ls"}}]}`, core.ActTool, ""},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, c.body) }))
		r := &Router{now: time.Now, http: http.DefaultClient, state: map[string]*state{}}
		rep, err := r.callAnthropic(context.Background(), Provider{ID: "api", Kind: "anthropic", URL: srv.URL}, "k", core.Task{}, core.ModelRequested{})
		srv.Close()
		if err != nil || rep.Action.Kind != c.kind || !strings.Contains(rep.Action.Reason, c.why) {
			t.Errorf("%s: %+v %v", name, rep.Action, err)
		}
	}
}

// A model stuck in prose is cut off, and the server notices.
func TestProseIsCutOff(t *testing.T) {
	gone := make(chan bool, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for r.Context().Err() == nil {
			fmt.Fprint(w, "data: "+`{"choices":[{"delta":{"content":"The work is done. "}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(time.Millisecond)
		}
		gone <- true
	}))
	defer srv.Close()
	rep, err := callTo(srv.URL, 8192)
	if err != nil || rep.Action.Kind != core.ActInvalid || rep.Usage.TokensOut == 0 || rep.Usage.TokensOut > 60 {
		t.Fatalf("%+v %v", rep, err)
	}
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Fatal("still generating")
	}
}

// The model gets its own steps as calls it made, each with its answer, and what it
// was told before never changes.
func TestStepsAreRealTurns(t *testing.T) {
	step := func(n int, a core.Action) core.Step {
		return core.Step{N: n, Response: &core.ModelResponded{Step: n, Action: a}}
	}
	cat := step(1, core.Action{Kind: core.ActTool, Tool: "shell", Input: json.RawMessage(`{"command":"cat a"}`)})
	cat.Call = &core.Call{Result: &core.ToolFinished{State: "done", Output: "TEXT OF A"}}
	prose := step(2, core.Action{Kind: core.ActInvalid, Reason: "no call"})
	prose.Refused = []string{"call a tool"}
	more := step(3, core.Action{Kind: core.ActInvalid})
	more.Refused = []string{"call a tool, please"}
	end := step(4, core.Action{Kind: core.ActComplete, Summary: "s"})
	end.Refused = []string{"no evidence"}
	k := core.Task{Tier: core.TierHelpers, Spec: core.Normalize(core.Spec{Goal: "g", Brief: "b", Tier: core.TierHelpers}), Steps: []core.Step{cat, prose, more, end}}
	var roles []string
	ms := conversation(k)
	for i, m := range ms {
		roles = append(roles, m.Role)
		if m.Role == "assistant" && (len(m.Calls) != 1 || ms[i+1].CallID != m.Calls[0].ID || !json.Valid([]byte(m.Calls[0].Function.Arguments))) {
			t.Fatalf("call %d has no answer: %+v", i, m)
		}
	}
	if got := strings.Join(roles, " "); got != "system user assistant tool user assistant tool" {
		t.Fatal(got)
	}
	if !strings.Contains(ms[3].Content, "TEXT OF A") || !strings.Contains(ms[4].Content, "please") || !strings.Contains(ms[6].Content, "no evidence") {
		t.Fatalf("%+v", ms)
	}
	k.Steps = k.Steps[:1]
	for i, m := range conversation(k) {
		if !reflect.DeepEqual(m, ms[i]) {
			t.Fatalf("turn %d changed", i)
		}
	}
}

// A bare host address means its /v1 API (some servers list models at the root
// but only chat under /v1); a root-only server is still found by asking there
// after a 404.
func TestBareAddressMeansV1(t *testing.T) {
	stream := func(w http.ResponseWriter) {
		fmt.Fprint(w, "data: {\"model\":\"m\",\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"name\":\"complete\",\"arguments\":\"{\\\"summary\\\":\\\"s\\\"}\"}}]}}]}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\ndata: [DONE]\n")
	}
	for name, only := range map[string]string{"v1 only": "/v1/chat/completions", "root only": "/chat/completions"} {
		var asked []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Path)
			if r.URL.Path != only {
				w.WriteHeader(404)
				fmt.Fprint(w, `{"error":{"message":"not found"}}`)
				return
			}
			stream(w)
		}))
		rep, err := callTo(srv.URL, 99)
		srv.Close()
		if err != nil || rep.Action.Kind != core.ActComplete {
			t.Errorf("%s: %+v %v (asked %v)", name, rep, err, asked)
		}
	}
	if got := (Provider{Kind: "local", URL: "http://box:8080/custom"}).address(); got != "http://box:8080/custom" {
		t.Errorf("a written path was changed: %s", got)
	}
}
