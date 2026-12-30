package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
)

// A passkey, asked for where the person already is: their chat. Before a person's chat
// task thinks for the first time, Zmora looks whether they could sign in with a passkey
// at its address. If not, and something can be done about it now, a card says why and
// what to do; the task waits for it and goes on by itself with what they asked.
//
// Browsers make passkeys only for a name reached over https, never for a number such as
// an IP address or a page over plain http. So a Zmora without a web address cannot give a
// passkey at all: its card offers to put it on the web first, step by step, on cards.
// A name that leads to another machine would make a passkey for that one: its card says
// so, and offers to move the name here.

// Why a person needs a passkey card now; "" when they do not.
const (
	needNoName    = "noname"    // Zmora has no web address yet
	needElsewhere = "elsewhere" // its address leads to something that is not this Zmora
	needMissing   = "missing"   // the address leads here, and the person has no passkey there
)

// Where the site's address leads, as last seen.
const (
	leadsHere      = "here"
	leadsElsewhere = "elsewhere"
	leadsUnknown   = "unknown" // no answer: no name yet in DNS, a tunnel down, no way out
)

type passkeyState struct {
	mu      sync.Mutex
	passed  map[string]bool // tasks that were looked at
	looking bool
	lead    struct {
		addr, how, detail string
		at                time.Time
	}
}

const (
	passkeyQuiet = 24 * time.Hour  // after "not now" the card waits this long to ask again
	leadFresh    = 2 * time.Minute // how long a look at the address counts
)

// leads says where the site's address leads now, and what was seen.
func (e *Engine) leads(ctx context.Context) (how, detail string) {
	addr := e.cfg.Settings.Config().Public().Address
	if !strings.HasPrefix(addr, "https://") {
		return leadsUnknown, "no address"
	}
	st := &e.pk
	st.mu.Lock()
	if st.lead.addr == addr && time.Since(st.lead.at) < leadFresh {
		how, detail = st.lead.how, st.lead.detail
		st.mu.Unlock()
		return how, detail
	}
	st.mu.Unlock()
	how, detail = lookOnce(ctx, addr)
	st.mu.Lock()
	st.lead.addr, st.lead.how, st.lead.detail, st.lead.at = addr, how, detail, time.Now()
	st.mu.Unlock()
	return how, detail
}

// leadsSeen says what was last seen at the address without waiting, and looks again in
// the background when that is old. For pages, which must not wait on the network.
func (e *Engine) leadsSeen() string {
	addr := e.cfg.Settings.Config().Public().Address
	st := &e.pk
	st.mu.Lock()
	how, fresh := st.lead.how, st.lead.addr == addr && time.Since(st.lead.at) < leadFresh
	if st.lead.addr != addr {
		how = leadsUnknown
	}
	looking := st.looking
	if !fresh && !looking {
		st.looking = true
	}
	st.mu.Unlock()
	if !fresh && !looking {
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			e.leads(ctx)
			st.mu.Lock()
			st.looking = false
			st.mu.Unlock()
		}()
	}
	return how
}

// lookOnce asks at addr for a token only this process knows, once.
func lookOnce(ctx context.Context, addr string) (how, detail string) {
	b := make([]byte, 16)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	reachTokens.Store(tok, true)
	defer reachTokens.Delete(tok)
	cl := reachClient(6 * time.Second)
	req, err := http.NewRequestWithContext(ctx, "GET", addr+reachPath+tok, nil)
	if err != nil {
		return leadsUnknown, err.Error()
	}
	res, err := cl.Do(req)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return leadsUnknown, err.Error()
	}
	body, _ := io.ReadAll(io.LimitReader(res.Body, 200))
	res.Body.Close()
	if res.StatusCode == 200 && string(body) == "zmora "+tok {
		return leadsHere, "it answers as this Zmora"
	}
	if res.StatusCode >= 500 { // a tunnel or server that is down says nothing about whose name it is
		return leadsUnknown, fmt.Sprintf("the name answers, but nothing behind it does (%d): a tunnel may be down", res.StatusCode)
	}
	d := fmt.Sprintf("something else answers there (%d", res.StatusCode)
	if l := res.Header.Get("Location"); l != "" {
		d += ", it sends on to " + core.Ends(l, 80)
	}
	return leadsElsewhere, d + ")"
}

// PasskeyNeed is what Zmora sees about a person's passkey.
type PasskeyNeed struct {
	Why    string // needNoName, needElsewhere, needMissing or ""
	Host   string // the site's host name, if it has one
	Open   bool
	Lead   string
	Detail string // what was seen at the address
	Here   int    // the person's passkeys for Host
	Other  []string
}

