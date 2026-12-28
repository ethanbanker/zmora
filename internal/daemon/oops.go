package daemon

import (
	"bytes"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"strings"

	"zmora/internal/model"
)

// OopsPage is what a browser sees where it would get a bare line of text.
type OopsPage struct {
	Shell
	In           bool // somebody is signed in
	Say, Do, Ref string
	Href, Label  string
}

// oopsWriter holds back the plain-text errors that a browser asking for HTML would get,
// and answers them with a page. Anything else passes as it is.
type oopsWriter struct {
	http.ResponseWriter
	s           *web
	r           *http.Request
	in          bool // set once it is known who this is; until then nobody is
	p           model.Person
	wrote, held bool
	code        int
	bare        bytes.Buffer
}

func (o *oopsWriter) WriteHeader(code int) {
	if o.wrote {
		return
	}
	o.wrote = true
	if code >= 400 && strings.HasPrefix(o.Header().Get("Content-Type"), "text/plain") && strings.Contains(o.r.Header.Get("Accept"), "text/html") {
		o.held, o.code = true, code
		return
	}
	o.ResponseWriter.WriteHeader(code)
}

func (o *oopsWriter) Write(b []byte) (int, error) {
	if !o.wrote {
		o.wrote = true
	}
	if o.held {
		return o.bare.Write(b)
	}
	return o.ResponseWriter.Write(b)
}

func (o *oopsWriter) Flush() {
	o.wrote = true
	if !o.held {
		http.NewResponseController(o.ResponseWriter).Flush()
	}
}

func (o *oopsWriter) Unwrap() http.ResponseWriter { return o.ResponseWriter }

// finish sends the page. If it cannot be made, the bare text goes out as it always did.
func (o *oopsWriter) finish() {
	if !o.held {
		return
	}
	code, page, ok := o.page()
	if !ok {
		o.ResponseWriter.WriteHeader(o.code)
		o.ResponseWriter.Write(o.bare.Bytes())
		return
	}
	h := o.Header()
	if code != o.code {
		h.Del("Allow")
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Del("Content-Length")
	o.ResponseWriter.WriteHeader(code)
	o.ResponseWriter.Write(page)
}

func (o *oopsWriter) page() (int, []byte, bool) {
	code := o.code
	if code == 405 && o.in && o.r.Method == "GET" {
		code = 404
	}
	p := OopsPage{Shell: Shell{App: o.s.app, Title: "That did not work"}, In: o.in, Href: "/login", Label: "Sign in"}
	if o.in {
		p.Shell = o.s.shell(scope{me: o.p}, p.Title)
		p.Href, p.Label = "/board", "Go to the board"
	}
	switch {
	case code == 500:
		p.Title, p.Say = "Something went wrong", "Something went wrong on our side."
		p.Do = "Try again in a moment. If it keeps happening, tell whoever runs this, and give them this reference."
		p.Ref = fmt.Sprintf("%08x", rand.Uint32())
		log.Printf("error %s: %s %q: %s", p.Ref, o.r.Method, o.r.URL.Path, strings.TrimSpace(o.bare.String()))
		if u := o.r.URL.RequestURI(); o.in && o.r.Method == "GET" && strings.HasPrefix(u, "/") && !strings.HasPrefix(u, "//") {
			p.Href, p.Label = u, "Try again"
		}
	case !o.in && (code == 401 || code == 403 || code == 404 || code == 405):
		p.Title, p.Say, p.Do = "Please sign in", "You cannot open this page yet.", "Sign in, then try again."
	case code == 429:
		p.Title, p.Say, p.Do = "Too many tries", "There were too many tries.", "Wait a minute, then try again."
	case !o.in:
		p.Say, p.Do = "That did not work.", "Try again."
	case code >= 400 && code < 500 && code != 404 && code != 405:
		p.Title, p.Say, p.Do = "Not done", uiLine(200, o.bare.String()), "Go back to the board and try again."
		if code == 403 && strings.TrimSpace(o.bare.String()) == "make your passkey first" {
			p.Do, p.Href, p.Label = "Make your passkey, then try again.", "/passkey", "Make your passkey"
		}
	case code == 404:
		p.Title, p.Say, p.Do = "Not found", "There is no such page.", "Go back to the board and look for it there."
	case code == 405:
		p.Title, p.Say, p.Do = "Not done", "This page does not take that.", "Go back to the board and try it from there."
	default:
		p.Say, p.Do = "That did not work.", "Go back to the board and try again."
	}
	var b bytes.Buffer
	if err := uiExec(&b, "ui-oops", p); err != nil {
		return 0, nil, false
	}
	return code, b.Bytes(), true
}
