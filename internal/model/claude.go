package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"zmora/internal/core"
)

const unknownReset = 15 * time.Minute // for a limit that names no reset time

var replySchema = compact(map[string]any{"type": "object", "required": []string{"kind"}, "properties": map[string]any{
	"kind":    map[string]any{"type": "string", "enum": []string{core.ActTool, core.ActComplete, core.ActBlocked}},
	"tool":    map[string]any{"type": "string", "description": "for tool: the tool's name"},
	"input":   map[string]any{"type": "object", "additionalProperties": true, "description": "for tool: its input"},
	"also":    map[string]any{"type": "array", "maxItems": 7, "description": "for tool: more independent calls in the same step, each {tool, input}; reads run together, anything that changes runs in order", "items": obj([]string{"tool", "input"}, map[string]any{"tool": str, "input": map[string]any{"type": "object", "additionalProperties": true}})},
	"summary": map[string]any{"type": "string", "description": "for complete"}, "evidence": map[string]any{"type": "object", "additionalProperties": true, "description": "for complete"},
	"artifacts": map[string]any{"type": "array", "items": str, "description": "for complete: files made"},
	"reason":    map[string]any{"type": "string", "description": "for blocked: what is missing"},
	"choices":   map[string]any{"type": "array", "items": obj([]string{"label"}, map[string]any{"label": str, "about": str}), "description": "for blocked, if the possible answers are known: 2 to 6, each a button. Leave out if the person has to write the answer, such as a name, a code or a story"},
}})

// claudeEnv drops every credential and Claude setting the daemon inherited. An
// API key in the environment would silently turn subscription calls into billed ones.
func claudeEnv(dir string, extra ...string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "ANTHROPIC_") && !strings.HasPrefix(kv, "CLAUDE") {
			env = append(env, kv)
		}
	}
	return append(append(env, "CLAUDE_CONFIG_DIR="+dir), extra...)
}

// elsewhere is the empty directory the CLI runs in. The CLI tells the model about
// it, and models took it for the workspace and sent workers there. The name is
// one that appears nowhere else, so that such a reply can be recognized.
func elsewhere() string {
	d := filepath.Join(os.TempDir(), elsewhereName)
	os.MkdirAll(d, 0o700)
	return d
}

const elsewhereName = "zmora-not-the-workspace"

func claude(ctx context.Context, bin string, p Provider, extra []string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, claudeBin(bin), args...)
	c.Env = claudeEnv(p.LoginDir, extra...)
	c.Dir = elsewhere()
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	return c
}

// output runs c and holds on to its thread meanwhile: the kernel ends c when the
// thread that started it goes, which has to mean the daemon was killed. Without
// this, an answer nobody waits for would go on using up the plan.
func output(c *exec.Cmd) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	return c.Output()
}

// SignIn is a sign-in Claude Code keeps on this machine.
type SignIn struct{ Account, Expires string }

// EndUnknown reports a sign-in that works but does not say when it ends, so no
// warning can come before it does.
func (s Status) EndUnknown() bool {
	_, err := time.Parse(time.RFC3339, s.Expires)
	return err != nil && s.Billing == Subscription && !s.Checked.IsZero() && s.State != "signed-out" && s.State != "off" && s.State != "untested"
}

// WhoIs asks Claude Code who is signed in under a directory. It fails unless
// that is a subscription.
func WhoIs(ctx context.Context, bin, dir string) (SignIn, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, runErr := output(claude(ctx, bin, Provider{LoginDir: dir}, nil, "auth", "status"))
	var s struct {
		LoggedIn       bool
		AuthMethod     string
		APIProvider    string
		Email          string
		LoginExpiresAt string
	}
	if errors.Is(runErr, exec.ErrNotFound) {
		return SignIn{}, errors.New("Claude Code is not installed on this machine")
	} else if json.Unmarshal(out, &s) != nil {
		return SignIn{}, fmt.Errorf("cannot read login status: %v", runErr)
	}
	switch {
	case !s.LoggedIn:
		return SignIn{}, errors.New("signed out")
	case s.AuthMethod != "claude.ai" || s.APIProvider != "firstParty":
		return SignIn{}, fmt.Errorf("not a subscription login (%s)", s.AuthMethod)
	}
	return SignIn{s.Email, s.LoginExpiresAt}, nil
}

// identify fails unless this is the account it was set up for.
func identify(ctx context.Context, bin string, p Provider) (SignIn, error) {
	s, err := WhoIs(ctx, bin, p.LoginDir)
	if err == nil && p.Account != "" && !strings.EqualFold(s.Account, p.Account) {
		err = errors.New("signed in to a different account than it was set up for")
	}
	return s, err
}

