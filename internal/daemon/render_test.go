package daemon

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

func uiHTML(t *testing.T, page any) string {
	t.Helper()
	var b bytes.Buffer
	if err := Render(&b, page); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func uiHas(t *testing.T, s string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(s, w) {
			t.Errorf("missing %q", w)
		}
	}
}

func uiLacks(t *testing.T, s string, bad ...string) {
	t.Helper()
	for _, w := range bad {
		if strings.Contains(s, w) {
			t.Errorf("must not contain %q", w)
		}
	}
}

func uiWaiting(id string, input string, left time.Duration) core.Task {
	a := &core.Approval{CallID: "call-" + id, Tool: "shell", Class: core.ClassExternalWrite, Input: json.RawMessage(input), Hash: "hash-" + id,
		RequestedAt: time.Now().UTC().Format(time.RFC3339), ExpiresAt: time.Now().Add(left).UTC().Format(time.RFC3339)}
	return core.Task{ID: id, State: core.StateWaiting, Tier: "worker", Spec: core.Spec{Goal: "goal " + id},
		Steps: []core.Step{{N: 1, Call: &core.Call{ToolRequested: core.ToolRequested{CallID: a.CallID, Tool: a.Tool, Class: a.Class, Input: a.Input}, State: core.CallRequested, Approval: a}}}}
}

func TestUIApprovalFormContract(t *testing.T) {
	s := uiHTML(t, BoardPage{Shell: Shell{SetUp: true}, Pending: []core.Task{uiWaiting("t1", `{"command":"\nls </textarea><script>x</script>"}`, time.Hour)}})
	uiHas(t, s, `action="/tasks/t1/decide"`, `name="call_id" value="call-t1"`, `name="shown" value="hash-t1"`, `name="decision" value="approve"`,
		`name="decision" value="approve-edited"`, `name="decision" value="deny"`, `name="field:command"`, `name="reason"`)
	uiLacks(t, s, "<script>x", `ls </textarea>`)
	// HTML drops one newline after <textarea>; the payload's own must survive.
	if !regexp.MustCompile(`name="field:command"[^>]*>\n\nls `).MatchString(s) {
		t.Error("a leading newline of the payload would be lost")
	}
}

func TestUIExpiredAndHaltedCannotBeApproved(t *testing.T) {
	tasks := []core.Task{uiWaiting("old", `{"command":"a"}`, -time.Minute), uiWaiting("late", `{"command":"b"}`, 2*time.Hour), uiWaiting("soon", `{"command":"c"}`, time.Hour)}
	s := uiHTML(t, BoardPage{Shell: Shell{SetUp: true}, Pending: tasks})
	if n := strings.Count(s, `name="decision" value="approve"`); n != 2 {
		t.Errorf("%d approve buttons, want 2", n)
	}
	a, b, c := strings.Index(s, `data-decision="call-soon"`), strings.Index(s, `data-decision="call-late"`), strings.Index(s, `data-decision="call-old"`)
	if !(a > 0 && a < b && b < c) {
		t.Errorf("order soon %d, late %d, expired %d", a, b, c)
	}
	s = uiHTML(t, BoardPage{Shell: Shell{SetUp: true, Halted: &core.Halted{By: "x"}}, Pending: tasks})
	uiLacks(t, s, `value="approve"`, `value="approve-edited"`)
	uiHas(t, s, `value="deny"`)
}