func (e *Engine) passkeyNeed(ctx context.Context, person string) PasskeyNeed {
	site := e.cfg.Settings.Config().Public()
	var n PasskeyNeed
	n.Open = site.Open
	if u, err := url.Parse(site.Address); err == nil && u.Scheme == "https" && u.Host != "" {
		n.Host = u.Hostname()
	}
	if a, err := e.access.read(); err == nil {
		for _, k := range a.of(person).Passkeys {
			if k.RP == n.Host && n.Host != "" {
				n.Here++
			} else if !slices.Contains(n.Other, k.RP) {
				n.Other = append(n.Other, k.RP)
			}
		}
	}
	if n.Host == "" {
		n.Why, n.Lead = needNoName, leadsUnknown
		return n
	}
	n.Lead, n.Detail = e.leads(ctx)
	switch {
	case n.Lead == leadsElsewhere:
		n.Why = needElsewhere
	case n.Here == 0:
		n.Why = needMissing
	}
	return n
}

// Words says what Zmora sees, for the person and the model; it has no secrets.
func (n PasskeyNeed) Words(person string) string {
	var l []string
	if n.Host == "" {
		l = append(l, "Zmora's web address: none yet. Passkeys need one: browsers make them only for a name reached over https, never for a number such as an IP address or a plain http page.")
	} else {
		open := "for the own network only"
		if n.Open {
			open = "open to the internet, passkeys only"
		}
		l = append(l, "Zmora's web address: https://"+n.Host+", "+open+".")
		switch n.Lead {
		case leadsHere:
			l = append(l, "It leads to this Zmora.")
		case leadsElsewhere:
			l = append(l, "It does not lead to this Zmora: "+n.Detail+". A passkey made at that address belongs to whatever answers there, not to this Zmora.")
		default:
			l = append(l, "Whether it leads to this Zmora could not be seen: "+n.Detail+".")
		}
		l = append(l, fmt.Sprintf("%s has %d passkey(s) for %s.", person, n.Here, n.Host))
	}
	if len(n.Other) > 0 {
		l = append(l, person+" has passkeys only for other names too: "+strings.Join(n.Other, ", ")+"; those do not work here.")
	}
	switch n.Why {
	case needNoName:
		l = append(l, "So: no passkey can be made until Zmora has a web address. In the chat, the card offers to put it on the web (a Cloudflare tunnel); then it gives the passkey card.")
	case needElsewhere:
		l = append(l, "So: a passkey made now would belong to the other machine. The card offers to move the name to this machine; that changes where the name leads, so it asks each time.")
	case needMissing:
		l = append(l, "So: "+person+" needs a passkey for "+n.Host+". The chat gives a card for it.")
	default:
		l = append(l, "So: nothing is missing; "+person+" signs in with a passkey at https://"+n.Host+".")
	}
	return strings.Join(l, "\n")
}

// passkeyFirst looks, once for each task, before it thinks the first time. It says
// whether the task waited, so the caller looks at the task again.
func (e *Engine) passkeyFirst(ctx context.Context, t core.Task) bool {
	sp := t.Spec
	if !sp.Chat || sp.Agent != nil || sp.ParentID != "" || len(t.Steps) > 0 {
		return false // only before a person's chat task first thinks, also after a restart
	}
	cfg := e.cfg.Settings.Config()
	p, known := cfg.Person(t.Profile)
	if !known {
		return false
	}
	// The setup page's own first task: the person looks at the setup page, which shows
	// no cards, so a card there would hold setup for ever. The first chat asks instead.
	if s, err := ReadStart(e.cfg.DataDir); err == nil && s.On && s.Finished == "" {
		return false
	}
	st := &e.pk
	st.mu.Lock()
	if st.passed == nil {
		st.passed = map[string]bool{}
	}
	done := st.passed[t.ID]
	st.passed[t.ID] = true
	st.mu.Unlock()
	if done {
		return false
	}
	n := e.passkeyNeed(ctx, t.Profile)
	host := p.Owner && HostHere() && slices.Contains(sp.Capabilities, core.CapHost)
	switch {
	case n.Why == needMissing && n.Lead == leadsHere:
	case (n.Why == needNoName || n.Why == needElsewhere) && host:
	default:
		return false
	}
	if time.Since(e.notNowAt(t.Profile+n.Why)) < passkeyQuiet {
		return false
	}
	c := core.Call{CallID: t.ID + "-passkey"}
	if _, err := e.passkeyCards(ctx, t, c, n, false); errors.Is(err, errNotNow) {
		e.notNow(t.Profile + n.Why)
	}
	return true
}