func callClaude(ctx context.Context, bin string, p Provider, t core.Task, req core.ModelRequested, now time.Time) (Reply, error) {
	args := []string{"-p", "--model", req.Model, "--output-format", "stream-json", "--verbose",
		"--json-schema", replySchema, "--system-prompt", system(t, true),
		// One turn: the first call it makes is its action, and the harness runs it.
		"--input-format", "stream-json", "--max-turns", "1", "--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence"}
	if limit := t.Spec.Budget.MaxCostUSD; limit > 0 {
		// What is left of the cap, counted the way the cap counts: list
		// price for an explicit cap the caller set (this CLI stop is the
		// in-call guard behind the router's pre-flight), metered spend
		// for a default cap, where it is only a runaway guard.
		args = append(args, "--max-budget-usd", fmt.Sprintf("%.4f", max(0.0001, limit-t.BudgetSpent())))
	}
	var extra []string
	switch req.Effort {
	case "":
	case "off":
		extra = append(extra, "MAX_THINKING_TOKENS=0")
	default:
		args = append(args, "--effort", req.Effort)
	}
	if req.MaxTokens > 0 {
		extra = append(extra, "CLAUDE_CODE_MAX_OUTPUT_TOKENS="+strconv.Itoa(req.MaxTokens))
	}
	// An hour is what the program itself uses on a subscription. It refuses a longer
	// one than its own, so if that ever changes the call is made again without.
	content := any(blocks(t, map[string]string{"type": "ephemeral", "ttl": "1h"}, "\n"+nextAction))
	ask := func() (Reply, error) {
		c := claude(ctx, bin, p, extra, args...)
		c.Stdin = strings.NewReader(compact(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}}) + "\n")
		var stderr bytes.Buffer
		c.Stderr = &stderr
		out, runErr := output(c)
		if ctx.Err() != nil {
			return Reply{}, ctx.Err()
		}
		return readClaude(out, structured(t), p.ID, fmt.Sprintf("%v: %s", runErr, short(stderr.String())), now)
	}
	rep, err := ask()
	if err != nil && strings.Contains(err.Error(), "cache_control") {
		content = transcript(t)
		rep, err = ask()
	}
	if err == nil && strings.Contains(compact(rep.Action), elsewhereName) {
		rep.Action = core.Action{Kind: core.ActInvalid, Reason: "you used the directory your client runs in; it is not the workspace and workers cannot see it. Use paths relative to the workspace"}
	}
	return rep, err
}

type rateInfo struct {
	Status         string  `json:"status"`
	ResetsAt       float64 `json:"resetsAt"`
	RateLimitType  string  `json:"rateLimitType"`
	IsUsingOverage bool    `json:"isUsingOverage"`
}

type claudeResult struct {
	Type       string          `json:"type"`
	Subtype    string          `json:"subtype"`
	IsError    bool            `json:"is_error"`
	APIError   string          `json:"api_error"`
	APIStatus  int             `json:"api_error_status"`
	Result     string          `json:"result"`
	StopReason string          `json:"stop_reason"`
	Structured json.RawMessage `json:"structured_output"`
	Cost       float64         `json:"total_cost_usd"`
	Usage      struct {
		In       int `json:"input_tokens"`
		Created  int `json:"cache_creation_input_tokens"`
		Read     int `json:"cache_read_input_tokens"`
		OutToken int `json:"output_tokens"`
	} `json:"usage"`
	ModelUsage map[string]struct {
		OutputTokens int `json:"outputTokens"`
		Window       int `json:"contextWindow"`
	} `json:"modelUsage"`
}

// parseCalls returns the action in a message, if there is one: one call, or
// several tool calls batched into one step. The model is asked to answer
// through StructuredOutput but often calls the harness's tools by name.
// The CLI does not know those and answers "No such tool", after which 7 of 16
// tasks gave up. Both forms mean the same and pass the same checks.
func parseCalls(message json.RawMessage, fields map[string][]string) *core.Action {
	var m struct {
		Content []struct {
			Type, Name string
			Input      json.RawMessage
		}
	}
	if json.Unmarshal(message, &m) != nil {
		return nil
	}
	var list []core.Action
	for _, c := range m.Content {
		if c.Type != "tool_use" {
			continue
		}
		var a core.Action
		if c.Name == "StructuredOutput" || c.Name == core.ActComplete || c.Name == core.ActBlocked {
			c.Input = unwrap(c.Input) // not for tools: one may have an "input" of its own
		}
		c.Input = unquote(c.Input, fields[c.Name])
		switch c.Name {
		case "StructuredOutput":
			if err := json.Unmarshal(c.Input, &a); err != nil || !modelKind(a.Kind) {
				a = core.Action{Kind: core.ActInvalid, Reason: "unreadable action: " + short(string(c.Input))}
			}
		case core.ActComplete, core.ActBlocked:
			if err := json.Unmarshal(c.Input, &a); err != nil {
				a = core.Action{Kind: core.ActInvalid, Reason: "unreadable action: " + short(string(c.Input))}
			} else {
				a.Kind = c.Name
			}
		default:
			a = core.Action{Kind: core.ActTool, Tool: c.Name, Input: c.Input}
		}
		list = append(list, a)
	}
	return combineActions(list)
}

