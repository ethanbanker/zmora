package daemon

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
)

// The machine Zmora runs on. What only root can do (an update, going back, the tunnel)
// goes to zmora-host, a helper install.sh puts in place, which does only its own few
// steps, each once for each call. Restarting Zmora and setting its address it does
// itself. What a person has to do on the way, such as signing in to Cloudflare or making
// a passkey, is a card in their chat; the call waits for it and goes on with what
// happened.

const hostSockDefault = "/run/zmora-host.sock"

func hostSock() string { return cmp.Or(os.Getenv("ZMORA_HOST_SOCK"), hostSockDefault) }

// HostHere says whether the helper is there to be asked.
func HostHere() bool {
	fi, err := os.Stat(hostSock())
	return err == nil && fi.Mode()&os.ModeSocket != 0
}

type hostAnswer struct {
	State string // running, done or failed
	RC    int
	URL   string
	Out   string
}

// hostAsk asks the helper about a job, which it starts the first time.
func hostAsk(ctx context.Context, call, action, arg string) (hostAnswer, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", hostSock())
	if err != nil {
		return hostAnswer{}, fmt.Errorf("the helper that looks after this machine does not answer (%w); install Zmora again with its install command to put it back", err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(60 * time.Second))
	line := strings.TrimSpace(call + " " + action + " " + arg)
	if _, err := fmt.Fprintln(conn, line); err != nil {
		return hostAnswer{}, err
	}
	var a hostAnswer
	sc := bufio.NewScanner(conn)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	var out []string
	body := false
	for sc.Scan() {
		l := sc.Text()
		if body {
			out = append(out, l)
			continue
		}
		k, v, _ := strings.Cut(l, " ")
		switch k {
		case "--":
			body = true
		case "state":
			a.State = v
		case "rc":
			a.RC, _ = strconv.Atoi(v)
		case "url":
			a.URL = v
		}
	}
	a.Out = strings.TrimSpace(strings.Join(out, "\n"))
	if a.State == "" {
		return a, errors.New("the helper that looks after this machine gave no answer")
	}
	return a, sc.Err()
}

// cfSignIn is the only page the Cloudflare card may lead to.
func cfSignIn(u string) bool {
	return strings.HasPrefix(u, "https://dash.cloudflare.com/argotunnel?") && !strings.ContainsAny(u, " \"'<>\\")
}

func (e *Engine) hostTool(ctx context.Context, t core.Task, c core.Call) (string, error) {
	if p, ok := e.cfg.Settings.Config().Person(t.Profile); len(e.cfg.Settings.Config().People) > 0 && (!ok || !p.Owner) {
		return "", errors.New("only an owner can look after this machine")
	}
	var in struct{ Action, Version, Name, Address, Tools, Command string }
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return "", err
	}
	switch {
	case c.Tool == core.HostStatus:
		return e.hostStatus(ctx, t.Profile)
	case c.Tool == core.HostWeb && in.Action == "use_address":
		return e.useAddress(ctx, t, c, strings.ToLower(in.Address))
	}
	action := in.Action
	arg := map[string]string{"update_apply": in.Version, "install_tools": in.Tools, "make_tunnel": in.Name, "route_address": strings.ToLower(in.Address), "move_address": strings.ToLower(in.Address)}[in.Action]
	if c.Tool == core.RootCommand {
		// One line to the helper, so the command travels encoded; the helper
		// checks the encoding and length and runs it as root, once per call.
		// The call, its approval and this note are the audit record.
		action, arg = "root", base64.RawURLEncoding.EncodeToString([]byte(in.Command))
		e.noteChange(t.Profile, "root command asked for in task %s: %s", t.ID, core.Ends(in.Command, 300))
	}
	for {
		a, err := hostAsk(ctx, c.CallID, action, arg)
		if err != nil {
			return "", err
		}
		if in.Action == "cloudflare_sign_in" && cfSignIn(a.URL) && a.State == "running" {
			if e.card(t, c, Card{Kind: CardLink, Title: "Sign in to Cloudflare",
				Text: "Cloudflare asks which of your domains Zmora's address will be under. Choose it there; this goes on by itself once you have.",
				URL:  a.URL, Button: "Open Cloudflare", Site: "dash.cloudflare.com"}) {
				return "", errors.New("your person chose not to sign in to Cloudflare now; nothing was changed. Ask them before you try again")
			}
		}
		switch a.State {
		case "done":
			e.dropCard(c.CallID)
			return cmp.Or(a.Out, "done"), nil
		case "failed":
			e.dropCard(c.CallID)
			return "", fmt.Errorf("%s did not work (exit %d): %s", action, a.RC, core.Ends(a.Out, 3000))
		}
		if now, _ := e.Task(t.ID); now.State == core.StateKilled {
			e.dropCard(c.CallID)
			return "", errors.New("the task was stopped; " + action + " may still finish by itself")
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// hostStatus is Zmora knowing its own platform: what version this is, its address
// and whether that is open, whether its person has a passkey there, how approvals
// stand, which providers and models are actually usable, and what the next setup
// step is if one is left. An agent asks this before acting on the machine, so a
// step that is already done is never chased again.
func (e *Engine) hostStatus(ctx context.Context, person string) (string, error) {
	cfg := e.cfg.Settings.Config()
	site := cfg.Public()
	lines := []string{"zmora " + cmp.Or(e.cfg.Build.Version, "dev") + " (this program)"}
	host := strings.TrimPrefix(site.Address, "https://")
	passkey := false
	if a, err := e.access.read(); err == nil && host != "" {
		passkey = len(a.of(person).at(host)) > 0
	}
	switch {
	case site.Address == "":
		lines = append(lines, "address none yet", "next setup step: route_address for a name the owner chose, then use_address; that pops the passkey card and opens the site")
	case site.Open && passkey:
		lines = append(lines, "address "+site.Address+", open to the internet, passkeys only", "passkey: "+person+" has one there", "web setup is done; do not redo the tunnel, DNS, passkey or opening")
	case site.Open:
		lines = append(lines, "address "+site.Address+", open to the internet, passkeys only", "passkey: "+person+" has none there yet", "next setup step: use_address pops the passkey card")
	case passkey:
		lines = append(lines, "address "+site.Address+", only for the own network", "passkey: "+person+" has one there", "next setup step: use_address opens the sign-in page to the internet")
	default:
		lines = append(lines, "address "+site.Address+", only for the own network", "passkey: "+person+" has none there yet", "next setup step: use_address pops the passkey card, then opens the site once it is made")
	}
	if e.ownerPerson(person) {
		lines = append(lines, "execution: trusted on this machine for "+person+"'s tasks and full-access seats, unless a task asks to be sandboxed; cards only for spending, deleting, sending out and root_command")
	} else {
		lines = append(lines, "execution: sandboxed for "+person+"'s tasks")
	}
	lines = append(lines, e.approvalsLine(person))
	for _, st := range e.model.Statuses() {
		line := "provider " + st.Name + ": " + st.State
		if st.Detail != "" {
			line += " (" + st.Detail + ")"
		}
		var names []string
		for _, m := range st.Models {
			names = append(names, m.ID)
		}
		if len(names) > 0 {
			line += "; models " + strings.Join(names, ", ")
		}
		// The sign-in's end is said always, not only inside the warning
		// window: a date a month out is when a person can still plan for it.
		if ends := at(st.Expires); !ends.IsZero() {
			line += "; sign-in ends " + ends.Local().Format("Jan 2 2006 15:04")
			if time.Until(ends) < expiryWarning {
				line += " (needs a new sign-in before then)"
			}
		} else if st.EndUnknown() {
			line += "; sign-in end not known, so no warning comes before it"
		}
		if st.SharedSignIn {
			line += "; its sign-in folder is not one Zmora made for it alone, so another program may share the sign-in and a renewal can invalidate either copy — signing in again on its Providers page moves it to a folder of its own and leaves the other copy as it is"
		}
		lines = append(lines, line)
	}
	tiers := make([]string, 0, len(cfg.Chains[person]))
	for tier := range cfg.Chains[person] {
		tiers = append(tiers, tier)
	}
	slices.Sort(tiers)
	for _, tier := range tiers {
		ch := cfg.Chains[person][tier]
		var steps []string
		for _, st := range ch.Steps {
			steps = append(steps, st.Model)
		}
		if len(steps) > 0 {
			lines = append(lines, "chain "+tier+": "+strings.Join(steps, " -> "))
		}
	}
	lines = append(lines, e.slotLines(person)...)
	if b := e.backups(); b.Count > 0 {
		lines = append(lines, "backups: "+strconv.Itoa(b.Count)+", newest "+b.Last)
	}
	lines = append(lines, "recovery: host_upkeep update_apply takes the newest signed release (backs up first, goes back by itself if it does not start); rollback returns to the version before; restart restarts Zmora")
	if !HostHere() {
		return strings.Join(append(lines, "helper not here: updates and the tunnel cannot be done from a chat on this machine"), "\n"), nil
	}
	a, err := hostAsk(ctx, "status", "status", "")
	if err != nil {
		return "", err
	}
	return strings.Join(append(lines, a.Out), "\n"), nil
}

// useAddress makes a host name that already leads here Zmora's address. The person gets
// a card to make a passkey there; once they have one, the sign-in page opens to the
// internet, where only passkeys get in.
func (e *Engine) useAddress(ctx context.Context, t core.Task, c core.Call, host string) (string, error) {
	if !core.HostName(host) {
		return "", errors.New("an address is a host name such as zmora.example.com")
	}
	addr := "https://" + host
	if err := reaches(ctx, addr); err != nil {
		return "", fmt.Errorf("%s does not lead to Zmora yet (%v); nothing was changed. route_address first, and wait a minute for the name to be known", addr, err)
	}
	site := e.cfg.Settings.Config().Public()
	if site.Address != addr {
		if err := e.SetSite(t.Profile, addr, false); err != nil {
			return "", err
		}
	}
	have := func() bool {
		a, err := e.access.read()
		return err == nil && len(a.of(t.Profile).at(host)) > 0
	}
	if !have() {
		inv, err := e.MakeInvite(t.Profile, InviteAsk{For: t.Profile})
		if err != nil {
			return "", err
		}
		// The link makes a passkey: it is for the person's eyes, on the card, and
		// nowhere else; not in the log and not for the model.
		outcome := e.cardUntil(ctx, t, c, Card{Kind: CardPasskey, Title: "Make your passkey for " + host,
			Text: "Your passkey for Zmora's new address. Open it on the phone or computer you sign in with; this goes on by itself once you have made it.",
			URL:  inv.Link, Button: "Make my passkey", Site: host}, have)
		if outcome == cardSkipped {
			return addr + " is Zmora's address now, but they did not make a passkey there yet, so it is open only to the own network. They can make one later under Me; ask them before you open it.", nil
		}
		if outcome == cardTimedOut {
			return addr + " is Zmora's address now, but the passkey card sat unanswered until its time ran out, so it is open only to the own network. Tell your person it was waiting in the chat; they can make one later under Me.", nil
		}
	}
	if !have() {
		return "", errors.New("the task was stopped before a passkey was made")
	}
	if err := e.SetSite(t.Profile, addr, true); err != nil {
		return "", err
	}
	return addr + " is Zmora's address now. " + t.Profile + " has a passkey there, and the sign-in page is open to the internet, for passkeys only.", nil
}

// reaches says whether addr answers like a web page of Zmora's, for up to a minute.
// reachPath answers, for any host name and before anything else, a token Zmora made a
// moment ago to see whether a name leads to it. It says nothing else, to anybody.
const reachPath = "/.well-known/zmora-reach/"

var reachTokens sync.Map

func answerReach(w http.ResponseWriter, r *http.Request) {
	tok := strings.TrimPrefix(r.URL.Path, reachPath)
	if _, ok := reachTokens.Load(tok); !ok || r.Method != "GET" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/plain")
	w.Header().Set("Cache-Control", "no-store")
	io.WriteString(w, "zmora "+tok)
}

// reachClient asks at a web name the way anybody would, and does not follow it on.
// ZMORA_HOST_TEST=1 is for tests only: it takes a stand-in's certificate, and with
// ZMORA_HOST_TEST_AT=name=host:port it finds that name at a stand-in.
func reachClient(d time.Duration) *http.Client {
	test := os.Getenv("ZMORA_HOST_TEST") == "1"
	tr := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: test}}
	if name, at, ok := strings.Cut(os.Getenv("ZMORA_HOST_TEST_AT"), "="); test && ok {
		tr.DialContext = func(ctx context.Context, network, a string) (net.Conn, error) {
			if h, _, _ := net.SplitHostPort(a); h == name {
				a = at
			}
			return (&net.Dialer{}).DialContext(ctx, network, a)
		}
	}
	return &http.Client{Timeout: d, Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// reaches says whether addr leads to this Zmora: it asks there for a token only this
// process knows. Before the name is Zmora's address it is not one the page answers
// to, nor open to the internet, so nothing else there would answer.
func reaches(ctx context.Context, addr string) error {
	b := make([]byte, 16)
	rand.Read(b)
	tok := hex.EncodeToString(b)
	reachTokens.Store(tok, true)
	defer reachTokens.Delete(tok)
	cl := reachClient(8 * time.Second)
	var last error
	for i := 0; i < 30; i++ {
		req, _ := http.NewRequestWithContext(ctx, "GET", addr+reachPath+tok, nil)
		res, err := cl.Do(req)
		if err == nil {
			body, _ := io.ReadAll(io.LimitReader(res.Body, 200))
			res.Body.Close()
			if res.StatusCode == 200 && string(body) == "zmora "+tok {
				return nil
			}
			err = fmt.Errorf("it answers %d, and not as this Zmora", res.StatusCode)
		}
		if last = err; ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return last
}

// ---- cards ---------------------------------------------------------------------------

const (
	CardLink    = "link"    // a page somewhere else the person opens; Zmora sees when it is done
	CardPasskey = "passkey" // a passkey for this site at a new address
	CardConnect = "connect" // an account: a key, or signing in
	CardWeb     = "web"     // a name to put Zmora on the web at, so that passkeys can be made
	CardMove    = "move"    // Zmora's name leads elsewhere: move it here
	CardPlugin  = "plugin"  // install a plugin the agent built and sandbox-tested
	CardChannel = "channel" // a messaging channel: its credential, then pairing
)

// Card is what a person acts on, in the chat, while a call waits for it.
type Card struct {
	Task, Call string
	Kind       string
	Title      string
	Text       string
	URL        string // what the button opens
	Button     string
	Site       string // the host the button leads to, as shown on it
	Shown      time.Time
	Expires    time.Time    // when waiting gives up; set by cardUntil
	Account    *AccountForm // for a connect card: what is asked for
	Channel    string       // for a channel card: the messaging app kind
	Problem    string       // what went wrong the last time they tried
	Field      string       // what a card's form is filled in with
	answered   chan string  // "skip", or what the card's form did
}

// card shows a card until the call is over, a person skips it, or the task ends. It
// says whether they skipped it. Calling it again for the same call keeps the card.
func (e *Engine) card(t core.Task, c core.Call, x Card) (skipped bool) {
	e.cardMu.Lock()
	defer e.cardMu.Unlock()
	if old := e.cards[c.CallID]; old != nil {
		select {
		case why := <-old.answered:
			return why == "skip"
		default:
			return false
		}
	}
	x.Task, x.Call, x.Shown, x.answered = t.ID, c.CallID, time.Now(), make(chan string, 1)
	e.cards[c.CallID] = &x
	e.cardTick.Add(1)
	return false
}

// cardOutcome is how a card wait ended.
type cardOutcome int

const (
	cardDone cardOutcome = iota
	cardSkipped
	cardTimedOut // nobody answered in the approval window; the call must say so
	cardStopped
)

// cardUntil shows a card and waits until done says so, the person skips it, the
// task ends, or the approval window runs out. It never waits for ever: a card
// nobody answers ends the call with a plain failure, not silent "working".
// While it waits, the task reads as blocked on the card (blocked.go).
func (e *Engine) cardUntil(ctx context.Context, t core.Task, c core.Call, x Card, done func() bool) cardOutcome {
	x.Expires = time.Now().Add(e.window(t))
	e.card(t, c, x)
	defer e.dropCard(c.CallID)
	for !done() {
		if e.card(t, c, x) {
			return cardSkipped
		}
		if now, _ := e.Task(t.ID); now.State == core.StateKilled || ctx.Err() != nil {
			return cardStopped
		}
		if time.Now().After(x.Expires) {
			return cardTimedOut
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return cardDone
}

func (e *Engine) dropCard(call string) {
	e.cardMu.Lock()
	if x := e.cards[call]; x != nil {
		e.waitedOn[call] += time.Since(x.Shown).Milliseconds()
		delete(e.cards, call)
		e.cardTick.Add(1)
	}
	e.cardMu.Unlock()
}

// cardWaited is how long the call waited for a person on cards, and forgets it.
func (e *Engine) cardWaited(call string) int64 {
	e.cardMu.Lock()
	defer e.cardMu.Unlock()
	n := e.waitedOn[call]
	delete(e.waitedOn, call)
	return n
}

// Cards are the open cards of a task.
func (e *Engine) Cards(task string) []Card {
	e.cardMu.Lock()
	defer e.cardMu.Unlock()
	var out []Card
	for _, x := range e.cards {
		if x.Task == task {
			out = append(out, *x)
		}
	}
	slices.SortFunc(out, func(a, b Card) int { return a.Shown.Compare(b.Shown) })
	return out
}

// answerCard is a person acting on a card: skip, or what its form did.
func (e *Engine) answerCard(person, task, call, what string) error {
	t, ok := e.Task(task)
	if !ok {
		return errors.New("there is no such task")
	}
	cfg := e.cfg.Settings.Config()
	if p, known := cfg.Person(person); len(cfg.People) > 0 && (!known || person != t.Profile && !p.Owner) {
		return errors.New("only " + t.Profile + " or an owner can answer this")
	}
	e.cardMu.Lock()
	defer e.cardMu.Unlock()
	x := e.cards[call]
	if x == nil || x.Task != task {
		return errors.New("this card is not open any more")
	}
	select {
	case x.answered <- what:
	default:
	}
	return nil
}
