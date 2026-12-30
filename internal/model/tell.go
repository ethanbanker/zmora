package model

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"zmora/internal/push"
)

// What a person can be told about, away from the page. The page shows all of it.
const (
	TellAsks   = "asks"   // something waits for their yes
	TellFailed = "failed" // work stopped, or something here does not work
	TellDone   = "done"   // work that took a while is finished
	TellChecks = "checks" // the regular check found something
)

var TellKinds = []string{TellAsks, TellFailed, TellDone, TellChecks}

// Notices is how a person is told things on their phone, in Discord or over ntfy.
// Addresses and keys are with the secrets.
type Notices struct {
	Off []string `json:"off,omitempty"` // TellKinds they do not want
	// Quiet hours, as HH:MM in Zone. What comes then is told when they are over.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	Zone string `json:"zone,omitempty"`
	// AsksAnyway lets TellAsks through in quiet hours.
	AsksAnyway bool `json:"asks_anyway,omitempty"`
	// Since is the last event before finished work was told. What ended before is not.
	Since   int64    `json:"since,omitempty"`
	Devices []Device `json:"devices,omitempty"`
	Ntfy    string   `json:"ntfy,omitempty"` // its server, to show; the topic is a secret
}

// Device is a phone or browser that takes notices.
type Device struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Added string `json:"added"`
	// Origin is the address it knows this by, so that a notice opens the right page.
	Origin string `json:"origin"`
	Via    string `json:"via"` // the push service
}

const (
	pushKey    = "push:" // and person:device
	pushSigner = "push-signer"
	ntfyKey    = "ntfy:" // and the person
	maxDevices = 10
)

// Wants says if a person is told about this kind. Finished work is told only to
// who has set something up here, since before that nobody asked for it.
func (p Person) Wants(kind string) bool {
	if p.Tell == nil {
		return kind != TellDone
	}
	return !slices.Contains(p.Tell.Off, kind)
}

// QuietUntil is when the quiet hours that hold at that time end, or zero.
func (t *Notices) QuietUntil(now time.Time) time.Time {
	if t == nil || t.From == "" {
		return time.Time{}
	}
	loc, err := time.LoadLocation(t.Zone)
	from, err1 := time.Parse("15:04", t.From)
	to, err2 := time.Parse("15:04", t.To)
	if errors.Join(err, err1, err2) != nil {
		return time.Time{}
	}
	now = now.In(loc)
	on := func(day int, h time.Time) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()+day, h.Hour(), h.Minute(), 0, 0, loc)
	}
	over := 0
	if !on(0, from).Before(on(0, to)) {
		over = 1 // past midnight
	}
	for day := -1; day <= 0; day++ {
		if a, b := on(day, from), on(day+over, to); !now.Before(a) && now.Before(b) {
			return b
		}
	}
	return time.Time{}
}

func (t *Notices) check() error {
	if t == nil {
		return nil
	}
	for _, k := range t.Off {
		if !slices.Contains(TellKinds, k) {
			return errors.New("there is no such kind of notice: " + k)
		}
	}
	if t.From == "" && t.To == "" {
		return nil
	}
	_, err1 := time.Parse("15:04", t.From)
	_, err2 := time.Parse("15:04", t.To)
	if err1 != nil || err2 != nil {
		return errors.New("quiet hours need a start and an end, such as 22:30 and 07:00")
	}
	if t.From == t.To {
		return errors.New("quiet hours that start and end at the same time would never end")
	}
	if _, err := time.LoadLocation(t.Zone); err != nil || t.Zone == "" {
		return errors.New("quiet hours need a time zone, such as Europe/Warsaw")
	}
	return nil
}

func (t *Notices) clone() *Notices {
	if t == nil {
		return nil
	}
	c := *t
	c.Off, c.Devices = slices.Clone(t.Off), slices.Clone(t.Devices)
	return &c
}

// UpdateTell changes how a person is told things. seq is the last event so far.
func (r *Router) UpdateTell(person string, seq int64, change func(*Notices) error, keys map[string]string) error {
	return r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		had := c.People[i].Wants(TellDone)
		t := c.People[i].Tell.clone()
		if t == nil {
			t = &Notices{}
		}
		if err := change(t); err != nil {
			return err
		}
		if c.People[i].Tell = t; !had && c.People[i].Wants(TellDone) {
			t.Since = seq
		}
		return nil
	}, keys)
}

// AddDevice keeps where a phone or browser takes notices. The same one again
// replaces what was known of it.
func (r *Router) AddDevice(person string, seq int64, d Device, s push.Subscription) (string, error) {
	if err := s.Check(); err != nil {
		return "", err
	}
	raw := make([]byte, 6)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	d.ID, d.Via = hex.EncodeToString(raw), s.Service()
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	old := r.deviceWith(person, s.Endpoint)
	return d.ID, r.UpdateTell(person, seq, func(t *Notices) error {
		t.Devices = slices.DeleteFunc(t.Devices, func(x Device) bool { return x.ID == old })
		if len(t.Devices) >= maxDevices {
			return errors.New("that is too many devices; remove one first")
		}
		t.Devices = append(t.Devices, d)
		return nil
	}, map[string]string{pushKey + person + ":" + d.ID: string(b)})
}

