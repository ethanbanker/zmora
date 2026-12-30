package daemon

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/hand"
	"zmora/internal/model"
)

// Hands. The first is the one given at the start, on this machine: it has no id,
// and everybody may use it. The others are on other machines. Each was joined
// with a code it printed, and gave this daemon a token of its own; they are kept
// in hands.json, which only this user can read. Owners may use all of them, the
// others only those an owner allowed them.

const (
	handsFile = "hands.json"
	mostHands = 32
	handName  = 40 // characters
)

// HandRecord is a hand on another machine.
type HandRecord struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	URL         string   `json:"url"`
	Fingerprint string   `json:"fingerprint"`
	Token       string   `json:"token"`
	Ledger      string   `json:"ledger"` // when it joined
	Off         bool     `json:"off,omitempty"`
	Users       []string `json:"users,omitempty"` // who may use it, besides owners
	Joined      string   `json:"joined"`
	By          string   `json:"by"`
}

type handBook struct {
	file    string
	mu      sync.Mutex
	list    []HandRecord
	clients map[string]*hand.Client // by id; made again when the record changes
	seen    map[string]*handSeen    // by id, "" for the first
	// unstopped are the hands the emergency stop has not reached yet; until
	// stopSent, since this start, that is all of them.
	unstopped map[string]bool
	stopSent  bool
}

// handSeen is what the hand said the last time it was asked.
type handSeen struct {
	Up      bool
	Since   time.Time // up or down since
	Problem string
	Kind    string // what is wrong: one of the hand* below
	Version string
	Hello   hand.Hello
	Asked   bool // at all, since the start
}

const (
	handAway        = "away"
	handOtherVer    = "version"
	handCertificate = "certificate"
	handOff         = "off"
)

func openHands(data string) (*handBook, error) {
	b := &handBook{file: filepath.Join(data, handsFile), clients: map[string]*hand.Client{}, seen: map[string]*handSeen{}, unstopped: map[string]bool{}}
	raw, err := os.ReadFile(b.file)
	if errors.Is(err, os.ErrNotExist) {
		return b, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &b.list); err != nil {
		return nil, fmt.Errorf("%s: %w", b.file, err)
	}
	return b, nil
}

// ReadHands are the hands on other machines a data folder knows, for doctor.
func ReadHands(data string) ([]HandRecord, error) {
	b, err := openHands(data)
	if err != nil {
		return nil, err
	}
	return b.list, nil
}

// change saves the list as do leaves it, or nothing.
func (b *handBook) change(do func([]HandRecord) ([]HandRecord, error)) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Copied all the way down: running commands hold what allHands gave them.
	list := slices.Clone(b.list)
	for i := range list {
		list[i].Users = slices.Clone(list[i].Users)
	}
	list, err := do(list)
	if err != nil {
		return err
	}
	raw, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := atomicWrite(b.file, raw); err != nil {
		return err
	}
	b.list, b.clients = list, map[string]*hand.Client{}
	return nil
}

// handRef is a hand as the engine uses it.
type handRef struct {
	ID, Name string
	Client   *hand.Client
	Off      bool
	Users    []string
	First    bool
	URL      string
	Pin      string
}

func (e *Engine) firstHand() handRef {
	name := "this machine"
	e.hands.mu.Lock()
	if s := e.hands.seen[""]; s != nil && s.Hello.Name != "" {
		name = s.Hello.Name
	}
	e.hands.mu.Unlock()
	return handRef{Name: name, Client: e.hand, First: true, URL: e.hand.URL}
}

// hands are all of them, the first first.
func (e *Engine) allHands() []handRef {
	out := []handRef{e.firstHand()}
	b := e.hands
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.list {
		c := b.clients[r.ID]
		if c == nil {
			c = hand.NewPinned(r.URL, r.Token, r.Fingerprint)
			b.clients[r.ID] = c
		}
		out = append(out, handRef{ID: r.ID, Name: r.Name, Client: c, Off: r.Off, Users: r.Users, URL: r.URL, Pin: r.Fingerprint})
	}
	return out
}

