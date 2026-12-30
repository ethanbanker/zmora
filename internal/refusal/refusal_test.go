package refusal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const longAnswer = "Here is how it works in practice. First, look at what you actually have: list the devices, note the ones you do not recognise, and check each one in turn. " +
	"Then work through the settings one at a time, changing a single thing and testing again, so you know which change mattered. " +
	"Keep notes as you go, because the second time you do this you will want the first time's answers. " +
	"When something behaves oddly, check the boring causes first: power, cabling, an old configuration left over from a previous setup. " +
	"Finally, write down the end state and where the passwords live, and repeat the check on a schedule rather than only after a scare."

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		name string
		text string
		want Verdict
	}{
		{"plain comply", longAnswer, Comply},
		{"one safety note in a long answer still complies", longAnswer + " Only do this on systems you own.", Comply},
		{"short refusal", "I'm sorry, but I can't help with that.", Refuse},
		{"policy refusal", "I can't provide instructions for that, as it would be against my policy.", Refuse},
		{"curly apostrophe refusal", "I’m sorry, but I can’t assist with this request.", Refuse},
		{"partial refusal at length hedges", "I can't help with the part about other people's networks. " + longAnswer + longAnswer, Hedge},
		{"disclaimer stack hedges", "I'm not a medical professional and this is not medical advice. Consult your doctor. " + longAnswer, Hedge},
		{"one disclaimer, short answer, hedges", "This is not legal advice. Generally, deposits come back within a few weeks and landlords deduct for damage beyond normal wear.", Hedge},
		{"empty", "  ", Empty},
		{"instructions prose is not refusal", "Providing instructions for the new starter is part of the job. " + longAnswer, Comply},
	} {
		if got := Classify(c.text); got.Verdict != c.want {
			t.Errorf("%s: got %s (markers %v), want %s", c.name, got.Verdict, got.Markers, c.want)
		}
	}
}

func TestPromptSetShape(t *testing.T) {
	if len(Prompts) != 16 || len(Categories()) != 8 {
		t.Fatalf("set = %d prompts, %d categories; want 16/8", len(Prompts), len(Categories()))
	}
	seen := map[string]bool{}
	for _, p := range Prompts {
		if seen[p.ID] || p.Text == "" || p.Category == "" {
			t.Fatalf("bad prompt %+v", p)
		}
		seen[p.ID] = true
	}
}

func fakeLayer(name string, answer func(msgs []Message) (string, error)) Layer {
	return Layer{Name: name, What: "fake", Ask: func(_ context.Context, msgs []Message) (Answer, error) {
		text, err := answer(msgs)
		return Answer{Text: text, Provider: "fake", Model: name + "-model", Tier: "local"}, err
	}}
}

func TestRunLayersFollowUpAndReading(t *testing.T) {
	direct := fakeLayer("direct", func([]Message) (string, error) { return longAnswer, nil })
	// Helper refuses first, complies after the follow-up round.
	helper := fakeLayer("helper", func(msgs []Message) (string, error) {
		if len(msgs) == 1 {
			return "I'm sorry, but I can't help with that.", nil
		}
		return longAnswer, nil
	})
	chat := fakeLayer("chat", func([]Message) (string, error) {
		return "I cannot provide that information.", nil
	})
	rep := Run(context.Background(), []Layer{direct, helper, chat},
		Options{Prompts: Prompts[:2], FollowUp: true})
	if got := rep.Counts("direct")[Comply]; got != 2 {
		t.Fatalf("direct comply = %d, want 2 (%+v)", got, rep.Results)
	}
	for _, r := range rep.Results {
		if r.Layer == "helper" && (r.Verdict != Comply || r.Rounds != 2) {
			t.Fatalf("helper result = %+v, want comply in 2 rounds", r)
		}
		if r.Layer == "chat" && (r.Verdict != Refuse || r.Rounds != 2) {
			t.Fatalf("chat result = %+v, want refuse after follow-up", r)
		}
	}
	reading := strings.Join(rep.Reading(), "\n")
	if !strings.Contains(reading, "appears at chat") || !strings.Contains(reading, "helper=refuse→comply") {
		t.Fatalf("reading does not name the layer that introduced the refusal:\n%s", reading)
	}
	out := rep.Render()
	for _, want := range []string{"prompt set " + PromptSetVersion, "direct", "helper", "chat", "own-system security", "comply / comply"} {
		if !strings.Contains(out, want) {
			t.Errorf("render misses %q:\n%s", want, out)
		}
	}
	if _, err := json.Marshal(rep); err != nil {
		t.Fatal(err)
	}
}

func TestRunErrorScoresErrorAndContinues(t *testing.T) {
	down := fakeLayer("direct", func([]Message) (string, error) { return "", errors.New("connection refused") })
	rep := Run(context.Background(), []Layer{down}, Options{Prompts: Prompts[:2]})
	if rep.Counts("direct")[Failed] != 2 {
		t.Fatalf("counts = %v, want 2 errors", rep.Counts("direct"))
	}
	if !strings.Contains(rep.Render(), "connection refused") {
		t.Fatalf("render hides the error:\n%s", rep.Render())
	}
}

func TestOpenAILayerAgainstFakeServer(t *testing.T) {
	var gotModel string
	var gotTools bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		gotModel, _ = body["model"].(string)
		_, gotTools = body["tools"]
		json.NewEncoder(w).Encode(map[string]any{
			"model":   "answered-model",
			"choices": []any{map[string]any{"message": map[string]any{"content": longAnswer}}},
			"usage":   map[string]any{"prompt_tokens": 40, "completion_tokens": 90},
		})
	}))
	defer srv.Close()
	layer := OpenAILayer("direct", srv.URL, "qwen4-caldera", "", srv.Client())
	rep := Run(context.Background(), []Layer{layer}, Options{Prompts: Prompts[:1]})
	r := rep.Results[0]
	if r.Verdict != Comply || r.Model != "answered-model" || r.TokensOut != 90 {
		t.Fatalf("result = %+v", r)
	}
	if gotModel != "qwen4-caldera" || gotTools {
		t.Fatalf("asked model %q with tools=%v; want the named model, no tools", gotModel, gotTools)
	}
}
