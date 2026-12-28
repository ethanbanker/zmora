package daemon

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// How each hand is, as the pages, the metrics and doctor show it. Every hand is
// asked every few seconds, each by itself, so one that does not answer holds up
// no other.

const handCheck = 10 * time.Second

// HandView is a hand as a person sees it.
type HandView struct {
	ID          string   `json:"id"` // "" for the first
	Name        string   `json:"name"`
	First       bool     `json:"first"`
	Address     string   `json:"address"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	State       string   `json:"state"` // works, away, version, certificate, ledger, off, unknown
	Words       string   `json:"words"`
	Since       string   `json:"since,omitempty"`
	Version     string   `json:"version,omitempty"`
	Dir         string   `json:"dir,omitempty"`
	Users       []string `json:"users,omitempty"`
	Everyone    bool     `json:"everyone,omitempty"`
	Running     int      `json:"running"`
	Unstopped   bool     `json:"unstopped,omitempty"` // the emergency stop has not reached it yet
}

// checkHands asks every hand how it is, all at once.
func (e *Engine) checkHands(ctx context.Context) {
	var wg sync.WaitGroup
	for _, h := range e.allHands() {
		wg.Go(func() { e.hello(ctx, h) })
	}
	wg.Wait()
}

// hello asks one hand who it is, for at most 2 s, and notes what came of it.
func (e *Engine) hello(ctx context.Context, h handRef) (hand.Hello, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	hello, err := h.Client.Hello(ctx)
	e.noteHand(h, hello, err)
	return hello, err
}

func (e *Engine) noteHand(h handRef, hello hand.Hello, err error) {
	kind := ""
	var other hand.ErrOtherVersion
	var cert *hand.ErrCertificate
	switch {
	case errors.As(err, &cert):
		kind = handCertificate
	case errors.As(err, &other):
		kind = handOtherVer
	case err != nil:
		kind = handAway
	}
	b := e.hands
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil && !h.First {
		for _, r := range b.list {
			if r.ID == h.ID && r.Ledger != "" && r.Ledger != hello.Ledger {
				kind, err = "ledger", fmt.Errorf("its records of calls are not the ones it had when it joined (%s, now %s)", r.Ledger, hello.Ledger)
			}
		}
	}
	s := b.seen[h.ID]
	if s == nil {
		s = &handSeen{}
		b.seen[h.ID] = s
	}
	if !s.Asked || s.Kind != kind {
		s.Since = time.Now()
	}
	s.Asked, s.Up, s.Kind, s.Problem, s.Version = true, err == nil, kind, "", other.Version
	if err != nil {
		s.Problem = err.Error()
	} else {
		s.Hello = hello
	}
}

// watchHands keeps what is known of each hand fresh, and sends the emergency stop
// to every hand it has not reached yet, as soon as it answers.
func (e *Engine) watchHands(ctx context.Context) error {
	for ctx.Err() == nil {
		e.checkHands(ctx)
		e.stopTheRest(ctx)
		if e.Halted() != nil {
			sleep(ctx, time.Second)
		} else {
			sleep(ctx, handCheck)
		}
	}
	return nil
}

func (e *Engine) seenOf(id string) handSeen {
	e.hands.mu.Lock()
	defer e.hands.mu.Unlock()
	if s := e.hands.seen[id]; s != nil {
		return *s
	}
	return handSeen{}
}

// handViews are the hands a person may use; an owner sees all of them.
func (e *Engine) handViews(me model.Person) []HandView {
	var out []HandView
	for _, h := range e.allHands() {
		if !me.Owner && e.mayUse(me.Name, h) != nil {
			continue
		}
		s := e.seenOf(h.ID)
		v := HandView{ID: h.ID, Name: h.Name, First: h.First, Address: h.URL, Fingerprint: h.Pin, Users: h.Users, Everyone: h.First,
			Running: e.runningOn(h.ID), Version: s.Version}
		e.hands.mu.Lock()
		v.Unstopped = e.hands.unstopped[h.ID]
		e.hands.mu.Unlock()
		if s.Asked {
			v.Since = stamp(s.Since)
		}
		switch {
		case h.Off:
			v.State, v.Words = handOff, "Turned off: no new work goes to it"
		case !s.Asked:
			v.State, v.Words = "unknown", "Not asked yet"
		case s.Up:
			v.State, v.Words, v.Dir = "works", "Works", s.Hello.Dir
		case s.Kind == handCertificate:
			v.State, v.Words = s.Kind, "Its certificate changed, so nothing is sent to it. If its machine was set up again, remove it here and join it again"
		case s.Kind == handOtherVer:
			v.State, v.Words = s.Kind, fmt.Sprintf("Runs another version of the program (%q), so it gets no work until both are the same", s.Version)
		case s.Kind == "ledger":
			v.State, v.Words = s.Kind, "Its records of calls were replaced; what it ran before cannot be known from it"
		default:
			v.State, v.Words = handAway, "Cannot be reached"
		}
		if !me.Owner {
			v.Fingerprint, v.Address, v.Dir = "", "", ""
		}
		out = append(out, v)
	}
	return out
}

// handLabels names the hands for metrics: "first", or letters, digits and dashes
// of the name, or else the id, so that no name can break or join a series.
func handLabels(vs []HandView) []HandView {
	taken := map[string]bool{}
	for i, v := range vs {
		l := slug(v.Name)
		switch {
		case v.First:
			l = "first"
		case l == "" || l == "first" || taken[l]:
			l = v.ID
		}
		taken[l] = true
		vs[i].Name = l
	}
	return vs
}

// localDirs are the work folders of the hands on this machine, which can be
// compared with folders of ours. Those of other machines cannot.
func (e *Engine) localDirs(ctx context.Context) ([]string, error) {
	if !e.hand.Local() {
		return nil, nil
	}
	h, err := e.hello(ctx, e.firstHand())
	if err != nil {
		return nil, err
	}
	return []string{h.Dir}, nil
}

// toolsOf are the tools of a hand as it said last; only Run uses it.
func (e *Engine) toolsOf(ctx context.Context, t core.Task) []core.Tool {
	h, err := e.handFor(t)
	if err != nil {
		return nil
	}
	if hello, err := e.hello(ctx, h); err == nil {
		return hello.Tools
	}
	return e.seenOf(h.ID).Hello.Tools
}
