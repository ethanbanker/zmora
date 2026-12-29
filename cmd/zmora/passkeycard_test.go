package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/webauthn/softkey"
)

// Zmora asks for a passkey itself, in the chat its person is in, and goes on with what
// they asked once they made it. They never type a command.

var cardAtRE = regexp.MustCompile(`action="(/cards/[^/"]+/[^/"]+)/(web|skip)"`)

// cardOf waits for a card in the chat of task id and says where its form posts.
func cardOf(r *rig, p *person, chat, id, want string) (at, page string) {
	r.t.Helper()
	r.until(15*time.Second, "the card: "+want, func() bool {
		page = p.get("/c/" + chat)
		if x := r.task(id); x.Terminal() {
			r.t.Fatalf("it ended: %s %s %q", x.State, x.Detail, outputs(x))
		}
		return cardRE.MatchString(page) && strings.Contains(page, want)
	})
	m := cardAtRE.FindStringSubmatch(page)
	if m == nil {
		r.t.Fatalf("the card has no form: %s", words(page))
	}
	return m[1], page
}

// notNowWeb answers the web card an owner's first chat gets on a machine without a web
// address: not now. What they asked goes on.
func notNowWeb(r *rig, p *person, id string) {
	r.t.Helper()
	at, _ := cardOf(r, p, id, id, "needs a web address first")
	p.post(at+"/skip", url.Values{})
}

// newPasskeyRig: the helper's stand-in, and name found at at (the front when "").
func newPasskeyRig(t *testing.T, name, at string) (*rig, *front, *fakeHost, string) {
	r := newPhase2(t)
	kill9(r.daemon)
	f := r.front()
	if at == "" {
		at = f.addr
	}
	sock := r.dir() + "/host.sock"
	h := newFakeHost(t, sock)
	env := "ZMORA_HOST_SOCK=" + sock
	r.startDaemon(env, "ZMORA_HOST_TEST=1", "ZMORA_HOST_TEST_AT="+name+"="+at)
	r.waitUp()
	return r, f, h, env
}

func TestZmoraAsksForAPasskeyItselfAndGoesOn(t *testing.T) {
	r, f, h, _ := newPasskeyRig(t, siteName, "")
	p := r.signIn()
	// The person asks something; Zmora has no web address, so no passkey can be made.
	// Before it thinks, a card says so and offers to put it on the web.
	first := p.said(nil, turnsJSON(answer("It is four.")))
	id := first.ID
	at, page := cardOf(r, p, id, id, "Make your passkey: Zmora needs a web address first")
	if !strings.Contains(page, `name="name"`) || alwaysRE.MatchString(page) {
		t.Fatalf("the web card: %s", words(page))
	}
	if x := r.task(id); len(outputs(x)) != 0 || x.State != core.StateRunning {
		t.Fatalf("it went on before the card was answered: %s %q", x.State, outputs(x))
	}
	// A name that is not one: the card says so and stays.
	p.post(at+"/web", url.Values{"name": {"not a name"}})
	if page = p.get("/c/" + id); !strings.Contains(page, "looks like zmora.example.com") || len(h.started()) != 0 {
		t.Fatalf("a wrong name: %s; helper %v", words(page), h.started())
	}
	p.post(at+"/web", url.Values{"name": {"https://" + siteName + "/"}})
	// Each step after it is the helper's; Cloudflare's sign-in is a card.
	_, page = cardOf(r, p, id, id, "Sign in to Cloudflare")
	if !strings.Contains(page, `href="https://dash.cloudflare.com/argotunnel?`) {
		t.Fatalf("the Cloudflare card: %s", words(page))
	}
	h.finish("cloudflare_sign_in", "signed in to Cloudflare")
	// Then the name leads here, and the passkey card links to it, over https.
	_, page = cardOf(r, p, id, id, "Make my passkey")
	link := linkRE.FindString(page)
	if link == "" {
		t.Fatalf("the passkey card has no link to https://%s: %s", siteName, words(page))
	}
	if got := strings.Join(h.started(), ","); got != "install_tunnel,cloudflare_sign_in,make_tunnel zmora,route_address "+siteName {
		t.Fatalf("the helper did %s", got)
	}
	for _, f := range []string{"events.jsonl", "tasks.jsonl"} {
		if b, _ := os.ReadFile(r.dir() + "/" + f); strings.Contains(string(b), strings.TrimPrefix(link, "https://"+siteName+"/join#")) {
			t.Errorf("the passkey link is in %s", f)
		}
	}
	// The phone, on the home Wi-Fi, opens the link at the site's own name and makes it.
	phone := f.visitor("10.0.0.7")
	phone.must("/join", "invite", link)
	key := softkey.New(-7)
	if code, x := phone.makes(key, ""); code != 200 {
		t.Fatalf("the phone made no passkey: %d %v", code, x)
	}
	// What they asked goes on by itself, and the site opens, for passkeys only.
	x := r.settled(id)
	if x.State != core.StateDone || x.Result == nil || x.Result.Summary != "It is four." {
		t.Fatalf("after the passkey: %s %s %+v", x.State, x.Detail, x.Result)
	}
	again := f.visitor("203.0.113.40")
	if again.taps(key); !again.in() {
		t.Error("the new passkey does not get in from the internet")
	}
	// Now the site is open, the person signs in there with the passkey, on any device,
	// and the next chat asks nothing.
	p = again
	second := p.said(&first, turnsJSON(answer("Hello again.")))
	if y := r.settled(second.ID); y.State != core.StateDone || cardRE.MatchString(p.get("/c/"+id)) {
		t.Fatalf("a second chat: %s %s", y.State, y.Detail)
	}

	// Lost the phone: in the chat, Zmora gives a card for another one, and the task goes on.
	third := p.said(&first, turnsJSON(use("passkey_check", map[string]string{}), use("passkey_new", map[string]string{}), answer("Done.")))
	_, page = cardOf(r, p, id, third.ID, "Make another passkey")
	link = linkRE.FindString(page)
	other := f.visitor("203.0.113.41")
	other.must("/join", "invite", link)
	if code, x := other.makes(softkey.New(-7), ""); code != 200 {
		t.Fatalf("a second passkey: %d %v", code, x)
	}
	y := r.settled(third.ID)
	out := strings.Join(outputs(y), "\n")
	if y.State != core.StateDone || !strings.Contains(out, "It leads to this Zmora.") || !strings.Contains(out, "made a passkey for "+siteName) {
		t.Fatalf("recovery: %s %s %q", y.State, y.Detail, out)
	}
}

