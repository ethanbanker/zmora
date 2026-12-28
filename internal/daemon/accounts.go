package daemon

import (
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/sso"
	"zmora/internal/webauthn"
)

// How people prove who they are: passkeys, the services that vouch for them,
// recovery codes, and the invites new people come in with. Nothing in the file lets
// anybody in: passkeys are kept as public keys, codes and invites as hashes.

const (
	accountsFile = "accounts.json"
	recoveryMade = 10
	resetWait    = 24 * time.Hour // before a service alone may replace a passkey
	resetLasts   = 72 * time.Hour // after that wait
	inviteLasts  = 7 * 24 * time.Hour
	inviteMost   = 30 * 24 * time.Hour
	invitesOpen  = 100
	passkeysMost = 20
)

type Passkey struct {
	webauthn.Key
	RP   string `json:"rp"` // the name it belongs to; it works nowhere else
	Name string `json:"name"`
	Made string `json:"made"`
	Used string `json:"used,omitempty"`
}

// Linked is a service's word for a person. It never signs anybody in alone.
type Linked struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Email string `json:"email,omitempty"`
	Made  string `json:"made"`
}

// Reset is a new passkey asked for by somebody who has only a linked service.
type Reset struct {
	Hash string `json:"hash"` // of the secret the asking browser holds
	At   string `json:"at"`
}

type Account struct {
	Person   string    `json:"person"`
	Handle   []byte    `json:"handle,omitempty"` // what passkeys know the person as; says nothing about them
	Passkeys []Passkey `json:"passkeys,omitempty"`
	Linked   []Linked  `json:"linked,omitempty"`
	Codes    []string  `json:"codes,omitempty"` // hashes of unused recovery codes
	Reset    *Reset    `json:"reset,omitempty"`
}

type Invite struct {
	ID      string `json:"id"`
	Hash    string `json:"hash"`
	By      string `json:"by"`
	Made    string `json:"made"`
	Ends    string `json:"ends"`
	Owner   bool   `json:"owner,omitempty"` // the role it gives
	For     string `json:"for,omitempty"`   // gives this person a new passkey instead
	Kind    string `json:"kind,omitempty"`  // only with this service
	Email   string `json:"email,omitempty"` // only for this address, as a service confirms it
	Used    string `json:"used,omitempty"`
	UsedBy  string `json:"used_by,omitempty"`
	Revoked string `json:"revoked,omitempty"`
}

type accounts struct {
	Accounts []Account `json:"accounts"`
	Invites  []Invite  `json:"invites"`
}

var (
	errInvite   = errors.New("this invite does not work: it was used, taken back, or is too old. Ask for a new one")
	errLinked   = errors.New("that sign-in already belongs to somebody here")
	errRecovery = errors.New("that recovery code does not work")
)

// of returns a person's account, making an empty one if there is none.
func (a *accounts) of(person string) *Account {
	i := slices.IndexFunc(a.Accounts, func(x Account) bool { return x.Person == person })
	if i < 0 {
		a.Accounts = append(a.Accounts, Account{Person: person})
		i = len(a.Accounts) - 1
	}
	return &a.Accounts[i]
}

// passkey finds whose passkey that is.
func (a *accounts) passkey(id []byte) (*Account, *Passkey) {
	for i := range a.Accounts {
		for j := range a.Accounts[i].Passkeys {
			if k := &a.Accounts[i].Passkeys[j]; len(id) > 0 && string(k.ID) == string(id) {
				return &a.Accounts[i], k
			}
		}
	}
	return nil, nil
}

func (a *accounts) linked(kind, id string) *Account {
	for i := range a.Accounts {
		if slices.ContainsFunc(a.Accounts[i].Linked, func(l Linked) bool { return id != "" && l.Kind == kind && l.ID == id }) {
			return &a.Accounts[i]
		}
	}
	return nil
}

// link ties a service's identity to one person, and one per service. What counts is
// the ID the service never changes. The address is kept only to show it: it can
// change, be given to somebody else, or be one that Apple made up.
func (a *accounts) link(person string, w sso.Who, now time.Time) error {
	if w.ID == "" || !slices.Contains(sso.Kinds, w.Kind) {
		return errors.New("that service did not say who it is")
	}
	if x := a.linked(w.Kind, w.ID); x != nil && x.Person != person {
		return errLinked
	}
	x := a.of(person)
	x.Linked = append(slices.DeleteFunc(x.Linked, func(l Linked) bool { return l.Kind == w.Kind }), Linked{w.Kind, w.ID, w.Email, stamp(now)})
	return nil
}

