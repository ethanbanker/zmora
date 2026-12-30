package daemon

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
)

// The API for programs and agents, on the web port. A key acts as its person and
// can do less than they can: start tasks, read them and stop them. Whatever needs
// a person, such as a yes, an answer or a change of settings, has no route here.

const (
	wrongKeys  = 10 // from one address within keyWindow; then it waits
	keyWindow  = 10 * time.Minute
	startsMost = 60 // tasks one key may start in a minute
	pageMost   = 200

	limiterMost = 10000 // addresses one limiter remembers
	eventsMost  = 1000
)

// limiter counts what happened lately, by address or by key.
type limiter struct {
	mu   sync.Mutex
	seen map[string][]time.Time
}

// count forgets what is older than d and says how much is left. Needs mu.
func (l *limiter) count(k string, d time.Duration) int {
	if l.seen == nil {
		l.seen = map[string][]time.Time{}
	}
	since := time.Now().Add(-d)
	l.seen[k] = slices.DeleteFunc(l.seen[k], func(t time.Time) bool { return t.Before(since) })
	if len(l.seen[k]) == 0 {
		delete(l.seen, k)
	}
	return len(l.seen[k])
}

// full reports whether there were n in the last d.
func (l *limiter) full(k string, n int, d time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.count(k, d) >= n
}

// take counts one more, unless there were n in the last d already.
func (l *limiter) take(k string, n int, d time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.count(k, d) >= n {
		return false
	}
	if _, there := l.seen[k]; !there && len(l.seen) >= limiterMost {
		l.sweep(time.Now().Add(-d))
	}
	l.seen[k] = append(l.seen[k], time.Now())
	return true
}

// sweep makes room, so that visitors from ever new addresses do not fill the memory.
// If all are recent, any one of them goes.
func (l *limiter) sweep(since time.Time) {
	for k, ts := range l.seen {
		if ts[len(ts)-1].Before(since) {
			delete(l.seen, k)
		}
	}
	for k := range l.seen {
		if len(l.seen) < limiterMost {
			break
		}
		delete(l.seen, k)
	}
}

type keyKey struct{}

func usedKey(r *http.Request) APIKey {
	k, _ := r.Context().Value(keyKey{}).(APIKey)
	return k
}

// bearer is the key in "Authorization: Bearer KEY", and nothing else.
func bearer(r *http.Request) (string, bool) {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	key = strings.TrimSpace(key)
	return key, ok && strings.EqualFold(scheme, "Bearer") && key != ""
}

// public answers /healthz, /metrics and /api. It never looks at the cookie.
func (s *web) public(w http.ResponseWriter, r *http.Request, from netip.Addr) {
	w.Header().Set("Cache-Control", "no-store")
	if o := r.Header.Get("Origin"); o != "" {
		if u, err := url.Parse(o); err != nil || u.Host != r.Host {
			refuse(w, 403, "request from another site")
			return
		}
	}
	if r.URL.Path == "/healthz" {
		s.healthz(w, r)
		return
	}
	addr := group(from.String())
	if s.wrong.full(addr, wrongKeys, keyWindow) {
		w.Header().Set("Retry-After", strconv.Itoa(int(keyWindow.Seconds())))
		refuse(w, 429, "too many wrong keys from this address; try again in a few minutes")
		return
	}
	if r.URL.Path == cardPath {
		s.card(w, r)
		return
	}
	if code, ok := strings.CutPrefix(r.URL.Path, linkPath); ok {
		s.connect(w, r, addr, code)
		return
	}
	if isOAuth(r.URL.Path) {
		s.oauthPublic(w, r, addr)
		return
	}
	key, ok := bearer(r)
	if !ok {
		s.challenge(w, r, false)
		refuse(w, 401, "send a key in the header Authorization: Bearer KEY")
		return
	}
	if s.keys.err != nil {
		refuse(w, 503, "keys cannot be used just now; an owner can see why on the People page")
		return
	}
	x, found := s.keys.find(key)
	p, known := s.e.cfg.Settings.Config().Person(x.Person)
	if !found || !known || x.Person == "" {
		// A token that ran out is nobody guessing: the app asks for a new one.
		h := keyHash(key)
		if !slices.ContainsFunc(s.keys.list(func(k APIKey) bool { return len(k.SignIns) > 0 }), func(k APIKey) bool { _, old := k.opens(h, time.Now()); return old }) {
			s.wrong.take(addr, wrongKeys, keyWindow)
		}
		s.challenge(w, r, true)
		refuse(w, 401, "that key does not work here")
		return
	}
	if x.token && r.URL.Path != mcpPath {
		refuse(w, 403, "this sign-in is for "+mcpPath+" only")
		return
	}
	ctx := context.WithValue(context.WithValue(r.Context(), viewerKey{}, p), keyKey{}, x)
	s.api.ServeHTTP(w, r.WithContext(ctx))
}