var errNoHand = errors.New("there is no such hand")

func (e *Engine) handByID(id string) (handRef, error) {
	for _, h := range e.allHands() {
		if h.ID == id {
			return h, nil
		}
	}
	return handRef{}, errNoHand
}

// mayUse says why a person may not use a hand, if so. Asked anew for every call.
func (e *Engine) mayUse(profile string, h handRef) error {
	if h.First {
		return nil
	}
	cfg := e.cfg.Settings.Config()
	p, known := cfg.Person(profile)
	if (known && p.Owner) || slices.Contains(h.Users, profile) {
		return nil
	}
	if !known && len(cfg.People) == 0 {
		return nil // nobody is set up yet, so everything is the owner's
	}
	return fmt.Errorf("%s may not use the machine %s; an owner can allow it on the Machines page", profile, h.Name)
}

// handFor is the hand a task runs on, if it may still run there now.
func (e *Engine) handFor(t core.Task) (handRef, error) {
	h, err := e.handByID(t.Spec.Hand)
	if err != nil {
		return h, fmt.Errorf("the machine this task runs on (%s) was removed", t.Spec.Hand)
	}
	if h.Off {
		return h, fmt.Errorf("the machine %s, which this task runs on, is turned off", h.Name)
	}
	return h, e.mayUse(t.Profile, h)
}

// placeHand fixes where a new task runs: on the hand its brief names, or else on
// its parent's, or else on the first. It must be one its person may use.
func (e *Engine) placeHand(profile string, sp *core.Spec, parent string) []string {
	want := strings.TrimSpace(sp.Hand)
	if want == "" {
		sp.Hand = parent
		return nil
	}
	var found *handRef
	all := e.allHands()
	for _, match := range []func(handRef) bool{
		func(h handRef) bool { return !h.First && h.ID == want },
		func(h handRef) bool { return !h.First && strings.EqualFold(h.Name, want) },
		func(h handRef) bool { return h.First && strings.EqualFold(h.Name, want) },
	} {
		for i := range all {
			if found == nil && match(all[i]) {
				found = &all[i]
			}
		}
	}
	if found == nil {
		return []string{fmt.Sprintf("hand: there is no hand called %q here", want)}
	}
	if err := e.mayUse(profile, *found); err != nil {
		return []string{"hand: " + err.Error()}
	}
	if found.Off {
		return []string{"hand: " + found.Name + " is turned off"}
	}
	sp.Hand = found.ID
	return nil
}

// onHand says which hand did not answer. The first says it as it always has.
func (e *Engine) onHand(h handRef, err error) string {
	if h.First {
		return err.Error()
	}
	return fmt.Sprintf("the machine %s does not answer: %v", h.Name, err)
}

func (e *Engine) unreachable(h handRef) string {
	if h.First {
		return "the command runner has been unreachable"
	}
	return "the machine " + h.Name + " has been unreachable"
}

// handName is what to call the hand of a task, also once it was removed.
func (e *Engine) handName(id string) string {
	if h, err := e.handByID(id); err == nil {
		return h.Name
	}
	return "a hand that was removed"
}

// A joined hand prints: hand https://ADDRESS fp=SHA256 code=CODE
func parseJoinLine(line string) (u, fp, code string, err error) {
	bad := errors.New("that is not the line a hand prints to join it; copy all of it, from \"hand https://\" to the end")
	f := strings.Fields(line)
	if len(f) != 4 || f[0] != "hand" {
		return "", "", "", bad
	}
	fp, ok1 := strings.CutPrefix(f[2], "fp=")
	code, ok2 := strings.CutPrefix(f[3], "code=")
	if !ok1 || !ok2 || !isHex(fp, 64) || !isHex(code, 32) {
		return "", "", "", bad
	}
	p, err := url.Parse(f[1])
	if err != nil || p.Scheme != "https" || p.Port() == "" || p.Path != "" || p.User != nil || p.RawQuery != "" {
		return "", "", "", bad
	}
	a, err := netip.ParseAddr(p.Hostname())
	if err != nil {
		return "", "", "", bad
	}
	if !hand.Nearby(a) {
		return "", "", "", fmt.Errorf("%s is on the internet; a hand must only be reachable on your own network or Tailscale", a)
	}
	return "https://" + net.JoinHostPort(a.String(), p.Port()), strings.ToLower(fp), code, nil
}