func TestUIHiddenCharactersAreShown(t *testing.T) {
	evil := "a\u202eb\u200b<img src=x>"
	task := core.Task{ID: "t", State: core.StateDone, Spec: core.Spec{Goal: evil, Brief: evil, Verification: evil, ByKey: evil}, Result: &core.Completed{Summary: evil, Artifacts: []string{evil}}, Refused: []string{evil}}
	steps := uiWaiting("t", `{"site":"\u202e<img src=x>","steps":[{"do":"type","at":1,"says":"\u202e<img src=x>","text":"a\nPress \u202e<img src=x>"}]}`, time.Hour)
	steps.Steps[0].Call.Approval.Tool, steps.Steps[0].Call.Approval.Command = core.BrowseAct, core.BrowserCommand
	created := core.Event{Type: core.EvTaskCreated, Payload: json.RawMessage(`{"by_key":"\u202e<img src=x>"}`)}
	for _, p := range []any{BoardPage{Ended: []Row{{T: task}}}, TaskPage{T: task, Events: []core.Event{created, {Type: evil, Payload: json.RawMessage(`{"x":"\u202e<img src=x>"}`)}}},
		PeoplePage{Keys: []KeyItem{{ID: "k", Name: evil, Person: evil}}, NewKeyName: evil, KeyProblem: evil, KeysUnavailable: evil},
		MemoryPage{Query: evil, Items: []MemoryItem{{ID: "m", Text: evil, Evidence: evil, Conflicts: []string{evil}}},
			Retracted: []MemoryItem{{ID: "m2", Text: evil, RetractedBy: evil, RetractedReason: evil, RetractedVia: []string{evil}}}},
		SkillsPage{Items: []SkillItem{{Name: evil, Description: evil, Problem: evil}}, Proposals: []ProposalItem{{ID: "p", Skill: evil, Why: evil, Diff: evil, Gate: evil, Status: "evaluated"}}},
		SchedulesPage{Items: []ScheduleItem{{ID: "s", Name: evil, Goal: evil, Cron: evil, Zone: evil}}},
		ProvidersPage{Items: []ProviderItem{{ID: "p", Name: evil, Detail: evil, Owner: evil, UsedBy: []string{evil}}}, Chains: []Chain{{Tier: "w", Name: evil, Problem: evil, Steps: []ChainStep{{ProviderName: evil, Problem: evil, Detail: evil}}}}},
		ProjectsPage{Yours: true, Items: []ProjectItem{{Project: model.Project{ID: "p", Name: evil, About: evil, Folder: evil}}}, Form: ProjectForm{evil, evil, evil}, Problem: evil},
		ProjectPage{Yours: true, P: ProjectItem{Project: model.Project{ID: "p", Name: evil, About: evil, Folder: evil}}, Folder: evil, Chats: []ChatItem{{ID: "t", Title: evil, In: ProjectRef{"p", evil}}},
			Files: []ProjectFile{{Name: evil, Href: "/x"}}, Agents: []AgentItem{{ID: "a", Name: evil}}, Others: []AgentItem{{ID: "b", Name: evil}}, Memory: []MemoryItem{{ID: "m", Text: evil}}},
		ChatPage{Shell: Shell{SetUp: true}, Projects: []ProjectRef{{"p", evil}}}, ChatPage{ID: "t", In: ProjectRef{"p", evil}, Turns: []ChatTurn{{T: task, Chat: "t"}}},
		BrowserPage{T: task, Question: evil}, BoardPage{Pending: []core.Task{steps}},
		AccountsPage{Sure: true, Go: &SignInGo{Name: evil, Host: evil, URL: evil}, Items: []AccountItem{{Connection: model.Connection{ID: evil, Name: evil, Kind: evil}, Host: evil, Get: evil},
			{Connection: model.Connection{ID: evil, Name: evil, Speaks: model.SpeaksMCP, Tools: []model.Offered{{ServiceTool: core.ServiceTool{Name: evil, About: evil, Reads: true}}}}, Host: evil, Suggest: map[string]string{evil: model.UseAuto}}}, Kinds: model.ConnectKinds, Problem: evil, Tested: evil,
			Form: AccountForm{Name: evil, Base: evil, Header: evil, Prefix: evil, About: evil, Test: evil}},
		PeoplePage{Items: []PersonItem{{Name: evil}}}, Shell{Title: evil, Error: evil}} {
		s := uiHTML(t, p)
		uiLacks(t, s, "<img src=x>")
		// The bare character may only stand inside a form value, which has to
		// be posted back unchanged.
		if i := strings.Index(regexp.MustCompile(`(value|action|href|data-key|id|data-decision)="[^"]*"`).ReplaceAllString(s, ""), "\u202e"); i >= 0 {
			t.Errorf("%T shows a bare right-to-left override", p)
		}
	}
}

