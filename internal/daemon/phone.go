package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"zmora/internal/model"
	"zmora/internal/name"
	"zmora/internal/push"
)

// The page as an app on a phone: how to get it there, signing in on it without
// typing a token, and which notices it gets.

// PhonePage is /phone. Without a signed-in person it is only the guide.
type PhonePage struct {
	Shell
	Guide
	Key      string // of this install, for a browser that subscribes
	Kinds    []KindChoice
	Tell     model.Notices
	Zone     string
	Devices  []DeviceItem
	Discord  bool
	Channels []ChannelItem
	Code     string // a sign-in code, just made
	Open     bool   // the site is open: only passkeys sign in
}

// Guide is what somebody needs to put the page on a phone. None of it is secret.
type Guide struct {
	Secure      bool // this page itself came over HTTPS
	Own         bool // with a certificate of this install, which a phone must be told to trust
	Address     string
	Plain       string // the same without HTTPS, where the certificate can be had
	CertName    string
	Fingerprint string
	Weak        bool // a device can also ask to be let in, without a passkey
}

type KindChoice struct {
	Kind, Name, Help string
	On               bool
}

type DeviceItem struct {
	model.Device
	Mark string // tells a browser which one it is itself
}

var kindChoices = []KindChoice{
	{model.TellAsks, "Something needs your yes or no", "Work waits until you answer.", false},
	{model.TellFailed, "Something stopped or went wrong", "A task that did not work out, a sign-in that ran out, a budget that is used up.", false},
	{model.TellDone, "Longer work is finished", "Only what took over a minute. You are still looking at the rest.", false},
	{model.TellChecks, "The regular check found something", "You hear nothing while all is well.", false},
}

// KindChoices are the kinds of notice with what a person chose.
func KindChoices(t *model.Notices) []KindChoice {
	out := slices.Clone(kindChoices)
	for i := range out {
		out[i].On = model.Person{Tell: t}.Wants(out[i].Kind)
	}
	return out
}

// codes let a person sign in on a phone by typing eight letters. They are only in
// memory, so a restart ends them.
type codes struct {
	mu sync.Mutex
	by map[string]*codeOf // by hash
}

type codeOf struct {
	person string
	until  time.Time
	left   int
}

const (
	codeLasts = 15 * time.Minute
	codeUses  = 3 // Safari and the app on the home screen sign in apart
	// Without letters that look alike.
	codeLetters = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"
)

// nobody is whose code it is while no one is set up here. No person can have this name.
const nobody = ""

// FirstCode lets the first person in to set this up. It is empty once somebody is here.
func (e *Engine) FirstCode() string {
	if len(e.cfg.Settings.Config().People) > 0 {
		return ""
	}
	return e.codes.make(nobody)
}

func (c *codes) make(person string) string {
	raw := make([]byte, 0, 8)
	for len(raw) < 8 {
		b := make([]byte, 1)
		rand.Read(b)
		if int(b[0]) < 256/len(codeLetters)*len(codeLetters) {
			raw = append(raw, codeLetters[int(b[0])%len(codeLetters)])
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.by == nil {
		c.by = map[string]*codeOf{}
	}
	for h, x := range c.by { // one at a time for a person
		if x.person == person || time.Now().After(x.until) {
			delete(c.by, h)
		}
	}
	c.by[tokenHash(string(raw))] = &codeOf{person, time.Now().Add(codeLasts), codeUses}
	return string(raw[:4]) + "-" + string(raw[4:])
}

func (c *codes) use(typed string) (string, bool) {
	typed = strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(typed))
	c.mu.Lock()
	defer c.mu.Unlock()
	x := c.by[tokenHash(typed)]
	if x == nil || time.Now().After(x.until) || x.left < 1 {
		return "", false
	}
	x.left--
	return x.person, true
}

func markOf(endpoint string) string {
	h := sha256.Sum256([]byte(endpoint))
	return hex.EncodeToString(h[:8])
}

// origin is where this browser has the page open. Behind a proxy the request itself is
// not encrypted, though the page is.
func (s *web) origin(r *http.Request) string {
	if s.atSite(r) {
		return s.site().Address
	}
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		return "https://" + r.Host
	}
	return "http://" + r.Host
}

func (s *web) guide(r *http.Request) Guide {
	g := Guide{Secure: !plain(r), Weak: !s.site().Open, Address: "https://" + r.Host, Plain: "http://" + r.Host}
	if s.phone != nil {
		g.Own, g.CertName, g.Fingerprint = true, s.phone.Name(), s.phone.Fingerprint()
	}
	return g
}