// ReplaceDevice swaps a device's push address for a new one the browser
// handed out (pushsubscriptionchange), keeping its name and place. An old
// address nobody has is simply added, as AddDevice would.
func (r *Router) ReplaceDevice(person string, seq int64, oldEndpoint string, d Device, s push.Subscription) (string, error) {
	if err := s.Check(); err != nil {
		return "", err
	}
	old := r.deviceWith(person, oldEndpoint)
	if old == "" || oldEndpoint == s.Endpoint {
		return r.AddDevice(person, seq, d, s)
	}
	b, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	return old, r.UpdateTell(person, seq, func(t *Notices) error {
		for i := range t.Devices {
			if t.Devices[i].ID == old {
				t.Devices[i].Via = s.Service()
				return nil
			}
		}
		return errors.New("that device is not on the list any more")
	}, map[string]string{pushKey + person + ":" + old: string(b)})
}

func (r *Router) deviceWith(person, endpoint string) string {
	for id, s := range r.Devices(person) {
		if s.Endpoint == endpoint {
			return id
		}
	}
	return ""
}

// Devices are a person's, by ID, with what is needed to reach them.
func (r *Router) Devices(person string) map[string]push.Subscription {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]push.Subscription{}
	for k, v := range r.secrets {
		var s push.Subscription
		if id, ok := strings.CutPrefix(k, pushKey+person+":"); ok && json.Unmarshal([]byte(v), &s) == nil {
			out[id] = s
		}
	}
	return out
}

func (r *Router) RemoveDevice(person, id string, seq int64) error {
	return r.UpdateTell(person, seq, func(t *Notices) error {
		n := len(t.Devices)
		if t.Devices = slices.DeleteFunc(t.Devices, func(d Device) bool { return d.ID == id }); len(t.Devices) == n {
			return errors.New("that device is not on the list any more")
		}
		return nil
	}, nil)
}

// PushKey is what the push services know this install by. It is made once: a new
// one would cut off every device.
func (r *Router) PushKey() (push.Key, error) {
	r.mu.Lock()
	kept := r.secrets[pushSigner]
	r.mu.Unlock()
	if kept != "" {
		return push.ParseKey(kept)
	}
	k, err := push.NewKey()
	if err != nil {
		return k, err
	}
	text, err := k.Text()
	if err != nil {
		return k, err
	}
	err = r.Update(func(*Config) error { return nil }, map[string]string{pushSigner: text})
	r.mu.Lock()
	kept = r.secrets[pushSigner]
	r.mu.Unlock()
	if err != nil {
		return k, err
	}
	return push.ParseKey(kept)
}

var ntfyTopic = regexp.MustCompile(`^[-_A-Za-z0-9]{1,64}$`)

// NtfyAddress reads where an ntfy topic is. Only ntfy.sh, unless anyServer: this
// machine should not send to an address on its network that a member made up.
func NtfyAddress(s string, anyServer bool) (server, topic string, err error) {
	if s = strings.TrimSpace(s); !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(strings.TrimRight(s, "/"))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !ntfyTopic.MatchString(strings.TrimPrefix(u.Path, "/")) {
		return "", "", errors.New("that is not an ntfy address such as ntfy.sh/a-long-name-nobody-guesses")
	}
	home := false
	if a, err := netip.ParseAddr(u.Hostname()); err == nil {
		home = a.Unmap().IsPrivate() || a.Unmap().IsLoopback()
	}
	switch {
	case u.Scheme != "https" && !(u.Scheme == "http" && home):
		return "", "", errors.New("an ntfy server needs https, unless it is at an address of your own network")
	case u.Host != "ntfy.sh" && !anyServer:
		return "", "", errors.New("only an owner can name a server other than ntfy.sh")
	}
	return u.Scheme + "://" + u.Host, strings.TrimPrefix(u.Path, "/"), nil
}

// SetNtfy sets a person's topic, or with an empty address takes it away.
func (r *Router) SetNtfy(person, address string, anyServer bool, seq int64) error {
	host := ""
	if address != "" {
		server, topic, err := NtfyAddress(address, anyServer)
		if err != nil {
			return err
		}
		address = server + "/" + topic
		_, host, _ = strings.Cut(server, "://")
	}
	return r.UpdateTell(person, seq, func(t *Notices) error { t.Ntfy = host; return nil }, map[string]string{ntfyKey + person: address})
}

// Ntfy is a person's topic with its server, or nothing.
func (r *Router) Ntfy(person string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secrets[ntfyKey+person]
}

// tellKeeps says if a secret of this file is still used, and if it is one.
func tellKeeps(c Config, id string) (keep, is bool) {
	if id == pushSigner {
		return true, true
	}
	if who, ok := strings.CutPrefix(id, ntfyKey); ok {
		p, _ := c.Person(who)
		return p.Tell != nil && p.Tell.Ntfy != "", true
	}
	if rest, ok := strings.CutPrefix(id, pushKey); ok {
		i := strings.LastIndexByte(rest, ':')
		if i < 0 {
			return false, true
		}
		p, _ := c.Person(rest[:i])
		return p.Tell != nil && slices.ContainsFunc(p.Tell.Devices, func(d Device) bool { return d.ID == rest[i+1:] }), true
	}
	return false, false
}