// combineActions folds the calls of one reply into one action. A single
// call is itself. Several tool calls become a batch (first in Tool/Input,
// the rest in Also, order kept). complete or blocked among several, or
// more calls than a step may hold, is an invalid reply the model is told
// about — never a silently shortened batch.
func combineActions(list []core.Action) *core.Action {
	if len(list) == 0 {
		return nil
	}
	if len(list) == 1 {
		return &list[0]
	}
	if len(list) > core.MaxBatch {
		return &core.Action{Kind: core.ActInvalid,
			Reason: fmt.Sprintf("%d tool calls in one step, at most %d; split them over steps", len(list), core.MaxBatch)}
	}
	for _, a := range list {
		if a.Kind != core.ActTool {
			return &core.Action{Kind: core.ActInvalid,
				Reason: a.Kind + " must stand alone in a reply, not batched with tool calls"}
		}
		if len(a.Also) > 0 {
			return &core.Action{Kind: core.ActInvalid,
				Reason: "ask for each call once, as its own tool call, not nested in also"}
		}
	}
	out := list[0]
	for _, a := range list[1:] {
		out.Also = append(out.Also, core.ToolAsk{Tool: a.Tool, Input: a.Input})
	}
	return &out
}

// refused is a provider declining to answer. Asking again, elsewhere or a tier up
// would only spread the same request, so the task goes to its person.
func refused(why string) core.Action {
	if why = strings.TrimSpace(why); why == "" {
		why = "the provider refused to answer and gave no reason"
	}
	return core.Action{Kind: core.ActRefused, Reason: short(why)}
}

// said is the text of a message, which is where a refusal gives its reason.
func said(message json.RawMessage) string {
	var m struct {
		Content []struct{ Type, Text string }
	}
	json.Unmarshal(message, &m)
	var out []string
	for _, c := range m.Content {
		if c.Type == "text" {
			out = append(out, c.Text)
		}
	}
	return strings.Join(out, "\n")
}

// modelKind: what a model itself may answer with. A refusal is the provider's
// signal and is never taken from what a model wrote.
func modelKind(k string) bool {
	return k == core.ActTool || k == core.ActComplete || k == core.ActBlocked
}

// structured lists, per tool, the inputs that are not text.
func structured(t core.Task) map[string][]string {
	out := map[string][]string{
		"delegate":       {"tasks", "scope", "capabilities", "budget", "uncertain", "own_copy", "attempts"},
		core.ActComplete: {"evidence", "artifacts"},
	}
	for _, x := range core.ToolsFor(t) {
		var s struct {
			Properties map[string]struct{ Type any }
		}
		json.Unmarshal(x.Input, &s)
		for name, p := range s.Properties {
			if p.Type != nil && p.Type != "string" {
				out[x.Name] = append(out[x.Name], name)
			}
		}
	}
	return out
}

// unwrap takes an answer out of a layer {"input": {...}} around it. The CLI passed one
// on like that in one of 180 calls.
func unwrap(input json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(input, &m) != nil || len(m) != 1 || !bytes.HasPrefix(m["input"], []byte("{")) {
		return input
	}
	return m["input"]
}

// unquote undoes what a model does to the inputs of a tool whose types it was not
// told: a list or an object arrives as text holding JSON. Only the named fields
// are looked at, so text that happens to be JSON stays text.
func unquote(input json.RawMessage, names []string) json.RawMessage {
	var m map[string]json.RawMessage
	if len(names) == 0 || json.Unmarshal(input, &m) != nil {
		return input
	}
	changed := false
	for _, n := range names {
		var s string
		if json.Unmarshal(m[n], &s) == nil && json.Valid([]byte(s)) {
			m[n], changed = json.RawMessage(s), true
		}
	}
	if !changed {
		return input
	}
	b, err := json.Marshal(m)
	if err != nil {
		return input
	}
	return b
}

