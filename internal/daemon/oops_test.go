package daemon

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"zmora/internal/learn"
	"zmora/internal/model"
)

func TestErrorPagesInternal(t *testing.T) {
	s := &web{app: "Zmora"}
	h := func(w http.ResponseWriter, r *http.Request) {
		ow := &oopsWriter{ResponseWriter: w, s: s, r: r}
		defer ow.finish()
		http.Error(ow, "open /secret/path/key: boom", 500)
	}
	ask := func(accept string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/x", nil)
		if accept != "" {
			r.Header.Set("Accept", accept)
		}
		h(w, r)
		return w
	}
	w := ask("text/html")
	if w.Code != 500 || !regexp.MustCompile(`Reference: <b>[0-9a-f]{8}</b>`).MatchString(w.Body.String()) || strings.Contains(w.Body.String(), "secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	w = ask("application/json")
	if w.Code != 500 || w.Body.String() != "open /secret/path/key: boom\n" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestErrorPagesSignedOutAndFailing(t *testing.T) {
	s := &web{app: "Zmora"}
	run := func(code int, text string, flush bool) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("POST", "/x", nil)
		r.Header.Set("Accept", "text/html")
		ow := &oopsWriter{ResponseWriter: w, s: s, r: r}
		if flush {
			ow.Flush()
		}
		http.Error(ow, text, code)
		ow.finish()
		return w
	}
	w := run(429, "slow down", false)
	b := w.Body.String()
	if w.Code != 429 || !strings.Contains(b, "too many tries") || strings.Contains(b, "Please sign in") || strings.Contains(b, "slow down") {
		t.Fatal(w.Code, b)
	}
	w = run(400, "secret <b>reason</b>", false)
	if w.Code != 400 || strings.Contains(w.Body.String(), "secret") || !strings.Contains(w.Body.String(), "Try again") {
		t.Fatal(w.Code, w.Body.String())
	}
	old := uiPages
	uiPages = template.Must(template.New("none").Parse(""))
	w = run(418, "bare words", false)
	uiPages = old
	if w.Code != 418 || w.Body.String() != "bare words\n" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = run(404, "late", true)
	if w.Code != 200 || w.Body.String() != "late\n" {
		t.Fatal("flush:", w.Code, w.Body.String())
	}
}

func TestErrorPagesPasskeyAndEscape(t *testing.T) {
	r, err := model.Open(t.TempDir()+"/config.json", t.TempDir()+"/secrets.json")
	if err != nil {
		t.Fatal(err)
	}
	s := &web{app: "Zmora", e: &Engine{cfg: Config{Settings: r}, learned: learn.NewState(), model: r}}
	for text, want := range map[string]string{"make your passkey first": `href="/passkey"`, "no <b>such</b> thing": "no &lt;b&gt;such&lt;/b&gt; thing"} {
		w := httptest.NewRecorder()
		q := httptest.NewRequest("POST", "/x", nil)
		q.Header.Set("Accept", "text/html")
		ow := &oopsWriter{ResponseWriter: w, s: s, r: q, in: true, p: model.Person{Name: "ada"}}
		http.Error(ow, text, 403)
		ow.finish()
		if w.Code != 403 || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", text, w.Code, w.Body.String())
		}
	}
}
