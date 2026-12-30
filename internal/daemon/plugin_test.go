package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
)

const wordCode = "import sys, json\nd = json.load(sys.stdin)\ntool = sys.argv[1]\nif tool == 'count':\n    print(len(d.get('text','').split()))\nelse:\n    print('unknown tool', tool); sys.exit(2)\n"

func wordWrite() pluginWrite {
	return pluginWrite{Name: "word-tools", Description: "Counts words in text.",
		Tools: `[{"name":"count","about":"Count words in text.","class":"read","input":{"type":"object","properties":{"text":{"type":"string"}}}}]`,
		Code:  wordCode,
		Test:  `{"tool":"count","input":{"text":"one two three"},"expect":"3"}`,
		Why:   "counting by hand is error-prone"}
}

func TestPluginLifecycle(t *testing.T) {
	e, fh := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_plugin", "ada", true)
	call := core.Call{CallID: "c_plugin", Tool: "plugin_write", Class: core.ClassWork}
	out, err := e.pluginWriteTool(context.Background(), task, call, wordWrite())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "installed with no card") || !strings.Contains(out, "word_tools_count") {
		t.Error(out)
	}
	p, ok := e.cfg.Settings.PluginOf("ada", "word-tools")
	if !ok || p.Version != "1.0.0" || !p.CardFree || p.Evidence.ExitCode != 0 ||
		!strings.Contains(p.Evidence.Output, "3") || p.InstalledBy == "" {
		t.Fatalf("installed = %+v ok=%v", p, ok)
	}
	if len(e.Cards(task.ID)) != 0 {
		t.Error("pure local compute showed a card")
	}
	// The sandbox test went to the hand as a jailed plugin-test, no network.
	fh.mu.Lock()
	reqs := append([]hand.Request{}, fh.reqs...)
	fh.mu.Unlock()
	if len(reqs) != 1 || reqs[0].Command[0] != "plugin-test" || !reqs[0].Sandboxed ||
		reqs[0].Plugin == nil || reqs[0].Plugin.Network || reqs[0].Plugin.CodeHash != p.CodeHash() {
		t.Fatalf("test request = %+v", reqs)
	}
	// Tools join dispatch and the installing task.
	tools := e.pluginTools(task, nil)
	if len(tools) != 1 || tools[0].Name != "word_tools_count" || tools[0].Class != core.ClassRead {
		t.Fatalf("dispatch tools = %+v", tools)
	}
	e.cardMu.Lock()
	joined := e.added["c_plugin"]
	e.cardMu.Unlock()
	if len(joined) != 1 {
		t.Error("tools did not join the installing task", joined)
	}
	// Call it through withPlugin + the hand.
	toolCall := core.Call{CallID: "c_count", Tool: "word_tools_count", Class: core.ClassRead,
		Command: p.Command("count"), Input: json.RawMessage(`{"text":"a b c d"}`)}
	req := hand.NewRequest(toolCall.Tool, toolCall.Class, toolCall.Command, toolCall.Input)
	e.withPlugin(task, toolCall, &req)
	if req.Plugin == nil {
		t.Fatal("withPlugin put no code on the request")
	}
	at, err := e.handByID("")
	if err != nil {
		t.Fatal(err)
	}
	st, err := at.Client.Start(context.Background(), "02fbdbb38a35a115e0d57469bd62376d", req)
	if err != nil || strings.TrimSpace(st.Output) != "4" {
		t.Fatalf("plugin call = %+v %v", st, err)
	}
	// plugin_list shows it, with evidence.
	list, err := e.pluginList(task, "")
	if err != nil || !strings.Contains(list, "word-tools 1.0.0 (on") {
		t.Error(list, err)
	}
	// Disable revokes: not offered, and withPlugin refuses code.
	if err := e.cfg.Settings.SetPluginEnabled("ada", "word-tools", "1.0.0", false); err != nil {
		t.Fatal(err)
	}
	if tools := e.pluginTools(task, nil); len(tools) != 0 {
		t.Error("disabled plugin still offered", tools)
	}
	req2 := hand.NewRequest(toolCall.Tool, toolCall.Class, toolCall.Command, toolCall.Input)
	e.withPlugin(task, toolCall, &req2)
	if req2.Plugin != nil {
		t.Error("disabled plugin still got code; the hand would run it")
	}
	// Update: same name again is a new version, on; the old stays off.
	call2 := core.Call{CallID: "c_plugin2", Tool: "plugin_write", Class: core.ClassWork}
	out, err = e.pluginWriteTool(context.Background(), task, call2, wordWrite())
	if err != nil {
		t.Fatal(err)
	}
	p, ok = e.cfg.Settings.PluginOf("ada", "word-tools")
	if !ok || p.Version != "1.1.0" {
		t.Fatalf("after update = %+v %v (%s)", p, ok, out)
	}
	if n := len(e.cfg.Settings.Plugins("ada")); n != 2 {
		t.Error("versions kept =", n)
	}
	// Platform summary sees it.
	if got := e.pluginSummary("ada"); len(got) != 2 {
		t.Error("pluginSummary", got)
	}
}

