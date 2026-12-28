package daemon

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/name"
)

// Webhooks: an owner names a web address for a person, and when a task of theirs
// ends or needs an answer, a small signed JSON message is posted there. It is one
// of the ways notices go, beside the program and Discord.

const (
	hookEnded   = "task.ended" // a notice only the webhook takes
	hookAsks    = "task.needs_answer"
	hookTest    = "test"
	hookTimeout = 10 * time.Second
)

// Header names. The signature is HMAC-SHA256, in hex, of the timestamp, a dot
// and the body.
var (
	hookSignature = name.App + "-Signature"
	hookTimestamp = name.App + "-Timestamp"
	hookDelivery  = name.App + "-Delivery"
	hookEvent     = name.App + "-Event"
)

// HookMessage is all a webhook is told: never what a task found or wrote.
type HookMessage struct {
	Event  string `json:"event"`
	TaskID string `json:"task_id,omitempty"`
	State  string `json:"state,omitempty"`
	Title  string `json:"title,omitempty"`
}

func newHookSecret() string {
	b := make([]byte, 32)
	rand.Read(b)
	return "whsec_" + hex.EncodeToString(b)
}

func sign(secret, ts string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(ts + "."))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

// title is one line of a task's goal, as a person would read it.
func title(goal string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(goal), "\n")
	rs := []rune(Visible(strings.TrimSpace(line)))
	return string(rs[:min(len(rs), 200)])
}

// hookClient follows no redirect, and plain http goes to this machine only. It is
// made for one message, so it keeps no connection.
func hookClient(scheme string) *http.Client {
	d := &net.Dialer{Timeout: hookTimeout}
	if scheme != "https" {
		d.Control = func(network, address string, _ syscall.RawConn) error { return model.LoopbackOnly(network, address) }
	}
	return &http.Client{Timeout: hookTimeout, Transport: &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: hookTimeout, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("it redirects elsewhere") }}
}

// postHook sends one message. The address may hold a secret of the receiver, so
// no error from here contains it.
func postHook(ctx context.Context, address, secret, delivery string, m HookMessage) error {
	u, err := model.HookAddress(address)
	if err != nil {
		return err
	}
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	req, err := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(body))
	if err != nil {
		return errors.New("the webhook address is not usable")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", name.App)
	req.Header.Set(hookTimestamp, ts)
	req.Header.Set(hookSignature, sign(secret, ts, body))
	req.Header.Set(hookDelivery, delivery)
	req.Header.Set(hookEvent, m.Event)
	res, err := hookClient(u.Scheme).Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // the outer one names the address
		}
		return fmt.Errorf("the webhook could not be reached: %w", err)
	}
	res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode > 299 {
		return fmt.Errorf("the webhook answered %d", res.StatusCode)
	}
	return nil
}

// delivery names a notice for its receiver, the same each time it is sent, so
// that a message sent again can be told from a new one.
func delivery(n NoticeItem) string {
	h := sha256.Sum256([]byte(n.TS))
	return strconv.FormatInt(n.Seq, 10) + "-" + hex.EncodeToString(h[:4])
}

// hookFor is what a webhook is told about a notice, if anything.
func (e *Engine) hookFor(n NoticeItem) (HookMessage, bool) {
	t, ok := e.Task(n.TaskID)
	if n.TaskID == "" || !ok {
		return HookMessage{}, false
	}
	m := HookMessage{TaskID: t.ID, Title: title(t.Spec.Goal)}
	switch n.Kind {
	case hookEnded:
		m.Event, m.State = hookEnded, t.State
	case core.EvApprovalRequested:
		m.Event, m.State = hookAsks, core.StateWaiting
	case core.EvToolLost, core.EvTaskBlocked, core.EvBudgetExceeded:
		m.Event, m.State = hookAsks, core.StateBlocked
	default:
		return m, false
	}
	return m, true
}

// endNotice is a notice that a task ended, for its person's webhook, and for the
// person if they want to know. Work a
// task handed out ends with it and is not told. Tasks that ended before the
// webhook was set are not told either, also when the log is read again.
func (e *Engine) endNotice(ev core.Event, t core.Task) (core.Notice, bool) {
	switch ev.Type {
	case core.EvTaskCompleted, core.EvTaskFailed, core.EvTaskKilled:
	default:
		return core.Notice{}, false
	}
	since, ok := e.cfg.Settings.HookSince(ev.Profile)
	if p, _ := e.cfg.Settings.Config().Person(ev.Profile); p.Tell != nil && (!ok || p.Tell.Since < since) {
		since, ok = p.Tell.Since, true
	}
	if !ok || ev.Seq <= since || !t.Terminal() || (t.Spec.ParentID != "" && t.Spec.Lifetime != core.Board) {
		return core.Notice{}, false
	}
	return core.Notice{Profile: ev.Profile, Kind: hookEnded, Text: "Ended: " + title(t.Spec.Goal), TaskID: t.ID}, true
}

// webhookRoutes: an owner names the address, since it sends data out.
func (s *web) webhookRoutes() {
	s.mux.HandleFunc("POST /people/{name}/webhook", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		secret, err := s.setHook(r)
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		pg := s.people(s.scope(r))
		pg.SecretName, pg.NewSecret = r.PathValue("name"), secret
		put(w, 200, pg)
	})
}

// setHook does what the form asks and returns a new secret, if it made one.
func (s *web) setHook(r *http.Request) (string, error) {
	who, set := r.PathValue("name"), s.e.cfg.Settings
	if err := owner(r); err != nil {
		return "", err
	}
	if _, ok := set.Config().Person(who); !ok {
		return "", errors.New("there is nobody by that name")
	}
	address, op := strings.TrimSpace(r.PostForm.Get("address")), r.PostForm.Get("op")
	switch {
	case op == "off":
		if err := set.SetHook(who, "", "", 0); err != nil {
			return "", err
		}
		return "", s.e.noteChange(viewer(r).Name, "stopped the webhook of %s", who)
	case op == "test":
		at, secret := set.Hook(who)
		if at == "" {
			return "", errors.New("there is no webhook to test")
		}
		ctx, cancel := context.WithTimeout(r.Context(), hookTimeout)
		defer cancel()
		return "", postHook(ctx, at, secret, "test-"+strconv.FormatInt(time.Now().UnixNano(), 10), HookMessage{Event: hookTest})
	}
	if _, err := model.HookAddress(address); err != nil {
		return "", err
	}
	secret := newHookSecret()
	if err := set.SetHook(who, address, secret, s.e.seq.Load()); err != nil {
		return "", err
	}
	return secret, s.e.noteChange(viewer(r).Name, "sends the ends and questions of tasks of %s to a webhook", who)
}
