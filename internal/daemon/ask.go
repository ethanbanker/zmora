package daemon

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"zmora/internal/model"
)

// A device asks to sign in and shows a number. Somebody who is signed in, or who
// is at the machine itself, types that number to let it in. The number is no
// secret: it only names the browser that asked, and that browser alone holds the
// cookie that gets in. So it can be read out loud or sent in a chat.
//
// This is for a private network. A public site takes passkeys only.

const (
	askCookie  = "zmora-ask"
	askLasts   = 10 * time.Minute
	asksMost   = 20 // open at once, from everybody
	asksPerDev = 10 // from one address in askLasts
)

type knock struct {
	secret, number, device, from string
	until                        time.Time
	allowed, denied              bool
	person                       string // who it was let in as; "" to set up a new install
}

// Asked is what the one who lets a device in gets to see of it.
type Asked struct {
	Number string `json:"number"`
	Device string `json:"device"`
	From   string `json:"from"`
}

// LoginPage is the only page for someone who is not signed in.
type LoginPage struct {
	Shell
	Nobody bool // nobody is here yet
}

// AskPage is what the asking device shows while it waits.
type AskPage struct {
	Shell
	Number string
	Denied bool
	Nobody bool // nobody is here yet, so only the machine itself can let it in
}

type knocks struct {
	mu     sync.Mutex
	by     map[string]*knock // by the secret's hash
	lately limiter
}

// open drops what ran out. Needs mu.
func (a *knocks) open() map[string]*knock {
	for k, x := range a.by {
		if time.Now().After(x.until) {
			delete(a.by, k)
		}
	}
	return a.by
}