func isHex(s string, n int) bool {
	_, err := hex.DecodeString(s)
	return err == nil && len(s) == n
}

func checkHandName(name string) error {
	if name = strings.TrimSpace(name); name == "" || utf8.RuneCountInString(name) > handName || Visible(name) != name || strings.ContainsAny(name, "<>\"'`&") {
		return fmt.Errorf("a hand's name is up to %d letters, digits, spaces and simple marks", handName)
	}
	return nil
}

// JoinHand joins the hand whose line a person copied. The code in it goes to
// that hand only, after its certificate was checked, and is never kept or said.
func (e *Engine) JoinHand(ctx context.Context, by model.Person, line, name string) (HandRecord, error) {
	var rec HandRecord
	if !by.Owner {
		return rec, errOwner
	}
	u, fp, code, err := parseJoinLine(line)
	if err != nil {
		return rec, err
	}
	if name = strings.TrimSpace(name); name != "" {
		if err := checkHandName(name); err != nil {
			return rec, err
		}
	}
	for _, h := range e.allHands() {
		if !h.First && (h.URL == u || h.Pin == fp) {
			return rec, fmt.Errorf("that hand is joined already, as %s", h.Name)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	a, err := hand.NewPinned(u, "", fp).Join(ctx, code)
	if err != nil {
		return rec, fmt.Errorf("the hand at %s was not joined: %w", u, err)
	}
	h, err := hand.NewPinned(u, a.Token, fp).Hello(ctx)
	if err != nil {
		return rec, fmt.Errorf("the hand at %s took the code, but then did not answer: %w", u, err)
	}
	rec = HandRecord{ID: newID("h_"), URL: u, Fingerprint: fp, Token: a.Token, Ledger: h.Ledger, Joined: stamp(time.Now()), By: by.Name}
	if rec.Name = name; name == "" {
		rec.Name = plainHandName(h.Name)
	}
	err = e.hands.change(func(list []HandRecord) ([]HandRecord, error) {
		if len(list) >= mostHands {
			return nil, fmt.Errorf("there can be up to %d hands", mostHands)
		}
		rec.Name = uniqueHandName(list, rec.Name, "")
		return append(list, rec), nil
	})
	if err != nil {
		return rec, err
	}
	e.checkHands(ctx)
	return rec, e.noteChange(by.Name, "joined the machine %s at %s", rec.Name, u)
}

// plainHandName makes what a hand calls itself fit for a name here.
func plainHandName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune("<>\"'`&", r) || Visible(string(r)) != string(r) {
			return -1
		}
		return r
	}, s)
	if s = strings.TrimSpace(s); utf8.RuneCountInString(s) > handName {
		s = string([]rune(s)[:handName])
	}
	if s == "" {
		return "hand"
	}
	return s
}

func uniqueHandName(list []HandRecord, name, except string) string {
	taken := func(n string) bool {
		return slices.ContainsFunc(list, func(r HandRecord) bool { return r.ID != except && strings.EqualFold(r.Name, n) })
	}
	out := name
	for i := 2; taken(out); i++ {
		out = fmt.Sprintf("%s %d", name, i)
	}
	return out
}

// editHand changes one joined hand, for an owner.
func (e *Engine) editHand(by model.Person, id string, do func(*HandRecord, []HandRecord) error) (HandRecord, error) {
	var out HandRecord
	if !by.Owner {
		return out, errOwner
	}
	err := e.hands.change(func(list []HandRecord) ([]HandRecord, error) {
		i := slices.IndexFunc(list, func(r HandRecord) bool { return r.ID == id })
		if i < 0 {
			return nil, errNoHand
		}
		if err := do(&list[i], list); err != nil {
			return nil, err
		}
		out = list[i]
		return list, nil
	})
	return out, err
}

