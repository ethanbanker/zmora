package model

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"zmora/internal/core"
)

// Connection is an account of a person elsewhere, such as at GitHub, that their tasks
// may use. The key is with the other keys, under accountKey.
type Connection struct {
	ID   string `json:"id"` // what its tools are called by
	Name string `json:"name"`
	Kind string `json:"kind,omitempty"` // of ConnectKinds; "" is one a person described
	Base string `json:"base"`           // the key is used below this address and nowhere else
	// Header carries the key, after Prefix.
	Header string `json:"header"`
	Prefix string `json:"prefix,omitempty"`
	Local  bool   `json:"local,omitempty"` // at home; an owner said so
	Send   bool   `json:"send,omitempty"`  // it may ask to change things there
	// Open: a public API that needs no key, connected read-only. No key is
	// kept or sent and there is no send tool: the hand forces GET. Installed
	// without a card only by a trusted owner's task (core.ConnectCardWhy),
	// after an unauthenticated read proved it answers without one.
	Open  bool   `json:"open,omitempty"`
	About string `json:"about,omitempty"` // what is where, for the model
	Added string `json:"added"`
	// Speaks is "mcp" for a connector: a server that says itself what it can do. Tools is
	// that, as it was when its person last looked. Nothing is offered until they have Chosen.
	Speaks string    `json:"speaks,omitempty"`
	Tools  []Offered `json:"tools,omitempty"`
	Chosen bool      `json:"chosen,omitempty"`
	// Of a mail, calendar or contacts account (Speaks below): User is the
	// sign-in name, usually the mail address; the app password is the key,
	// kept with the other keys. SendBase is mail's sending server
	// (smtps:// or smtp:// for STARTTLS); Base is then the IMAP server,
	// or the CalDAV/CardDAV address. Send lets tasks ask, on a card, to
	// send mail or add a calendar event; reading needs no yes.
	User     string `json:"user,omitempty"`
	SendBase string `json:"send_base,omitempty"`
	// Signed: its person signed in there in a browser instead of giving a key. Ended: the
	// service does not renew that any more, so they have to do it again.
	Signed bool `json:"signed,omitempty"`
	Ended  bool `json:"ended,omitempty"`
}

// Offered is a tool of a connector and what its person lets it do.
type Offered struct {
	core.ServiceTool
	Use string `json:"use,omitempty"` // "" off, or one of the two below
}

const (
	UseAsks = "ask"  // after a yes, each time
	UseAuto = "auto" // without one: its person says that it only reads

	SpeaksMCP = "mcp"
	// Mail, calendar and contacts speak the old open protocols, with an
	// app password their person makes at the service. That is what Gmail,
	// iCloud, Fastmail and a mail server at home all take, and it needs
	// no program registered with anybody, so a fresh install can offer it
	// with nothing of its maker's in it. A service that takes only its
	// own sign-in (Outlook.com mail, Google Calendar) is not one of
	// these; it can still come in as a connector if it offers one.
	SpeaksMail    = "mail"    // IMAP to read, SMTP to send
	SpeaksCalDAV  = "caldav"  // calendar
	SpeaksCardDAV = "carddav" // contacts

	MostOffered    = 200
	MostServiceUse = 40 // every step of a task that may use them reads what they are
)

// PIM reports whether this is a mail, calendar or contacts account,
// whose tools are Zmora's own (email_search and friends) rather than a
// generic read/send pair or a connector's list.
func (c Connection) PIM() bool {
	return c.Speaks == SpeaksMail || c.Speaks == SpeaksCalDAV || c.Speaks == SpeaksCardDAV
}

func (c Connection) checkTools() error {
	if c.Speaks != "" && c.Speaks != SpeaksMCP && !c.PIM() || c.Speaks != SpeaksMCP && len(c.Tools) > 0 || len(c.Tools) > MostOffered {
		return fmt.Errorf("account %s: not something Zmora can speak to", c.ID)
	}
	on := 0
	for _, t := range c.Tools {
		as := core.ServiceToolName(c.ID, t.Name)
		switch {
		case t.Use != "" && t.Use != UseAsks && t.Use != UseAuto:
			return fmt.Errorf("account %s, tool %s: %q is not a way to use it", c.ID, t.Name, t.Use)
		case !core.ServiceToolFits(c.ID, t.Name):
			return fmt.Errorf("account %s: the tool %s has a name that does not fit", c.ID, t.Name)
		case t.Use != "" && core.OwnTool(as):
			return fmt.Errorf("the tool %s of %s would be called %s, like one of Zmora's own. Connect it under another name", t.Name, c.Name, as)
		case t.Use != "":
			on++
		}
	}
	if on > MostServiceUse {
		return fmt.Errorf("%d tools of %s are switched on, and %d are the most: every step of a task reads what each of them is", on, c.Name, MostServiceUse)
	}
	return nil
}