func (a *accounts) addPasskey(person, rp, name string, k webauthn.Key, now time.Time) error {
	if x, _ := a.passkey(k.ID); x != nil {
		return errors.New("that passkey is here already")
	}
	x := a.of(person)
	if len(x.Passkeys) >= passkeysMost {
		return fmt.Errorf("up to %d passkeys; remove one first", passkeysMost)
	}
	x.Passkeys = append(x.Passkeys, Passkey{Key: k, RP: rp, Name: cmp.Or(uiLine(60, name), "Passkey"), Made: stamp(now)})
	x.Reset = nil
	return nil
}

// at are the passkeys that work under a name.
func (x *Account) at(rp string) (out []Passkey) {
	for _, k := range x.Passkeys {
		if k.RP == rp {
			out = append(out, k)
		}
	}
	return out
}

// dropPasskey never takes the last one: that would lock the person out.
func (a *accounts) dropPasskey(person string, id []byte) error {
	x, k := a.passkey(id)
	if k == nil || x.Person != person {
		return errors.New("there is no such passkey of yours")
	}
	if len(x.at(k.RP)) == 1 {
		return errors.New("this is your only passkey; add another one first")
	}
	x.Passkeys = slices.DeleteFunc(x.Passkeys, func(p Passkey) bool { return string(p.ID) == string(id) })
	return nil
}

// newCodes replaces a person's recovery codes. They are shown once.
func (a *accounts) newCodes(person string) []string {
	x := a.of(person)
	x.Codes = nil
	var out []string
	for range recoveryMade {
		c := rand.Text()[:16] // 80 bits
		out = append(out, c[:4]+"-"+c[4:8]+"-"+c[8:12]+"-"+c[12:])
		x.Codes = append(x.Codes, keyHash(c))
	}
	return out
}

// useCode spends a recovery code and says whose it was.
func (a *accounts) useCode(code string) (string, error) {
	code = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	h := keyHash(code)
	for i := range a.Accounts {
		for j, c := range a.Accounts[i].Codes {
			if same(h, c) {
				a.Accounts[i].Codes = slices.Delete(a.Accounts[i].Codes, j, j+1)
				return a.Accounts[i].Person, nil
			}
		}
	}
	return "", errRecovery
}

// state is open, used, revoked or expired. A time that cannot be read is expired.
func (i Invite) state(now time.Time) string {
	switch {
	case i.Revoked != "":
		return "revoked"
	case i.Used != "":
		return "used"
	case !now.Before(at(i.Ends)):
		return "expired"
	}
	return "open"
}

// fits says whether the person a service vouches for is the one invited.
func (i Invite) fits(w *sso.Who) error {
	if i.Kind == "" && i.Email == "" {
		return nil
	}
	switch {
	case w == nil:
		return errors.New("this invite needs you to say who you are first")
	case i.Kind != "" && w.Kind != i.Kind:
		return fmt.Errorf("this invite is for signing in with %s", sso.Name(i.Kind))
	case i.Email != "" && w.Private:
		return errors.New("this invite is for one e-mail address, and yours is hidden by Apple. Use another service, or ask for an invite without an address")
	case i.Email != "" && (!w.Verified || !strings.EqualFold(w.Email, i.Email)):
		return errors.New("this invite is for another e-mail address")
	}
	return nil
}

// newInvite returns the secret for the link; only its hash is kept.
func (a *accounts) newInvite(i Invite, lasts time.Duration, now time.Time) (string, Invite, error) {
	open := 0
	for _, x := range a.Invites {
		if x.state(now) == "open" {
			open++
		}
	}
	i.Email = strings.ToLower(strings.TrimSpace(i.Email))
	switch {
	case open >= invitesOpen:
		return "", i, fmt.Errorf("%d invites are open; take some back first", open)
	case lasts <= 0 || lasts > inviteMost:
		return "", i, errors.New("an invite lasts from an hour to 30 days")
	case i.Kind != "" && !slices.Contains(sso.Kinds, i.Kind):
		return "", i, errors.New("there is no such service")
	case i.Email != "" && (strings.Count(i.Email, "@") != 1 || strings.ContainsAny(i.Email, " ,;<>") || len(i.Email) > 254 || Visible(i.Email) != i.Email):
		return "", i, errors.New("that is not an e-mail address")
	case sso.Relay(i.Email):
		return "", i, errors.New("that address hides who somebody is; use the real one, or no address")
	}
	id := make([]byte, 8)
	rand.Read(id)
	secret := rand.Text()
	i.ID, i.Hash, i.Made, i.Ends = hex.EncodeToString(id), keyHash(secret), stamp(now), stamp(now.Add(lasts))
	i.Used, i.UsedBy, i.Revoked = "", "", ""
	a.Invites = append(a.Invites, i)
	return secret, i, nil
}

