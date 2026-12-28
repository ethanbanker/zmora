package daemon

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"zmora/internal/model"
)

// Sessions, the names the page answers to, and wrong tokens.

// SessionKeyFile signs the cookies. It is never in a backup, and a restore
// makes a new one, so that a backup cannot be turned into a session.
const SessionKeyFile = "session-key"

const sessionDays = 30

// SessionKey reads the key, making one the first time.
func SessionKey(data string) (string, error) {
	file := filepath.Join(data, SessionKeyFile)
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return newSessionKey(data)
	}
	if err == nil && len(strings.TrimSpace(string(b))) < 32 {
		err = fmt.Errorf("%s: too short for a key", file)
	}
	return strings.TrimSpace(string(b)), err
}

// newSessionKey replaces the key, which ends every session.
func newSessionKey(data string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	key := hex.EncodeToString(raw)
	return key, atomicWrite(filepath.Join(data, SessionKeyFile), []byte(key))
}

func atomicWrite(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// ticket is what a cookie says: who, which session, and since when.
type ticket struct {
	name, id string
	issued   int64 // unix nanoseconds
}

func (s *web) mac(t ticket, p model.Person) string {
	m := hmac.New(sha256.New, []byte(s.key))
	fmt.Fprintf(m, "web session\n%s\n%s\n%s\n%d", t.name, p.TokenHash, t.id, t.issued)
	return hex.EncodeToString(m.Sum(nil))
}

func (s *web) cookieOf(t ticket, p model.Person) string {
	return t.name + "." + t.id + "." + strconv.FormatInt(t.issued, 10) + "." + s.mac(t, p)
}

// read checks a cookie: it is ours, of somebody who exists with this token,
// not older than sessionDays, and not ended.
func (s *web) read(value string, cfg model.Config) (model.Person, ticket, bool) {
	parts := strings.Split(value, ".")
	if len(parts) != 4 {
		return model.Person{}, ticket{}, false
	}
	t := ticket{name: parts[0], id: parts[1]}
	var err error
	if t.issued, err = strconv.ParseInt(parts[2], 10, 64); err != nil {
		return model.Person{}, t, false
	}
	p, ok := cfg.Person(t.name)
	if !ok && (t.name != "" || len(cfg.People) > 0) {
		return model.Person{}, t, false
	}
	age := time.Since(time.Unix(0, t.issued))
	if !same(parts[3], s.mac(t, p)) || age > sessionDays*24*time.Hour || age < -time.Minute || s.ended.has(t) {
		return model.Person{}, t, false
	}
	return p, t, true
}

// ended is what is needed to refuse a session that was signed out: per person,
// when they last signed out everywhere, and the single sessions ended since.
type ended struct {
	mu   sync.Mutex
	file string
	by   map[string]*endedOf
}

type endedOf struct {
	Before int64            `json:"before,omitempty"` // sessions issued before this
	IDs    map[string]int64 `json:"ids,omitempty"`    // and when each would have ended anyway
}

func loadEnded(file string) (*ended, error) {
	x := &ended{file: file, by: map[string]*endedOf{}}
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return x, nil
	} else if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &x.by); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return x, nil
}

func (x *ended) has(t ticket) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	o := x.by[t.name]
	if o == nil {
		return false
	}
	_, gone := o.IDs[t.id]
	return gone || t.issued <= o.Before
}

// end ends one session, or with everywhere all of that person's.
func (x *ended) end(t ticket, everywhere bool) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	o := x.by[t.name]
	if o == nil {
		o = &endedOf{}
		x.by[t.name] = o
	}
	if everywhere {
		o.Before, o.IDs = time.Now().UnixNano(), nil
	} else {
		if o.IDs == nil {
			o.IDs = map[string]int64{}
		}
		o.IDs[t.id] = time.Unix(0, t.issued).Add(sessionDays * 24 * time.Hour).UnixNano()
	}
	// What has run out by itself need not be kept.
	now := time.Now()
	for name, o := range x.by {
		for id, until := range o.IDs {
			if now.UnixNano() > until {
				delete(o.IDs, id)
			}
		}
		if now.Sub(time.Unix(0, o.Before)) > sessionDays*24*time.Hour {
			o.Before = 0
		}
		if o.Before == 0 && len(o.IDs) == 0 {
			delete(x.by, name)
		}
	}
	b, err := json.Marshal(x.by)
	if err != nil {
		return err
	}
	return atomicWrite(x.file, b)
}