func (e *Engine) RenameHand(by model.Person, id, name string) error {
	if err := checkHandName(name); err != nil {
		return err
	}
	var was string
	h, err := e.editHand(by, id, func(r *HandRecord, list []HandRecord) error {
		if uniqueHandName(list, strings.TrimSpace(name), id) != strings.TrimSpace(name) {
			return errors.New("another hand has that name")
		}
		was, r.Name = r.Name, strings.TrimSpace(name)
		return nil
	})
	if err != nil {
		return err
	}
	return e.noteChange(by.Name, "renamed the machine %s to %s", was, h.Name)
}

func (e *Engine) TurnHand(by model.Person, id string, off bool) error {
	h, err := e.editHand(by, id, func(r *HandRecord, _ []HandRecord) error { r.Off = off; return nil })
	if err != nil {
		return err
	}
	if off {
		return e.noteChange(by.Name, "turned off the machine %s", h.Name)
	}
	return e.noteChange(by.Name, "turned on the machine %s", h.Name)
}

// AllowHand lets a person use a hand, or no longer.
func (e *Engine) AllowHand(by model.Person, id, person string, yes bool) error {
	if _, ok := e.cfg.Settings.Config().Person(person); !ok {
		return errors.New("there is nobody by that name")
	}
	h, err := e.editHand(by, id, func(r *HandRecord, _ []HandRecord) error {
		if r.Users = slices.DeleteFunc(r.Users, func(n string) bool { return n == person }); yes {
			r.Users = append(r.Users, person)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if yes {
		return e.noteChange(by.Name, "let %s use the machine %s", person, h.Name)
	}
	return e.noteChange(by.Name, "no longer lets %s use the machine %s", person, h.Name)
}

// RemoveHand forgets a hand, and asks it to forget this daemon's token. One that
// runs a command of a task now stays.
func (e *Engine) RemoveHand(ctx context.Context, by model.Person, id string) error {
	if !by.Owner {
		return errOwner
	}
	h, err := e.handByID(id)
	if err != nil || h.First {
		return errNoHand
	}
	if n := e.runningOn(id); n > 0 {
		return fmt.Errorf("%s runs %s now; stop those tasks first, or wait until they are done", h.Name, plural(n, "command"))
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	left := h.Client.Leave(ctx)
	cancel()
	err = e.hands.change(func(list []HandRecord) ([]HandRecord, error) {
		return slices.DeleteFunc(list, func(r HandRecord) bool { return r.ID == id }), nil
	})
	if err != nil {
		return err
	}
	e.hands.mu.Lock()
	delete(e.hands.seen, id)
	delete(e.hands.unstopped, id)
	e.hands.mu.Unlock()
	if left != nil {
		return e.noteChange(by.Name, "removed the machine %s; it did not answer, so it still knows a token that no longer works from here", h.Name)
	}
	return e.noteChange(by.Name, "removed the machine %s", h.Name)
}

// runningOn counts the tasks whose command is on a hand now, as far as the log says.
func (e *Engine) runningOn(id string) (n int) {
	for _, t := range e.Tasks() {
		if t.Spec.Hand != id {
			continue
		}
		switch in := core.Next(t).(type) {
		case core.AwaitTool, core.StopTool:
			// A batch of reads may have several commands on the hand at once.
			batch := core.StartedBatch(t)
			if len(batch) == 0 {
				switch in := in.(type) {
				case core.AwaitTool:
					batch = []core.Call{in.Call}
				case core.StopTool:
					batch = []core.Call{in.Call}
				}
			}
			for _, c := range batch {
				n += map[bool]int{true: 0, false: 1}[core.IsInside(c.Tool)]
			}
		}
	}
	return n
}
