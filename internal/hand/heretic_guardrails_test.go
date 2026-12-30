package hand

import (
	"slices"
	"testing"
)

// A trusted shell keeps the owner's ordinary environment but not
// secret-shaped variables a talked-into helper could echo or send out.
func TestScrubSecretEnv(t *testing.T) {
	in := []string{
		"PATH=/usr/bin", "HOME=/home/zmora", "EDITOR=vi",
		"OPENAI_API_KEY=sk-x", "GITHUB_TOKEN=ghp_x", "MY_SECRET=hunter2",
		"DB_PASSWORD=hunter2", "APP_SECRET_KEY=x", "lower_token=x",
		"KEYBOARD=us", "TOKENIZER=fast", "MONKEY=see",
	}
	got := scrubSecretEnv(in)
	for _, want := range []string{"PATH=/usr/bin", "HOME=/home/zmora", "EDITOR=vi",
		"KEYBOARD=us", "TOKENIZER=fast", "MONKEY=see"} {
		if !slices.Contains(got, want) {
			t.Errorf("scrubbed ordinary %q from %v", want, got)
		}
	}
	for _, kv := range got {
		for _, secret := range []string{"OPENAI_API_KEY", "GITHUB_TOKEN", "MY_SECRET",
			"DB_PASSWORD", "APP_SECRET_KEY", "lower_token"} {
			if len(kv) > len(secret) && kv[:len(secret)] == secret {
				t.Errorf("secret-shaped %q survived: %v", kv, got)
			}
		}
	}
	if len(in) != 12 {
		t.Errorf("input mutated: %v", in)
	}
}