// "Not now" is kept in the data directory, so a restart does not ask again at once.
func (e *Engine) notNowFile() string { return filepath.Join(e.cfg.DataDir, "passkey-not-now.json") }

func (e *Engine) notNowAt(key string) time.Time {
	m := map[string]time.Time{}
	if b, err := os.ReadFile(e.notNowFile()); err == nil {
		json.Unmarshal(b, &m)
	}
	return m[key]
}

func (e *Engine) notNow(key string) {
	st := &e.pk
	st.mu.Lock()
	defer st.mu.Unlock()
	m := map[string]time.Time{}
	if b, err := os.ReadFile(e.notNowFile()); err == nil {
		json.Unmarshal(b, &m)
	}
	m[key] = time.Now()
	if b, err := json.Marshal(m); err == nil {
		os.WriteFile(e.notNowFile()+".new", b, 0o600)
		os.Rename(e.notNowFile()+".new", e.notNowFile())
	}
}

var errNotNow = errors.New("they chose not to now; nothing was changed")

// passkeyTool is passkey_check and passkey_new.
func (e *Engine) passkeyTool(ctx context.Context, t core.Task, c core.Call) (string, error) {
	n := e.passkeyNeed(ctx, t.Profile)
	if c.Tool == core.PasskeyCheck {
		return n.Words(t.Profile), nil
	}
	p, _ := e.cfg.Settings.Config().Person(t.Profile)
	if (n.Why == needNoName || n.Why == needElsewhere) && !(p.Owner && HostHere()) {
		return "", errors.New(n.Words(t.Profile) + "\nOnly an owner, on a machine with Zmora's helper, can change that from a chat")
	}
	return e.passkeyCards(ctx, t, c, n, true)
}

// passkeyCards gives the cards a passkey needs: first a web address, or the name moved
// here, then the passkey. With fresh it gives a passkey card even to a person who has
// one: for another phone, or after they lost it.
func (e *Engine) passkeyCards(ctx context.Context, t core.Task, c core.Call, n PasskeyNeed, fresh bool) (string, error) {
	if n.Why == needNoName || n.Why == needElsewhere {
		host, err := e.webCards(ctx, t, c, n)
		if err != nil {
			return "", err
		}
		// useAddress gave the passkey card, and opened the site once they had one.
		return "https://" + host + " leads to this Zmora now, and " + t.Profile + " has a passkey there.", nil
	}
	have := e.passkeysAt(t.Profile, n.Host)
	before := have()
	if before > 0 && !fresh {
		return t.Profile + " has a passkey for " + n.Host + " already.", nil
	}
	inv, err := e.MakeInvite(t.Profile, InviteAsk{For: t.Profile})
	if err != nil {
		return "", err
	}
	title, text := "Make your passkey", "Zmora asks for it here, so you can sign in from anywhere. "
	if before > 0 {
		title, text = "Make another passkey", "For a new phone, or the one you lost: your other passkeys stay until you remove them under Me. "
	}
	if !n.Open {
		text += "Zmora is open only to your own network for now, so use a phone on your home Wi-Fi. "
	}
	text += "Open it on your phone, or on this computer, where your browser can also make it on your phone (choose to use a phone and scan the code it shows). Then approve it with your face, finger or screen lock. This chat goes on by itself once you have."
	// The link makes a passkey: it is for the person's eyes, on the card, and nowhere
	// else; not in the log and not for the model.
	outcome := e.cardUntil(ctx, t, c, Card{Kind: CardPasskey, Title: title + " for " + n.Host, Text: text,
		URL: inv.Link, Button: "Make my passkey", Site: n.Host}, func() bool { return have() > before })
	switch {
	case outcome == cardSkipped:
		return "", errNotNow
	case outcome == cardTimedOut && have() <= before:
		return "", errors.New("the passkey card sat unanswered until its time ran out. Tell your person it is waiting in the chat before you ask again")
	case have() <= before:
		return "", errors.New("the task was stopped before a passkey was made")
	}
	return t.Profile + " made a passkey for " + n.Host + "; they sign in with it at https://" + n.Host + ".", nil
}

func (e *Engine) passkeysAt(person, host string) func() int {
	return func() int {
		a, err := e.access.read()
		if err != nil {
			return 0
		}
		return len(a.of(person).at(host))
	}
}

