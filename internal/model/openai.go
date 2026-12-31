package model

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"

	"zmora/internal/core"
)

func obj(required []string, props map[string]any) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

var (
	str = map[string]any{"type": "string"}
	// llama.cpp builds its grammar from this: without additionalProperties the
	// only object it can produce is {}.
	anyObject = map[string]any{"type": "object", "additionalProperties": true}
	// choicesShape: ready answers, each a button for whoever is asked.
	choicesShape = map[string]any{"type": "array", "maxItems": 6, "items": obj([]string{"label"}, map[string]any{"label": str, "about": str}), "description": "If the brief already names the possible answers (this or that), list them here, 2 to 6: each becomes a button. Leave out if the person has to write the answer, such as a name or a code."}
	strs         = map[string]any{"type": "array", "items": str}
)

type function struct {
	name, desc string
	input      any
}

// toolList is what the model can call. Order and wording are measured, not
// taste. With loose descriptions and a closing action listed early, one local
// model opens with "blocked: need to inspect the file" (24 of 60 tries) or a
// false "complete" (6 of 24). This way: 0 of 60.
func toolList(t core.Task) (out []function) {
	if j := t.Spec.Job; j != nil { // no other way out: what it is unsure of has its own place
		return []function{{"complete", "Give your answer.", fields("evidence", answerShape(*j), "summary", map[string]any{"type": "string", "maxLength": 300})}}
	}
	trivial := trivialHelper(t)
	for _, x := range core.ToolsFor(t) {
		if trivial && slices.Contains(trivialTrimmed, x.Name) {
			continue // the prose trim must reach the native list too
		}
		desc, input := x.Description, x.Input
		if trivial {
			// The standing prose already says what these do; the native
			// list only needs the name, a line, and the shape.
			desc, input = shortDesc(x.Name, desc), leanInput(input)
		}
		out = append(out, function{x.Name, desc, input})
	}
	if core.ToolProblem(t, "delegate") == "" {
		// Delegate belongs in the native list, not only in prose: a
		// model constrained to listed functions (every local server,
		// the Anthropic API) otherwise has no delegate tool at all and
		// says so — measured live when a tiny-cap worker task fell
		// through to the helpers tier and could not spawn helpers.
		out = append(out, delegateFunction())
	}
	completeDesc := "Report finished work. Only after the output exists and you have seen the verification pass."
	blockedDesc := "Ask the person for something only they can give, or say what stops you. Only when the brief leaves out something you cannot find by looking, such as which files or which people. Not for reporting progress or plans."
	blockedInput := obj([]string{"reason"}, map[string]any{"reason": map[string]any{"type": "string", "description": "the question, as you would say it to the person"}, "choices": choicesShape})
	if trivial {
		completeDesc = "Report finished work, after the verification passes."
		blockedDesc = "Say what stops you, or what only the requester can give."
		blockedInput = obj([]string{"reason"}, map[string]any{"reason": str, "choices": map[string]any{"type": "array", "maxItems": 6, "items": obj([]string{"label"}, map[string]any{"label": str, "about": str})}})
	}
	return append(out,
		function{"complete", completeDesc,
			obj([]string{"summary", "evidence"}, map[string]any{"summary": str, "evidence": anyObject, "artifacts": strs})},
		function{"blocked", blockedDesc, blockedInput})
}

// delegateFunction is delegate as a native tool. The brief fields are
// named with their types and the five every brief needs are required in
// the description; required itself stays empty because the {"tasks":[...]}
// form carries its briefs one level down, and a grammar that demanded
// goal at the top would refuse it. The harness fills sensible defaults
// for scope/output/verification rather than refusing the round.
func delegateFunction() function {
	brief := map[string]any{
		"goal": str, "brief": str, "tier": str, "lifetime": str, "playbook": str,
		"scope": strs, "output": str, "verification": str, "capabilities": strs,
		"skills": strs, "notes": strs, "notes_write": strs,
		"budget": obj(nil, map[string]any{"max_tokens": map[string]any{"type": "number"},
			"max_wall_seconds": map[string]any{"type": "number"}, "max_cost_usd": map[string]any{"type": "number"}}),
		"uncertain": map[string]any{"type": "boolean"}, "own_copy": map[string]any{"type": "boolean"},
		"changes_nothing": map[string]any{"type": "boolean"}, "sandboxed": map[string]any{"type": "boolean"},
		"attempts": map[string]any{"type": "number"},
	}
	input := obj(nil, brief)
	nested := make(map[string]any, len(brief))
	for k, v := range brief {
		nested[k] = v
	}
	input["properties"].(map[string]any)["tasks"] = map[string]any{"type": "array",
		"items": obj(nil, nested)}
	return function{"delegate",
		"Hand work to helpers. One brief, or {tasks:[brief,...]} for several at once. Every brief needs goal, brief, scope, output and verification.",
		input}
}