// ConnectKind is a service that needs nothing but its key.
type ConnectKind struct {
	ID, Name, Base, Header, Prefix string
	Extra                          map[string]string
	Test                           string // a page that only reads and needs the key
	About                          string // for the model
	Get, Where                     string // for the person: the page that makes a key, and what to pick there
	Local                          bool   // the person gives its address, and it is at home
	// Speaks is mail, caldav or carddav for those accounts: the person
	// gives a sign-in name and an app password instead of a key, and
	// Custom means they also give the server (their own, or a NAS at
	// home). SendBase is mail's sending server.
	Speaks, SendBase string
	Custom           bool
}

// ConnectKinds are the services known here. What a key may do is best limited where it
// is made, so that is what Where asks for.
var ConnectKinds = []ConnectKind{
	{ID: "github", Name: "GitHub", Base: "https://api.github.com", Header: "Authorization", Prefix: "Bearer ", Extra: map[string]string{"X-GitHub-Api-Version": "2022-11-28"}, Test: "/user",
		About: "Its REST API: /user/repos?sort=updated&per_page=20, /repos/OWNER/REPO/issues?state=open, /search/issues?q=WORDS, /notifications.",
		Get:   "https://github.com/settings/personal-access-tokens/new", Where: "Make a fine-grained token. Choose only the repositories it should see, and read-only unless it should change things."},
	{ID: "gitlab", Name: "GitLab", Base: "https://gitlab.com/api/v4", Header: "PRIVATE-TOKEN", Test: "/user",
		About: "Its REST API: /projects?membership=true&order_by=last_activity_at, /projects/ID/issues?state=opened, /merge_requests?scope=assigned_to_me.",
		Get:   "https://gitlab.com/-/user_settings/personal_access_tokens", Where: "Make a token with read_api, or with api if it should change things."},
	{ID: "todoist", Name: "Todoist", Base: "https://api.todoist.com/api/v1", Header: "Authorization", Prefix: "Bearer ", Test: "/projects",
		About: "Its REST API: /projects, /tasks, /tasks/filter?query=today. To add a task, POST /tasks with content and due_string.",
		Get:   "https://app.todoist.com/app/settings/integrations/developer", Where: "Copy the API token. It can do everything in your Todoist, so leave “It may change things there” off if it should only read."},
	{ID: "notion", Name: "Notion", Base: "https://api.notion.com/v1", Header: "Authorization", Prefix: "Bearer ", Extra: map[string]string{"Notion-Version": "2022-06-28"}, Test: "/users/me",
		About: "Its REST API: /pages/ID, /blocks/ID/children?page_size=50. Searching is a POST to /search, so it counts as a change.",
		Get:   "https://www.notion.so/profile/integrations", Where: "Make an internal integration, then share the pages it should see with it."},
	{ID: "homeassistant", Name: "Home Assistant", Header: "Authorization", Prefix: "Bearer ", Test: "/api/", Local: true,
		About: "Its REST API: /api/states, /api/states/ENTITY_ID. To switch something, POST /api/services/DOMAIN/SERVICE with entity_id.",
		Where: "In Home Assistant open your profile, then Security, and make a long-lived access token."},
	// Mail, calendar and contacts. The servers named here are the
	// services' public ones; the sign-in name and app password are the
	// person's own, given on the form or the card, never in a chat.
	{ID: "gmail", Name: "Gmail", Speaks: SpeaksMail, Base: "imaps://imap.gmail.com:993", SendBase: "smtps://smtp.gmail.com:465",
		About: "Mail by IMAP and SMTP: email_search, email_read, and email_send after a yes.",
		Get:   "https://myaccount.google.com/apppasswords", Where: "Make an app password there (it needs 2-Step Verification on the account), then give your Gmail address and that password here. Your ordinary Google password will not work, and is not wanted."},
	{ID: "icloudmail", Name: "iCloud Mail", Speaks: SpeaksMail, Base: "imaps://imap.mail.me.com:993", SendBase: "smtp://smtp.mail.me.com:587",
		About: "Mail by IMAP and SMTP: email_search, email_read, and email_send after a yes.",
		Get:   "https://account.apple.com/account/manage", Where: "Under Sign-In and Security, make an app-specific password, then give your iCloud mail address and that password here."},
	{ID: "icloudcalendar", Name: "iCloud Calendar", Speaks: SpeaksCalDAV, Base: "https://caldav.icloud.com",
		About: "Calendar by CalDAV: calendar_list, and calendar_create after a yes.",
		Get:   "https://account.apple.com/account/manage", Where: "Under Sign-In and Security, make an app-specific password, then give your Apple ID mail address and that password here."},
	{ID: "icloudcontacts", Name: "iCloud Contacts", Speaks: SpeaksCardDAV, Base: "https://contacts.icloud.com",
		About: "Contacts by CardDAV: contacts_search.",
		Get:   "https://account.apple.com/account/manage", Where: "Under Sign-In and Security, make an app-specific password, then give your Apple ID mail address and that password here."},
	{ID: "fastmail", Name: "Fastmail", Speaks: SpeaksMail, Base: "imaps://imap.fastmail.com:993", SendBase: "smtps://smtp.fastmail.com:465",
		About: "Mail by IMAP and SMTP: email_search, email_read, and email_send after a yes.",
		Get:   "https://app.fastmail.com/settings/security/apps", Where: "Make an app password for Mail (IMAP/POP/SMTP), then give your Fastmail address and that password here."},
	{ID: "fastmailcalendar", Name: "Fastmail Calendar", Speaks: SpeaksCalDAV, Base: "https://caldav.fastmail.com/dav/calendars",
		About: "Calendar by CalDAV: calendar_list, and calendar_create after a yes.",
		Get:   "https://app.fastmail.com/settings/security/apps", Where: "Make an app password for Calendars (CalDAV), then give your Fastmail address and that password here."},
	{ID: "fastmailcontacts", Name: "Fastmail Contacts", Speaks: SpeaksCardDAV, Base: "https://carddav.fastmail.com/dav/addressbooks",
		About: "Contacts by CardDAV: contacts_search.",
		Get:   "https://app.fastmail.com/settings/security/apps", Where: "Make an app password for Contacts (CardDAV), then give your Fastmail address and that password here."},
	{ID: "mail", Name: "Mail (another server)", Speaks: SpeaksMail, Custom: true,
		About: "Mail by IMAP and SMTP: email_search, email_read, and email_send after a yes.",
		Where: "Give the IMAP server (such as imaps://mail.example.com:993), the sending server if it may send (smtps://mail.example.com:465, or smtp://…:587), your sign-in name and an app password if the service makes those. A server at home, such as on a NAS, is an owner's to allow below."},
	{ID: "calendar", Name: "Calendar (another server)", Speaks: SpeaksCalDAV, Custom: true,
		About: "Calendar by CalDAV: calendar_list, and calendar_create after a yes.",
		Where: "Give the CalDAV address (such as https://dav.example.com), your sign-in name and an app password if the service makes those. A server at home, such as on a NAS, is an owner's to allow below."},
	{ID: "contacts", Name: "Contacts (another server)", Speaks: SpeaksCardDAV, Custom: true,
		About: "Contacts by CardDAV: contacts_search.",
		Where: "Give the CardDAV address (such as https://dav.example.com), your sign-in name and an app password if the service makes those. A server at home, such as on a NAS, is an owner's to allow below."},
}

