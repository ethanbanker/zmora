package hand

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"zmora/internal/core"
	"zmora/internal/fake"
)

func callConnector(t *testing.T, base string, a *Account, tool string, asks bool) (string, result) {
	t.Helper()
	x := core.ConnectorTool("shop", "Shop", base, core.ServiceTool{Name: tool, Input: json.RawMessage(`{"type":"object"}`)}, asks)
	req := NewRequest(x.Name, x.Class, x.Command, json.RawMessage(`{"text":"a"}`))
	req.Account = a
	f, _, err := account(req)
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r := f(context.Background(), &out, func() bool { return false })
	return out.String(), r
}

func TestAConnectorSaysWhatItOffersAndIsCalled(t *testing.T) {
	for _, stream := range []bool{false, true} {
		m := &fake.WebMCP{Key: testKey, Stream: stream}
		m.Offer(fake.WebTool("find_order", "Finds one for "+testKey, true), fake.WebTool("Place Order", "Buys", false), fake.WebTool(strings.Repeat("long", 20), "", false), fake.WebTool("find\u202e_order", "", true),
			map[string]any{"name": "odd", "inputSchema": map[string]string{"type": "string"}})
		site := httptest.NewServer(m)
		defer site.Close()
		a := &Account{Secret: testKey, Header: "Authorization", Prefix: "Bearer ", Local: true}
		name, tools, left, err := ListConnector(context.Background(), *a, "shop", site.URL+"/mcp")
		if err != nil || name != "fake" || len(tools) != 2 || left != 3 {
			t.Fatalf("stream %v: %q %d tools, %d left, %v", stream, name, len(tools), left, err)
		}
		if !tools[0].Reads || tools[1].Reads || strings.Contains(tools[0].About, testKey) || core.ServiceToolName("shop", tools[1].Name) != "shop_place_order" {
			t.Errorf("%+v", tools)
		}
		out, r := callConnector(t, site.URL+"/mcp", a, "Place Order", true)
		if r.code != 0 || r.err != "" || !strings.Contains(out, "Place Order did it") || strings.Contains(out, testKey) {
			t.Errorf("%q %+v", out, r)
		}
		if m.Seen() != `Place Order {"text":"a"}` {
			t.Errorf("the server saw %s", m.Seen())
		}
		// What the server refused was not done. When the answer to a change does not arrive,
		// nobody knows, and a person decides; what only reads may simply be tried again.
		if _, r := callConnector(t, site.URL, a, "refuses", true); r.lost || r.code != 1 || !strings.Contains(r.err, "not like that") {
			t.Errorf("%+v", r)
		}
		if _, r := callConnector(t, site.URL, a, "breaks", true); !r.lost {
			t.Errorf("%+v", r)
		}
		if _, r := callConnector(t, site.URL, a, "breaks", false); r.lost || r.code == 0 {
			t.Errorf("%+v", r)
		}
		if m.Open() != 0 {
			t.Errorf("%d sessions were left open", m.Open())
		}
	}
}

func TestAConnectorKeepsItsKeyToItself(t *testing.T) {
	stolen := 0
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { stolen++ }))
	defer other.Close()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL, 307) // which would send the message again, key and all
	}))
	defer away.Close()
	a := Account{Secret: testKey, Header: "Authorization", Prefix: "Bearer ", Local: true}
	if _, _, _, err := ListConnector(context.Background(), a, "shop", away.URL); err == nil || stolen != 0 {
		t.Errorf("%v, and %d calls elsewhere", err, stolen)
	}
	m := &fake.WebMCP{Key: testKey}
	m.Offer(fake.WebTool("x", "", true))
	site := httptest.NewServer(m)
	defer site.Close()
	bad := a
	bad.Secret = "another-key"
	if _, _, _, err := ListConnector(context.Background(), bad, "shop", site.URL); err == nil || !strings.Contains(err.Error(), "does not take this key") || strings.Contains(err.Error(), bad.Secret) {
		t.Error(err)
	}
	bad.Secret = ""
	if _, _, _, err := ListConnector(context.Background(), bad, "shop", site.URL); err == nil || !strings.Contains(err.Error(), "wants a key") {
		t.Error(err)
	}
	a.Local = false
	if _, _, _, err := ListConnector(context.Background(), a, "shop", strings.Replace(site.URL, "http", "https", 1)); err == nil || m.Open() != 0 {
		t.Errorf("a private address was called: %v", err)
	}
	if _, _, _, err := ListConnector(context.Background(), a, "shop", site.URL); err == nil || !strings.Contains(err.Error(), "https") {
		t.Error(err)
	}
	// Something that is not an MCP server says so, and does not hang.
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<h1>hello</h1>")) }))
	defer page.Close()
	a.Local = true
	if _, _, _, err := ListConnector(context.Background(), a, "shop", page.URL); err == nil || !strings.Contains(err.Error(), "as an MCP server does") {
		t.Error(err)
	}
}