// shortDesc is a trivial helper's one-line tool description; the full
// text is in its standing prose where it matters (shell, web_get).
func shortDesc(name, desc string) string {
	switch name {
	case "shell":
		return "Run a command."
	case "web_get":
		return "Fetch a web page as text."
	case "network_shell":
		return "Run a command that needs the network."
	case "recall":
		return "Search what earlier tasks left behind."
	case "file_read":
		return "Read a workspace file with line numbers."
	case "file_list":
		return "List a workspace folder."
	case "file_search":
		return "Search workspace text for a phrase."
	case "file_write":
		return "Write a whole workspace file."
	case "file_edit":
		return "Replace one exact piece of text in a workspace file."
	}
	if i := strings.Index(desc, ". "); i > 0 && i < 120 {
		return desc[:i+1]
	}
	return desc
}

// leanInput is a tool input schema with field descriptions stripped:
// types and required stay, the prose goes. For trivial helpers, whose
// standing prompt already carries the words.
func leanInput(raw json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var strip func(x any) any
	strip = func(x any) any {
		switch x := x.(type) {
		case map[string]any:
			out := map[string]any{}
			for k, val := range x {
				if k == "description" {
					continue
				}
				out[k] = strip(val)
			}
			return out
		case []any:
			for i := range x {
				x[i] = strip(x[i])
			}
			return x
		}
		return x
	}
	b, err := json.Marshal(strip(v))
	if err != nil {
		return raw
	}
	return b
}

// Because a tool call is required, the server does not let a reply end without
// one. A model that starts to write prose then repeats itself up to the token
// cap: 2 minutes for nothing. Measured on a finished task, 32 tries each: with
// nextAction 17 went that way, with this 0.
const callOneTool = "Call one tool now, with no text before it — or several at once when they are independent and only read. If the work is finished, that tool is complete."

func prompt(t core.Task) string { return strings.TrimSuffix(transcript(t), nextAction) + callOneTool }

