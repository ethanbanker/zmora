package daemon

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"zmora/internal/model"
)

// Dec 30, live: adding an agent and updating kept asking the owner for a
// passkey again, then dumped him on People (or Your account) to navigate
// back from. His call: already logged in is enough for an owner. Everybody
// else still shows a fresh passkey, and the step-up returns to its page.
func TestAnOwnerIsNotAskedForAPasskeyAgain(t *testing.T) {
	r, _ := settings(t)
	if err := r.SetSite("https://zmora.example.com", true); err != nil {
		t.Fatal(err)
	}
	s := &web{e: &Engine{cfg: Config{Settings: r}}}
	stale := ticket{name: "ada", id: strongID + "x", issued: time.Now().Add(-time.Hour).UnixNano()}
	for name, c := range map[string]struct {
		me   model.Person
		want bool // asked again
	}{
		"owner, passkey an hour ago": {model.Person{Name: "ada", Owner: true}, false},
		"not an owner, same":         {model.Person{Name: "ben"}, true},
		"nobody":                     {model.Person{}, true},
	} {
		req := httptest.NewRequest("POST", "https://zmora.example.com/agents", nil)
		req = req.WithContext(context.WithValue(context.WithValue(req.Context(), viewerKey{}, c.me), ticketKey{}, stale))
		if asked := s.sure(req) != nil; asked != c.want {
			t.Errorf("%s: asked again=%v, want %v", name, asked, c.want)
		}
	}
}

func TestTheStepUpReturnsToWhereItStarted(t *testing.T) {
	for in, want := range map[string]string{
		"/agents": "/agents", "/health#update": "/health#update", "/people#agents": "/people#agents",
		"/c/t_4f27a666bf99": "/c/t_4f27a666bf99", "/projects/abc-1": "/projects/abc-1", "/": "/",
		"/c/../settings": "/me", "//evil.example/c/x": "/me", "/c/x?y=1": "/me",
		"https://x/c/y": "/me", "/people#agents?x": "/me", "": "/me",
	} {
		if got := sureTo(in); got != want {
			t.Errorf("sureTo(%q)=%q, want %q", in, got, want)
		}
	}
	for name, c := range map[string]struct{ referer, fallback, want string }{
		"from Agents":   {"https://zmora.example.com/agents", "/people#agents", "/sure?to=%2Fagents"},
		"from Health":   {"https://zmora.example.com/health", "/health#update", "/sure?to=%2Fhealth%23update"},
		"from People":   {"https://zmora.example.com/people", "/people#agents", "/sure?to=%2Fpeople%23agents"},
		"no referer":    {"", "/people#agents", "/sure?to=%2Fpeople%23agents"},
		"query referer": {"https://zmora.example.com/agents?x=1", "/people#agents", "/sure?to=%2Fpeople%23agents"},
	} {
		req := httptest.NewRequest("POST", "https://zmora.example.com/agents", nil)
		if c.referer != "" {
			req.Header.Set("Referer", c.referer)
		}
		if got := sureBack(req, c.fallback); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A cloud agent cannot connect while agents may come in only from the own
// network, and nothing on the page said so. The owner now sees why, and the
// one press that lets them in.
func TestPeoplePageSaysWhenCloudAgentsCannotConnect(t *testing.T) {
	shut := uiHTML(t, PeoplePage{Shell: Shell{Viewer: Viewer{Name: "ada", Owner: true}}, AgentsShut: true})
	uiHas(t, shut, "cannot connect yet", `action="/access/site-agents"`, "Let agents in from the internet")
	open := uiHTML(t, PeoplePage{Shell: Shell{Viewer: Viewer{Name: "ada", Owner: true}}, AgentsOpen: true})
	uiHas(t, open, "may come in from the internet", `action="/access/site-agents"`)
	uiLacks(t, open, "cannot connect yet")
}
