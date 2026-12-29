package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"zmora/internal/hand"
	"zmora/internal/model"
)

// Signing in to a connector: the person presses a link to the service, allows it there, and
// their browser comes back to signedInAt. That request comes from another site, so it does
// not bring the session; the cookie of the visit says whose it is.

const signedInAt = "/accounts/back"

// SignInGo is the link to the service. Name is what they called the connector, Host the
// place that will ask them to sign in, which can be another one.
type SignInGo struct {
	Name, Host, URL string
	visit           connecting
	person          string
}

// connecting is a sign-in under way.
type connecting struct {
	c     model.Connection
	in    *hand.SignIn
	try   hand.Try
	again bool   // the connector is there already
	back  string // where the person goes on afterwards: their chat, if a card began it
}

// backHere is where the service sends the browser afterwards. Most take only an encrypted
// address, or one on the person's own machine.
func (s *web) backHere(r *http.Request) (string, error) {
	if s.atSite(r) {
		return s.site().Address + signedInAt, nil
	}
	u := url.URL{Scheme: "http", Host: r.Host, Path: signedInAt}
	if r.TLS != nil {
		u.Scheme = "https"
	}
	if u.Scheme == "http" && !hand.Loopback(u.Host) {
		where := "at its https address"
		if a := s.site().Address; strings.HasPrefix(a, "https://") {
			where = "at " + a
		}
		return "", errors.New("it wants a sign-in, and services send people back only to an encrypted page. Open Zmora " + where + " and connect it there")
	}
	return u.String(), nil
}

func (s *web) askSignIn(r *http.Request, person string, c model.Connection, again bool) (*SignInGo, error) {
	back, err := s.backHere(r)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	in, err := hand.FindSignIn(ctx, c.Base, c.Local)
	if err == nil {
		err = in.Register(ctx, back)
	}
	if err != nil {
		return nil, err
	}
	try := hand.NewTry()
	u, err := url.Parse(in.URL(try))
	if err != nil {
		return nil, err
	}
	return &SignInGo{Name: c.Name, Host: u.Host, URL: u.String(), person: person, visit: connecting{c: c, in: in, try: try, again: again}}, nil
}

func (s *web) goSignIn(w http.ResponseWriter, r *http.Request, g *SignInGo) error {
	_, err := s.begin(w, r, door{why: "connect", person: g.person, connect: &g.visit})
	return err
}

// connects takes a sign-in under way out, so that it is finished once.
func (x *doors) connects(key string) (d door, ok bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	d, ok = x.by[key]
	if ok = ok && time.Now().Before(d.until) && d.connect != nil; ok {
		delete(x.by, key)
	}
	return d, ok
}

func (s *web) signedIn(w http.ResponseWriter, r *http.Request) {
	fail := func(code int, title, text string) {
		put(w, code, DoorPage{Shell: s.doorShell(title, uiUpper(text)), Step: "lost", To: "/accounts"})
	}
	key, _, _ := s.visit(r)
	d, ok := s.doors.connects(key)
	if !ok {
		fail(403, "Start again", "That took too long, or this is another browser than the one you began in. Nothing was connected.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	g := d.connect
	token, err := g.in.Finish(ctx, g.try, r.URL.Query())
	if err == nil {
		if err = s.connected(ctx, d.person, g, token); err != nil {
			g.in.End(ctx, token)
		}
	}
	if err != nil {
		title := map[bool]string{true: "Not connected", false: "That did not work"}[errors.Is(err, hand.ErrNotAllowed)]
		fail(409, title, strings.TrimSuffix(err.Error(), ".")+".")
		return
	}
	put(w, 200, DoorPage{Shell: s.doorShell("Connected", ""), Step: "on", To: cmp.Or(g.back, "/accounts")})
}

func (s *web) connected(ctx context.Context, person string, g *connecting, token string) error {
	set, c := s.e.cfg.Settings, g.c
	raw, err := json.Marshal(g.in)
	if err != nil {
		return err
	}
	if g.again {
		if err := set.Renew(person, c.ID, c.Base, "", token, string(raw)); err != nil {
			return err
		}
		return s.e.noteChange(person, "signed in to %s again (%s)", c.Name, c.Base)
	}
	if slices.ContainsFunc(set.Connections(person), func(x model.Connection) bool { return x.ID == c.ID }) {
		return errors.New("there is an account called " + c.Name + " already")
	}
	tools, _, err := s.e.lookAt(ctx, c, token)
	if err != nil {
		return err
	}
	c.Tools = tools
	if err := set.ConnectSigned(person, c, token, string(raw)); err != nil {
		return err
	}
	return s.e.noteChange(person, "signed in to %s (%s), a connector with %s, none switched on", c.Name, c.Base, count(len(tools), "tool"))
}
