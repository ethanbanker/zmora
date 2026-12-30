package hand

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func browserHere(t *testing.T) string {
	exe := FindBrowser()
	if exe == "" {
		t.Skip("no Chromium on this machine")
	}
	return exe
}

func newBrowserServer(t *testing.T) *Server {
	d := t.TempDir()
	s, err := NewServer(Options{Name: "h", State: d + "/state", Work: d + "/work", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestChromeStartsInTheSandbox(t *testing.T) {
	exe := browserHere(t)
	s := newBrowserServer(t)
	c, err := startChrome(exe, t.TempDir()+"/b", t.TempDir()+"/files", s, func(string, string, json.RawMessage) {}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer c.end()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var v struct{ Product string }
	if err := c.call(ctx, "", "Browser.getVersion", nil, &v); err != nil {
		c.end()
		t.Fatalf("%v: %s", err, c.why)
	}
	t.Log(v.Product)
}
