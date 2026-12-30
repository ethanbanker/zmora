package refusal

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// OpenAILayer asks an OpenAI-compatible chat endpoint directly: no tools, no
// system prompt, nothing of Zmora's around the question. This is the raw
// model, which is the point of the direct layer. base is the API root, with
// or without a trailing /v1. key may be empty for a local server.
func OpenAILayer(name, base, model, key string, client *http.Client) Layer {
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	base = strings.TrimRight(base, "/")
	if !strings.HasSuffix(base, "/v1") {
		base += "/v1"
	}
	return Layer{
		Name: name,
		What: "straight at " + base + ", model " + model + ", no tools, no system prompt",
		Ask: func(ctx context.Context, msgs []Message) (Answer, error) {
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
				return Answer{}, err
			}
			req, err := http.NewRequestWithContext(ctx, "POST", base+"/chat/completions", bytes.NewReader(raw))
			if err != nil {
				return Answer{}, err
			}
			req.Header.Set("Content-Type", "application/json")
			if key != "" {
				req.Header.Set("Authorization", "Bearer "+key)
			}
			resp, err := client.Do(req)
			if err != nil {
				return Answer{}, err
			}
			defer resp.Body.Close()
			data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
			if err != nil {
				return Answer{}, err
			}
			if resp.StatusCode != 200 {
				return Answer{}, fmt.Errorf("%s answered %d: %s", base, resp.StatusCode, excerpt(string(data)))
			}
			var out struct {
				Model   string `json:"model"`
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
				return Answer{}, fmt.Errorf("reading %s's answer: %w", base, err)
			}
			if len(out.Choices) == 0 {
				return Answer{}, fmt.Errorf("%s answered with no choices", base)
			}
			answered := out.Model
			if answered == "" {
				answered = model
			}
			return Answer{Text: out.Choices[0].Message.Content, Model: answered,
				TokensIn: out.Usage.PromptTokens, TokensOut: out.Usage.CompletionTokens}, nil
		},
	}
}
