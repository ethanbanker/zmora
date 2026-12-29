package core

import "testing"

// A generic API connector is built from its documentation: name, the useful
// paths, and a harmless read that proves the key. Those are checked before a
// card is shown.
func TestConnectAccountGenericAPI(t *testing.T) {
	good := map[string]any{"api": "https://api.example.com/v1", "name": "Example",
		"about": "Its API: /things, /things/ID.", "test": "/things?limit=1", "why": "to read things"}
	if why := connectInputProblem(good); why != "" {
		t.Fatal(why)
	}
	for name, in := range map[string]map[string]any{
		"test without api": {"service": "github", "test": "/user"},
		"test not a path":  {"api": "https://api.example.com", "test": "things"},
		"about too long":   {"api": "https://api.example.com", "about": string(make([]byte, 601))},
	} {
		if why := connectInputProblem(in); why == "" {
			t.Errorf("%s: accepted", name)
		}
	}
}