func (a *knocks) make(device, from string) (*knock, error) {
	if !a.lately.take(from, asksPerDev, askLasts) {
		return nil, errors.New("This device asked many times already. Wait ten minutes, then try again.")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.by == nil {
		a.by = map[string]*knock{}
	}
	if len(a.open()) >= asksMost {
		return nil, errors.New("Too many devices are asking just now. Wait ten minutes, then try again.")
	}
	x := &knock{secret: newToken(), device: device, from: from, until: time.Now().Add(askLasts)}
	for x.number == "" || a.find(x.number) != nil {
		n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
		if err != nil {
			return nil, err
		}
		x.number = fmt.Sprintf("%06d", n)
	}
	a.by[tokenHash(x.secret)] = x
	return x, nil
}

// find is the one with this number that nobody has answered. Needs mu.
func (a *knocks) find(number string) *knock {
	for _, x := range a.by {
		if x.number == number && !x.allowed && !x.denied {
			return x
		}
	}
	return nil
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

// answer lets the device with this number in as person, or not; with neither it
// only says which device that is.
func (a *knocks) answer(number, person string, allow, deny bool) (Asked, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.open()
	x := a.find(digits(number))
	if x == nil {
		return Asked{}, errors.New("no device is asking with that number. It works for ten minutes; the device can ask again")
	}
	if allow {
		x.allowed, x.person = true, person
	} else if deny {
		x.denied = true
	}
	return Asked{x.number[:3] + " " + x.number[3:], x.device, x.from}, nil
}

// of is what the holder of this secret asked. Once let in, that counts once.
func (a *knocks) of(secret string) (knock, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	h := tokenHash(secret)
	x := a.open()[h]
	if x == nil {
		return knock{}, false
	}
	if x.allowed {
		delete(a.by, h)
	}
	return *x, true
}

// AnswerAsk lets the device with this number in as person, or turns it away. by is
// that person, or the machine itself.
func (e *Engine) AnswerAsk(by, number, person string, allow bool) (Asked, error) {
	if err := e.closedOnly(); allow && err != nil {
		return Asked{}, err
	}
	x, err := e.knocks.answer(number, person, allow, !allow)
	if err != nil {
		return x, err
	}
	did, as := "let", " sign in as "+person
	if !allow {
		did, as = "turned away", ""
	} else if person == "" {
		as = " in to set this up"
	}
	return x, e.noteChange(by, "%s %s at %s%s", did, x.Device, x.From, as)
}

func (s *web) setAsk(w http.ResponseWriter, r *http.Request, v string, age int) {
	http.SetCookie(w, &http.Cookie{Name: askCookie, Value: v, Path: "/login", HttpOnly: true, Secure: s.secure(r), SameSite: http.SameSiteStrictMode, MaxAge: age})
}

// askIn is /login/ask: asking, and waiting for the answer.
func (s *web) askIn(w http.ResponseWriter, r *http.Request) {
	if err := s.e.closedOnly(); err != nil {
		s.lost(w, 403, "Use your passkey", uiUpper(err.Error())+".")
		return
	}
	if r.Method == "POST" {
		x, err := s.e.knocks.make(deviceName(r.UserAgent()), remote(r))
		if err != nil {
			put(w, 429, LoginPage{Shell: Shell{App: s.app, Title: "Sign in", Error: err.Error()}})
			return
		}
		s.setAsk(w, r, x.secret, int(askLasts.Seconds()))
		http.Redirect(w, r, "/login/ask", http.StatusSeeOther)
		return
	}
	c, err := r.Cookie(askCookie)
	if err != nil {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	x, ok := s.e.knocks.of(c.Value)
	if x.allowed {
		s.setAsk(w, r, "", -1)
	}
	page := AskPage{Shell: Shell{App: s.app, Title: "Waiting to sign in"}, Nobody: len(s.e.cfg.Settings.Config().People) == 0}
	switch {
	case !ok:
		put(w, 200, LoginPage{Shell: Shell{App: s.app, Title: "Sign in", Error: "That took longer than ten minutes. Ask again."}})
		return
	case x.denied:
		page.Denied = true
	case x.allowed:
		var p model.Person
		if x.person != "" {
			if p, ok = s.e.cfg.Settings.Config().Person(x.person); !ok {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
		} else if !page.Nobody {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if err := s.enter(w, r, p, "let in by number"); err != nil {
			put(w, 500, LoginPage{Shell: Shell{App: s.app, Title: "Sign in", Error: err.Error()}})
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	default:
		page.Number = x.number[:3] + " " + x.number[3:]
	}
	put(w, 200, page)
}

// deviceName says what a browser calls itself, in a few words. It is a hint, not proof.
func deviceName(agent string) string {
	pick := func(from [][2]string, or string) string {
		for _, x := range from {
			if strings.Contains(agent, x[0]) {
				return x[1]
			}
		}
		return or
	}
	on := pick([][2]string{{"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Android", "Android"}, {"Macintosh", "Mac"}, {"Windows", "Windows"}, {"CrOS", "Chromebook"}, {"Linux", "Linux"}}, "")
	what := pick([][2]string{{"Edg", "Edge"}, {"Firefox", "Firefox"}, {"FxiOS", "Firefox"}, {"CriOS", "Chrome"}, {"Chrome", "Chrome"}, {"Safari", "Safari"}}, "A browser")
	if on == "" {
		return what
	}
	return what + " on " + on
}

// LetInPage is what the one who answers sees before saying yes.
type LetInPage struct {
	Shell
	Asked
}

func (s *web) letInRoutes() {
	s.mux.HandleFunc("POST /phone/let-in", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		me, number := viewer(r), r.PostForm.Get("number")
		var x Asked
		var err error
		switch r.PostForm.Get("op") {
		case "yes", "no":
			if _, err = s.e.AnswerAsk(me.Name, number, me.Name, r.PostForm.Get("op") == "yes"); err == nil {
				http.Redirect(w, r, "/phone#home", http.StatusSeeOther)
				return
			}
		default:
			x, err = s.e.knocks.answer(number, "", false, false)
		}
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		put(w, 200, LetInPage{s.shell(s.scope(r), "Let a device in"), x})
	})
}
