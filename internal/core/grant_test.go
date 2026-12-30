package core

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSiteOf(t *testing.T) {
	for in, want := range map[string]string{
		"https://Example.com/a?b": "example.com", "http://a.b:8080/x": "a.b:8080", " https://x.org. ": "x.org",
		"https://evil.com" + "@good.com/": "", "ftp://x.org": "", "https://": "", "x.org": "", "https://:80/": "",
		"https://good.com\\@evil.com": "", "javascript:alert(1)": "",
	} {
		if got := SiteOf(in); got != want {
			t.Errorf("SiteOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func approval(tool, class string, input any) Approval {
	b, _ := json.Marshal(input)
	return Approval{CallID: "c1", Tool: tool, Class: class, Input: b, Hash: "h"}
}

func TestScopeIsNarrow(t *testing.T) {
	web := func(u string) Approval { return approval("web_get", ClassExternalRead, map[string]string{"url": u}) }
	a, _ := ScopeOf(web("https://a.example/x"))
	b, _ := ScopeOf(web("https://a.example/y?z"))
	c, _ := ScopeOf(web("https://b.example/x"))
	if a != b || a == c || a.Site != "a.example" {
		t.Fatal(a, b, c)
	}
	if _, ok := ScopeOf(web("not an address")); ok {
		t.Fatal("a web call with no site can be always allowed")
	}
	up := func(action string) Approval {
		return approval(HostUpkeep, ClassHost, map[string]string{"action": action})
	}
	x, ok1 := ScopeOf(up("update_apply"))
	y, ok2 := ScopeOf(up("restart"))
	if !ok1 || !ok2 || x == y {
		t.Fatal("upkeep actions share an always-allow", x, y)
	}
	if _, ok := ScopeOf(up("rm -rf /")); ok {
		t.Fatal("an unknown action can be always allowed")
	}
	for _, class := range []string{ClassExternalWrite, ClassDestructive, ClassSpend, "", "made-up"} {
		if _, ok := ScopeOf(approval("x", class, map[string]string{})); ok {
			t.Error(class, "can be always allowed")
		}
	}
	// Zmora's own web steps are upkeep (TestHostWebIsUpkeepNotSending), but the
	// person's Cloudflare sign-in is not.
	if _, ok := ScopeOf(approval(HostWeb, ClassExternalWrite, map[string]string{"action": "cloudflare_sign_in"})); ok {
		t.Error("cloudflare_sign_in can be always allowed")
	}
	if _, ok := ScopeOf(approval("my_tool", ClassHost, map[string]string{"action": "restart"})); ok {
		t.Fatal("a tool that is not the helper can be always allowed as host")
	}
	f := web("https://a.example/")
	f.Files = []File{{Path: "x"}}
	if _, ok := ScopeOf(f); ok {
		t.Fatal("a call that writes files can be always allowed")
	}
}

func TestCovers(t *testing.T) {
	a := approval("web_get", ClassExternalRead, map[string]string{"url": "https://a.example/x"})
	s, _ := ScopeOf(a)
	g := Grant{ID: "g1", Person: "ada", By: "ada", Scope: s}
	mine := Task{Profile: "ada"}
	if !g.Covers(mine, a) {
		t.Fatal("does not cover its own scope")
	}
	agent := mine
	agent.Spec.Agent = &ByAgent{}
	if !g.Covers(agent, a) {
		t.Fatal("does not cover an agent-started task of its own person")
	}
	other := Task{Profile: "ben"}
	otherAgent := other
	otherAgent.Spec.Agent = &ByAgent{}
	revoked := g
	revoked.Revoked = "now"
	if g.Covers(other, a) || g.Covers(otherAgent, a) || revoked.Covers(mine, a) || revoked.Covers(agent, a) {
		t.Fatal("covers someone else's task, or after it was taken back")
	}
	for _, class := range []string{ClassSpend, ClassDestructive, ClassExternalWrite} {
		if g.Covers(agent, approval("web_get", class, map[string]string{"url": "https://a.example/x"})) {
			t.Fatal("covers", class, "in an agent-started task")
		}
	}
	widened := g
	widened.Class = ClassExternalWrite // as if the record were edited
	if widened.Covers(mine, approval("web_get", ClassExternalWrite, map[string]string{"url": "https://a.example/x"})) {
		t.Fatal("covers sending out")
	}
}

// Whatever the daemon does, the core does not take an always-allow's yes for what
// sends out, deletes or spends.
func TestApplyRefusesAGrantForWhatAlwaysAsks(t *testing.T) {
	for _, class := range []string{ClassExternalRead, ClassExternalWrite, ClassDestructive, ClassSpend} {
		a := approval("web_get", class, map[string]string{"url": "https://a.example/"})
		tk := Task{ID: "t1", Profile: "ada", State: StateWaiting}
		tk.Steps = []Step{{N: 1, Call: &Call{ToolRequested: ToolRequested{CallID: "c1", Tool: "x", Class: class}, State: CallRequested, Approval: &a}}}
		ev := Event{Type: EvApprovalDecided, TaskID: "t1"}
		ev.Payload, _ = json.Marshal(Decided{CallID: "c1", Decision: Approve, By: "ada", Shown: "h", Hash: "h", Grant: "g1"})
		_, err := Apply(tk, ev)
		if class == ClassExternalRead { // the control: what can be always allowed is taken
			if err != nil {
				t.Fatal("control:", err)
			}
		} else if err == nil || !strings.Contains(err.Error(), "always-allow") {
			t.Error(class, ": the core took an always-allow's yes:", err)
		}
	}
}

// Putting Zmora itself on the web is upkeep: approve all and always-allows cover
// each step but the person's own Cloudflare sign-in.
func TestHostWebIsUpkeepNotSending(t *testing.T) {
	for _, action := range []string{"install_tunnel", "make_tunnel", "route_address", "use_address"} {
		a := approval(HostWeb, ClassExternalWrite, map[string]string{"action": action, "address": "zmora.example.com", "name": "zmora"})
		if s, ok := ScopeOf(a); !ok || s.Action != action {
			t.Errorf("%s: scope %+v %v", action, s, ok)
		}
		if !ModeSays(ModeApproveAll, a) {
			t.Errorf("%s: approve all does not cover it", action)
		}
	}
	a := approval(HostWeb, ClassExternalWrite, map[string]string{"action": "cloudflare_sign_in"})
	if _, ok := ScopeOf(a); ok || ModeSays(ModeApproveAll, a) {
		t.Error("the person's Cloudflare sign-in can be always allowed")
	}
	if !ModeSays(ModeYolo, a) {
		t.Error("YOLO does not cover it")
	}
}