func hostZone() string {
	if z := time.Local.String(); z != "Local" {
		return z
	}
	at, _ := os.Readlink("/etc/localtime")
	if _, z, ok := strings.Cut(at, "zoneinfo/"); ok {
		return z
	}
	return ""
}

func (s *web) phonePage(r *http.Request, sc scope) PhonePage {
	set := s.e.cfg.Settings
	p, _ := set.Config().Person(sc.me.Name)
	x := PhonePage{Shell: s.shell(sc, "Phone and notices"), Guide: s.guide(r), Discord: p.Discord, Channels: s.channelItems(sc.me.Name), Zone: hostZone(), Open: set.Config().Public().Open}
	if k, err := set.PushKey(); err == nil {
		x.Key = k.Public()
	} else {
		x.Error = "Notices cannot be set up: " + err.Error()
	}
	x.Kinds = KindChoices(p.Tell)
	if p.Tell != nil {
		x.Tell = *p.Tell
		if x.Tell.Zone != "" {
			x.Zone = x.Tell.Zone
		}
		subs := set.Devices(p.Name)
		for _, d := range x.Tell.Devices {
			x.Devices = append(x.Devices, DeviceItem{d, markOf(subs[d.ID].Endpoint)})
		}
	}
	return x
}

// AppFiles serves what a browser fetches for the app itself, before anybody signs in.
func AppFiles(app string, ca *Authority, w http.ResponseWriter, r *http.Request) bool {
	if r.Method != "GET" && r.Method != "HEAD" {
		return false
	}
	h := w.Header()
	switch r.URL.Path {
	case "/sw.js":
		b, err := uiFiles.ReadFile("web/ui/sw.js")
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Cache-Control", "private, no-cache") // or a proxy keeps it, and phones stay on the old app
		w.Write([]byte(strings.ReplaceAll(string(b), "@@VERSION@@", uiVersion)))
	case "/manifest.webmanifest":
		h.Set("Content-Type", "application/manifest+json")
		h.Set("Cache-Control", "no-cache")
		icon := func(size, purpose string) map[string]string {
			return map[string]string{"src": "/ui/icon-" + size + ".png?v=" + uiVersion, "sizes": size + "x" + size, "type": "image/png", "purpose": purpose}
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "/", "name": app, "short_name": app, "description": "Give it work, and say yes or no.",
			"start_url": "/", "scope": "/", "display": "standalone", "background_color": "#0b0a0f", "theme_color": "#0b0a0f", "lang": "en",
			"categories": []string{"productivity", "utilities"},
			"shortcuts": []any{
				map[string]any{"name": "Chat", "url": "/", "icons": []any{icon("192", "any")}},
				map[string]any{"name": "Search", "url": "/search", "icons": []any{icon("192", "any")}},
				map[string]any{"name": "Board", "url": "/board", "icons": []any{icon("192", "any")}},
				map[string]any{"name": "Schedules", "url": "/schedules", "icons": []any{icon("192", "any")}},
			},
			"icons": []any{icon("192", "any"), icon("512", "any"), icon("512", "maskable")}})
	case "/offline":
		h.Set("Content-Type", "text/html; charset=utf-8")
		h.Set("Cache-Control", "no-cache")
		renderOffline(w, app)
	case "/phone/ca.crt":
		if ca == nil {
			http.NotFound(w, r)
			return true
		}
		h.Set("Content-Type", "application/x-x509-ca-cert")
		h.Set("Content-Disposition", `attachment; filename="`+name.Command+`.crt"`)
		w.Write(ca.DER())
	default:
		return false
	}
	return true
}

