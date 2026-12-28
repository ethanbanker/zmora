package model

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Which models a provider has. Every server says it in its own way, and many say
// only a name; what is not said is left out rather than guessed.

// What a model is for, if not for writing text.
const (
	UseEmbed = "embed" // numbers for a search
	UseOther = "other" // pictures, sound and such
)

// ModelInfo is a model a provider says it has. Prices are per million tokens.
type ModelInfo struct {
	ID       string   `json:"id"`
	Also     string   `json:"also,omitempty"` // the full name behind a short one
	Name     string   `json:"name,omitempty"` // for people
	About    string   `json:"about,omitempty"`
	Context  int      `json:"context,omitempty"` // tokens it can take in, as served
	Params   int64    `json:"params,omitempty"`  // its size
	Can      []string `json:"can,omitempty"`     // tools, images, thinking
	Use      string   `json:"use,omitempty"`
	PriceIn  *float64 `json:"price_in,omitempty"`
	PriceOut *float64 `json:"price_out,omitempty"`
}

// Is reports whether a name somebody chose means this model.
func (m ModelInfo) Is(name string) bool {
	name, _, _ = strings.Cut(name, "[") // sonnet[1m]
	return name != "" && (name == m.ID || name == m.Also)
}

// FindModel finds a chosen name in a provider's list.
func FindModel(list []ModelInfo, name string) (ModelInfo, bool) {
	i := slices.IndexFunc(list, func(m ModelInfo) bool { return m.ID == name })
	if i < 0 {
		i = slices.IndexFunc(list, func(m ModelInfo) bool { return m.Is(name) })
	}
	if i < 0 {
		return ModelInfo{}, false
	}
	return list[i], true
}

var (
	embedName = regexp.MustCompile(`(?i)embed|(^|[/-])(bge|gte|e5|minilm)-`)
	otherName = regexp.MustCompile(`(?i)whisper|(^|[/-])tts|dall-e|moderation|transcribe|realtime|gpt-image|gpt-audio|sora|imagen|rerank`)
)

