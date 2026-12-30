package main

import (
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/model"
)

// cliIn runs a command with something on its standard input.
func (r *rig) cliIn(stdin string, args ...string) (string, error) {
	c := exec.Command(bin, append(args, "--data", r.data)...)
	c.Stdin = strings.NewReader(stdin)
	out, err := c.CombinedOutput()
	return string(out), err
}

func (r *rig) cliOK(args ...string) string {
	r.t.Helper()
	out, err := r.cli(args...)
	if err != nil {
		r.t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return out
}

// refused expects a command to fail and say why.
func (r *rig) refused(why string, args ...string) {
	r.t.Helper()
	out, err := r.cli(args...)
	if err == nil || !strings.Contains(out, why) {
		r.t.Fatalf("%v: %v, want it refused with %q:\n%s", args, err, why, out)
	}
}

// A local model at temperature 0 can repeat itself without end. A new setting
// below 0.1 is refused, on the page and the command line; a config that has one
// from before still starts.
func TestALocalTemperatureOf0IsRefused(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	ada.provider("Box", newServer(t).URL, false)
	step := func(temp string) url.Values {
		return url.Values{"on_fallback": {"tell"}, "provider": {"box"}, "model": {"small-model"}, "max_tokens": {""}, "temperature": {temp}, "price_in": {""}, "price_out": {""}}
	}
	if code, page := ada.post("/chains/local", step("0")); code != 409 || !strings.Contains(words(page), "the temperature is 0.1 to 0.2. At 0 a small model can repeat itself") {
		t.Fatalf("%d %s", code, words(page))
	}
	r.refused("the temperature is 0.1 to 0.2", "chain", "set", "local", "--step", "box/small-model,temperature=0.05")
	r.cliOK("chain", "set", "local", "--step", "box/small-model,temperature=0.15")

	kill9(r.daemon)
	var c model.Config
	b, _ := os.ReadFile(r.data + "/config.json")
	json.Unmarshal(b, &c)
	zero := 0.0
	c.Chains["ada"][core.TierHelpers].Steps[0].Temperature = &zero
	os.WriteFile(r.data+"/config.json", mustJSON(c), 0o600)
	r.startReal()
	if out := r.cliOK("chain", "show"); !strings.Contains(out, "box/small-model") {
		t.Fatal(out)
	}
}

func TestEachNewCommandHasHelp(t *testing.T) {
	r := newRig(t)
	for _, cmd := range [][]string{{"providers"}, {"providers", "add"}, {"providers", "remove"}, {"chain", "show"}, {"chain", "set"}, {"budget"}, {"rules", "show"}, {"rules", "set"}, {"rules", "common"}} {
		out, err := r.cli(append(cmd, "--help")...)
		if err != nil || !strings.Contains(out, "zmora "+strings.Join(cmd, " ")) || !strings.Contains(out, "Options:") || !strings.Contains(out, "-as") && cmd[0] != "providers" {
			t.Errorf("%v: %v\n%s", cmd, err, out)
		}
	}
}

// Everything the browser does for providers, chains, budgets and rules, from the
// command line, refused where the browser refuses it.
func TestTheCommandLineSetsUpLikeTheBrowser(t *testing.T) {
	r := newFresh(t)
	box, api := newServer(t), newServer(t)
	ada := r.signIn()
	ada.must("/people", "name", "Ben", "owner", "false")

	// A key never comes from an argument, and never comes back out.
	const key = "sk-from-standard-input-1234"
	r.refused("flag provided but not defined: -key", "providers", "add", "compatible", "--name", "Paid", "--url", api.URL+"/v1", "--key", key, "--as", "ada")
	out, err := r.cliIn(key+"\n", "providers", "add", "compatible", "--name", "Paid", "--url", api.URL+"/v1", "--billing", "metered", "--key-fd", "0", "--as", "ada")
	if err != nil || !strings.Contains(out, "added paid") || strings.Contains(out, key) {
		t.Fatalf("%v\n%s", err, out)
	}
	if keys, _ := os.ReadFile(r.data + "/keys.json"); !strings.Contains(string(keys), key) {
		t.Fatal("the key was not kept")
	}
	for _, f := range []string{r.data + "/config.json", r.dir() + "/log"} {
		if b, _ := os.ReadFile(f); strings.Contains(string(b), key) {
			t.Errorf("the key is in %s", f)
		}
	}
	r.refused("no API key came on file descriptor 0", "providers", "add", "openai", "--name", "O", "--key-fd", "0", "--as", "ada")

	// The same words as the form, because it is the same code.
	r.refused("name: Give it a name.", "providers", "add", "local", "--url", box.URL+"/v1", "--as", "ada")
	r.refused("slots: A whole number from 1 to 64.", "providers", "add", "local", "--name", "Box", "--url", box.URL+"/v1", "--slots", "100", "--as", "ada")
	r.refused("key: It needs a key.", "providers", "add", "openai", "--name", "O", "--as", "ada")
	if out := r.cliOK("providers", "add", "local", "--name", "Box", "--url", box.URL+"/v1"+"/", "--as", "ada"); !strings.Contains(out, "added box") || !strings.Contains(out, "small-model") {
		t.Fatal(out)
	}
	if !strings.Contains(words(ada.get("/providers")), "Box") {
		t.Fatal("the browser does not show it")
	}
	// What a person who is not an owner may not do in the browser, they may not do here.
	r.refused("This kind of provider cannot be added here.", "providers", "add", "local", "--name", "Mine", "--url", box.URL+"/v1", "--as", "ben")
	r.refused("An owner has to set this up for you", "providers", "add", "claude-code", "--name", "Plan", "--login-dir", r.dir(), "--as", "ben")
	r.refused("uses a provider that is not theirs", "chain", "set", "worker", "--step", "paid/small-model,price_in=1,price_out=1", "--as", "ben")
	r.refused("only an owner can do this", "rules", "set", "--tokens", "5000", "--as", "ben")
	r.refused("there is nobody called", "budget", "5", "--as", "nobody")
	r.refused("there is no such provider of yours", "providers", "remove", "box", "--as", "ben")

	// Paid work runs only once its person has given a budget, as in the browser.
	r.cliOK("chain", "set", "worker", "--step", "paid/small-model,price_in=1,price_out=1,max_tokens=4096", "--as", "ada")
	r.refused("The price has to be a number", "chain", "set", "deep", "--step", "paid/small-model,price_in=cheap", "--as", "ada")
	r.refused("a step is PROVIDER/MODEL", "chain", "set", "deep", "--step", "paid", "--as", "ada")
	if x := r.settled(r.as("ada", plain(core.TierOrchestrator, core.Board))); x.State != core.StateBlocked || !strings.Contains(x.Detail, "budget") || api.calls.Load() != 0 {
		t.Fatalf("%s %s, %d paid calls", x.State, x.Detail, api.calls.Load())
	}
	if out := r.cliOK("budget", "--as", "ada"); !strings.Contains(out, "no daily budget") {
		t.Fatal(out)
	}
	r.refused("a daily budget is an amount in dollars", "budget", "lots", "--as", "ada")
	if out := r.cliOK("budget", "5", "--as", "ada"); !strings.Contains(out, "may spend $5 a day") {
		t.Fatal(out)
	}
	if x := r.settled(r.as("ada", plain(core.TierOrchestrator, core.Board))); x.State != core.StateDone || api.calls.Load() == 0 {
		t.Fatalf("%s %s", x.State, x.Detail)
	}
	r.cliOK("chain", "set", "local", "--step", "box/small-model", "--step", "paid/small-model,price_in=1,price_out=1", "--on-fallback", "ask", "--as", "ada")
	if out := r.cliOK("chain", "show", "--as", "ada"); !strings.Contains(out, "box/small-model, then paid/small-model ($1 in, $1 out); when the first cannot be used: ask") {
		t.Fatal(out)
	}
	var chains map[string]struct {
		Steps      []struct{ Provider, Model string }
		OnFallback string `json:"on_fallback"`
	}
	if err := json.Unmarshal([]byte(r.cliOK("chain", "show", "--json", "--as", "ada")), &chains); err != nil || len(chains["local"].Steps) != 2 || chains["local"].OnFallback != "ask" {
		t.Fatalf("%v %+v", err, chains)
	}

	// What is not given stays, the steps and their prices too. Only --empty empties.
	r.cliOK("chain", "set", "local", "--on-fallback", "stop", "--as", "ada")
	if out := r.cliOK("chain", "show", "--as", "ada"); !strings.Contains(out, "box/small-model, then paid/small-model ($1 in, $1 out); when the first cannot be used: stop") {
		t.Fatal(out)
	}
	r.refused("do not go together", "chain", "set", "local", "--empty", "--step", "box/small-model", "--as", "ada")
	r.cliOK("chain", "set", "local", "--empty", "--as", "ada")
	if out := r.cliOK("chain", "show", "--as", "ada"); !strings.Contains(out, "local         nothing; when") || !strings.Contains(out, "worker        paid/small-model") {
		t.Fatal(out)
	}

	// Rules: what is not given stays; the limits are the browser's.
	r.refused("Tokens: a whole number from 4096 to 10000000", "rules", "set", "--tokens", "10", "--as", "ada")
	r.cliOK("rules", "set", "--tokens", "5000", "--ask-web", "--as", "ada")
	if page := ada.get("/rules"); !strings.Contains(page, `value="5000"`) {
		t.Fatal("the browser does not show the new limit")
	}
	r.cliOK("rules", "set", "--for", "ben", "--helpers", "3", "--as", "ada")
	var v daemon.SettingsView
	if err := json.Unmarshal([]byte(r.cliOK("rules", "show", "--for", "ben", "--json", "--as", "ada")), &v); err != nil ||
		!v.OwnRules || v.Rules.Helpers != 3 || v.Rules.Tokens != 5000 || !v.Rules.AskWeb || v.Common.Helpers == 3 {
		t.Fatalf("%v %+v", err, v)
	}
	r.refused("a whole number from 1 to", "rules", "set", "--for", "ben", "--helpers", "99", "--as", "ben") // stricter only
	r.refused("Tokens: at most 5000, as in the rules for everyone", "rules", "set", "--for", "ben", "--tokens", "6000", "--as", "ben")
	if out := r.cliOK("rules", "show", "--for", "ben", "--as", "ada"); !strings.Contains(out, "helpers at once") || !strings.Contains(out, " 3\n") {
		t.Fatal(out)
	}
	r.cliOK("rules", "common", "--for", "ben", "--as", "ada")
	if out := r.cliOK("rules", "show", "--for", "ben", "--as", "ben"); !strings.Contains(out, "the same as everyone's") {
		t.Fatal(out)
	}

	// Removed, it is gone from every order too; the log says who did each.
	r.cliOK("providers", "remove", "box", "--as", "ada")
	var ps []struct{ ID string }
	if err := json.Unmarshal([]byte(r.cliOK("providers", "--json")), &ps); err != nil || len(ps) != 1 || ps[0].ID != "paid" {
		t.Fatalf("%v %+v", err, ps)
	}
	if out := r.cliOK("chain", "show", "--as", "ada"); strings.Contains(out, "box/") {
		t.Fatal(out)
	}
	if n := r.count("", core.EvSettings); n < 8 {
		t.Fatalf("%d changes on record", n)
	}
}
