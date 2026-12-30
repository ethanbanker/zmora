package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// The plugin lifecycle: plugin_write scaffolds a manifest, the code is
// sandbox-tested on the local hand with evidence kept, then it installs —
// at once for pure local compute from a trusted owner's task written by
// a paid model, on a card otherwise (core.PluginCardWhy: a free/local
// author cards, however trusted the task). Installed tools join tasks through the
// usual dispatch; every call re-checks the enabled version and hash, so
// switching off or removing revokes at once. The person sees and controls
// them under Accounts; installs are noted in the record with who and why.

type pluginWrite struct {
	Name, Description, Tools, Code, Test, Why, Permissions string
}

// pluginTools offers the enabled plugins' tools to a task. Local hand only:
// the code is the person's, kept here, and never sent to another machine.
func (e *Engine) pluginTools(t core.Task, tools []core.Tool) []core.Tool {
	if t.Spec.Private() || t.Spec.Job != nil || !e.keyStaysHere(t) {
		return tools
	}
	taken := map[string]bool{}
	for _, x := range append(slices.Clone(core.Builtins), tools...) {
		taken[x.Name] = true
	}
	tools = slices.Clone(tools)
	for _, p := range e.cfg.Settings.Plugins(t.Profile) {
		if !p.Enabled {
			continue
		}
		for _, td := range p.Tools {
			name := p.ToolName(td.Name)
			if taken[name] {
				continue
			}
			taken[name] = true
			tools = append(tools, core.Tool{Name: name, Class: td.Class,
				Description: p.Name + " plugin: " + td.About, Input: td.Input, Command: p.Command(td.Name)})
		}
	}
	return tools
}

// withPlugin puts the approved code on the request at call time, after
// re-checking that this exact version is still enabled. Switched off,
// replaced or removed means the hand runs nothing.
func (e *Engine) withPlugin(t core.Task, c core.Call, req *hand.Request) {
	name, version, tool, hash, ok := core.PluginOf(c.Command)
	if !ok {
		return
	}
	p, there := e.cfg.Settings.PluginOf(t.Profile, name)
	if !there || p.Version != version || p.Hash() != hash {
		return // no code on the request; the hand refuses plainly
	}
	td, there := p.Tool(tool)
	if !there || td.Class != c.Class {
		return
	}
	req.Plugin = &hand.PluginCall{Code: p.Code, CodeHash: p.CodeHash(), Network: p.HasPermission("network")}
}