func (a *accounts) invite(secret string, now time.Time) (*Invite, error) {
	h := keyHash(secret)
	for i := range a.Invites {
		if same(h, a.Invites[i].Hash) && a.Invites[i].state(now) == "open" {
			return &a.Invites[i], nil
		}
	}
	return nil, errInvite
}

// use spends an invite for a person. It is checked again here, so that of two
// browsers with the same link one gets in.
func (a *accounts) use(secret, person string, w *sso.Who, now time.Time) (Invite, error) {
	i, err := a.invite(secret, now)
	if err != nil {
		return Invite{}, err
	}
	if err := i.fits(w); err != nil {
		return Invite{}, err
	}
	if i.For != "" && i.For != person {
		return Invite{}, errInvite
	}
	i.Used, i.UsedBy = stamp(now), person
	return *i, nil
}

func (a *accounts) revoke(id string, now time.Time) (Invite, error) {
	for i := range a.Invites {
		if x := &a.Invites[i]; x.ID == id && x.state(now) == "open" {
			x.Revoked = stamp(now)
			return *x, nil
		}
	}
	return Invite{}, errors.New("there is no such open invite")
}

// forget takes away everything of a person, so that a later one by the same name
// does not get it, and the open invites they made or that were for them.
func (a *accounts) forget(person string, now time.Time) {
	a.Accounts = slices.DeleteFunc(a.Accounts, func(x Account) bool { return x.Person == person })
	for i := range a.Invites {
		if x := &a.Invites[i]; (x.For == person || x.By == person) && x.state(now) == "open" {
			x.Revoked = stamp(now)
		}
	}
}

// void ends what a restored backup could bring back to life: open invites, waiting
// resets and recovery codes, any of which may have been used since.
func (a *accounts) void(now time.Time) {
	for i := range a.Invites {
		if a.Invites[i].state(now) == "open" {
			a.Invites[i].Revoked = stamp(now)
		}
	}
	for i := range a.Accounts {
		a.Accounts[i].Reset, a.Accounts[i].Codes = nil, nil
	}
}

// resetState is waiting, ready or gone.
func (r *Reset) state(now time.Time) string {
	if r == nil || at(r.At).IsZero() || now.After(at(r.At).Add(resetWait+resetLasts)) {
		return "gone"
	}
	if now.Before(at(r.At).Add(resetWait)) {
		return "waiting"
	}
	return "ready"
}

type accountStore struct {
	file string
	mu   sync.Mutex
	a    accounts
	err  error // the file could not be read; then nobody signs in with it
}

func openAccounts(dir string) *accountStore {
	s := &accountStore{file: filepath.Join(dir, accountsFile)}
	f, err := os.Open(s.file)
	if errors.Is(err, fs.ErrNotExist) {
		return s
	}
	if err == nil {
		defer f.Close()
		var fi os.FileInfo
		if fi, err = f.Stat(); err == nil && fi.Mode().Perm()&0o077 != 0 {
			err = fmt.Errorf("%s can be read by others; make it readable only by this user (chmod 600)", accountsFile)
		} else if err == nil && json.NewDecoder(f).Decode(&s.a) != nil {
			err = fmt.Errorf("%s cannot be read", accountsFile)
		}
	}
	if s.err = err; err != nil {
		s.a = accounts{}
	}
	return s
}

func (a accounts) clone() (b accounts, err error) {
	raw, err := json.Marshal(a)
	if err == nil {
		err = json.Unmarshal(raw, &b)
	}
	return b, err
}

// read returns a copy.
func (s *accountStore) read() (accounts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return accounts{}, s.err
	}
	return s.a.clone()
}

// update makes a change: all of it, on the disk, or nothing.
func (s *accountStore) update(change func(*accounts) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	next, err := s.a.clone()
	if err != nil {
		return err
	}
	if err := change(&next); err != nil {
		return err
	}
	b, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(s.file), ".accounts-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), s.file); err != nil {
		return err
	}
	s.a = next
	return nil
}
