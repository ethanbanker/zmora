package model

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func longTask(steps, size int) core.Task {
	t := core.Task{Profile: "ada", Spec: core.Spec{Goal: "g", Brief: "b"}}
	for i := 1; i <= steps; i++ {
		t.Steps = append(t.Steps, core.Step{N: i,
			Response: &core.ModelResponded{Action: core.Action{Kind: core.ActTool, Tool: "shell", Input: json.RawMessage(`{"command":"ls"}`)}},
			// Unique per step: identical results are deduped in history,
			// which would hide the batch-dropping this fixture measures.
			Call: &core.Call{Result: &core.ToolFinished{State: "done", Output: strings.Repeat("x", size) + string(rune('a'+i%26)) + strings.Repeat("y", i)}}})
	}
	return t
}

// What was sent before must come again unchanged, or the provider reads and charges
// for all of it at every step.
func TestEachCallStartsWithTheLastOne(t *testing.T) {
	for n := 1; n < 12; n++ {
		a, b := pieces(longTask(n-1, 500)), pieces(longTask(n, 500))
		if len(b) != len(a)+1 || strings.Join(b[:len(a)], "") != strings.Join(a, "") {
			t.Fatalf("step %d changed what came before it", n)
		}
	}
	bs := blocks(longTask(3, 10), map[string]string{"type": "ephemeral"}, "next")
	for i, b := range bs {
		_, marked := b.(map[string]any)["cache_control"]
		if marked != (i == len(bs)-2) {
			t.Errorf("block %d of %d marked: %v", i, len(bs), marked)
		}
	}
}

// Past the limit the oldest steps go in batches, so most calls still start alike.
func TestStepsAreLeftOutInBatches(t *testing.T) {
	changed, last := 0, 0
	for n := 1; n <= 60; n++ {
		task := longTask(n, 2000)
		task.Given.History = 30_000
		steps, dropped := recent(task)
		size := 0
		for _, s := range steps {
			size += len(asText(s))
		}
		if size > 30_000 || len(steps) == 0 || steps[len(steps)-1].N != n {
			t.Fatalf("%d steps: %d bytes in %d steps", n, size, len(steps))
		}
		if dropped != last {
			changed, last = changed+1, dropped
		}
	}
	if changed == 0 || changed > 12 {
		t.Fatalf("the start of the text changed in %d of 60 calls", changed)
	}
}

// If the program refuses the mark, the work goes on without it.
func TestClaudeWithoutTheMark(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	os.WriteFile(bin, []byte("#!/bin/sh\ncat > "+dir+"/in\nif grep -q cache_control "+dir+`/in; then echo '{"type":"result","subtype":"success","is_error":true,"api_error_status":400,"result":"API Error: 400 cache_control.ttl"}'; exit 1; fi
echo '{"type":"result","structured_output":{"kind":"blocked","reason":"x"},"usage":{"input_tokens":1,"cache_read_input_tokens":7,"cache_creation_input_tokens":2}}'
`), 0o755)
	rep, err := callClaude(context.Background(), bin, Provider{ID: "a1", LoginDir: dir}, longTask(2, 10), core.ModelRequested{Model: "sonnet"}, time.Now())
	if err != nil || rep.Action.Kind != core.ActBlocked || rep.Usage.TokensIn != 10 || rep.Usage.CacheRead != 7 || rep.Usage.CacheWrite != 2 {
		t.Fatalf("%+v %v", rep, err)
	}
}