type message struct {
	Role    string     `json:"role"`
	Content string     `json:"content"`
	Calls   []toolCall `json:"tool_calls,omitempty"`
	CallID  string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// conversation is the task as the turns it was. Told as one text instead, the local
// model does not see its own steps as done: after reading a file once it read the
// same file again in 64 of 64 tries, and with real turns in 0 of 64. Nothing earlier
// changes until steps no longer fit, so a server can reuse what it has read.
func conversation(t core.Task) []message {
	first := opening(t)
	steps, dropped := recent(t)
	first += before(t, dropped)
	first += "\n" + callOneTool
	out := []message{{Role: "system", Content: system(t, false)}, {Role: "user", Content: first}}
	for _, s := range deduped(steps) {
		a := s.Response.Action
		if a.Kind == core.ActTool && len(a.Also) > 0 && s.Refused == nil {
			// A batch, as it was asked: several calls, a result for each,
			// in ask order. Ids stay nine letters and digits.
			var calls []toolCall
			for i, ask := range a.Asks() {
				var c toolCall
				c.ID, c.Type = fmt.Sprintf("call%04d%d", s.N%10000, i), "function"
				c.Function.Name, c.Function.Arguments = ask.Tool, string(clipInput(ask.Input))
				if !strings.HasPrefix(c.Function.Arguments, "{") {
					c.Function.Arguments = "{}"
				}
				calls = append(calls, c)
			}
			out = append(out, message{Role: "assistant", Calls: calls})
			for i, c := range calls {
				var call *core.Call
				if i < len(s.Calls()) {
					call = s.Calls()[i]
				}
				out = append(out, message{Role: "tool", CallID: c.ID, Content: callOutcome(call)})
			}
			continue
		}
		var c toolCall
		// Some servers insist on exactly nine letters and digits.
		c.ID, c.Type = fmt.Sprintf("call%05d", s.N%100000), "function"
		switch a.Kind {
		case core.ActTool:
			c.Function.Name, c.Function.Arguments = a.Tool, string(clipInput(a.Input))
		case core.ActComplete:
			c.Function.Name, c.Function.Arguments = "complete", compact(map[string]any{"summary": a.Summary, "evidence": a.Evidence, "artifacts": a.Artifacts})
		case core.ActBlocked:
			c.Function.Name, c.Function.Arguments = "blocked", compact(asked(a))
		default: // there was no call to answer
			out = say(out, "Your last reply was "+outcome(s))
			continue
		}
		if !strings.HasPrefix(c.Function.Arguments, "{") {
			c.Function.Arguments = "{}"
		}
		out = append(out, message{Role: "assistant", Calls: []toolCall{c}}, message{Role: "tool", CallID: c.ID, Content: outcome(s)})
	}
	if nudge := delegateNudge(t); nudge != "" {
		out = say(out, strings.TrimSpace(nudge))
	}
	return out
}

// say adds to what the person's side says: some models refuse two such turns in a row.
func say(out []message, text string) []message {
	if l := &out[len(out)-1]; l.Role == "user" {
		l.Content += "\n\n" + text
		return out
	}
	return append(out, message{Role: "user", Content: text})
}

const noCall = "you wrote text instead of calling a tool. Call a tool, and if the work is finished, call complete"

func cutOff(limit int) core.Action {
	return core.Action{Kind: core.ActInvalid, Reason: fmt.Sprintf("cut off at max_tokens (%d)", limit)}
}

// maxProse ends a reply that goes that way after all, on a server where that
// frees a slot. Good replies have no text.
const maxProse = 400

type streamed struct {
	model, finish, text, name, args string
	refusal                         string // what the provider said when it declined
	calls                           int
	list                            []streamedCall // every call, in index order
	usage                           core.Usage
	prose                           bool
}

type streamedCall struct{ name, args string }

// readStream reads one streamed reply. Its usage is what the server reported;
// a server that reports none (some local ones) still generated tokens, and
// budgets count from the recorded usage, so what arrived is counted instead:
// about one token a piece. A reply that breaks off keeps that count too, so
// a failed call that generated is not recorded as free of tokens.
func readStream(r io.Reader, stopProse bool) (streamed, error) {
	var out streamed
	lines := bufio.NewScanner(io.LimitReader(r, 64<<20))
	lines.Buffer(nil, 16<<20)
	pieces := 0
	counted := func() streamed {
		if out.usage.TokensOut == 0 {
			out.usage.TokensOut = pieces
		}
		return out
	}
	for lines.Scan() {
		data, ok := bytes.CutPrefix(lines.Bytes(), []byte("data: "))
		if !ok || string(data) == "[DONE]" {
			continue
		}
		var ev struct {
			Model   string
			Error   json.RawMessage
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content   string
					Refusal   string
					ToolCalls []struct {
						Index    int
						Function struct{ Name, Arguments string }
					} `json:"tool_calls"`
				}
			}
			Usage struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
				// Cache writes are named differently by the servers that
				// report them at all; either name is kept.
				CacheWrite int `json:"cache_creation_input_tokens"`
				Details    struct {
					Cached     int `json:"cached_tokens"`
					CacheWrite int `json:"cache_write_tokens"`
				} `json:"prompt_tokens_details"`
			}
		}
		if err := json.Unmarshal(data, &ev); err != nil {
			return counted(), fmt.Errorf("unreadable reply: %s", short(string(data)))
		}
		if len(ev.Error) > 0 && string(ev.Error) != "null" {
			return counted(), fmt.Errorf("failed during the reply: %s", short(string(ev.Error)))
		}
		if ev.Model != "" {
			out.model = ev.Model
		}
		// Whatever part of the usage it sends is kept, even with no tokens
		// out yet: the prompt count is real either way.
		if ev.Usage.PromptTokens > 0 || ev.Usage.CompletionTokens > 0 {
			out.usage = core.Usage{TokensIn: ev.Usage.PromptTokens, TokensOut: ev.Usage.CompletionTokens,
				CacheRead: ev.Usage.Details.Cached, CacheWrite: max(ev.Usage.CacheWrite, ev.Usage.Details.CacheWrite)}
		}
		for _, c := range ev.Choices {
			pieces++
			out.text += c.Delta.Content
			out.refusal += c.Delta.Refusal
			for _, tc := range c.Delta.ToolCalls {
				out.calls = max(out.calls, tc.Index+1)
				for len(out.list) <= tc.Index {
					out.list = append(out.list, streamedCall{})
				}
				out.list[tc.Index].name += tc.Function.Name
				out.list[tc.Index].args += tc.Function.Arguments
				if tc.Index == 0 {
					out.name, out.args = out.list[0].name, out.list[0].args
				}
			}
			if c.FinishReason != "" {
				out.finish = c.FinishReason
			}
		}
		if stopProse && out.calls == 0 && len(out.text) > maxProse {
			// Closing the connection frees the slot. The server sends usage only at
			// the end, so count what came: about one token each.
			out.prose, out.usage.TokensOut = true, pieces
			return out, nil
		}
	}
	if err := lines.Err(); err != nil {
		return counted(), &unreachable{why: "the reply broke off: " + plain(err), sent: true, onlyModel: true}
	}
	if out.finish == "" {
		return counted(), &unreachable{why: "the reply broke off", sent: true, onlyModel: true}
	}
	return counted(), nil
}