// readClaude interprets one run's output stream.
func readClaude(out []byte, fields map[string][]string, provider, failure string, now time.Time) (Reply, error) {
	var res *claudeResult
	var limit rateInfo
	var action, refusal *core.Action
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var line struct {
			Type    string          `json:"type"`
			Rate    rateInfo        `json:"rate_limit_info"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil {
			continue
		}
		switch line.Type {
		case "assistant":
			var m struct {
				StopReason string `json:"stop_reason"`
			}
			json.Unmarshal(line.Message, &m)
			if m.StopReason == "refusal" && refusal == nil {
				a := refused(said(line.Message))
				refusal = &a
			}
			if action == nil {
				action = parseCalls(line.Message, fields)
			}
		case "rate_limit_event":
			// Overage and rejection stick; a later "allowed" does not clear them.
			if !limit.IsUsingOverage && limit.Status != "rejected" {
				limit = line.Rate
			}
		case "result":
			res = new(claudeResult)
			if err := json.Unmarshal(sc.Bytes(), res); err != nil {
				return Reply{}, fmt.Errorf("claude: unreadable result: %w", err)
			}
		}
	}
	until := now.Add(unknownReset)
	if at := limit.ResetsAt; at > 0 {
		if at > 1e11 { // milliseconds
			at /= 1000
		}
		if x := time.Unix(int64(at), 0); x.After(now) {
			until = x
		}
	}
	paid := limit.IsUsingOverage || limit.RateLimitType == "overage"
	if res == nil {
		if limit.Status == "rejected" {
			return Reply{}, &Problem{Provider: provider, Until: until, Why: "plan limit reached (" + limit.RateLimitType + ")"}
		}
		if low := strings.ToLower(failure); strings.Contains(low, "not logged in") ||
			strings.Contains(low, "logged out") || strings.Contains(low, "authentication_error") {
			return Reply{}, &Problem{Provider: provider, Why: "logged out: " + short(failure), LoggedOut: true}
		}
		return Reply{}, fmt.Errorf("claude: no result (%s)", failure)
	}
	rep := Reply{Usage: core.Usage{TokensIn: res.Usage.In + res.Usage.Created + res.Usage.Read, TokensOut: res.Usage.OutToken, CostUSD: res.Cost, CacheRead: res.Usage.Read, CacheWrite: res.Usage.Created}}
	best := -1
	for name, u := range res.ModelUsage {
		if u.OutputTokens > best {
			rep.Model, rep.window, best = name, u.Window, u.OutputTokens
		}
	}
	if paid {
		rep.Rest = &Problem{Provider: provider, Until: until, Why: "plan limit passed; more calls would be billed as extra usage"}
	}
	switch {
	case res.APIError == "no_credential" || res.APIStatus == 401 || res.APIStatus == 403:
		return rep, &Problem{Provider: provider, Why: "logged out: " + short(res.Result), LoggedOut: true}
	case res.IsError && (limit.Status == "rejected" || strings.Contains(res.Result, "You've hit your")):
		return rep, &Problem{Provider: provider, Until: until, Why: short(res.Result)}
	case res.IsError && (res.APIStatus == 429 || res.APIStatus == 529 || res.APIStatus >= 500):
		// Overloaded or broken at their end, not the task's fault and not
		// the sign-in's: rest briefly so the next step of the chain runs.
		return rep, &Problem{Provider: provider, Until: now.Add(2 * time.Minute),
			Why: fmt.Sprintf("claude: %s (status %d)", short(res.Result), res.APIStatus)}
	case refusal != nil:
		rep.Action = *refusal
		return rep, nil
	case res.StopReason == "refusal":
		rep.Action = refused(res.Result)
		return rep, nil
	case res.Subtype == "error_max_budget_usd":
		rep.Action = core.Action{Kind: core.ActBudget, Reason: "stopped at the cost budget set for this task; a stronger model would only cost more, so it does not escalate"}
		return rep, nil
	case action != nil && (!res.IsError || res.Subtype == "error_max_turns"):
		rep.Action = *action
		return rep, nil
	case res.Subtype == "error_max_turns":
		rep.Action = core.Action{Kind: core.ActInvalid, Reason: "no action in the reply"}
		return rep, nil
	case res.IsError:
		return rep, fmt.Errorf("claude: %s %s (status %d)", res.Subtype, short(res.Result), res.APIStatus)
	}
	if err := json.Unmarshal(res.Structured, &rep.Action); err != nil || !modelKind(rep.Action.Kind) {
		rep.Action = core.Action{Kind: core.ActInvalid, Reason: "no structured action; text: " + short(res.Result)}
	}
	return rep, nil
}
