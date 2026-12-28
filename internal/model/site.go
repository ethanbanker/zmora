package model

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"zmora/internal/sso"
)

// Site is the address people outside open this install at, and how they show who
// they are there. Passkeys belong to its name, so changing it means new passkeys.
type Site struct {
	Address string `json:"address,omitempty"` // such as https://zmora.example.com
	// Open lets anybody on the internet reach the sign-in page. Then only passkeys
	// sign in: no codes, no tokens, no numbers.
	Open bool `json:"open,omitempty"`
	// Agents lets keys be used at that address from the internet as well. Without it
	// agents and programs come in only from this machine and its network.
	Agents   bool      `json:"agents,omitempty"`
	Services []Service `json:"services,omitempty"`
}

// Service is this install as Apple, Discord or Google knows it. Its secret is with
// the keys.
type Service struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	Team  string `json:"team,omitempty"`   // Apple only
	KeyID string `json:"key_id,omitempty"` // Apple only
}

const ssoKey = "sso:" // and the kind

// Host is the name in the address, without port.
func (s Site) Host() string {
	u, err := url.Parse(s.Address)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// SiteAddress checks an address and writes it the one way browsers do.
func SiteAddress(s string) (string, error) {
	s = strings.TrimSuffix(strings.TrimSpace(s), "/")
	if s == "" {
		return "", nil
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(strings.ToLower(s))
	if err != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil || !WebName(u.Hostname()) {
		return "", errors.New("write the address like https://zmora.example.com, with nothing after the name")
	}
	h, last := u.Hostname(), u.Hostname()[strings.LastIndex(u.Hostname(), ".")+1:]
	if h != "localhost" && strings.Trim(last, "0123456789") == "" {
		return "", errors.New("passkeys need a name such as zmora.example.com; they do not work with a number like 10.0.0.5")
	}
	if h != "localhost" && !strings.Contains(h, ".") {
		return "", errors.New("passkeys need a whole name with a dot in it, such as zmora.example.com")
	}
	if u.Scheme != "https" && h != "localhost" {
		return "", errors.New("the address has to start with https://, or browsers do not allow passkeys")
	}
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		u.Host = h
	}
	return u.Scheme + "://" + u.Host, nil
}

// Names is the site's name, if it has one.
func (s Site) Names() []string {
	if h := s.Host(); h != "" {
		return []string{h}
	}
	return nil
}

func (s *Site) check() error {
	if s == nil {
		return nil
	}
	if a, err := SiteAddress(s.Address); err != nil || a != s.Address {
		return fmt.Errorf("the site address %q is not usable", s.Address)
	}
	if s.Open && s.Address == "" {
		return errors.New("a site cannot be open without an address")
	}
	seen := map[string]bool{}
	for _, x := range s.Services {
		switch {
		case !slices.Contains(sso.Kinds, x.Kind) || seen[x.Kind]:
			return fmt.Errorf("sign-in service %q: apple, discord or google, each once", x.Kind)
		case x.ID == "" || len(x.ID) > 300 || strings.ContainsAny(x.ID, " \t\r\n"):
			return fmt.Errorf("%s needs the ID it gave you", sso.Name(x.Kind))
		case x.Kind == sso.Apple && (len(x.Team) != 10 || len(x.KeyID) != 10):
			return errors.New("Apple needs the Team ID and the Key ID, ten characters each")
		}
		seen[x.Kind] = true
	}
	return nil
}

// Public is the site, with nothing in it if there is none.
func (c Config) Public() Site {
	if c.Site == nil {
		return Site{}
	}
	return *c.Site
}

// SSO are the services that can be used, in the order they are shown.
func (r *Router) SSO() (out []sso.Client) {
	r.mu.Lock()
	defer r.mu.Unlock()
	site := r.cfg.Public()
	for _, kind := range sso.Kinds {
		for _, x := range site.Services {
			if secret := r.secrets[ssoKey+kind]; x.Kind == kind && secret != "" && site.Address != "" {
				out = append(out, sso.Client{Kind: kind, ID: x.ID, Secret: secret, Team: x.Team, KeyID: x.KeyID, Back: SSOBack(site.Address, kind)})
			}
		}
	}
	return out
}

// SSOBack is the address a service sends people back to.
func SSOBack(address, kind string) string { return address + "/sso/" + kind + "/back" }

// SetSSO adds or changes a service. Without a new secret the old one stays.
func (r *Router) SetSSO(x Service, secret string) error {
	secret = strings.TrimSpace(secret)
	keys := map[string]string{}
	if secret != "" {
		if x.Kind == sso.Apple {
			if _, err := sso.AppleKey(secret); err != nil {
				return err
			}
		}
		keys[ssoKey+x.Kind] = secret
	} else if !r.HasKey(ssoKey + x.Kind) {
		return fmt.Errorf("%s needs its secret too", sso.Name(x.Kind))
	}
	return r.Update(func(c *Config) error {
		s := c.Public()
		s.Services = append(slices.DeleteFunc(slices.Clone(s.Services), func(o Service) bool { return o.Kind == x.Kind }), x)
		c.Site = &s
		return nil
	}, keys)
}

// SetSiteAgents changes from where keys can be used.
func (r *Router) SetSiteAgents(on bool) error {
	return r.Update(func(c *Config) error {
		s := c.Public()
		s.Agents = on
		c.Site = &s
		return nil
	}, nil)
}

// DropSSO removes a service; its secret goes with it.
func (r *Router) DropSSO(kind string) error {
	return r.Update(func(c *Config) error {
		s := c.Public()
		s.Services = slices.DeleteFunc(slices.Clone(s.Services), func(o Service) bool { return o.Kind == kind })
		c.Site = &s
		return nil
	}, nil)
}

// SetSite sets the address and whether it is open.
func (r *Router) SetSite(address string, open bool) error {
	a, err := SiteAddress(address)
	if err != nil {
		return err
	}
	return r.Update(func(c *Config) error {
		s := c.Public()
		s.Address, s.Open = a, open
		c.Site = &s
		return nil
	}, nil)
}

// ssoKeeps says if a secret is of a service that is still there.
func ssoKeeps(c Config, id string) (keep, is bool) {
	kind, is := strings.CutPrefix(id, ssoKey)
	return is && slices.ContainsFunc(c.Public().Services, func(x Service) bool { return x.Kind == kind }), is
}
