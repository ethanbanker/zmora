package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
)

// A subscription sign-in made from the web page: Claude Code shows a link, the
// person signs in wherever they like and pastes back the code, and the sign-in is
// kept in a folder of its own next to the usual one. Each finished sign-in is a
// provider; several of one person take turns when one reaches its limit.

const claudeCode = "claude-code"

// subSignInFor is how long an unfinished sign-in is kept.
const subSignInFor = 15 * time.Minute

type pendingSub struct {
	login  *model.Login
	person string
	at     time.Time
}

type subSignIns struct {
	mu sync.Mutex
	m  map[string]*pendingSub
}

// drop ends a sign-in and forgets its folder, which holds nothing of use yet.
func (p *pendingSub) drop() {
	p.login.Close()
	os.RemoveAll(p.login.Dir)
}

// sentence is an error as a sentence: capitalised, and ended once.
func sentence(s string) string {
	s = strings.TrimSpace(uiUpper(s))
	if s != "" && !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

// canSignIn reports whether Claude Code is on this machine, where the service
// finds it.
func (s *web) canSignIn() bool {
	_, err := model.ClaudePath(s.e.cfg.Settings.Config().Claude)
	return err == nil
}

// beginSignIn starts a sign-in for a person and returns its id and the link.
func (s *web) beginSignIn(person string) (id, link string, err error) {
	s.subs.mu.Lock()
	if s.subs.m == nil {
		s.subs.m = map[string]*pendingSub{}
	}
	mine := 0
	for k, p := range s.subs.m {
		if time.Since(p.at) > subSignInFor || p.login.Ended() {
			p.drop()
			delete(s.subs.m, k)
		} else if p.person == person {
			mine++
		}
	}
	s.subs.mu.Unlock()
	if mine >= 3 {
		return "", "", errors.New("three sign-ins are open already. Finish one, or wait a quarter of an hour")
	}
	b := make([]byte, 6)
	rand.Read(b)
	id = hex.EncodeToString(b)
	dir := s.claudeDir() + "-" + id
	l, err := model.StartLogin(s.e.cfg.Settings.Config().Claude, dir)
	if err != nil {
		os.RemoveAll(dir)
		return "", "", err
	}
	s.subs.mu.Lock()
	s.subs.m[id] = &pendingSub{login: l, person: person, at: time.Now()}
	s.subs.mu.Unlock()
	return id, l.URL, nil
}

// endSignIn finishes a person's sign-in with the code they pasted and adds it as
// a provider of theirs.
func (s *web) endSignIn(ctx context.Context, person, id, code string) (model.Provider, error) {
	s.subs.mu.Lock()
	p := s.subs.m[id]
	if p != nil && p.person == person {
		delete(s.subs.m, id) // one try: Claude Code ends when given a code
	}
	s.subs.mu.Unlock()
	if p == nil || p.person != person {
		return model.Provider{}, errors.New("this sign-in has ended. Start it again")
	}
	if time.Since(p.at) > subSignInFor {
		p.drop()
		return model.Provider{}, errors.New("this sign-in has ended. Start it again")
	}
	who, err := p.login.Finish(ctx, s.e.cfg.Settings.Config().Claude, code)
	if err != nil {
		p.drop()
		return model.Provider{}, err
	}
	cfg := s.e.cfg.Settings.Config()
	if i := slices.IndexFunc(cfg.Providers, func(x model.Provider) bool {
		return x.Kind == claudeCode && x.Owner == person && strings.EqualFold(x.Account, who.Account)
	}); i >= 0 {
		p.drop()
		return cfg.Providers[i], nil // signed in again: the one there is that account
	}
	return s.addSub(person, p.login.Dir, who.Account, func() { p.drop() })
}

func (s *web) addSub(person, dir, account string, undo func()) (model.Provider, error) {
	p := model.Provider{Name: "Claude, " + account, Kind: claudeCode, Owner: person, LoginDir: dir, Account: account, Slots: core.DefaultExecutionConcurrency}
	if len(p.Name) > 60 {
		p.Name = "Claude subscription"
	}
	if err := s.e.addProvider(person, &p, nil); err != nil {
		if undo != nil {
			undo()
		}
		return model.Provider{}, err
	}
	return p, nil
}

// adoptSignIn adds a sign-in found on this machine as a provider of the owner.
func (s *web) adoptSignIn(ctx context.Context, me model.Person, dir string) (model.Provider, error) {
	if !me.Owner {
		return model.Provider{}, errors.New("an owner has to add this: it is a sign-in on this machine")
	}
	for _, f := range s.finds(ctx, s.e.cfg.Settings.Config()) {
		if f.ID == dir {
			return s.addSub(me.Name, f.ID, f.Account, nil)
		}
	}
	return model.Provider{}, errors.New("this sign-in is not there any more, or is in use already")
}
