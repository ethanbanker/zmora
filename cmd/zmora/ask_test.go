package main

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var askNumber = regexp.MustCompile(`data-wait>(\d{3} \d{3})<`)

// stranger is a browser that never signed in.
func (r *rig) stranger() *person {
	jar, _ := cookiejar.New(nil)
	return &person{r, r.webBase(), &http.Client{Jar: jar, Timeout: 20 * time.Second}}
}

func (p *person) asks() string {
	p.r.t.Helper()
	m := askNumber.FindStringSubmatch(p.must("/login/ask"))
	if m == nil {
		p.r.t.Fatal("no number")
	}
	return m[1]
}

func TestADeviceIsLetInByItsNumber(t *testing.T) {
	r := newFresh(t)
	ada, phone, other := r.signIn(), r.stranger(), r.stranger()
	number := phone.asks()
	if phone.get("/login/ask"); phone.signedIn() {
		t.Fatal("asking alone let it in")
	}
	if page := ada.must("/phone/let-in", "number", number); !strings.Contains(page, "127.0.0.1") || !strings.Contains(page, number) {
		t.Error("it does not say which device: " + words(page))
	}
	if phone.get("/login/ask"); phone.signedIn() {
		t.Fatal("looking at it let it in")
	}
	ada.must("/phone/let-in", "number", number, "op", "yes")
	// The number is no secret: only the browser that asked gets in.
	other.get("/login/ask")
	other.asks()
	if other.get("/login/ask"); other.signedIn() {
		t.Error("another browser got in")
	}
	if n, _ := other.post("/login", url.Values{"token": {number}}); n != 401 {
		t.Errorf("the number was taken as a code: %d", n)
	}
	thief := phone.copied()
	if phone.get("/login/ask"); !phone.signedIn() {
		t.Error("it was let in, but is not signed in")
	}
	if thief.get("/login/ask"); thief.signedIn() {
		t.Error("being let in worked twice")
	}
	if n, _ := ada.post("/phone/let-in", url.Values{"number": {number}, "op": {"yes"}}); n != 409 {
		t.Errorf("a number that was used: %d", n)
	}
	if n, _ := r.stranger().post("/phone/let-in", url.Values{"number": {number}, "op": {"yes"}}); n != 401 {
		t.Errorf("a stranger let somebody in: %d", n)
	}
}

func TestADeviceIsTurnedAway(t *testing.T) {
	r := newFresh(t)
	ada, phone := r.signIn(), r.stranger()
	ada.must("/phone/let-in", "number", phone.asks(), "op", "no")
	if page := phone.get("/login/ask"); !strings.Contains(page, "Turned away") || phone.signedIn() {
		t.Error("not turned away: " + words(page))
	}
}

// Nobody can fill the list of those who ask.
func TestAskingIsLimited(t *testing.T) {
	r := newFresh(t)
	p := r.stranger()
	for range 10 {
		p.asks()
	}
	if n, _ := p.post("/login/ask", nil); n != 429 {
		t.Errorf("the eleventh time: %d", n)
	}
}

func TestTheMachineLetsADeviceIn(t *testing.T) {
	r := newFresh(t)
	first := r.stranger()
	number := first.asks()
	if out := r.cliOK("allow", number, "--look"); !strings.Contains(out, number) || first.signedIn() {
		t.Fatal(out)
	}
	r.cliOK(append([]string{"allow"}, strings.Fields(number)...)...) // as the page shows it
	if page := first.get("/login/ask"); !strings.Contains(page, `action="/people"`) {
		t.Fatal("the first device does not get to setup: " + words(page))
	}
	first.must("/people", "name", "Ada", "from", "setup")
	second := r.stranger()
	number = second.asks()
	r.refused("nobody", "allow", number, "--as", "Bob")
	r.refused("number", "allow", "000")
	r.cliOK("allow", strings.ReplaceAll(number, " ", ""))
	if second.get("/login/ask"); !second.signedIn() {
		t.Error("the second device is not in")
	}
}

// One who was let in to set it up does not get in once somebody else did that.
func TestSetupIsForTheFirstOnly(t *testing.T) {
	r := newFresh(t)
	late, first := r.stranger(), r.stranger()
	r.cliOK("allow", late.asks())
	r.cliOK("allow", first.asks())
	first.get("/login/ask")
	first.must("/people", "name", "Ada", "from", "setup")
	if late.get("/login/ask"); late.signedIn() {
		t.Error("the late one got in")
	}
}

// sudo and timers may not set HOME; the data is still the user's own.
func TestTheDataIsFoundWithoutHOME(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("ZMORA_DATA", "")
	if d := defaultData(); !filepath.IsAbs(d) {
		t.Errorf("without HOME: %q", d)
	}
}