func (e *Engine) pluginList(t core.Task, name string) (string, error) {
	all := e.cfg.Settings.Plugins(t.Profile)
	if name = strings.TrimSpace(name); name != "" {
		var lines []string
		for _, p := range all {
			if p.Name != name {
				continue
			}
			by := ""
			if plain := p.Author.Plain(); plain != "" {
				by = ", " + plain
			}
			lines = append(lines, fmt.Sprintf("%s %s (%s, permissions: %s, installed by %s at %s%s)\n%s\nwhy: %s\ntest evidence: %s on %s gave %q (exit %d, %s)\n\n%s",
				p.Name, p.Version, onOff(p.Enabled), cmpOr(strings.Join(p.Permissions, ", "), "none"),
				p.InstalledBy, p.InstalledAt, by, p.Description, p.Why,
				p.Evidence.Tool, p.Evidence.Input, p.Evidence.Output, p.Evidence.ExitCode, p.Evidence.Sandbox, p.Code))
		}
		if len(lines) == 0 {
			return "", fmt.Errorf("there is no plugin called %s here", name)
		}
		return strings.Join(lines, "\n\n"), nil
	}
	var lines []string
	for _, p := range all {
		var tools []string
		for _, td := range p.Tools {
			tools = append(tools, p.ToolName(td.Name)+" ("+td.Class+")")
		}
		by := ""
		if plain := p.Author.Plain(); plain != "" {
			by = "; " + plain
		}
		lines = append(lines, fmt.Sprintf("- %s %s (%s, permissions: %s%s): %s Tools: %s.",
			p.Name, p.Version, onOff(p.Enabled), cmpOr(strings.Join(p.Permissions, ", "), "none"), by,
			p.Description, strings.Join(tools, ", ")))
	}
	if len(lines) == 0 {
		return "no plugins are kept here yet; plugin_write builds the first one. Starter ideas, when the same small job keeps coming back:\n- " + strings.Join(model.PluginIdeas, "\n- "), nil
	}
	return strings.Join(lines, "\n"), nil
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func cmpOr(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func versionAfter(a, b string) bool {
	if b == "" {
		return a != ""
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := range pa {
		var na, nb int
		fmt.Sscanf(pa[i], "%d", &na)
		if i < len(pb) {
			fmt.Sscanf(pb[i], "%d", &nb)
		}
		if na != nb {
			return na > nb
		}
	}
	return false
}

func (e *Engine) pluginWriteTool(ctx context.Context, t core.Task, c core.Call, in pluginWrite) (string, error) {
	if !e.keyStaysHere(t) {
		return "", errors.New("plugins are built and kept on this machine, and this task runs elsewhere")
	}
	var tools []core.PluginToolDef
	if err := json.Unmarshal([]byte(in.Tools), &tools); err != nil {
		return "", errors.New("tools is a JSON array of {name, about, class, input}: " + err.Error())
	}
	var test struct {
		Tool   string          `json:"tool"`
		Input  json.RawMessage `json:"input"`
		Expect string          `json:"expect"`
	}
	if err := json.Unmarshal([]byte(in.Test), &test); err != nil || test.Tool == "" {
		return "", errors.New("test is JSON {tool, input, expect}: one tool, its input, and text its output must contain")
	}
	name := strings.TrimSpace(in.Name)
	latest := ""
	for _, x := range e.cfg.Settings.Plugins(t.Profile) {
		if x.Name == name && versionAfter(x.Version, latest) {
			latest = x.Version
		}
	}
	version := "1.0.0"
	if latest != "" {
		version = bumpMinor(latest)
	}
	p := core.Plugin{Name: name, Version: version, Description: strings.TrimSpace(in.Description),
		Permissions: csv(in.Permissions), Tools: tools, Code: in.Code, Why: strings.TrimSpace(in.Why),
		InstalledBy: "the agent in task " + t.ID, InstalledAt: stamp(time.Now()), Author: e.authoring(t)}
	if why := core.PluginProblem(p); why != "" {
		return "", errors.New(why)
	}
	if _, there := p.Tool(test.Tool); !there {
		return "", errors.New("the test names tool " + test.Tool + ", which the plugin does not have")
	}
	// The same manifest already on: nothing to do, its tools join this task.
	if cur, there := e.cfg.Settings.PluginOf(t.Profile, name); there && cur.Hash() == p.Hash() {
		e.joinPluginTools(c, cur)
		return fmt.Sprintf("%s %s is already installed and on; its tools are yours in this task.", cur.Name, cur.Version), nil
	}
	evidence, err := e.runPluginTest(ctx, t, c, p, test.Tool, test.Input, test.Expect)
	if err != nil {
		return "", err
	}
	p.Evidence = evidence
	why := core.PluginCardWhy(p, e.trustedNow(t))
	p.CardFree, p.CardWhy = why == "", why
	if why != "" {
		if err := e.pluginCard(ctx, t, c, p); err != nil {
			return "", err
		}
	} else {
		if err := e.cfg.Settings.InstallPlugin(t.Profile, p); err != nil {
			return "", err
		}
		if err := e.noteChange(t.Profile, "the agent in task %s installed plugin %s %s without a card (pure local compute, %s; sandbox test: %s gave %q). Switch it off or remove it under Accounts",
			t.ID, p.Name, p.Version, p.Author.Plain(), evidence.Tool, core.Ends(evidence.Output, 120)); err != nil {
			return "", err
		}
	}
	e.joinPluginTools(c, p)
	how := "installed with no card"
	if !p.CardFree {
		how = "installed on your person's card"
	}
	var names []string
	for _, td := range p.Tools {
		names = append(names, p.ToolName(td.Name))
	}
	return fmt.Sprintf("Plugin %s %s %s. Sandbox test: %s gave %q. Your new tools: %s. %s can switch it off or remove it under Accounts.",
		p.Name, p.Version, how, evidence.Tool, core.Ends(evidence.Output, 200), strings.Join(names, ", "), t.Profile), nil
}

func (e *Engine) joinPluginTools(c core.Call, p core.Plugin) {
	var own []core.Tool
	for _, td := range p.Tools {
		own = append(own, core.Tool{Name: p.ToolName(td.Name), Class: td.Class,
			Description: p.Name + " plugin: " + td.About, Input: td.Input, Command: p.Command(td.Name)})
	}
	e.cardMu.Lock()
	e.added[c.CallID] = own
	e.cardMu.Unlock()
}

// runPluginTest runs one tool jailed on the local hand, exactly as a call
// would, and keeps the evidence. A failing test installs nothing.
func (e *Engine) runPluginTest(ctx context.Context, t core.Task, c core.Call, p core.Plugin, tool string, input json.RawMessage, expect string) (core.PluginEvidence, error) {
	at, err := e.handByID("")
	if err != nil || !at.Client.Local() {
		return core.PluginEvidence{}, errors.New("there is no hand on this machine to sandbox-test the plugin")
	}
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	td, _ := p.Tool(tool)
	req := hand.NewRequest(p.ToolName(tool), td.Class, []string{"plugin-test", tool}, input)
	req.Task, req.Sandboxed = t.ID, true
	req.Plugin = &hand.PluginCall{Code: p.Code, CodeHash: p.CodeHash(), Network: p.HasPermission("network")}
	// The hand's call ids are 32 hex characters (hand's idRE, as
	// core.CallID makes). Sixteen was refused as a bad call id by every
	// real hand, so no plugin ever installed live; the fake hand in
	// tests now checks the shape too.
	sum := sha256.Sum256([]byte(c.CallID + p.Hash()))
	id := hex.EncodeToString(sum[:])[:32]
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	st, err := at.Client.Start(ctx, id, req)
	if err != nil {
		return core.PluginEvidence{}, fmt.Errorf("the sandbox test could not run: %w", err)
	}
	for st.State == hand.Running {
		select {
		case <-ctx.Done():
			return core.PluginEvidence{}, errors.New("the sandbox test did not finish in time; nothing was installed")
		case <-time.After(150 * time.Millisecond):
		}
		if st, err = at.Client.Get(ctx, id); err != nil {
			return core.PluginEvidence{}, fmt.Errorf("the sandbox test could not be read: %w", err)
		}
	}
	ev := core.PluginEvidence{Tool: tool, Input: string(input), Output: core.Ends(st.Output, 500),
		ExitCode: st.ExitCode, Sandbox: "jailed on the local hand", At: stamp(time.Now())}
	if p.HasPermission("network") {
		ev.Sandbox = "jailed on the local hand, with the network"
	}
	if st.State != hand.Done || st.ExitCode != 0 {
		return ev, fmt.Errorf("the sandbox test failed (exit %d): %s%s Nothing was installed; fix the code and write it again",
			st.ExitCode, core.Ends(strings.TrimSpace(st.Output+" "+st.Error), 400), refusedNote(st))
	}
	if expect != "" && !strings.Contains(st.Output, expect) {
		return ev, fmt.Errorf("the sandbox test ran but its output %q does not contain %q. Nothing was installed",
			core.Ends(st.Output, 200), expect)
	}
	return ev, nil
}

func refusedNote(st hand.Status) string {
	if len(st.Refused) == 0 {
		return ""
	}
	return " The sandbox refused: " + strings.Join(st.Refused, "; ") + "."
}

// pluginCard asks the person to install a plugin that needs a card. The
// candidate waits in memory; a yes installs exactly it, by hash.
func (e *Engine) pluginCard(ctx context.Context, t core.Task, c core.Call, p core.Plugin) error {
	e.cardMu.Lock()
	e.pendingPlugins[c.CallID] = p
	e.cardMu.Unlock()
	defer func() {
		e.cardMu.Lock()
		delete(e.pendingPlugins, c.CallID)
		e.cardMu.Unlock()
	}()
	var tools []string
	for _, td := range p.Tools {
		tools = append(tools, p.ToolName(td.Name)+" ("+td.Class+")")
	}
	by := ""
	if plain := p.Author.Plain(); plain != "" {
		by = " It was " + plain + "."
	}
	text := fmt.Sprintf("%s Why: %s It needs a card because %s.%s Permissions: %s. Tools: %s. Sandbox test: %s on %s gave %q (exit %d, %s). It always runs jailed; you can switch it off or remove it under Accounts.",
		p.Description, p.Why, p.CardWhy, by, cmpOr(strings.Join(p.Permissions, ", "), "none"),
		strings.Join(tools, ", "), p.Evidence.Tool, p.Evidence.Input, core.Ends(p.Evidence.Output, 200),
		p.Evidence.ExitCode, p.Evidence.Sandbox)
	done := func() bool {
		cur, there := e.cfg.Settings.PluginOf(t.Profile, p.Name)
		return there && cur.Hash() == p.Hash()
	}
	outcome := e.cardUntil(ctx, t, c, Card{Kind: CardPlugin,
		Title: "Install plugin " + p.Name + " " + p.Version, Text: core.Ends(text, 900),
		Button: "Install it"}, done)
	switch outcome {
	case cardDone:
		return nil
	case cardSkipped:
		return errors.New("your person chose not to install plugin " + p.Name + " now. Nothing was installed; go on without it")
	case cardTimedOut:
		return errors.New("the card to install plugin " + p.Name + " sat unanswered until its time ran out, so nothing was installed. Tell your person it is waiting in the chat before you ask again")
	default:
		return errors.New("the task was stopped before plugin " + p.Name + " was installed")
	}
}

// installPendingPlugin is a person saying yes on the card.
func (e *Engine) installPendingPlugin(person, task, call string) error {
	t, ok := e.Task(task)
	if !ok {
		return errors.New("there is no such task")
	}
	cfg := e.cfg.Settings.Config()
	if p, known := cfg.Person(person); len(cfg.People) > 0 && (!known || person != t.Profile && !p.Owner) {
		return errors.New("only " + t.Profile + " or an owner can answer this")
	}
	e.cardMu.Lock()
	p, there := e.pendingPlugins[call]
	e.cardMu.Unlock()
	if !there {
		return errors.New("this card is not open any more")
	}
	if err := e.cfg.Settings.InstallPlugin(t.Profile, p); err != nil {
		return err
	}
	return e.noteChange(t.Profile, "%s on a card in a chat installed plugin %s %s (%s; %s; sandbox test: %s gave %q)",
		person, p.Name, p.Version, p.CardWhy, p.Author.Plain(), p.Evidence.Tool, core.Ends(p.Evidence.Output, 120))
}

type pluginSummary struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Enabled     bool     `json:"enabled"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions,omitempty"`
	Tools       []string `json:"tools"`
	InstalledBy string   `json:"installed_by"`
	InstalledAt string   `json:"installed_at"`
	CardFree    bool     `json:"card_free"`
	// Author is who wrote it (provider/model/billing); empty on
	// grandfathered plugins installed before provenance was tracked.
	Author core.Provenance `json:"author,omitempty"`
}

func (e *Engine) pluginSummary(person string) []pluginSummary {
	var out []pluginSummary
	for _, p := range e.cfg.Settings.Plugins(person) {
		var tools []string
		for _, td := range p.Tools {
			tools = append(tools, p.ToolName(td.Name))
		}
		out = append(out, pluginSummary{Name: p.Name, Version: p.Version, Enabled: p.Enabled,
			Description: p.Description, Permissions: p.Permissions, Tools: tools,
			InstalledBy: p.InstalledBy, InstalledAt: p.InstalledAt, CardFree: p.CardFree, Author: p.Author})
	}
	return out
}

// pluginDisableTool switches a plugin off from a trusted task: the agent
// that could install pure local compute without a card can also stop it
// without sending its person to Accounts. Revocation is immediate —
// pluginTools stops offering it and withPlugin stops putting code on
// requests. Audited like an install.
func (e *Engine) pluginDisableTool(t core.Task, name, version, why string) (string, error) {
	if !e.trustedNow(t) {
		return "", errors.New("plugin_disable: only an owner's task or a full-access seat can switch a plugin off")
	}
	name, version, why = strings.TrimSpace(name), strings.TrimSpace(version), strings.TrimSpace(why)
	if name == "" || why == "" {
		return "", errors.New("plugin_disable needs the plugin's name and why it stops")
	}
	if version == "" {
		cur, there := e.cfg.Settings.PluginOf(t.Profile, name)
		if !there {
			// Already off (or never there): say which, plainly.
			for _, p := range e.cfg.Settings.Plugins(t.Profile) {
				if p.Name == name {
					return fmt.Sprintf("%s %s is already off; nothing changed.", name, p.Version), nil
				}
			}
			return "", fmt.Errorf("there is no plugin called %s here", name)
		}
		version = cur.Version
	}
	if err := e.cfg.Settings.SetPluginEnabled(t.Profile, name, version, false); err != nil {
		return "", err
	}
	if err := e.noteChange(t.Profile, "the agent in task %s switched plugin %s %s off: %s. Its tools refuse from now on; switch it back on under Accounts",
		t.ID, name, version, short(why, 200)); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s is off; its tools stop at once. %s can switch it back on under Accounts.", name, version, t.Profile), nil
}

// pluginDeleteTool removes every version of a plugin from a trusted task,
// audited. plugin_write can build it again; nothing else is touched.
func (e *Engine) pluginDeleteTool(t core.Task, name, why string) (string, error) {
	if !e.trustedNow(t) {
		return "", errors.New("plugin_delete: only an owner's task or a full-access seat can delete a plugin")
	}
	name, why = strings.TrimSpace(name), strings.TrimSpace(why)
	if name == "" || why == "" {
		return "", errors.New("plugin_delete needs the plugin's name and why it goes")
	}
	versions := 0
	for _, p := range e.cfg.Settings.Plugins(t.Profile) {
		if p.Name == name {
			versions++
		}
	}
	if versions == 0 {
		return "", fmt.Errorf("there is no plugin called %s here", name)
	}
	if err := e.cfg.Settings.RemovePlugin(t.Profile, name); err != nil {
		return "", err
	}
	if err := e.noteChange(t.Profile, "the agent in task %s deleted plugin %s (%d version(s)): %s",
		t.ID, name, versions, short(why, 200)); err != nil {
		return "", err
	}
	return fmt.Sprintf("Plugin %s is deleted, every version (%d). plugin_write can build it again.", name, versions), nil
}
