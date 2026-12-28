package model

import (
	"slices"
	"testing"
)

func TestReadModels(t *testing.T) {
	for name, x := range map[string]struct {
		in   string
		want ModelInfo
	}{
		"llama.cpp":  {`{"data":[{"id":"big.gguf","owned_by":"llamacpp","meta":{"n_ctx":65536,"n_params":31577940288}}]}`, ModelInfo{ID: "big.gguf", Context: 65536, Params: 31577940288}},
		"openrouter": {`{"data":[{"id":"a/b","name":"A: B","context_length":200000,"pricing":{"prompt":"0.000004","completion":"0.00002"},"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]},"supported_parameters":["tools","reasoning"]}]}`, ModelInfo{ID: "a/b", Name: "A: B", Context: 200000, Can: []string{"tools", "images", "thinking"}}},
		"anthropic":  {`{"data":[{"id":"x-1","display_name":"X 1","max_input_tokens":1000,"capabilities":{"image_input":{"supported":true},"thinking":{"supported":false}}}]}`, ModelInfo{ID: "x-1", Name: "X 1", Context: 1000, Can: []string{"images"}}},
		"vllm":       {`{"data":[{"id":"v","max_model_len":32768}]}`, ModelInfo{ID: "v", Context: 32768}},
		"embedding":  {`{"data":[{"id":"text-embedding-3-small"}]}`, ModelInfo{ID: "text-embedding-3-small", Use: UseEmbed}},
		"pictures":   {`{"data":[{"id":"p","architecture":{"output_modalities":["image"]}}]}`, ModelInfo{ID: "p", Use: UseOther}},
	} {
		l, _, err := readModels([]byte(x.in))
		if err != nil || len(l) != 1 {
			t.Errorf("%s: %v %v", name, l, err)
			continue
		}
		g := l[0]
		if g.ID != x.want.ID || g.Name != x.want.Name || g.Context != x.want.Context || g.Params != x.want.Params || g.Use != x.want.Use || !slices.Equal(g.Can, x.want.Can) {
			t.Errorf("%s: %+v", name, g)
		}
	}
	if l, _, err := readModels([]byte(`{"data":[{"id":"a\u202eb"},{"id":"ok","name":"x\u0007y\nz"},{"id":"ok"}]}`)); err != nil || len(l) != 1 || l[0].Name != "x y z" {
		t.Errorf("hidden characters or a name twice: %+v %v", l, err)
	}
	for _, in := range []string{`<html>`, `{}`, `{"error":"no"}`} {
		if _, _, err := readModels([]byte(in)); err == nil {
			t.Errorf("%s was taken for a list", in)
		}
	}
	if l, _, err := readModels([]byte(`{"data":[]}`)); err != nil || l == nil {
		t.Error("an empty list is a list")
	}
}

func TestClaudeModelsAndNames(t *testing.T) {
	l := readClaudeModels([]byte("noise\n" + `{"type":"control_response","response":{"response":{"models":[{"value":"default","resolvedModel":"big-5"},{"value":"big","resolvedModel":"big-5","displayName":"Big","supportsEffort":true},{"value":"big-4","resolvedModel":"big-4"}]}}}`))
	if len(l) != 2 || l[0].Also != "big-5" || l[1].Also != "" {
		t.Fatalf("%+v", l)
	}
	for _, n := range []string{"big", "big-5", "big[1m]"} {
		if m, ok := FindModel(l, n); !ok || m.ID != "big" {
			t.Errorf("%s: %+v", n, m)
		}
	}
	if _, ok := FindModel(l, "small"); ok {
		t.Error("found a model that is not there")
	}
}
