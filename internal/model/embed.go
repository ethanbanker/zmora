package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"zmora/internal/core"
)

// EmbedAtOnce is how many texts go into one request; EmbedBytes how much of each.
// Small embedding models read only a few hundred words.
const (
	EmbedAtOnce = 32
	EmbedBytes  = 1500
)

// Embed turns texts into numbers with the provider and model that Choose gave.
func (r *Router) Embed(ctx context.Context, profile string, req core.ModelRequested, texts []string) (out [][]float32, u core.Usage, err error) {
	r.mu.Lock()
	p, ok := r.cfg.Provider(req.Provider)
	key := r.secrets[p.ID]
	r.mu.Unlock()
	if !ok || !p.MayUse(profile) {
		return nil, u, fmt.Errorf("provider %q is not available to %s", req.Provider, profile)
	}
	k, _ := KindOf(p.Kind)
	if k.Speaks != speakOpenAI {
		return nil, u, fmt.Errorf("%s has no embedding models", p.Name)
	}
	cut := make([]string, len(texts))
	size := 0
	for i, t := range texts {
		cut[i] = core.Ends(t, EmbedBytes)
		size += len(cut[i])
	}
	body, _ := json.Marshal(map[string]any{"model": req.Model, "input": cut})
	ctx, done := context.WithTimeout(ctx, 2*time.Minute)
	defer done()
	began := r.now()
	resp, err := r.send(ctx, "POST", p.address()+"/embeddings", headersFor(k, key), body)
	if err != nil {
		var stop context.CancelCauseFunc = func(error) {}
		return nil, u, r.judge(ctx, p, req.Model, Reply{}, blame(p, req.Model, resp, err, r.now()), false, &stop)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	var a struct {
		Data []struct {
			Index     int
			Embedding []float32
		}
		Usage struct {
			In int `json:"prompt_tokens"`
		}
	}
	u = core.Usage{TokensIn: a.Usage.In, LatencyMS: r.now().Sub(began).Milliseconds()}
	if err != nil || json.Unmarshal(raw, &a) != nil {
		return nil, u, errors.New("the reply is not a list of embeddings")
	}
	if u.TokensIn = a.Usage.In; u.TokensIn == 0 {
		u.TokensIn = size / 3
	}
	if req.Billing == Metered {
		u.CostUSD = cost(u, req.Plan)
	}
	out = make([][]float32, len(texts))
	for _, d := range a.Data {
		if d.Index < 0 || d.Index >= len(out) || len(d.Embedding) == 0 || len(d.Embedding) != len(a.Data[0].Embedding) {
			return nil, u, errors.New("the embeddings do not fit the texts")
		}
		for _, x := range d.Embedding {
			if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
				return nil, u, errors.New("the embeddings have unusable numbers")
			}
		}
		out[d.Index] = d.Embedding
	}
	for _, v := range out {
		if v == nil {
			return nil, u, errors.New("a text got no embedding")
		}
	}
	return out, u, nil
}
