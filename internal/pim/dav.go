package pim

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// DAV is one calendar (CalDAV) or contacts (CardDAV) account. Base is
// the address its person gave: a service root such as
// https://caldav.icloud.com, a home set, or one collection. Discovery
// walks from there to the collections, as the protocols intend, so
// the same code serves iCloud, Fastmail, Nextcloud and a NAS.
type DAV struct {
	Base, User, Pass string
	Calendar         bool // CalDAV; otherwise CardDAV
	Plain            bool // http at home, an owner allowed it
	Dialer           *net.Dialer
	Zone             *time.Location // the person's clock, for floating times
}

func (d DAV) zone() *time.Location {
	if d.Zone != nil {
		return d.Zone
	}
	return time.Local
}

func (d DAV) client() *http.Client {
	dialer := d.Dialer
	if dialer == nil {
		dialer = &net.Dialer{Timeout: 10 * time.Second}
	}
	return &http.Client{
		Transport: &http.Transport{DialContext: dialer.DialContext, DisableKeepAlives: true},
		// iCloud sends caldav.icloud.com to a numbered host of its own.
		// Follow only https (or http at home), and the password goes
		// along only within the same service: same host, or hosts
		// sharing their last two name parts (caldav.icloud.com to
		// p12-caldav.icloud.com). Anywhere else the answer is taken
		// as it stands and the call fails, rather than the password
		// travelling.
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > 5 {
				return http.ErrUseLastResponse
			}
			if next.URL.Scheme != "https" && !(d.Plain && next.URL.Scheme == "http") {
				return http.ErrUseLastResponse
			}
			if !sameService(via[0].URL.Hostname(), next.URL.Hostname()) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
}

func sameService(a, b string) bool {
	if a == b {
		return true
	}
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	return len(pa) >= 2 && len(pb) >= 2 && pa[len(pa)-1] == pb[len(pb)-1] && pa[len(pa)-2] == pb[len(pb)-2]
}

func (d DAV) do(ctx context.Context, method, to, depth, body string) (int, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, to, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.SetBasicAuth(d.User, d.Pass)
	req.Header.Set("User-Agent", "zmora/2")
	if depth != "" {
		req.Header.Set("Depth", depth)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/xml; charset=utf-8")
	}
	resp, err := d.client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return resp.StatusCode, b, err
}

type davResponse struct {
	Href string `xml:"href"`
	Prop []struct {
		DisplayName string `xml:"displayname"`
		Principal   struct {
			Href string `xml:"href"`
		} `xml:"current-user-principal"`
		CalendarHome struct {
			Href string `xml:"href"`
		} `xml:"calendar-home-set"`
		AddressHome struct {
			Href string `xml:"href"`
		} `xml:"addressbook-home-set"`
		ResourceType struct {
			Inner string `xml:",innerxml"`
		} `xml:"resourcetype"`
		CalendarData string `xml:"calendar-data"`
		AddressData  string `xml:"address-data"`
	} `xml:"propstat>prop"`
}

type davMultistatus struct {
	Responses []davResponse `xml:"response"`
}

func (r davResponse) prop() (p struct {
	DisplayName string
	Principal   string
	CalHome     string
	BookHome    string
	Kinds       string
	Data        string
}) {
	for _, x := range r.Prop {
		if x.DisplayName != "" {
			p.DisplayName = x.DisplayName
		}
		if x.Principal.Href != "" {
			p.Principal = x.Principal.Href
		}
		if x.CalendarHome.Href != "" {
			p.CalHome = x.CalendarHome.Href
		}
		if x.AddressHome.Href != "" {
			p.BookHome = x.AddressHome.Href
		}
		p.Kinds += x.ResourceType.Inner
		if x.CalendarData != "" {
			p.Data = x.CalendarData
		}
		if x.AddressData != "" {
			p.Data = x.AddressData
		}
	}
	return p
}

func resolve(base, href string) string {
	b, err := url.Parse(base)
	if err != nil {
		return href
	}
	h, err := url.Parse(href)
	if err != nil {
		return href
	}
	return b.ResolveReference(h).String()
}

func (d DAV) propfind(ctx context.Context, to, depth, props string) ([]davResponse, error) {
	body := `<?xml version="1.0" encoding="utf-8"?><propfind xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:A="urn:ietf:params:xml:ns:carddav"><prop>` + props + `</prop></propfind>`
	status, b, err := d.do(ctx, "PROPFIND", to, depth, body)
	if err != nil {
		return nil, fmt.Errorf("%s could not be reached: %w", hostOf(to), err)
	}
	if status == 401 || status == 403 {
		return nil, fmt.Errorf("%s does not take that sign-in name and app password. Check both, and that the password is an app password made for %s", hostOf(to), map[bool]string{true: "calendars", false: "contacts"}[d.Calendar])
	}
	if status != 207 {
		return nil, fmt.Errorf("%s answered %d to being asked what is there; that address may not be a %s server", hostOf(to), status, map[bool]string{true: "calendar", false: "contacts"}[d.Calendar])
	}
	var ms davMultistatus
	if err := xml.Unmarshal(b, &ms); err != nil {
		return nil, fmt.Errorf("%s answered, but not as a %s server", hostOf(to), map[bool]string{true: "calendar", false: "contacts"}[d.Calendar])
	}
	return ms.Responses, nil
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	return u.Host
}

// Collection is one calendar or address book.
type Collection struct {
	Name string
	Href string
}

// Collections discovers the calendars or address books of the account.
func (d DAV) Collections(ctx context.Context) ([]Collection, error) {
	kind := "addressbook"
	homeProp := "<A:addressbook-home-set/>"
	if d.Calendar {
		kind = "calendar"
		homeProp = "<C:calendar-home-set/>"
	}
	base := strings.TrimSuffix(d.Base, "/") + "/"
	resps, err := d.propfind(ctx, base, "0", "<displayname/><resourcetype/><current-user-principal/>"+homeProp)
	if err != nil {
		return nil, err
	}
	home := ""
	for _, r := range resps {
		p := r.prop()
		if strings.Contains(p.Kinds, kind) {
			return []Collection{{Name: orName(p.DisplayName, kind), Href: resolve(base, r.Href)}}, nil
		}
		if h := d.homeOf(p); h != "" {
			home = resolve(base, h)
		}
		if p.Principal != "" && home == "" {
			principal := resolve(base, p.Principal)
			if presps, err := d.propfind(ctx, principal, "0", homeProp); err == nil {
				for _, pr := range presps {
					if h := d.homeOf(pr.prop()); h != "" {
						home = resolve(principal, h)
					}
				}
			}
		}
	}
	if home == "" {
		home = base // the address given may be the home set itself
	}
	resps, err = d.propfind(ctx, home, "1", "<displayname/><resourcetype/>")
	if err != nil {
		return nil, err
	}
	var out []Collection
	for _, r := range resps {
		p := r.prop()
		if strings.Contains(p.Kinds, kind) {
			out = append(out, Collection{Name: orName(p.DisplayName, kind), Href: resolve(home, r.Href)})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no %s was found at %s for that sign-in name", kind, hostOf(d.Base))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// homeOf is the home set for this kind of account; a principal often
// names both, and the other one is not this account's.
func (d DAV) homeOf(p struct {
	DisplayName string
	Principal   string
	CalHome     string
	BookHome    string
	Kinds       string
	Data        string
}) string {
	if d.Calendar {
		return p.CalHome
	}
	return p.BookHome
}

func orName(name, kind string) string {
	if strings.TrimSpace(name) == "" {
		return kind
	}
	return name
}

// Probe discovers the collections, and nothing more. It is what
// connecting runs before anything is saved.
func (d DAV) Probe(ctx context.Context) error {
	_, err := d.Collections(ctx)
	return err
}

// ---- calendar ---------------------------------------------------------------

// Event is one calendar event.
type Event struct {
	Title, Where, Notes, Calendar string
	Start, End                    time.Time
	AllDay, Repeats               bool
}

// Events lists events starting in [from, to), across every calendar
// of the account, soonest first. A repeating event is listed at the
// time it was made with Repeats set; its later times are not worked
// out here.
func (d DAV) Events(ctx context.Context, from, to time.Time) ([]Event, error) {
	collections, err := d.Collections(ctx)
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, col := range collections {
		body := `<?xml version="1.0" encoding="utf-8"?><C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav"><D:prop><D:getetag/><C:calendar-data/></D:prop><C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VEVENT"><C:time-range start="` +
			from.UTC().Format("20060102T150405Z") + `" end="` + to.UTC().Format("20060102T150405Z") + `"/></C:comp-filter></C:comp-filter></C:filter></C:calendar-query>`
		status, b, err := d.do(ctx, "REPORT", col.Href, "1", body)
		if err != nil {
			return nil, fmt.Errorf("%s could not be reached: %w", hostOf(col.Href), err)
		}
		if status != 207 {
			continue // one calendar refusing does not hide the others
		}
		var ms davMultistatus
		if xml.Unmarshal(b, &ms) != nil {
			continue
		}
		for _, r := range ms.Responses {
			for _, ev := range parseEvents(r.prop().Data, d.zone()) {
				ev.Calendar = col.Name
				if !ev.Start.Before(from) && ev.Start.Before(to) || ev.Repeats && ev.Start.Before(to) && (ev.End.IsZero() || !ev.End.Before(from)) {
					out = append(out, ev)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.Before(out[j].Start) })
	return out, nil
}

// CreateEvent adds one event to the first calendar (by name) of the
// account. The caller has already had the person's yes on a card.
func (d DAV) CreateEvent(ctx context.Context, ev Event) (string, error) {
	collections, err := d.Collections(ctx)
	if err != nil {
		return "", err
	}
	col := collections[0]
	id := make([]byte, 8)
	rand.Read(id)
	uid := hex.EncodeToString(id) + "@zmora"
	var b strings.Builder
	b.WriteString("BEGIN:VCALENDAR\r\nVERSION:2.0\r\nPRODID:-//Zmora//EN\r\nBEGIN:VEVENT\r\n")
	fmt.Fprintf(&b, "UID:%s\r\nDTSTAMP:%s\r\n", uid, time.Now().UTC().Format("20060102T150405Z"))
	if ev.AllDay {
		fmt.Fprintf(&b, "DTSTART;VALUE=DATE:%s\r\nDTEND;VALUE=DATE:%s\r\n", ev.Start.Format("20060102"), ev.End.Format("20060102"))
	} else {
		fmt.Fprintf(&b, "DTSTART:%s\r\nDTEND:%s\r\n", ev.Start.UTC().Format("20060102T150405Z"), ev.End.UTC().Format("20060102T150405Z"))
	}
	fmt.Fprintf(&b, "SUMMARY:%s\r\n", escapeText(ev.Title))
	if ev.Where != "" {
		fmt.Fprintf(&b, "LOCATION:%s\r\n", escapeText(ev.Where))
	}
	if ev.Notes != "" {
		fmt.Fprintf(&b, "DESCRIPTION:%s\r\n", escapeText(ev.Notes))
	}
	b.WriteString("END:VEVENT\r\nEND:VCALENDAR\r\n")
	to := strings.TrimSuffix(col.Href, "/") + "/" + uid + ".ics"
	req, err := http.NewRequestWithContext(ctx, "PUT", to, strings.NewReader(b.String()))
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(d.User, d.Pass)
	req.Header.Set("Content-Type", "text/calendar; charset=utf-8")
	req.Header.Set("If-None-Match", "*")
	resp, err := d.client().Do(req)
	if err != nil {
		return "", fmt.Errorf("%s could not be reached: %w", hostOf(to), err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != 201 && resp.StatusCode != 204 {
		return "", fmt.Errorf("%s would not add the event (%d)", hostOf(to), resp.StatusCode)
	}
	return col.Name, nil
}

func escapeText(s string) string {
	return strings.NewReplacer(`\`, `\\`, ";", `\;`, ",", `\,`, "\r\n", `\n`, "\n", `\n`).Replace(s)
}

func unescapeText(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\N`, "\n", `\,`, ",", `\;`, ";", `\\`, `\`).Replace(s)
}

// unfold joins the folded lines of iCalendar and vCard text.
func unfold(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && len(out) > 0 {
			out[len(out)-1] += line[1:]
		} else if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

// propOf splits NAME;PARAM=value:value.
func propOf(line string) (name string, params map[string]string, value string) {
	left, value, _ := strings.Cut(line, ":")
	parts := strings.Split(left, ";")
	name = strings.ToUpper(parts[0])
	params = map[string]string{}
	for _, p := range parts[1:] {
		k, v, _ := strings.Cut(p, "=")
		params[strings.ToUpper(k)] = v
	}
	return name, params, value
}

func parseWhen(value string, params map[string]string, zone *time.Location) (time.Time, bool) {
	if t, err := time.ParseInLocation("20060102", value, zone); err == nil {
		return t, true
	}
	if t, err := time.Parse("20060102T150405Z", value); err == nil {
		return t.In(zone), false
	}
	loc := zone
	if tz := params["TZID"]; tz != "" {
		if l, err := time.LoadLocation(strings.Trim(tz, `"`)); err == nil {
			loc = l
		}
	}
	if t, err := time.ParseInLocation("20060102T150405", value, loc); err == nil {
		return t.In(zone), false
	}
	return time.Time{}, false
}

func parseEvents(data string, zone *time.Location) []Event {
	var out []Event
	var ev *Event
	for _, line := range unfold(data) {
		name, params, value := propOf(line)
		switch {
		case name == "BEGIN" && value == "VEVENT":
			ev = &Event{}
		case name == "END" && value == "VEVENT" && ev != nil:
			if ev.End.IsZero() {
				ev.End = ev.Start
			}
			out = append(out, *ev)
			ev = nil
		case ev == nil:
		case name == "SUMMARY":
			ev.Title = unescapeText(value)
		case name == "LOCATION":
			ev.Where = unescapeText(value)
		case name == "DESCRIPTION":
			ev.Notes = unescapeText(value)
		case name == "DTSTART":
			ev.Start, ev.AllDay = parseWhen(value, params, zone)
		case name == "DTEND":
			ev.End, _ = parseWhen(value, params, zone)
		case name == "RRULE":
			ev.Repeats = true
		}
	}
	return out
}

// ---- contacts ---------------------------------------------------------------

// Contact is one person in an address book.
type Contact struct {
	Name, Org string
	Emails    []string
	Phones    []string
}

// SearchContacts finds contacts whose name, address, number or
// organisation contains query, across every address book.
func (d DAV) SearchContacts(ctx context.Context, query string) ([]Contact, error) {
	collections, err := d.Collections(ctx)
	if err != nil {
		return nil, err
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []Contact
	for _, col := range collections {
		body := `<?xml version="1.0" encoding="utf-8"?><A:addressbook-query xmlns:D="DAV:" xmlns:A="urn:ietf:params:xml:ns:carddav"><D:prop><D:getetag/><A:address-data/></D:prop></A:addressbook-query>`
		status, b, err := d.do(ctx, "REPORT", col.Href, "1", body)
		if err != nil {
			return nil, fmt.Errorf("%s could not be reached: %w", hostOf(col.Href), err)
		}
		if status != 207 {
			continue
		}
		var ms davMultistatus
		if xml.Unmarshal(b, &ms) != nil {
			continue
		}
		for _, r := range ms.Responses {
			for _, c := range parseContacts(r.prop().Data) {
				hay := strings.ToLower(c.Name + " " + c.Org + " " + strings.Join(c.Emails, " ") + " " + strings.Join(c.Phones, " "))
				if q == "" || strings.Contains(hay, q) {
					out = append(out, c)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) > 50 {
		out = out[:50]
	}
	return out, nil
}

func parseContacts(data string) []Contact {
	var out []Contact
	var c *Contact
	for _, line := range unfold(data) {
		name, _, value := propOf(line)
		// Grouped properties (item1.EMAIL) keep their plain name.
		if _, rest, ok := strings.Cut(name, "."); ok {
			name = rest
		}
		switch {
		case name == "BEGIN" && value == "VCARD":
			c = &Contact{}
		case name == "END" && value == "VCARD" && c != nil:
			if c.Name == "" && len(c.Emails) > 0 {
				c.Name = c.Emails[0]
			}
			out = append(out, *c)
			c = nil
		case c == nil:
		case name == "FN":
			c.Name = unescapeText(value)
		case name == "ORG":
			c.Org = unescapeText(strings.Split(value, ";")[0])
		case name == "EMAIL":
			c.Emails = append(c.Emails, strings.TrimSpace(value))
		case name == "TEL":
			c.Phones = append(c.Phones, strings.TrimSpace(value))
		}
	}
	return out
}