// The name Zmora has leads to another machine: no passkey is asked for there, the chat
// says why, and the person still gets in on the own network instead of being sent there.
// elsewhere is another machine's web server, which sends everybody on to its own page.
func elsewhere(t *testing.T) string {
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, "https://elsewhere.test/login", http.StatusSeeOther)
	}))
	t.Cleanup(s.Close)
	return s.Listener.Addr().String()
}

func TestAPasskeyIsNotAskedForAtANameThatLeadsElsewhere(t *testing.T) {
	r, _, _, _ := newPasskeyRig(t, "elsewhere.test", elsewhere(t))
	p := r.signIn()
	r.cliOK("site", "https://elsewhere.test") // another server answers there
	r.cliOK("invite", "--for", "ada")
	r.cliOK("site", "--open")
	for i := 0; ; i++ {
		code, page := p.page("/")
		if code == 200 && !strings.Contains(page, `data-page="door"`) {
			break
		}
		if i == 100 {
			t.Fatalf("on the own network the person is sent away: %d %s", code, words(page))
		}
		time.Sleep(100 * time.Millisecond)
	}
	x := p.said(nil, turnsJSON(use("passkey_check", map[string]string{}), answer("Seen.")))
	at, page := cardOf(r, p, x.ID, x.ID, "leads to another machine")
	if !strings.Contains(page, "something else answers there (303, it sends on to https://elsewhere.test/login)") {
		t.Errorf("the card does not say what answers there: %s", words(page))
	}
	if !strings.Contains(page, "Move elsewhere.test here") {
		t.Fatalf("the move card: %s", words(page))
	}
	p.post(at+"/skip", url.Values{})
	y := r.settled(x.ID)
	out := strings.Join(outputs(y), "\n")
	if y.State != core.StateDone || !strings.Contains(out, "does not lead to this Zmora") {
		t.Fatalf("%s %s %q", y.State, y.Detail, out)
	}
	if code, page := p.page("/"); code != 200 || strings.Contains(page, `data-page="door"`) {
		t.Errorf("on the own network the person is sent away: %d %s", code, words(page))
	}
}