func (s *web) healthz(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		refuse(w, 405, "use GET")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if _, err := s.e.hand.Hello(ctx); err != nil {
		reply(w, 503, map[string]string{"status": "unavailable"})
		return
	}
	reply(w, 200, map[string]string{"status": "ok"})
}

// APITask is a task as a program sees it.
type APITask struct {
	ID       string  `json:"id"`
	Goal     string  `json:"goal"`
	State    string  `json:"state"`
	Reason   string  `json:"reason,omitempty"`
	Detail   string  `json:"detail,omitempty"`
	Tier     string  `json:"tier"`
	Profile  string  `json:"profile"`
	ParentID string  `json:"parent_id,omitempty"`
	ByKey    string  `json:"started_by_key,omitempty"`
	Steps    int     `json:"steps"`
	CostUSD  float64 `json:"cost_usd"`
	// UsageEstimated: some of the usage behind CostUSD was estimated,
	// not measured, so the cost is not exact.
	UsageEstimated bool `json:"usage_estimated,omitempty"`
	// Status is State in words that need no knowledge of the inside: queued, working,
	// needs_answer, needs_person, done, failed or stopped. Note says why.
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
	// BlockedOn names the card this task is waiting on, when it is.
	BlockedOn string          `json:"blocked_on,omitempty"`
	Choices   core.Choices    `json:"choices,omitempty"` // ready answers to its question
	CreatedAt string          `json:"created_at"`
	UpdatedAt string          `json:"updated_at"`
	Result    *core.Completed `json:"result,omitempty"`
}

func apiTask(t core.Task) APITask {
	status, note := outside(t)
	return APITask{ID: t.ID, Goal: t.Spec.Goal, State: t.State, Reason: t.Reason, Detail: t.Detail, Tier: cmp.Or(t.Tier, t.Spec.Tier),
		Profile: t.Profile, ParentID: t.Spec.ParentID, ByKey: t.Spec.ByKey, Steps: core.StepCount(t), CostUSD: t.Usage.CostUSD + t.ChildCost, UsageEstimated: t.Usage.Estimated || t.ChildEstimated,
		Status: status, Note: note, Choices: t.Choices, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, Result: t.Result}
}

var errNoTask = errors.New("there is no such task")

// body reads at most 4 MB, and says so when there was more.
func body(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	var big *http.MaxBytesError
	switch {
	case errors.As(err, &big):
		refuse(w, 413, "the body can be at most 4 MB")
	case err != nil:
		refuse(w, 400, "the body could not be read")
	default:
		return b, true
	}
	return nil, false
}

func (s *web) apiRoutes() {
	m := http.NewServeMux()
	m.HandleFunc("POST /api/v1/tasks", s.apiCreate)
	m.HandleFunc("GET /api/v1/tasks", s.apiList)
	m.HandleFunc("GET /api/v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.theirs(r)
		if err != nil {
			refuse(w, 404, errNoTask.Error())
			return
		}
		wait, err := strconv.Atoi(cmp.Or(r.URL.Query().Get("wait"), "0"))
		if err != nil || wait < 0 || wait > waitMost {
			refuse(w, 400, fmt.Sprintf("wait is a number of seconds from 0 to %d", waitMost))
			return
		}
		reply(w, 200, s.e.apiTaskOf(s.e.soFar(s.e.waitFor(r.Context(), t, time.Duration(wait)*time.Second))))
	})
	m.HandleFunc("GET /api/v1/tasks/{id}/events", s.apiEvents)
	m.HandleFunc("POST /api/v1/tasks/{id}/stop", s.apiStop)
	m.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		if k := usedKey(r); k.Agent != nil && !k.Agent.Full { // these are of everything its person does
			refuse(w, 403, "an agent's key does not open this")
			return
		}
		s.metrics(w, r)
	})
	s.agentRoutes(m)
	s.adminRoutes(m)
	s.observeRoutes(m)
	// Approving, denying and answering for a person are not here. Settings and the
	// record are here only for an agent seat an owner gave those rights (admin.go).
	m.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { refuse(w, 404, "there is no such route") })
	s.api = m
}

