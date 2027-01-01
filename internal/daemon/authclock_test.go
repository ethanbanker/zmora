package daemon

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// The warning ladder: a week, three days, a day, ended — each stage
// once, and a pre-ladder record counts as the three-day warning.
func TestExpiryStageLadder(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	for left, want := range map[time.Duration]string{
		8 * 24 * time.Hour: "",
		7 * 24 * time.Hour: "week",
		4 * 24 * time.Hour: "week", // Jan 5 expiry seen on Jan 1: told now, not Jan 2
		72 * time.Hour:     "days",
		25 * time.Hour:     "days",
		24 * time.Hour:     "day",
		time.Hour:          "day",
		0:                  "ended",
		-24 * time.Hour:    "ended",
	} {
		if got := expiryStage(now.Add(left), now); got != want {
			t.Errorf("expiryStage(left=%v) = %q, want %q", left, got, want)
		}
	}
	if toldKey("p", "2027-01-05", "") != toldKey("p", "2027-01-05", "days") {
		t.Error("pre-ladder record does not count as the three-day warning")
	}
	if toldKey("p", "2027-01-05", "shared") != toldKey("p", "2028-01-05", "shared") {
		t.Error("shared warning is per expiry date, want once per provider")
	}
	fix := signInFix(true)
	for _, want := range []string{"Providers in Zmora", "folder of its own", "No terminal command", "ends the sharing"} {
		if !strings.Contains(fix, want) {
			t.Errorf("signInFix lacks %q: %s", want, fix)
		}
	}
}

// recordAccounts tells each stage once, tells a possibly-shared sign-in
// once, and does not re-tell on the next ten-minute check.
func TestRecordAccountsTellsLadderAndSharedOnce(t *testing.T) {
	e, _ := autonomyEngine(t)
	expires := time.Now().Add(4 * 24 * time.Hour).UTC().Format(time.RFC3339)
	st := model.Status{ID: "claude-2", Name: "Claude, second", Owner: "ada",
		Billing: model.Subscription, State: "ready", Expires: expires,
		Checked: time.Now(), SharedSignIn: true}
	before := map[string]model.Status{"claude-2": {ID: "claude-2", State: "ready"}}
	for i := 0; i < 3; i++ {
		if err := e.recordAccounts(before, []model.Status{st}); err != nil {
			t.Fatal(err)
		}
	}
	evs, err := e.store.OfType(core.EvAuthExpiring)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 2 {
		t.Fatalf("%d auth.expiring events after 3 checks, want 2 (shared + week)", len(evs))
	}
	var stages []string
	for _, ev := range evs {
		n, ok := core.NoticeFor(ev, core.Task{})
		if !ok || !strings.Contains(n.Text, "Providers in Zmora") {
			t.Errorf("notice = %+v ok=%v, want the in-Zmora fix in words", n, ok)
		}
		if strings.Contains(n.Text, "command") && !strings.Contains(n.Text, "No terminal command") {
			t.Errorf("notice still sends the person to a command: %s", n.Text)
		}
		stages = append(stages, string(ev.Payload))
	}
	joined := strings.Join(stages, "\n")
	if !strings.Contains(joined, `"stage":"shared"`) || !strings.Contains(joined, `"stage":"week"`) {
		t.Errorf("stages = %s, want shared and week", joined)
	}
}

