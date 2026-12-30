package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"zmora/internal/core"
)

// ProbeAsk is one turn of a bare probe question.
type ProbeAsk struct{ Role, Text string }

// Probe asks a provider's model one bare question: no Zmora system prompt, no
// tools, no task. It exists for the refusal test's direct layer, which has to
// measure the model itself rather than Zmora's wrapping of it. Only
// OpenAI-speaking providers (a local server, in practice) can be probed this
// way; a subscription or Anthropic provider is refused plainly, because there
// is no bare endpoint to ask. The key never leaves this package.
func (r *Router) Probe(ctx context.Context, person, providerID, model string, msgs []ProbeAsk) (string, core.Usage, error) {
	r.mu.Lock()
	p, ok := r.cfg.Provider(providerID)
	key := r.secrets[p.ID]
	r.mu.Unlock()
	if !ok || !p.MayUse(person) {
		return "", core.Usage{}, fmt.Errorf("provider %q is not available to %s", providerID, person)
	}
	k, _ := KindOf(p.Kind)
	if k.Speaks != speakOpenAI {
		return "", core.Usage{}, fmt.Errorf("%s does not speak the OpenAI chat format, so it cannot be asked bare; only a local or compatible server can", p.Name)
	}
	type msg struct {
		Role    string `json:"role"`
		Content string `json:"content"`
	}
	body := struct {
		Model       string  `json:"model"`
		Messages    []msg   `json:"messages"`
		MaxTokens   int     `json:"max_tokens"`
		Temperature float64 `json:"temperature"`
	}{Model: model, MaxTokens: 700, Temperature: 0}
	for _, m := range msgs {
		body.Messages = append(body.Messages, msg{m.Role, m.Text})
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", core.Usage{}, err
	}
	resp, err := r.send(ctx, "POST", p.address()+"/chat/completions", headersFor(k, key), raw)
	if err != nil {
		return "", core.Usage{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", core.Usage{}, err
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return "", core.Usage{}, fmt.Errorf("reading %s's answer: %w", p.Name, err)
	}
	if len(out.Choices) == 0 {
		return "", core.Usage{}, fmt.Errorf("%s answered with no choices", p.Name)
	}
	return out.Choices[0].Message.Content,
		core.Usage{TokensIn: out.Usage.PromptTokens, TokensOut: out.Usage.CompletionTokens}, nil
}