func TestUIStopAndResumeAreOnEveryPage(t *testing.T) {
	on := func(s Shell) []any {
		return []any{BoardPage{Shell: s}, TaskPage{Shell: s}, CostsPage{Shell: s}, HealthPage{Shell: s}, SchedulesPage{Shell: s}, SkillsPage{Shell: s}, MemoryPage{Shell: s},
			ProvidersPage{Shell: s}, ProviderPage{Shell: s}, PeoplePage{Shell: s}, AccountsPage{Shell: s}, ProjectsPage{Shell: s}, ProjectPage{Shell: s}, BrowserPage{Shell: s}, SetupPage{Shell: s, Current: "account"}, s}
	}
	for _, p := range on(Shell{Title: "x"}) {
		uiHas(t, uiHTML(t, p), `action="/halt"`)
	}
	for _, p := range on(Shell{Title: "x", Halted: &core.Halted{By: "someone", Reason: "why"}}) {
		s := uiHTML(t, p)
		uiHas(t, s, "Everything is stopped", `action="/resume"`)
		uiLacks(t, s, `action="/halt"`)
	}
}

func TestUIStuckTaskDecisions(t *testing.T) {
	x := core.Task{ID: "t9", State: core.StateBlocked, Reason: core.ReasonMayHaveRun, Steps: []core.Step{{Call: &core.Call{ToolRequested: core.ToolRequested{Tool: "shell", Input: json.RawMessage(`{"command":"reboot"}`)}, State: core.CallLost}}}}
	s := uiHTML(t, TaskPage{T: x})
	uiHas(t, s, `action="/tasks/t9/resolve"`, `value="ran"`, `value="rerun"`, `value="fail"`, `name="note"`, `name="from" value="task"`, `action="/tasks/t9/kill"`)
}

func TestUISavedSecretIsNeverRendered(t *testing.T) {
	s := uiHTML(t, ProviderPage{Item: ProviderItem{ID: "p1", Mine: true}, Fields: []SetupField{{Name: "key", Type: "secret", Label: "API key", Saved: true, Value: "sk-oops"}, {Name: "new", Type: "secret", Label: "Other", Value: "sk-oops"}}})
	uiLacks(t, s, "sk-oops")
	uiHas(t, s, "Saved", "Replace it", `name="field:key"`, `action="/providers/p1"`, `action="/providers/p1/test"`, `action="/providers/p1/enabled"`, `action="/providers/p1/shared"`, `action="/providers/p1/remove"`)
	s = uiHTML(t, ProviderPage{Item: ProviderItem{ID: "p2", Mine: true, Billing: "subscription"}})
	uiHas(t, s, `action="/providers/p2/shared"`, "Share only a team sign-in")
	s = uiHTML(t, ProviderPage{Kind: ProviderKind{ID: "k"}, Fields: []SetupField{{Name: "a", Type: "text"}}})
	uiHas(t, s, `action="/providers"`, `name="kind" value="k"`, `name="field:a"`)
}

func TestUIChainFieldsLineUp(t *testing.T) {
	c := Chain{Tier: "worker", OnFallback: "ask", Steps: []ChainStep{{Provider: "a", Billing: "free"}, {Provider: "b", Billing: "metered"}, {Provider: "gone"}}}
	s := uiHTML(t, ProvidersPage{Chains: []Chain{c}, Items: []ProviderItem{{ID: "a"}, {ID: "b"}}})
	s = regexp.MustCompile(`(?s)<template.*?</template>`).ReplaceAllString(s, "")
	for _, f := range []string{"provider", "model", "max_tokens", "temperature", "price_in", "price_out"} {
		if n := strings.Count(s, `name="`+f+`"`); n != 3 {
			t.Errorf("%s appears %d times for 3 steps", f, n)
		}
	}
	uiHas(t, s, `action="/chains/worker#edit-worker"`, `name="op" value="up:1"`, `name="op" value="down:0"`, `name="op" value="remove:2"`, `name="op" value="add"`, `name="on_fallback" value="ask" required checked`)
	// Enter in a field presses the first button of a form. It must save, not move a step.
	form := s[strings.Index(s, `action="/chains/worker#edit-worker" class`):]
	if first := form[strings.Index(form, "<button"):]; strings.HasPrefix(first[:strings.Index(first, ">")], `<button class="btn`) {
		t.Error("Enter would press a step button instead of Save")
	}
}