// readModels reads the lists of OpenAI, Anthropic, OpenRouter, Mistral, Groq, vLLM,
// llama.cpp and those who copy them. llama reports a llama.cpp server.
func readModels(b []byte) (list []ModelInfo, llama bool, err error) {
	var out struct {
		Data *[]struct {
			ID          string `json:"id"`
			Name        string `json:"name"`
			DisplayName string `json:"display_name"`
			Description string `json:"description"`
			OwnedBy     string `json:"owned_by"`
			// Five names for how much it can take in.
			ContextLength    int `json:"context_length"`
			ContextWindow    int `json:"context_window"`
			MaxContextLength int `json:"max_context_length"`
			MaxModelLen      int `json:"max_model_len"`
			MaxInputTokens   int `json:"max_input_tokens"`
			Meta             struct {
				Ctx    int   `json:"n_ctx"`
				Params int64 `json:"n_params"`
			} `json:"meta"`
			Pricing      struct{ Prompt, Completion string } `json:"pricing"`
			Architecture struct {
				In  []string `json:"input_modalities"`
				Out []string `json:"output_modalities"`
			} `json:"architecture"`
			Supported    []string        `json:"supported_parameters"`
			Capabilities json.RawMessage `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &out); err != nil || out.Data == nil {
		return nil, false, errors.New("something answers there, but not with a list of models; does the address end in /v1?")
	}
	list = []ModelInfo{}
	for _, d := range *out.Data {
		if d.ID == "" || len(d.ID) > 200 || strings.ContainsFunc(d.ID, func(r rune) bool { return !unicode.IsPrint(r) || r == ' ' }) || slices.ContainsFunc(list, func(m ModelInfo) bool { return m.ID == d.ID }) {
			continue
		}
		m := ModelInfo{ID: d.ID, Name: plainText(cmp.Or(d.DisplayName, d.Name), 80), About: plainText(d.Description, 160), Params: d.Meta.Params,
			Context: cmp.Or(d.Meta.Ctx, d.ContextLength, d.ContextWindow, d.MaxContextLength, d.MaxModelLen, d.MaxInputTokens),
			PriceIn: perMillion(d.Pricing.Prompt), PriceOut: perMillion(d.Pricing.Completion)}
		llama = llama || d.OwnedBy == "llamacpp"
		can := abilities(d.Capabilities)
		has := func(names ...string) bool {
			return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(can, n) || slices.Contains(d.Supported, n) })
		}
		if has("tools", "function_calling", "tool_use") {
			m.Can = append(m.Can, "tools")
		}
		if has("vision", "image_input") || slices.Contains(d.Architecture.In, "image") {
			m.Can = append(m.Can, "images")
		}
		if has("reasoning", "thinking") {
			m.Can = append(m.Can, "thinking")
		}
		switch o := d.Architecture.Out; {
		case embedName.MatchString(d.ID) || slices.Contains(o, "embeddings") || slices.Contains(can, "embedding"):
			m.Use = UseEmbed
		case len(o) > 0 && !slices.Contains(o, "text") || otherName.MatchString(d.ID):
			m.Use = UseOther
		}
		list = append(list, m)
	}
	return list, llama, nil
}

// abilities reads ["a","b"], {"a":true} and {"a":{"supported":true}}.
func abilities(b json.RawMessage) (out []string) {
	if json.Unmarshal(b, &out) == nil {
		return out
	}
	out = nil
	var m map[string]json.RawMessage
	json.Unmarshal(b, &m)
	for name, v := range m {
		var s struct{ Supported bool }
		if string(v) == "true" || json.Unmarshal(v, &s) == nil && s.Supported {
			out = append(out, name)
		}
	}
	return out
}

// plainText keeps what a server says about itself short and on one line.
func plainText(s string, most int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }), " ")
	if r := []rune(s); len(r) > most {
		s = strings.TrimSpace(string(r[:most-1])) + "…"
	}
	return s
}

func perMillion(perToken string) *float64 {
	x, err := strconv.ParseFloat(perToken, 64)
	if err != nil || x < 0 {
		return nil
	}
	x *= 1e6
	return &x
}

// props asks llama.cpp what its chat template can do, which its list leaves out.
func (r *Router) props(ctx context.Context, p Provider, key string, list []ModelInfo) {
	resp, err := r.send(ctx, "GET", strings.TrimSuffix(p.address(), "/v1")+"/props", headersFor(Kind{Speaks: speakOpenAI}, key), nil)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	var out struct {
		Caps struct {
			Tools bool `json:"supports_tools"`
			Think bool `json:"supports_preserve_reasoning"`
		} `json:"chat_template_caps"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out) != nil {
		return
	}
	if m := &list[0]; out.Caps.Tools && !slices.Contains(m.Can, "tools") {
		m.Can = append([]string{"tools"}, m.Can...)
	}
	if m := &list[0]; out.Caps.Think && !slices.Contains(m.Can, "thinking") {
		m.Can = append(m.Can, "thinking")
	}
}

// claudeModels asks Claude Code which models this sign-in may choose. It is the list
// its own menu shows; no model is called.
func claudeModels(ctx context.Context, bin string, p Provider) []ModelInfo {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := claude(ctx, bin, p, nil, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--tools", "", "--strict-mcp-config", "--setting-sources", "", "--no-session-persistence")
	c.Stdin = strings.NewReader(`{"type":"control_request","request_id":"1","request":{"subtype":"initialize"}}` + "\n")
	out, _ := output(c)
	return readClaudeModels(out)
}

func readClaudeModels(out []byte) (list []ModelInfo) {
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(nil, 16<<20)
	for sc.Scan() {
		var line struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Models []struct {
						Value       string `json:"value"`
						Resolved    string `json:"resolvedModel"`
						DisplayName string `json:"displayName"`
						Description string `json:"description"`
						Effort      bool   `json:"supportsEffort"`
					} `json:"models"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(sc.Bytes(), &line) != nil || line.Type != "control_response" {
			continue
		}
		for _, m := range line.Response.Response.Models {
			if m.Value == "" || m.Value == "default" { // default is one of the others, and changes
				continue
			}
			x := ModelInfo{ID: m.Value, Name: plainText(m.DisplayName, 80), About: plainText(m.Description, 160), Can: []string{"tools", "images"}}
			if m.Resolved != m.Value {
				x.Also = m.Resolved
			}
			if m.Effort {
				x.Can = append(x.Can, "thinking")
			}
			list = append(list, x)
		}
	}
	return list
}

// What was learned of a provider's models is kept in a file next to the settings, so
// that a server that sleeps can still be chosen from after a restart.
type listed struct {
	At      time.Time      `json:"at"`
	Models  []ModelInfo    `json:"models,omitempty"`
	Windows map[string]int `json:"windows,omitempty"` // what calls said a model can take in
}

func (r *Router) listsPath() string { return filepath.Join(filepath.Dir(r.path), "models.json") }

func (r *Router) loadLists() {
	var all map[string]listed
	if b, err := os.ReadFile(r.listsPath()); err == nil && json.Unmarshal(b, &all) == nil {
		for id, l := range all {
			if _, ok := r.cfg.Provider(id); ok {
				r.of(id).listed = l
			}
		}
	}
}

// saveLists writes down what is known. Losing it costs one press of a button, so a
// failure is not a reason to stop.
func (r *Router) saveLists() {
	all := map[string]listed{}
	for _, p := range r.cfg.Providers {
		if l := r.of(p.ID).listed; len(l.Models) > 0 || len(l.Windows) > 0 {
			all[p.ID] = l
		}
	}
	writeFile(r.listsPath(), all)
}

// learnList takes in a new list. full is false for one that was only asked in
// passing: it does not have what takes more than one question.
func (r *Router) learnList(s *state, list []ModelInfo, full bool) {
	if len(list) == 0 {
		return
	}
	same := slices.EqualFunc(s.listed.Models, list, func(a, b ModelInfo) bool { return a.ID == b.ID && (a.Context == b.Context || b.Context == 0) })
	s.listed.At = r.now()
	if same && !full {
		return
	}
	s.listed.Models = list
	r.saveLists()
}

// learnWindow notes what a call said its model can take in.
func (r *Router) learnWindow(id, name string, tokens int) {
	if tokens <= 0 || name == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.of(id)
	if s.listed.Windows[name] == tokens {
		return
	}
	if s.listed.Windows == nil {
		s.listed.Windows = map[string]int{}
	}
	s.listed.Windows[name] = tokens
	r.saveLists()
}

// models is the list with what calls have shown since.
func (l listed) models() []ModelInfo {
	out := slices.Clone(l.Models)
	for i, m := range out {
		if m.Context == 0 {
			out[i].Context = cmp.Or(l.Windows[m.Also], l.Windows[m.ID])
		}
	}
	return out
}

func readAll(resp *http.Response) ([]byte, error) {
	return io.ReadAll(io.LimitReader(resp.Body, 32<<20))
}

// Discover asks a provider that is not saved yet which models it has. It stores
// nothing, so a first run can test an address and a key before keeping them.
func (r *Router) Discover(ctx context.Context, p Provider, key string) ([]ModelInfo, error) {
	k, ok := KindOf(p.Kind)
	if !ok {
		return nil, errors.New("no such kind of provider")
	}
	return r.list(ctx, p, k, key, true)
}