func (s *web) apiCreate(w http.ResponseWriter, r *http.Request) {
	k := usedKey(r)
	b, ok := body(w, r)
	if !ok {
		s.starts.take(k.ID, startsMost, time.Minute) // it counts, or a key could send large ones without end
		return
	}
	s.started(w, r, func() (string, error) { return s.e.CreateByKey(k, b) })
}

// cursor marks where a page ended: the newest-first order is by creation, then id.
func cursor(t core.Task) string {
	return base64.RawURLEncoding.EncodeToString([]byte(t.CreatedAt + "\n" + t.ID))
}

func (s *web) apiList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 50
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > pageMost {
			refuse(w, 400, fmt.Sprintf("limit is a number from 1 to %d", pageMost))
			return
		}
		limit = n
	}
	var after, afterID string
	if v := q.Get("cursor"); v != "" {
		b, err := base64.RawURLEncoding.DecodeString(v)
		var ok bool
		if after, afterID, ok = strings.Cut(string(b), "\n"); err != nil || !ok {
			refuse(w, 400, "that cursor is not one this gave out")
			return
		}
	}
	sc := scope{me: viewer(r)}
	out := struct {
		Tasks []APITask `json:"tasks"`
		Next  string    `json:"next,omitempty"`
	}{Tasks: []APITask{}}
	var last core.Task
	for _, t := range slices.Backward(s.e.Tasks()) {
		if !sc.sees(t.Profile) || !usedKey(r).mine(t) || (after != "" && (t.CreatedAt > after || t.CreatedAt == after && t.ID >= afterID)) {
			continue
		}
		if len(out.Tasks) == limit {
			out.Next = cursor(last)
			break
		}
		out.Tasks, last = append(out.Tasks, s.e.apiTaskOf(s.e.soFar(t))), t
	}
	reply(w, 200, out)
}

func (s *web) apiEvents(w http.ResponseWriter, r *http.Request) {
	t, err := s.theirs(r)
	if err != nil {
		refuse(w, 404, errNoTask.Error())
		return
	}
	var after int64
	if v := r.URL.Query().Get("after"); v != "" {
		if after, err = strconv.ParseInt(v, 10, 64); err != nil || after < 0 {
			refuse(w, 400, "after is the number of an event, such as 0")
			return
		}
	}
	evs, err := s.e.EventsOf(t)
	if err != nil {
		refuse(w, 500, "the steps could not be read")
		return
	}
	out := struct {
		Events []core.Event `json:"events"`
		More   bool         `json:"more"`
	}{Events: []core.Event{}}
	for _, ev := range evs {
		if ev.Seq <= after {
			continue
		}
		if len(out.Events) == eventsMost {
			out.More = true
			break
		}
		out.Events = append(out.Events, ev)
	}
	reply(w, 200, out)
}

func (s *web) apiStop(w http.ResponseWriter, r *http.Request) {
	t, err := s.theirs(r)
	if err != nil {
		refuse(w, 404, errNoTask.Error())
		return
	}
	b, ok := body(w, r)
	if !ok {
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if len(strings.TrimSpace(string(b))) > 0 {
		d := json.NewDecoder(bytes.NewReader(b))
		d.DisallowUnknownFields()
		if d.Decode(&in) != nil {
			refuse(w, 400, `the body is empty or {"reason": "..."}`)
			return
		}
	}
	if err := s.stopByKey(usedKey(r), t, in.Reason); err != nil {
		refuse(w, 409, err.Error())
		return
	}
	t, _ = s.e.Task(t.ID)
	reply(w, 200, s.e.apiTaskOf(t))
}
