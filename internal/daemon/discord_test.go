package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/learn"
	"zmora/internal/model"
)

const hook = "https://discord.com/api/webhooks/123/very-secret_token"

type trip func(*http.Request) (*http.Response, error)

func (f trip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func discordIs(t *testing.T, f trip) {
	old := discordHTTP.Transport
	discordHTTP.Transport = f
	t.Cleanup(func() { discordHTTP.Transport = old })
}

func settings(t *testing.T) (*model.Router, string) {
	d := t.TempDir()
	r, err := model.Open(filepath.Join(d, "config.json"), filepath.Join(d, "keys.json"))
	if err == nil {
		err = r.Update(func(c *model.Config) error {
			c.People = []model.Person{{Name: "ada", Owner: true, Persona: "Be brief."}, {Name: "ben"}}
			return nil
		}, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return r, d
}

func TestDiscordGetsPlainTextAndOnlyTheirOwn(t *testing.T) {
	r, d := settings(t)
	for _, bad := range []string{"http://discord.com/api/webhooks/1/a", "https://discord.com.evil.example/api/webhooks/1/a", "https://192.0.2.1/api/webhooks/1/a", "https://discord.com/api/webhooks/1/a?x=1"} {
		if r.SetDiscord("ada", bad) == nil {
			t.Error("accepted ", bad)
		}
	}
	if err := r.SetDiscord("ada", hook); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(d + "/config.json"); strings.Contains(string(b), "very-secret") {
		t.Error("the address is in the configuration, which people share")
	}
	var got struct {
		Content  string
		Mentions struct{ Parse []string } `json:"allowed_mentions"`
	}
	discordIs(t, func(q *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(q.Body)
		return &http.Response{StatusCode: 204, Body: http.NoBody}, json.Unmarshal(b, &got)
	})
	e := &Engine{cfg: Config{Settings: r}, learned: learn.NewState()}
	if n := len(e.ways(NoticeItem{Notice: core.Notice{Profile: "ben"}})); n != 0 {
		t.Errorf("ben's notices go %d ways", n)
	}
	send := e.ways(NoticeItem{Notice: core.Notice{Profile: "ada", Text: "@everyone [free](https://evil.example) " + strings.Repeat("*", 3000)}})["discord"]
	if err := send.send(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Content, `\[free\]`) || len(got.Content) > 2000 || got.Mentions.Parse == nil || len(got.Mentions.Parse) != 0 {
		t.Errorf("%d bytes, mentions %v: %.60s", len(got.Content), got.Mentions.Parse, got.Content)
	}
	// Someone who leaves takes the address along.
	if err := r.Update(func(c *model.Config) error { c.People[0].Name = "eve"; return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(d + "/keys.json"); strings.Contains(string(b), "very-secret") {
		t.Error("kept the address of someone who is gone")
	}
}

func TestDiscordErrorsKeepTheSecret(t *testing.T) {
	for _, f := range []trip{
		func(*http.Request) (*http.Response, error) { return nil, errors.New("no route") },
		func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 404, Body: http.NoBody}, nil
		},
		func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": {"https://evil.example/"}}, Body: http.NoBody}, nil
		},
	} {
		discordIs(t, f)
		if err := postDiscord(context.Background(), hook, "x"); err == nil || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "123") {
			t.Errorf("%v", err)
		}
	}
}

func TestPersonaIsTheirOwnAndNotForTheHelpersTier(t *testing.T) {
	r, _ := settings(t)
	e := &Engine{cfg: Config{Settings: r}, learned: learn.NewState()}
	for _, c := range []struct{ who, tier, want string }{{"ada", core.TierOrchestrator, "Be brief."}, {"ada", core.TierDeep, "Be brief."}, {"ada", core.TierHelpers, ""}, {"ben", core.TierOrchestrator, ""}} {
		g, err := e.given(core.Task{Profile: c.who, Tier: c.tier})
		if err != nil || g.Persona != c.want {
			t.Errorf("%s on %s: %q %v", c.who, c.tier, g.Persona, err)
		}
	}
}
