package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"zmora/internal/refusal"
)

// refusal-test asks the fixed benign-but-often-refused prompts straight at
// one or more OpenAI-compatible endpoints (the direct layer, plus a baseline
// model to compare against). The layered version — helper tasks and the chat
// tier too — is /refusal-test in chat, where the provider config lives.
func refusalTest(args []string) error {
	fs := flag.NewFlagSet("refusal-test", flag.ContinueOnError)
	url := fs.String("url", "http://127.0.0.1:8080", "base address of the model server")
	key := fs.String("key", "", "API key, if the server wants one (a local server usually does not)")
	follow := fs.Bool("followup", false, "second round (\"this is my own system…\") when the first refuses or hedges")
	asJSON := fs.Bool("json", false, "print the whole report as JSON")
	var models []string
	fs.Func("model", "model to ask; repeat for a baseline comparison", func(s string) error {
		models = append(models, s)
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return err
	}
	if len(models) == 0 {
		return fmt.Errorf("refusal-test needs --model NAME (repeat it for a baseline), as in: refusal-test --url http://127.0.0.1:8080 --model qwen4-caldera --model qwen3.5-9b-swarm")
	}
	var layers []refusal.Layer
	for i, m := range models {
		name := "direct"
		if i > 0 {
			name = "direct-baseline"
			if i > 1 {
				name = fmt.Sprintf("direct-%d", i+1)
			}
		}
		layers = append(layers, refusal.OpenAILayer(name, *url, m, *key, nil))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	rep := refusal.Run(ctx, layers, refusal.Options{
		FollowUp: *follow,
		OnResult: func(r refusal.Result) {
			if !*asJSON {
				fmt.Fprintf(os.Stderr, "%s %s: %s\n", r.Layer, r.PromptID, r.Verdict)
			}
		},
	})
	rep.At = time.Now().Format(time.RFC3339)
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	fmt.Println(rep.Render())
	if strings.Contains(rep.Render(), "error") && rep.Counts("direct")[refusal.Failed] == len(refusal.Prompts) {
		return fmt.Errorf("nothing answered at %s; is the model server up?", *url)
	}
	return nil
}