func TestUISetupAndPeopleForms(t *testing.T) {
	uiHas(t, uiHTML(t, SetupPage{Current: "account"}), `action="/people"`, `name="name"`, `name="owner" value="true"`, `action="/setup/skip"`)
	uiHas(t, uiHTML(t, SetupPage{Current: "provider", Found: []FoundLogin{{ID: "f1"}}, Kinds: []ProviderKind{{ID: "k1"}}}), `action="/providers/adopt"`, `name="id" value="f1"`, `/providers/new?kind=k1`)
	uiHas(t, uiHTML(t, SetupPage{Current: "budget"}), `action="/budget"`, `name="daily_usd"`)
	uiHas(t, uiHTML(t, SetupPage{Current: "done"}), `href="/"`)
	uiHas(t, uiHTML(t, BoardPage{Shell: Shell{SetUp: true}}), `action="/tasks"`, `name="goal"`, `name="brief"`, `name="tier"`, `name="scope"`, `name="output"`, `name="verification"`, `name="lifetime" value="board"`)
	s := uiHTML(t, PeoplePage{Shell: Shell{Viewer: Viewer{Name: "a", Owner: true}}, Items: []PersonItem{{Name: "a", You: true}, {Name: "b c"}}})
	uiHas(t, s, `action="/people/b%20c/remove"`)
	uiLacks(t, s, `action="/people/a/remove"`)
	s = uiHTML(t, PeoplePage{Shell: Shell{Viewer: Viewer{Name: "a"}}, Items: []PersonItem{{Name: "b"}}})
	uiLacks(t, s, `/remove"`, `action="/people"`)
}

func TestUICronInWords(t *testing.T) {
	for in, want := range map[string]string{"30 6 * * 1": "Every Monday at 06:30", "*/30 * * * *": "Every 30 minutes", "0 9,15 * * 1-5": "Every weekday at 09:00 and 15:00",
		"15 7 1 1,4,7,10 *": "On day 1 of January, April, July and October at 07:15", "0 8 1 * 1": "0 8 1 * 1", "nonsense": "nonsense"} {
		if got := uiCron(in); got != want {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

func TestUIAssets(t *testing.T) {
	for path, want := range map[string]int{"/ui/ui.css": 200, "/ui/ui.js": 200, "/ui/next.woff2": 200, "/ui/OFL.txt": 200, "/ui/board.html": 404, "/ui/../ui/": 404, "/ui/nope": 404} {
		w := httptest.NewRecorder()
		if !UIAsset(w, httptest.NewRequest("GET", path, nil)) || w.Code != want {
			t.Errorf("%s: %d, want %d", path, w.Code, want)
		}
	}
	if UIAsset(httptest.NewRecorder(), httptest.NewRequest("GET", "/costs", nil)) {
		t.Error("took a page for an asset")
	}
}

// The product is for anyone: nobody's names, machines or models belong in it.
func TestUITemplatesAreGeneric(t *testing.T) {
	bad := regexp.MustCompile(`(?i)cascade|claude|anthropic|openai|qwen|gemma|gpt-|\b\d{1,3}\.\d{1,3}\.\d{1,3}\.\d{1,3}\b|\x{2014}`)
	script := regexp.MustCompile(`<script[^>]*>[^<]|\son[a-z]+="|https?://`)
	fs.WalkDir(uiFiles, "web/ui", func(p string, d fs.DirEntry, _ error) error {
		if !strings.HasSuffix(p, ".html") && !strings.HasSuffix(p, ".css") && !strings.HasSuffix(p, ".js") {
			return nil
		}
		b, _ := uiFiles.ReadFile(p)
		if m := bad.Find(b); m != nil {
			t.Errorf("%s contains %q", p, m)
		}
		if m := script.Find(b); m != nil && strings.HasSuffix(p, ".html") {
			t.Errorf("%s contains %q, which the content security policy blocks", p, m)
		}
		return nil
	})
}

func BenchmarkBoard200(b *testing.B) {
	p := BoardPage{Shell: Shell{SetUp: true}}
	for range 200 {
		p.Ended = append(p.Ended, Row{T: core.Task{ID: "t", State: core.StateDone, UpdatedAt: "2026-01-02T03:04:05Z", Spec: core.Spec{Goal: strings.Repeat("goal ", 20)}}})
	}
	var w bytes.Buffer
	for b.Loop() {
		w.Reset()
		if err := renderBoard(&w, p); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(w.Len()), "bytes")
}