// webCards asks, on a card, for the name to put Zmora on the web at, or to move its
// name here, and then does each step; Cloudflare's sign-in and the passkey are cards on
// the way. It asks every time: this changes what the world sees.
func (e *Engine) webCards(ctx context.Context, t core.Task, c core.Call, n PasskeyNeed) (string, error) {
	x := Card{Kind: CardWeb, Title: "Make your passkey: Zmora needs a web address first",
		Text: "Passkeys work only at a name reached over https, such as zmora.example.com; this Zmora has none yet. " +
			"Zmora can put itself on the web with a Cloudflare tunnel, under a domain of yours at Cloudflare: it installs Cloudflare's cloudflared, you sign in to Cloudflare on a card, it makes the tunnel and the name's DNS record, and then you make your passkey there. Only passkeys get in from the internet.",
		Button: "Put Zmora on the web", Site: "your Cloudflare account"}
	if n.Why == needElsewhere {
		x = Card{Kind: CardMove, Title: "Make your passkey: " + n.Host + " leads to another machine",
			Text: "Zmora's address is https://" + n.Host + ", but " + n.Detail + ", not this Zmora. A passkey made there would belong to that one, so none is asked for. " +
				"Zmora can move the name to this machine, through a Cloudflare tunnel of its own: afterwards " + n.Host + " leads here and no longer to what it leads to now.",
			Button: "Move " + n.Host + " here", Site: n.Host, Field: n.Host}
	}
	for try := 1; ; try++ {
		ans, ok := e.cardAnswer(ctx, t, c, x)
		if !ok {
			return "", errors.New("the task was stopped; nothing was changed")
		}
		if ans == "skip" {
			return "", errNotNow
		}
		if ans == "timeout" {
			return "", errors.New("the card sat unanswered until its time ran out, so nothing was changed. Tell your person it is waiting in the chat before you ask again")
		}
		host := strings.TrimSpace(strings.TrimPrefix(ans, "web "))
		if n.Why == needElsewhere {
			host = n.Host
		}
		if err := e.goOnWeb(ctx, t, c.CallID, try, host, n.Why == needElsewhere); errors.Is(err, errNotNow) {
			return "", err
		} else if err != nil {
			x.Problem, x.Field = uiUpper(strings.TrimSuffix(err.Error(), "."))+".", host
			continue
		}
		return host, nil
	}
}

// goOnWeb does the steps, each once for this try; the helper keeps one job per call, so
// after a restart a step that was done is not done again.
func (e *Engine) goOnWeb(ctx context.Context, t core.Task, call string, try int, host string, move bool) error {
	if !core.HostName(host) || !strings.Contains(host, ".") {
		return errors.New("a web name looks like zmora.example.com")
	}
	route := "route_address"
	if move {
		route = "move_address"
	}
	steps := []struct{ action, name string }{{"install_tunnel", ""}, {"cloudflare_sign_in", ""}, {"make_tunnel", "zmora"}, {route, ""}}
	for _, s := range steps {
		in, _ := json.Marshal(map[string]string{"action": s.action, "name": s.name, "address": host})
		c := core.Call{CallID: fmt.Sprintf("%s-%d-%s", call, try, strings.ReplaceAll(s.action, "_", "")), Tool: core.HostWeb, Input: in}
		if _, err := e.hostTool(ctx, t, c); err != nil {
			return err
		}
	}
	out, err := e.useAddress(ctx, t, core.Call{CallID: fmt.Sprintf("%s-%d-use", call, try), Tool: core.HostWeb}, host)
	if err == nil && !strings.Contains(out, "has a passkey there") {
		return errNotNow
	}
	return err
}

// cardAnswer shows a card until the person answers it, and says what they did; false
// when the task ended first. Unanswered for the approval window it answers
// "timeout", so the call fails plainly instead of waiting for ever.
func (e *Engine) cardAnswer(ctx context.Context, t core.Task, c core.Call, x Card) (string, bool) {
	e.dropCard(c.CallID)
	x.Expires = time.Now().Add(e.window(t))
	e.card(t, c, x)
	defer e.dropCard(c.CallID)
	e.cardMu.Lock()
	ch := e.cards[c.CallID].answered
	e.cardMu.Unlock()
	for {
		select {
		case ans := <-ch:
			return ans, true
		case <-ctx.Done():
			return "", false
		case <-time.After(time.Second):
		}
		if now, _ := e.Task(t.ID); now.State == core.StateKilled {
			return "", false
		}
		if time.Now().After(x.Expires) {
			return "timeout", true
		}
	}
}
