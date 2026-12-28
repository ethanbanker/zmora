package model

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strings"
)

// Hook says that a person's tasks are told to a web address an owner named. The
// address and its secret are with the keys.
type Hook struct {
	// Since is the last event before it was set. Tasks that ended before are not told.
	Since int64  `json:"since"`
	Host  string `json:"host"` // to show where it goes, without the rest of the address
}

const (
	hookKey       = "webhook:" // and the person
	hookSecretKey = "webhook-secret:"
)

// hookOf says whose webhook a secret is, if it is one.
func hookOf(id string) (string, bool) {
	if who, ok := strings.CutPrefix(id, hookKey); ok {
		return who, true
	}
	return strings.CutPrefix(id, hookSecretKey)
}

// HookAddress checks where a webhook may go: https, or plain http to this
// machine only. No name and password in it.
func HookAddress(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("that is not a web address such as https://example.com/hook")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && ThisMachine(u.Hostname()):
	default:
		return nil, errors.New("a webhook needs https, unless it is on this machine")
	}
	return u, nil
}

// ThisMachine reports whether a host is a loopback address, or localhost.
func ThisMachine(host string) bool {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap().IsLoopback()
	}
	return strings.EqualFold(host, "localhost")
}

// LoopbackOnly is a dialer's check that plain http only reaches this machine,
// whatever a name resolved to.
func LoopbackOnly(network, address string) error {
	host, _, err := net.SplitHostPort(address)
	if a, perr := netip.ParseAddr(host); err != nil || perr != nil || !a.Unmap().IsLoopback() {
		return errors.New("plain http only goes to this machine")
	}
	return nil
}

// Hook is where a person's tasks are told, and the secret its messages are signed with.
func (r *Router) Hook(person string) (address, secret string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secrets[hookKey+person], r.secrets[hookSecretKey+person]
}

// HookSince says whether a person has a webhook, and since which event.
func (r *Router) HookSince(person string) (int64, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	i := slices.IndexFunc(r.cfg.People, func(p Person) bool { return p.Name == person })
	if i < 0 || r.cfg.People[i].Webhook == nil {
		return 0, false
	}
	return r.cfg.People[i].Webhook.Since, true
}

// SetHook sets a person's webhook, or with an empty address takes it away.
func (r *Router) SetHook(person, address, secret string, since int64) error {
	var h *Hook
	if address != "" {
		u, err := HookAddress(address)
		if err != nil {
			return err
		}
		if len(secret) < 32 {
			return errors.New("the secret is too short")
		}
		h = &Hook{Since: since, Host: u.Host}
	} else {
		secret = ""
	}
	return r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Webhook = h
		return nil
	}, map[string]string{hookKey + person: address, hookSecretKey + person: secret})
}
