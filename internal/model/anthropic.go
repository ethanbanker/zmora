package model

import (
	"context"
	"encoding/json"
	"io"

	"zmora/internal/core"
)

// The newest Claude models refuse a forced tool call, so this asks for one and
// treats a reply without it as invalid.
func anthropicBody(t core.Task, req core.ModelRequested) ([]byte, error) {
	var tools []any
	for _, f := range toolList(t) {
		tools = append(tools, map[string]any{"name": f.name, "description": f.desc, "input_schema": f.input})
	}
	body := map[string]any{
		"model": req.Model, "max_tokens": req.MaxTokens, "tools": tools,
		// Parallel tool use is on: independent reads in one reply run
		// together, and core serializes anything that changes things.
		"tool_choice": map[string]any{"type": "auto", "disable_parallel_tool_use": false},
		// Tools come before this in the prompt, so both are cached.
		"system":   []any{map[string]any{"type": "text", "text": system(t, false), "cache_control": map[string]string{"type": "ephemeral"}}},
		"messages": []any{map[string]any{"role": "user", "content": blocks(t, map[string]string{"type": "ephemeral"}, callOneTool)}},
	}
	if req.Temperature != nil {
		body["temperature"] = *req.Temperature
	}
	switch req.Effort {
	case "":
	case "off":
		body["thinking"] = map[string]any{"type": "disabled"}
	default:
		body["output_config"] = map[string]any{"effort": req.Effort}
	}
	return json.Marshal(body)
}

func (r *Router) callAnthropic(ctx context.Context, p Provider, key string, t core.Task, req core.ModelRequested) (Reply, error) {
	body, err := anthropicBody(t, req)
	if err != nil {
		return Reply{}, err
	}
	k, _ := KindOf(p.Kind)
	resp, err := r.send(ctx, "POST", p.address()+"/messages", headersFor(k, key), body)
	if err != nil {
		return Reply{}, blame(p, req.Model, resp, err, r.now())
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	var m struct {
		Model      string
		StopReason string `json:"stop_reason"`
		Usage      struct {
			In    int `json:"input_tokens"`
			Write int `json:"cache_creation_input_tokens"`
			Read  int `json:"cache_read_input_tokens"`
			Out   int `json:"output_tokens"`
		}
	}
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return Reply{}, &unreachable{why: "the reply broke off", sent: true, onlyModel: true}
	}
	u := m.Usage
	rep := Reply{Model: m.Model, Usage: core.Usage{TokensIn: u.In + u.Write + u.Read, TokensOut: u.Out, CacheRead: u.Read, CacheWrite: u.Write}}
	switch a := parseCalls(raw, structured(t)); {
	case m.StopReason == "refusal":
		rep.Action = refused(said(raw))
	case m.StopReason == "max_tokens":
		rep.Action = cutOff(req.MaxTokens)
	case a != nil:
		rep.Action = *a
	default:
		rep.Action = core.Action{Kind: core.ActInvalid, Reason: noCall}
	}
	return rep, nil
}