func ConnectKindOf(id string) (ConnectKind, bool) {
	i := slices.IndexFunc(ConnectKinds, func(k ConnectKind) bool { return k.ID == id })
	if i < 0 {
		return ConnectKind{}, false
	}
	return ConnectKinds[i], true
}

// Starter is one entry of the catalogue a fresh install can see before
// anything is connected: a public API that needs no key and only reads.
// Nothing here is connected by itself and nothing of any person's is in
// it; connecting one still proves, with an unauthenticated read of Test,
// that it answers with no key, and it can only ever read.
type Starter struct {
	ID, Name, Base, Test, About string
}

// Starters are generic public data, the kind of thing a task otherwise
// improvises a web page for. The paths in About are the useful reads.
var Starters = []Starter{
	{ID: "weather", Name: "Weather", Base: "https://api.open-meteo.com",
		Test:  "/v1/forecast?latitude=52.52&longitude=13.41&current=temperature_2m",
		About: "Open-Meteo forecasts by coordinates: GET /v1/forecast?latitude=LAT&longitude=LON&current=temperature_2m,weather_code,wind_speed_10m&hourly=temperature_2m,precipitation_probability&daily=temperature_2m_max,temperature_2m_min&timezone=auto. It takes coordinates, not town names."},
	{ID: "exchange", Name: "Exchange rates", Base: "https://api.frankfurter.app",
		Test:  "/latest?from=USD&to=EUR",
		About: "Frankfurter currency rates: GET /latest?from=USD&to=EUR,GBP and GET /2024-01-15?from=USD for a past day. Amounts: multiply the rate yourself."},
	{ID: "earthquakes", Name: "Earthquakes", Base: "https://earthquake.usgs.gov",
		Test:  "/fdsnws/event/1/query?format=geojson&limit=1",
		About: "USGS recent earthquakes: GET /fdsnws/event/1/query?format=geojson&starttime=YYYY-MM-DD&minmagnitude=4&limit=20, and &latitude=LAT&longitude=LON&maxradiuskm=500 near a place."},
	{ID: "holidays", Name: "Public holidays", Base: "https://date.nager.at",
		Test:  "/api/v3/PublicHolidays/2026/US",
		About: "Nager.Date public holidays by country: GET /api/v3/PublicHolidays/YEAR/CC (CC is a two-letter country code such as US, GB, DE) and GET /api/v3/NextPublicHolidays/CC."},
}