func openAIBody(t core.Task, req core.ModelRequested, tokensField string, local bool, drop map[string]bool) ([]byte, error) {
	var tools []any
	for _, f := range toolList(t) {
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": f.name, "description": f.desc, "parameters": f.input}})
	}
	body := map[string]any{
		"model": req.Model, tokensField: req.MaxTokens,
		// Parallel calls are on: independent reads in one reply run
		// together, and core serializes anything that changes things.
		// A server that refuses the field drops it (see optional) and
		// the model simply asks one at a time again.
		"tools": tools, "tool_choice": "required", "parallel_tool_calls": true,
		"stream": true, "stream_options": map[string]any{"include_usage": true},
		"messages": conversation(t),
	}
	if t.Spec.Job != nil && !drop["response_format"] {
		// All there is to do is answer, so hold the server to the shape from the first
		// token. With a tool to call instead, a local model thought for two minutes
		// first and then judged worse: 10 of 12 routine records became facts, against 5
		// of 64 this way.
		delete(body, "tools")
		delete(body, "tool_choice")
		delete(body, "parallel_tool_calls")
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "answer", "schema": toolList(t)[0].input}}
		body["messages"] = []message{{Role: "system", Content: system(t, false)}, {Role: "user", Content: strings.TrimSuffix(transcript(t), nextAction) + `Answer now, in JSON: {"evidence": {...}, "summary": "..."}`}}
	}
	// Unless the person chose: off for these jobs, the server's own way for the rest.
	// On ordinary file work the same model finished 24 of 24 tasks with thinking and
	// 20 of 24 without, in 143 s against 54 s.
	effort := req.Effort
	if effort == "" && local && t.Spec.Job != nil {
		effort = "off"
	}
	switch {
	case effort == "":
	case local:
		body["chat_template_kwargs"] = map[string]any{"enable_thinking": effort != "off"}
		if effort != "off" {
			body["reasoning_effort"] = effort
		}
	case effort == "off":
		body["reasoning_effort"] = "none"
	default:
		body["reasoning_effort"] = effort
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	for field := range drop {
		delete(body, field)
	}
	if drop["max_tokens"] {
		body["max_completion_tokens"] = req.MaxTokens
	}
	return json.Marshal(body)
}

// optional are the fields some servers or models refuse. They can go: without
// them the reply is checked the same way. max_tokens has a newer name.
var optional = []string{"tool_choice", "parallel_tool_calls", "stream_options", "temperature", "max_tokens", "response_format", "chat_template_kwargs", "reasoning_effort"}