func (s *web) phoneRoutes() {
	s.channelRoutes()
	s.get("/phone", func(r *http.Request, sc scope) any { return s.phonePage(r, sc) })
	s.mux.HandleFunc("POST /phone/code", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		if err := s.e.closedOnly(); err != nil {
			s.message(w, r, 403, "Not done", err.Error())
			return
		}
		p := s.phonePage(r, scope{me: viewer(r)})
		p.Code = s.e.codes.make(viewer(r).Name)
		if err := s.e.noteChange(viewer(r).Name, "made a code to sign in on another device"); err != nil {
			s.message(w, r, 500, "Not done", err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		Render(w, p)
	})
	post := func(path string, do func(r *http.Request, who string) error) {
		s.post(path, func(r *http.Request) (string, error) { return "/phone", do(r, viewer(r).Name) })
	}
	set := s.e.cfg.Settings
	post("/phone/device", func(r *http.Request, who string) error {
		var sub push.Subscription
		if err := json.Unmarshal([]byte(r.PostForm.Get("subscription")), &sub); err != nil {
			return errors.New("the browser sent something else than an address for notices")
		}
		label := clipRunes(strings.TrimSpace(Visible(r.PostForm.Get("name"))), 40)
		if label == "" {
			label = "A browser"
		}
		id, err := set.AddDevice(who, s.e.seq.Load(), model.Device{Name: label, Added: time.Now().UTC().Format(time.RFC3339), Origin: s.origin(r)}, sub)
		if err != nil {
			return err
		}
		if err := s.e.noteChange(who, "sends notices of %s to %s", who, label); err != nil {
			return err
		}
		return s.tryDevice(r, who, id)
	})
	// The browser changed this device's push address by itself
	// (pushsubscriptionchange in sw.js): swap it in place so notices keep
	// coming without the person opening the app first.
	post("/phone/device/rotate", func(r *http.Request, who string) error {
		var sub push.Subscription
		if err := json.Unmarshal([]byte(r.PostForm.Get("subscription")), &sub); err != nil {
			return errors.New("the browser sent something else than an address for notices")
		}
		_, err := set.ReplaceDevice(who, s.e.seq.Load(), r.PostForm.Get("old"),
			model.Device{Name: "A browser", Added: time.Now().UTC().Format(time.RFC3339), Origin: s.origin(r)}, sub)
		return err
	})
	post("/phone/device/{id}/remove", func(r *http.Request, who string) error {
		if err := set.RemoveDevice(who, r.PathValue("id"), s.e.seq.Load()); err != nil {
			return err
		}
		return s.e.noteChange(who, "stopped notices of %s to one device", who)
	})
	post("/phone/device/{id}/test", func(r *http.Request, who string) error { return s.tryDevice(r, who, r.PathValue("id")) })
	post("/phone/notices", func(r *http.Request, who string) error {
		f := r.PostForm
		err := set.UpdateTell(who, s.e.seq.Load(), func(t *model.Notices) error {
			t.Off = nil
			for _, k := range model.TellKinds {
				if !slices.Contains(f["kind"], k) {
					t.Off = append(t.Off, k)
				}
			}
			t.From, t.To, t.Zone, t.AsksAnyway = "", "", "", f.Get("asks_anyway") != ""
			if f.Get("quiet") != "" {
				t.From, t.To, t.Zone = f.Get("from"), f.Get("to"), strings.TrimSpace(f.Get("zone"))
			}
			return nil
		}, nil)
		if err != nil {
			return err
		}
		return s.e.noteChange(who, "changed what %s is told about", who)
	})
	post("/phone/ntfy", func(r *http.Request, who string) error {
		address := strings.TrimSpace(r.PostForm.Get("address"))
		switch op := r.PostForm.Get("op"); {
		case op == "off":
			address = ""
		case op == "test" && address == "":
			if set.Ntfy(who) == "" {
				return errors.New("there is no ntfy topic to test")
			}
			return postNtfy(r.Context(), set.Ntfy(who), s.origin(r), helloNotice)
		case address == "":
			return errors.New("give the address of a topic")
		default:
			server, topic, err := model.NtfyAddress(address, viewer(r).Owner)
			if err != nil {
				return err
			}
			if err := postNtfy(r.Context(), server+"/"+topic, s.origin(r), helloNotice); err != nil {
				return err
			}
		}
		if err := set.SetNtfy(who, address, viewer(r).Owner, s.e.seq.Load()); err != nil {
			return err
		}
		if address == "" {
			return s.e.noteChange(who, "stopped notices of %s over ntfy", who)
		}
		return s.e.noteChange(who, "sends notices of %s over ntfy", who)
	})
}

var helloNotice = noticeText{Title: "Notices work", Body: "This is where " + name.App + " tells you when something needs you.", Path: "/phone", Badge: -1, Tag: "hello"}

func (s *web) tryDevice(r *http.Request, who, id string) error {
	p, _ := s.e.cfg.Settings.Config().Person(who)
	i := -1
	if p.Tell != nil {
		i = slices.IndexFunc(p.Tell.Devices, func(d model.Device) bool { return d.ID == id })
	}
	if i < 0 {
		return errors.New("that device is not on the list any more")
	}
	err := s.e.pushTo(r.Context(), who, p.Tell.Devices[i], s.e.cfg.Settings.Devices(who)[id], helloNotice)
	if errors.Is(err, push.ErrGone) {
		return errors.New("that device no longer takes notices, so it was taken off the list. Turn them on again on the device itself")
	}
	if err != nil {
		return fmt.Errorf("the device is on the list, but the test did not go out: %w", err)
	}
	return nil
}
