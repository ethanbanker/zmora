package main

import (
	"strings"
	"testing"
)

const htmlAccept = "text/html,application/xhtml+xml"

func (p *person) sendFrom(method, path string, header ...string) (int, string) {
	return p.send(method, path, append([]string{"Origin", p.base}, header...)...)
}

func TestErrorPagesBrowser(t *testing.T) {
	r := newFresh(t)
	ada, nobody := r.signIn(), r.stranger()

	// wrong method: the status stays, a browser gets a page
	code, page := ada.sendFrom("POST", "/board", "Accept", htmlAccept)
	if code != 405 || !strings.Contains(page, `href="/board"`) || strings.Contains(page, "Method Not Allowed") {
		t.Fatal("wrong method:", code, page)
	}
	// an unknown address opened with GET is a 404
	code, page = ada.send("GET", "/halt", "Accept", htmlAccept)
	if code != 404 || !strings.Contains(page, `class="brand"`) || !strings.Contains(page, "<h1>Not found</h1>") {
		t.Fatal("unknown address:", code, page)
	}
	// a program gets what it got
	code, page = ada.sendFrom("POST", "/board", "Accept", "application/json")
	if code != 405 || page != "Method Not Allowed\n" {
		t.Fatalf("program: %d %q", code, page)
	}
	code, page = ada.sendFrom("POST", "/board")
	if code != 405 || page != "Method Not Allowed\n" {
		t.Fatalf("no accept: %d %q", code, page)
	}

	// signed out: nothing about what exists, a way to sign in
	for _, path := range []string{"/board", "/nowhere"} {
		code, page = nobody.sendFrom("POST", path, "Accept", htmlAccept)
		if code != 401 || !strings.Contains(page, `href="/login"`) || strings.Contains(page, `href="/board`) || strings.Contains(page, "Method") {
			t.Fatal("signed out", path, code, page)
		}
		code, page = nobody.sendFrom("POST", path)
		if code != 401 || page != "sign in first\n" {
			t.Fatalf("signed out program %s: %d %q", path, code, page)
		}
	}

	// what was typed never comes back
	code, page = ada.sendFrom("POST", "/%3Cscript%3Ealert(1)%3C/script%3E", "Accept", htmlAccept)
	if code != 405 || strings.Contains(page, "<script>alert") || strings.Contains(page, "alert(1)") {
		t.Fatal("escaping:", code, page)
	}
}

func TestErrorPagesReasonAndTooMany(t *testing.T) {
	r := newFresh(t)
	ada := r.signIn()
	code, page := ada.sendFrom("POST", "/hands/join?a=%<b>", "Accept", htmlAccept)
	if code != 400 || !strings.Contains(page, "invalid URL escape") || !strings.Contains(page, "%&lt;b") || strings.Contains(page, "<b>") && strings.Contains(page, "%<b") {
		t.Fatal("signed-in 400:", code, page)
	}
	code, page = ada.send("POST", "/board", "Accept", htmlAccept)
	if code != 403 || !strings.Contains(page, "Please sign in") {
		t.Fatal("403 before anybody is known:", code, page)
	}
}