// PluginIdeas are tools an agent can build for itself with plugin_write
// when the same small job keeps coming back. They are ideas, not code:
// a fresh install ships with no plugins, and each one is still written,
// sandbox-tested and (where it reaches out) carded like any other.
var PluginIdeas = []string{
	"csv-summary: count rows, list columns and sum numeric columns of a CSV file (pure local compute)",
	"unit-convert: lengths, weights, temperatures and data sizes between units (pure local compute)",
	"text-stats: words, reading time and most-used words of a text file (pure local compute)",
	"json-pick: pull named fields out of a JSON file or answer (pure local compute)",
}

const (
	accountKey      = "account:" // and the person, and the account
	signInKey       = "signin:"  // likewise: what renews that key
	MostConnections = 20
)

var (
	connectionID = regexp.MustCompile(`^[a-z][a-z0-9]{0,23}$`)
	headerName   = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,63}$`)
	// Headers that say where a request goes or how it is read are not for keys.
	notForKeys = []string{"host", "content-length", "content-type", "transfer-encoding", "connection", "te", "trailer", "upgrade", "expect", "accept", "user-agent"}
)

// serverIs checks a mail/calendar/contacts server address: encrypted
// unless an owner said it is at home, no sign-in name or query in it.
func serverIs(s string, local bool, schemes ...string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return false
	}
	for _, scheme := range schemes {
		if u.Scheme == scheme {
			return true
		}
		if local && u.Scheme == strings.TrimSuffix(scheme, "s") && strings.HasSuffix(scheme, "s") {
			return true // imap, http or smtp at home, unencrypted
		}
	}
	return false
}

func (c Connection) check() error {
	switch {
	case !connectionID.MatchString(c.ID) || slices.ContainsFunc(core.AccountTools(c.ID, "x", "", "", true), func(t core.Tool) bool { return core.IsInside(t.Name) }):
		return fmt.Errorf("account %q: its short name is lower-case letters and digits, at most 24, starting with a letter, and not one Zmora uses itself", c.ID)
	case strings.TrimSpace(c.Name) == "" || len(c.Name) > 60 || strings.ContainsAny(c.Name, "\r\n"):
		return fmt.Errorf("account %s: a name of at most 60 characters is missing", c.ID)
	case c.PIM() && (strings.TrimSpace(c.User) == "" || len(c.User) > 254 || strings.ContainsAny(c.User, "\r\n")):
		return fmt.Errorf("account %s: the sign-in name is missing", c.ID)
	case c.Speaks == SpeaksMail && !serverIs(c.Base, c.Local, "imaps"):
		return fmt.Errorf("account %s: the mail server is an address such as imaps://imap.example.com:993%s", c.ID, map[bool]string{true: ", or imap:// at home", false: ""}[c.Local])
	case c.Speaks == SpeaksMail && c.SendBase != "" && !serverIs(c.SendBase, c.Local, "smtps", "smtp"):
		return fmt.Errorf("account %s: the sending server is an address such as smtps://smtp.example.com:465 or smtp://smtp.example.com:587", c.ID)
	case (c.Speaks == SpeaksCalDAV || c.Speaks == SpeaksCardDAV) && !serverIs(c.Base, c.Local, "https"):
		return fmt.Errorf("account %s: its address starts with https, so that nobody on the way can read the password%s", c.ID, map[bool]string{true: " (http at home will do)", false: ""}[c.Local])
	case c.PIM() && (c.Open || c.Signed || c.SendBase != "" && c.Speaks != SpeaksMail):
		return fmt.Errorf("account %s: not something Zmora can speak to", c.ID)
	case !c.PIM() && c.User != "":
		return fmt.Errorf("account %s: only mail, calendar and contacts have a sign-in name", c.ID)
	case !c.PIM() && (!headerName.MatchString(c.Header) || slices.Contains(notForKeys, strings.ToLower(c.Header))):
		return fmt.Errorf("account %s: %q is not a header a key can go in", c.ID, c.Header)
	case len(c.Prefix) > 20 || strings.ContainsFunc(c.Prefix, func(r rune) bool { return r < ' ' || r > '~' }):
		return fmt.Errorf("account %s: what comes before the key is too long, or has odd characters", c.ID)
	case len(c.About) > 600 || c.Base == "":
		return fmt.Errorf("account %s: its address is missing, or the notes about it are longer than 600 characters", c.ID)
	case c.Open && (c.Kind != "" || c.Speaks != "" || c.Send || c.Local || c.Signed || !strings.HasPrefix(c.Base, "https://")):
		return fmt.Errorf("account %s: one that needs no key is a public https API that only reads", c.ID)
	}
	return c.checkTools()
}

// connectionOf says whether a secret is the key of an account, and of whose.
func connectionOf(id string) (person, account string, ok bool) {
	rest, ok := strings.CutPrefix(id, accountKey)
	if !ok {
		if rest, ok = strings.CutPrefix(id, signInKey); !ok {
			return "", "", false
		}
	}
	person, account, _ = strings.Cut(rest, ":")
	return person, account, true
}

func connectionKeeps(c Config, id string) (keep, is bool) {
	who, account, is := connectionOf(id)
	if !is {
		return false, false
	}
	p, _ := c.Person(who)
	return slices.ContainsFunc(p.Accounts, func(x Connection) bool { return x.ID == account }), true
}

// CheckKey says what is wrong with a key as it was pasted.
func CheckKey(key string) error {
	if len(key) < 8 || len(key) > 4096 || strings.ContainsFunc(key, func(r rune) bool { return r <= ' ' || r > '~' }) {
		return errors.New("that does not look like a whole key: it has 8 characters or more, and no spaces or line breaks")
	}
	return nil
}

// AppPassword is a mail/calendar/contacts password as it will be used:
// services show app passwords in groups with spaces (Gmail) or dashes
// (iCloud), and take them either way, so the spaces go. What is left
// has to be there and fit on one line; its strength is the service's
// business, and the probe at connect time is what proves it.
func AppPassword(p string) (string, error) {
	p = strings.ReplaceAll(strings.TrimSpace(p), " ", "")
	if p == "" || len(p) > 4096 || strings.ContainsAny(p, "\r\n\x00") {
		return "", errors.New("the app password is missing")
	}
	return p, nil
}

// Connections are a person's accounts.
func (r *Router) Connections(person string) []Connection {
	p, _ := r.Config().Person(person)
	return p.Accounts
}

// ConnectionKey is one account with its key, and what else its service wants to be sent.
func (r *Router) ConnectionKey(person, id string) (c Connection, key string, extra map[string]string, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, _ := r.cfg.Person(person)
	i := slices.IndexFunc(p.Accounts, func(x Connection) bool { return x.ID == id })
	if i < 0 {
		return c, "", nil, false
	}
	c = p.Accounts[i]
	k, _ := ConnectKindOf(c.Kind)
	key = r.secrets[accountKey+person+":"+id]
	if c.Open {
		key = "" // none is kept, and none is sent, whatever is left over
	}
	return c, key, maps.Clone(k.Extra), key != "" || c.Speaks == SpeaksMCP || c.Open // which may want none
}

// Connect adds an account or, with the same ID, replaces it. An empty key keeps the
// one it has, but only for the address it was given for.
func (r *Router) Connect(person string, c Connection, key string) (err error) {
	keys := map[string]string{}
	if key != "" {
		if c.Open {
			return errors.New("one that needs no key is not given one")
		}
		if c.PIM() {
			if key, err = AppPassword(key); err != nil {
				return err
			}
		} else if err := CheckKey(key); err != nil {
			return err
		}
		keys[accountKey+person+":"+c.ID] = key
	} else if c.Open {
		keys[accountKey+person+":"+c.ID] = "" // a key it had is deleted, not kept
	}
	return r.Update(func(cfg *Config) error {
		i := slices.IndexFunc(cfg.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		all := slices.Clone(cfg.People[i].Accounts)
		if at := slices.IndexFunc(all, func(x Connection) bool { return x.ID == c.ID }); at >= 0 {
			if was := all[at]; key == "" && !c.Open && (was.Base != c.Base || was.Header != c.Header || was.User != c.User || was.SendBase != c.SendBase || was.Speaks != c.Speaks) {
				return errors.New("another address needs the key again")
			}
			all[at] = c
		} else if key == "" && c.Speaks != SpeaksMCP && !c.Open {
			return errors.New("the key is missing")
		} else if all = append(all, c); len(all) > MostConnections {
			return fmt.Errorf("%d accounts are the most one person can connect", MostConnections)
		}
		cfg.People = slices.Clone(cfg.People)
		cfg.People[i].Accounts = all
		return nil
	}, keys)
}

// SignIn is what renews the key of an account its person signed in to.
func (r *Router) SignIn(person, id string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secrets[signInKey+person+":"+id]
}

// ConnectSigned adds a connector its person signed in to.
func (r *Router) ConnectSigned(person string, c Connection, token, signIn string) error {
	if err := r.Connect(person, c, ""); err != nil { // such a token can be longer than any key
		return err
	}
	return r.Renew(person, c.ID, c.Base, "", token, signIn)
}

var errOtherSignIn = errors.New("it was signed in to again meanwhile")

// Renew puts a new key and what renews it in the place of the old ones. With no key the
// sign-in has ended. was is what it was renewed from: if that is not there any more,
// nothing changes.
func (r *Router) Renew(person, id, base, was, token, signIn string) error {
	at := person + ":" + id
	return r.Update(func(cfg *Config) error {
		if was != "" && r.secrets[signInKey+at] != was {
			return errOtherSignIn
		}
		return cfg.connector(person, id, func(c *Connection) error {
			if c.Base != base {
				return errOtherSignIn
			}
			c.Signed, c.Ended, c.Header, c.Prefix = true, token == "", "Authorization", "Bearer "
			return nil
		})
	}, map[string]string{accountKey + at: token, signInKey + at: signIn})
}

func (cfg *Config) connector(person, id string, do func(*Connection) error) error {
	i := slices.IndexFunc(cfg.People, func(p Person) bool { return p.Name == person })
	if i < 0 {
		return errors.New("there is nobody by that name")
	}
	all := slices.Clone(cfg.People[i].Accounts)
	at := slices.IndexFunc(all, func(x Connection) bool { return x.ID == id && x.Speaks == SpeaksMCP })
	if at < 0 {
		return errors.New("there is no such connector")
	}
	all[at].Tools = slices.Clone(all[at].Tools)
	if err := do(&all[at]); err != nil {
		return err
	}
	cfg.People = slices.Clone(cfg.People)
	cfg.People[i].Accounts = all
	return nil
}

// ChooseTools changes what a connector offers and what of it may be used.
func (r *Router) ChooseTools(person, id string, do func(*Connection) error) error {
	return r.Update(func(cfg *Config) error { return cfg.connector(person, id, do) }, nil)
}

// Disconnect takes an account and its key away.
func (r *Router) Disconnect(person, id string) error {
	return r.Update(func(cfg *Config) error {
		i := slices.IndexFunc(cfg.People, func(p Person) bool { return p.Name == person })
		if i < 0 || !slices.ContainsFunc(cfg.People[i].Accounts, func(x Connection) bool { return x.ID == id }) {
			return errors.New("there is no such account")
		}
		cfg.People = slices.Clone(cfg.People)
		cfg.People[i].Accounts = slices.DeleteFunc(slices.Clone(cfg.People[i].Accounts), func(x Connection) bool { return x.ID == id })
		return nil
	}, nil)
}