func sessionID() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// hostname is the name in a Host header, without port, brackets or final dot.
func hostname(hostport string) string {
	h, _, err := net.SplitHostPort(hostport)
	if err != nil {
		h = hostport
	}
	return strings.TrimSuffix(strings.ToLower(strings.Trim(h, "[]")), ".")
}

// knownHost: the page answers only to names it was told, so that a web site
// cannot reach it by pointing its own name at this machine. This machine
// itself and the listen address always work, so nobody can lock themselves out.
func (s *web) knownHost(host string) bool {
	h := hostname(host)
	if h == "localhost" || h == hostname(s.listen) || h == s.site().Host() {
		return true
	}
	if a, err := netip.ParseAddr(h); err == nil {
		// A web site's page has its own name, never an address.
		l, err := netip.ParseAddr(hostname(s.listen))
		return a.IsLoopback() || err == nil && l.IsUnspecified()
	}
	for _, n := range s.e.cfg.Settings.Config().WebNames {
		if n == h {
			return true
		}
	}
	return false
}

// encrypted says if nobody on the way can read the page.
func (s *web) encrypted() bool {
	if s.tls {
		return true
	}
	h := hostname(s.listen)
	a, err := netip.ParseAddr(h)
	return h == "localhost" || err == nil && a.IsLoopback()
}

// tries counts wrong tokens per address, in memory. After triesPerMinute in a
// minute that address waits; others do not.
type tries struct {
	mu sync.Mutex
	by map[string]*triesOf
}

const (
	triesPerMinute = 10
	triesKept      = 1000 // addresses
)

type triesOf struct {
	recent []time.Time // the last triesPerMinute
	hours  [24]struct {
		hour int64
		n    int
	}
	last time.Time
}

func (x *tries) limited(addr string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	o := x.by[addr]
	return o != nil && len(o.recent) == triesPerMinute && time.Since(o.recent[0]) < time.Minute
}

func (x *tries) failed(addr string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.by == nil {
		x.by = map[string]*triesOf{}
	}
	o := x.by[addr]
	if o == nil {
		if len(x.by) >= triesKept {
			x.forgetOldest()
		}
		o = &triesOf{}
		x.by[addr] = o
	}
	now := time.Now()
	o.last = now
	if o.recent = append(o.recent, now); len(o.recent) > triesPerMinute {
		o.recent = o.recent[1:]
	}
	h := now.Unix() / 3600
	b := &o.hours[h%24]
	if b.hour != h {
		b.hour, b.n = h, 0
	}
	b.n++
}

func (x *tries) forgetOldest() {
	oldest := ""
	for a, o := range x.by {
		if oldest == "" || o.last.Before(x.by[oldest].last) {
			oldest = a
		}
	}
	delete(x.by, oldest)
}

// day is how many failed from each address in about the last day, most first.
func (x *tries) day() (out []FailedSignIns) {
	x.mu.Lock()
	defer x.mu.Unlock()
	now := time.Now().Unix() / 3600
	for a, o := range x.by {
		n := 0
		for _, b := range o.hours {
			if b.hour > now-24 {
				n += b.n
			}
		}
		if n > 0 {
			out = append(out, FailedSignIns{Address: a, Count: n})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Count > out[j].Count || out[i].Count == out[j].Count && out[i].Address < out[j].Address
	})
	return out
}

// remote is who sent a request, for the log and for counting.
func remote(r *http.Request) string {
	if a, err := visitor(r); err == nil {
		return a.String()
	}
	return r.RemoteAddr
}