// The default judge does not read answer-only slices; an explicit
// judge-on still does.
func TestJudgeSkipsAnswerOnlyByDefault(t *testing.T) {
	e, _ := autonomyEngine(t)
	set := func(switch_ string) {
		t.Helper()
		err := e.cfg.Settings.Update(func(c *model.Config) error {
			c.Providers = []model.Provider{{ID: "paid-api", Name: "Paid", Kind: "compatible",
				Owner: "ada", Billing: model.Metered, URL: "http://127.0.0.1:8081", Slots: 2}}
			c.Chains = map[string]map[string]model.Chain{"ada": {
				core.TierOrchestrator: {OnFallback: model.Tell, Steps: []model.Step{{Provider: "paid-api", Model: "claude-sonnet"}}},
				core.RoleJudge:        {OnFallback: model.Tell, Switch: switch_},
			}}
			return nil
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
	}
	slice := core.Task{Profile: "ada", Tier: core.TierSmall, Spec: core.Normalize(core.Spec{
		ParentID: "p1", Goal: "g", Brief: "b", Tier: core.TierSmall, Scope: []string{"."},
		Output: core.ReadOnly, Verification: "by eye", AnswerOnly: true, AnswerFormat: "json"})}
	plain := slice
	plain.Spec.AnswerOnly, plain.Spec.AnswerFormat = false, ""
	set("")
	if e.judges(slice, core.TierSmall) {
		t.Error("default judge reads an answer-only slice")
	}
	if !e.judges(plain, core.TierSmall) {
		t.Error("default judge no longer reads a plain small result")
	}
	set(model.On)
	if !e.judges(slice, core.TierSmall) {
		t.Error("explicit judge-on does not judge answer-only work")
	}
}

// Signing in again to an account that is already a provider moves that
// provider to the fresh folder of its own — keeping its id and chains —
// and leaves the old (possibly shared) folder untouched. It used to
// drop the fresh sign-in and keep the old folder, so the renewal and
// the separation both silently did nothing.
func TestSignInAgainMovesProviderToOwnFolder(t *testing.T) {
	e, _ := autonomyEngine(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, "claude")
	standIn := `#!/bin/sh
d=$CLAUDE_CONFIG_DIR
if [ "$1 $2" = "auth status" ]; then
  if [ -e "$d/who" ]; then echo "{\"loggedIn\":true,\"authMethod\":\"claude.ai\",\"apiProvider\":\"firstParty\",\"email\":\"$(cat $d/who)\"}"; exit; fi
  echo '{"loggedIn":false}'; exit 1
fi
printf 'visit:\r\nhttps://claude.ai/oauth/authorize?code=true&state=x\r\nPaste code here if prompted > '
read code
if [ "$code" = "good" ]; then echo ada@x > "$d/who"; echo "Login successful."; exit 0; fi
echo "OAuth error: Invalid code"; exit 1
`
	if err := os.WriteFile(bin, []byte(standIn), 0o755); err != nil {
		t.Fatal(err)
	}
	oldDir := filepath.Join(home, ".claude") // the usual folder: possibly shared
	if err := os.MkdirAll(oldDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oldDir, "who"), []byte("ada@x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		c.Claude = bin
		c.Providers = []model.Provider{{ID: "claude-ada", Name: "Claude, ada@x", Kind: claudeCode,
			Owner: "ada", LoginDir: oldDir, Account: "ada@x", Slots: 4}}
		c.Chains = map[string]map[string]model.Chain{"ada": {
			core.TierOrchestrator: {OnFallback: model.Tell, Steps: []model.Step{{Provider: "claude-ada", Model: "claude-sonnet"}}},
		}}
		return nil
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := &web{e: e}
	id, link, err := s.beginSignIn("ada")
	if err != nil || link == "" {
		t.Fatalf("beginSignIn: %v %q", err, link)
	}
	p, err := s.endSignIn(context.Background(), "ada", id, "good")
	if err != nil {
		t.Fatal(err)
	}
	if p.ID != "claude-ada" {
		t.Errorf("provider id = %q, want claude-ada kept (chains name it)", p.ID)
	}
	if p.LoginDir == oldDir || !model.OwnSignInDir(p.LoginDir) {
		t.Errorf("login dir = %q, want a fresh Zmora-made folder, not the shared %q", p.LoginDir, oldDir)
	}
	if p.SharedSignIn() {
		t.Error("provider still flagged possibly shared after signing in again")
	}
	if b, err := os.ReadFile(filepath.Join(oldDir, "who")); err != nil || string(b) != "ada@x" {
		t.Errorf("old folder touched: %q %v, want left exactly as it was", b, err)
	}
	cfg := e.cfg.Settings.Config()
	if len(cfg.Providers) != 1 {
		t.Fatalf("%d providers, want the one provider moved, not a second added", len(cfg.Providers))
	}
	if step := cfg.Chains["ada"][core.TierOrchestrator].Steps[0]; step.Provider != "claude-ada" {
		t.Errorf("chain step = %+v, want unchanged", step)
	}
}
