package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Every page renders in every situation, whole, and without raw input in it.
func TestEveryPageInEveryState(t *testing.T) {
	srv := httptest.NewServer(handler())
	defer srv.Close()
	paths := []string{"/", "/tasks/t-70", "/tasks/t-60", "/tasks/t-91", "/tasks/t-88", "/tasks/t-88/browser", "/costs", "/health", "/schedules", "/skills", "/memory", "/memory?q=nothing", "/providers",
		"/providers/new?kind=claude-plan", "/providers/new?kind=local", "/providers/new?kind=openai", "/providers/plan", "/providers/api", "/people", "/accounts", "/agents", "/projects", "/projects/garden-shop", "/projects/trip", "/login",
		"/setup?step=account", "/setup?step=provider", "/setup?step=models", "/setup?step=budget", "/setup?step=done"}
	for _, state := range states {
		for _, p := range paths {
			req, _ := http.NewRequest("GET", srv.URL+p, nil)
			req.AddCookie(&http.Cookie{Name: "as", Value: state})
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(res.Body)
			res.Body.Close()
			s := string(b)
			if res.StatusCode != 200 || !strings.HasSuffix(strings.TrimSpace(s), "</html>") {
				t.Errorf("%s %s: status %d, %d bytes", state, p, res.StatusCode, len(s))
			}
			for _, bad := range []string{"<script>alert", "\u202e", "ZgotmplZ", "<no value>", "%!"} {
				if strings.Contains(s, bad) {
					t.Errorf("%s %s contains %q", state, p, bad)
				}
			}
		}
	}
}