func (r *Router) callOpenAI(ctx context.Context, p Provider, k Kind, key string, t core.Task, req core.ModelRequested) (Reply, error) {
	tokensField := cmp.Or(k.tokensField, "max_tokens")
	r.mu.Lock()
	drop := maps.Clone(r.of(p.ID).drop)
	r.mu.Unlock()
	var resp *http.Response
	base := p.address()
	for {
		body, err := openAIBody(t, req, tokensField, p.Kind == "local", own(drop, req.Model))
		if err != nil {
			return Reply{}, err
		}
		if resp, err = r.send(ctx, "POST", base+"/chat/completions", headersFor(k, key), body); err == nil {
			break
		}
		// address() added /v1 to a bare host; a server that only answers at its
		// root says 404 there, so ask the root once before giving up.
		var missing *refusal
		if errors.As(err, &missing) && missing.status == 404 && strings.HasSuffix(base, "/v1") && p.URL != "" && !strings.HasSuffix(strings.TrimRight(p.URL, "/"), "/v1") {
			base = strings.TrimSuffix(base, "/v1")
			continue
		}
		// A refusal that names a field we can do without: leave it out from now on.
		var no *refusal
		learned := false
		if errors.As(err, &no) && (no.status == 400 || no.status == 422) {
			for _, f := range optional {
				if name := req.Model + " " + f; strings.Contains(no.text, f) && !drop[name] {
					// A local model guesses more without it, so that is for a person to know.
					if f == "temperature" && p.Bills() == Free {
						return Reply{}, fmt.Errorf("%s refuses the temperature setting for %s, and it does not run without one: %s", p.Name, req.Model, short(no.text))
					}
					r.mu.Lock()
					r.of(p.ID).drop[name] = true
					r.mu.Unlock()
					drop[name], learned = true, true
					break
				}
			}
		}
		if !learned {
			return Reply{}, blame(p, req.Model, resp, err, r.now())
		}
	}
	defer resp.Body.Close()
	c, err := readStream(resp.Body, p.Bills() == Free && t.Spec.Job == nil)
	if err != nil {
		return Reply{Usage: c.usage}, err
	}
	rep := Reply{Model: c.model, Usage: c.usage}
	invalid := func(why string) (Reply, error) {
		rep.Action = core.Action{Kind: core.ActInvalid, Reason: why}
		return rep, nil
	}
	if c.refusal != "" || c.finish == "content_filter" {
		why := c.refusal
		if why == "" {
			why = "the provider's content filter stopped the answer"
		}
		rep.Action = refused(why)
		return rep, nil
	}
	if c.prose {
		return invalid(noCall)
	}
	if c.finish == "length" {
		rep.Action = cutOff(req.MaxTokens)
		return rep, nil
	}
	if t.Spec.Job != nil && c.calls == 0 {
		// A job held to its answer shape replies with plain JSON and no tool
		// call at all. That JSON is the complete call. It has to land in the
		// list the loop below reads: naming it in c.name alone left the list
		// empty, and combining an empty list panicked the whole daemon, on
		// every restart, for as long as the job stayed open (Dec 30: a title
		// aside on the side model, bad gateway for everything else).
		args := ""
		if from, to := strings.Index(c.text, "{"), strings.LastIndex(c.text, "}"); from >= 0 && from < to {
			args = c.text[from : to+1]
		}
		var bare map[string]json.RawMessage
		if json.Unmarshal([]byte(args), &bare) == nil {
			if _, wrapped := bare["evidence"]; !wrapped {
				// The shape itself, without the evidence wrapper around it.
				if out, err := json.Marshal(map[string]json.RawMessage{"evidence": json.RawMessage(args)}); err == nil {
					args = string(out)
				}
			}
		}
		c.list = append(c.list, streamedCall{core.ActComplete, args})
		c.calls = 1
	}
	if c.calls == 0 {
		return invalid(noCall)
	}
	var list []core.Action
	for _, call := range c.list {
		args := json.RawMessage(call.args)
		if !json.Valid(args) {
			return invalid("arguments are not JSON: " + short(call.args))
		}
		switch call.name {
		case core.ActComplete, core.ActBlocked:
			var a core.Action
			if err := json.Unmarshal(args, &a); err != nil {
				return invalid(err.Error())
			}
			a.Kind = call.name
			list = append(list, a)
		default:
			list = append(list, core.Action{Kind: core.ActTool, Tool: call.name, Input: args})
		}
	}
	act := combineActions(list)
	if act == nil {
		return invalid(noCall)
	}
	rep.Action = *act
	return rep, nil
}

// own picks the fields to leave out for one model; models behind one address differ.
func own(drop map[string]bool, model string) map[string]bool {
	out := map[string]bool{}
	for name := range drop {
		if f, ok := strings.CutPrefix(name, model+" "); ok {
			out[f] = true
		}
	}
	return out
}

func short(s string) string {
	if len(s) > 400 {
		s = strings.ToValidUTF8(s[:400], "") + "..."
	}
	return strings.TrimSpace(s)
}

func asked(a core.Action) map[string]any {
	out := map[string]any{"reason": a.Reason}
	if len(a.Choices) > 0 {
		out["choices"] = a.Choices
	}
	return out
}