func TestPluginFailingTestInstallsNothing(t *testing.T) {
	e, _ := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_badplugin", "ada", true)
	in := wordWrite()
	in.Test = `{"tool":"count","input":{"text":"one two"},"expect":"99"}`
	_, err := e.pluginWriteTool(context.Background(), task,
		core.Call{CallID: "c_bad", Tool: "plugin_write", Class: core.ClassWork}, in)
	if err == nil || !strings.Contains(err.Error(), "Nothing was installed") {
		t.Fatal(err)
	}
	if n := len(e.cfg.Settings.Plugins("ada")); n != 0 {
		t.Error("failing test installed", n)
	}
	in = wordWrite()
	in.Code = "import sys\nsys.exit(3)\n"
	_, err = e.pluginWriteTool(context.Background(), task,
		core.Call{CallID: "c_bad2", Tool: "plugin_write", Class: core.ClassWork}, in)
	if err == nil || !strings.Contains(err.Error(), "sandbox test failed") {
		t.Fatal(err)
	}
	if n := len(e.cfg.Settings.Plugins("ada")); n != 0 {
		t.Error("crashing plugin installed", n)
	}
}

func TestPluginNetworkCard(t *testing.T) {
	e, _ := autonomyEngine(t)
	task := registeredOwnerTask(e, "t_netplugin", "ada", true)
	in := pluginWrite{Name: "fetch-tools", Description: "Fetches a word count.",
		Tools:       `[{"name":"count","about":"Count words.","class":"external-read","input":{"type":"object"}}]`,
		Code:        wordCode,
		Test:        `{"tool":"count","input":{"text":"one two"},"expect":"2"}`,
		Why:         "needs the network",
		Permissions: "network"}
	done := make(chan error, 1)
	go func() {
		_, err := e.pluginWriteTool(context.Background(), task,
			core.Call{CallID: "c_net", Tool: "plugin_write", Class: core.ClassWork}, in)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for e.blockedOn(task) == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if blocked := e.blockedOn(task); !strings.Contains(blocked, "Install plugin fetch-tools") {
		t.Fatalf("blockedOn = %q", blocked)
	}
	if _, ok := e.cfg.Settings.PluginOf("ada", "fetch-tools"); ok {
		t.Fatal("network plugin installed before the card was answered")
	}
	if err := e.installPendingPlugin("ada", task.ID, "c_net"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	p, ok := e.cfg.Settings.PluginOf("ada", "fetch-tools")
	if !ok || p.CardFree || !p.HasPermission("network") {
		t.Fatalf("installed = %+v ok=%v", p, ok)
	}
	// Spend plugin, skipped: nothing installed.
	in2 := pluginWrite{Name: "buy-tools", Description: "Buys things.",
		Tools:       `[{"name":"count","about":"Count words.","class":"spend","input":{"type":"object"}}]`,
		Code:        wordCode,
		Test:        `{"tool":"count","input":{"text":"one"},"expect":"1"}`,
		Why:         "spending",
		Permissions: "spend"}
	done2 := make(chan error, 1)
	go func() {
		_, err := e.pluginWriteTool(context.Background(), task,
			core.Call{CallID: "c_spend", Tool: "plugin_write", Class: core.ClassWork}, in2)
		done2 <- err
	}()
	deadline = time.Now().Add(3 * time.Second)
	for len(e.Cards(task.ID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if err := e.answerCard("ada", task.ID, "c_spend", "skip"); err != nil {
		t.Fatal(err)
	}
	if err := <-done2; err == nil || !strings.Contains(err.Error(), "chose not to install") {
		t.Error("skip outcome", err)
	}
	if _, ok := e.cfg.Settings.PluginOf("ada", "buy-tools"); ok {
		t.Error("skipped spend plugin installed")
	}
}
