package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/push"
)

// Telling a person things when they do not have the page open: on their phone or
// in their browser (Web Push), over ntfy, and in Discord. All three are theirs to
// set, and keep their quiet hours. The webhook and the notice command belong to
// whoever runs this machine and are told at once.

// longWork is how long a task runs before its end is worth a notice. Whoever
// asked something short is still looking at the page.
const longWork = time.Minute

// noticeText is a notice as a person reads it, on a screen others may see too. It says
// what the work was called, never what it found.
type noticeText struct {
	Title, Body, Path string
	Urgent            bool
	Tag               string // a later notice with the same one replaces this
	Badge             int    // what waits for this person; -1 leaves the number alone
}

// tellKind is which of model.TellKinds a notice is, or "" if it is not for people.
func (e *Engine) tellKind(n NoticeItem) string {
	switch n.Kind {
	case core.EvApprovalRequested, core.EvToolLost, core.EvWork:
		return model.TellAsks
	case core.EvHeartbeat, core.EvCredit:
		return model.TellChecks
	case hookEnded:
		switch t, _ := e.Task(n.TaskID); {
		case t.State == core.StateFailed:
			return model.TellFailed
		case t.State == core.StateDone && ranFor(t) >= longWork:
			return model.TellDone
		}
		return "" // short, or ended by the person
	}
	return model.TellFailed
}

func ranFor(t core.Task) time.Duration { return at(t.UpdatedAt).Sub(at(t.CreatedAt)) }

// wants says if a person is told about a notice. One that says a paid model
// stands in cannot be turned off, nor can one about who gets in. A reminder they set
// themselves, and take away where they set it; the same goes for the credit of an agent.
func (e *Engine) wants(p model.Person, n NoticeItem) bool {
	k := e.tellKind(n)
	return k != "" && (p.Wants(k) || n.Kind == core.EvFallback || n.Kind == core.EvAccount || n.Kind == core.EvCredit || n.Kind == core.NoticeReminder)
}

// settled is a question that was answered before anybody was told of it.
func (e *Engine) settled(n NoticeItem) bool {
	if n.Kind == core.EvCredit {
		return localDay(n.TS) != localDay(now()) // that day is over, and the credit with it
	}
	if e.tellKind(n) != model.TellAsks {
		return false
	}
	t, ok := e.Task(n.TaskID)
	return ok && t.State != core.StateWaiting && t.State != core.StateBlocked
}

// quietUntil is when a notice may be told, if not now. For a reminder they chose the hour.
func (e *Engine) quietUntil(p model.Person, n NoticeItem, now time.Time) time.Time {
	if p.Tell == nil || n.Kind == core.NoticeReminder || p.Tell.AsksAnyway && e.tellKind(n) == model.TellAsks {
		return time.Time{}
	}
	return p.Tell.QuietUntil(now)
}

func (e *Engine) tellOf(n NoticeItem) noticeText {
	m := noticeText{Body: Visible(n.Text), Path: "/", Badge: -1, Tag: strconv.FormatInt(n.Seq, 10)}
	t, isTask := e.Task(n.TaskID)
	if n.TaskID != "" && isTask {
		m.Body, m.Tag, m.Path = Visible(title(t.Spec.Goal)), t.ID, "/tasks/"+t.ID
		if t.Spec.Chat {
			e.mu.Lock()
			m.Path = "/c/" + chatRoot(e.tasks, t.ID) + "#end"
			e.mu.Unlock()
		}
	}
	m.Urgent = e.tellKind(n) == model.TellAsks
	if isTask && m.Urgent {
		if t.Spec.Chat {
			// The approval cards, not the composer at #end: a tap on the
			// notice should land on the yes-or-no itself.
			m.Path = strings.TrimSuffix(m.Path, "#end") + "#decisions"
		} else {
			m.Path += "#ask" // the question itself, with what is asked beside the answer
		}
	}
	switch n.Kind {
	case core.EvApprovalRequested:
		m.Title = "Needs your yes or no"
	case core.EvToolLost:
		m.Title = "Did this run? Only you can tell"
	case core.EvTaskBlocked, core.EvBudgetExceeded:
		m.Title = "Stopped, and waits for you"
	case hookEnded:
		if m.Title = "Finished"; t.State == core.StateFailed {
			m.Title = "Did not work out"
		}
	case core.EvWork:
		m.Title, m.Path = "An agent needs you", "/agents"
	case core.EvCredit:
		m.Title, m.Path = "Credit is about to be lost", "/agents"
	case core.EvHeartbeat:
		m.Title, m.Path = "The regular check found something", "/health"
	case core.NoticeReminder:
		m.Title, m.Path = "Reminder", "/schedules"
	case core.EvFallback:
		m.Title, m.Path = "Now using another model", "/health"
	case core.EvAuthFailed, core.EvAuthExpiring:
		m.Title, m.Path = "A sign-in needs you", "/providers"
	case core.EvAccount:
		m.Title, m.Path = "Your account changed", "/me"
	case core.EvSpendStopped:
		m.Title, m.Path = "Today's money is used up", "/costs"
	case core.EvSpendNear:
		m.Title, m.Path = "Today's money is nearly used up", "/costs"
	default:
		m.Title, m.Path = "Something here needs a look", "/health"
	}
	return m
}

// waitingFor counts what waits for a person: the number on the app's icon.
func (e *Engine) waitingFor(person string) int {
	n := 0
	for _, t := range e.Tasks() {
		if t.Profile == person && (t.State == core.StateWaiting || e.needsPerson(t)) {
			n++
		}
	}
	return n + e.workWaits(person)
}

// places are where a person is told things, by a name that stays the same.
func (e *Engine) places(p model.Person) map[string]func(context.Context, noticeText) error {
	out := map[string]func(context.Context, noticeText) error{}
	set := e.cfg.Settings
	if topic := set.Ntfy(p.Name); topic != "" {
		out["ntfy"] = func(ctx context.Context, m noticeText) error { return postNtfy(ctx, topic, e.linkFor(p), m) }
	}
	if hook := set.Discord(p.Name); hook != "" {
		out["discord"] = func(ctx context.Context, m noticeText) error { return postDiscord(ctx, hook, m.Title+": "+m.Body) }
	}
	for _, ch := range p.Channels {
		transport, ok := transportOf(ch.Kind)
		token := set.ChannelToken(p.Name, ch.Kind)
		if !ok || !ch.Paired() || token == "" {
			continue
		}
		out[ch.Kind] = func(ctx context.Context, m noticeText) error {
			return transport.Send(ctx, token, ch.ChatID, m.Title+": "+m.Body)
		}
	}
	if p.Tell == nil || len(p.Tell.Devices) == 0 {
		return out
	}
	subs := set.Devices(p.Name)
	for _, d := range p.Tell.Devices {
		out["push "+d.ID] = func(ctx context.Context, m noticeText) error { return e.pushTo(ctx, p.Name, d, subs[d.ID], m) }
	}
	return out
}

// linkFor is an address of the page that worked for one of a person's devices.
func (e *Engine) linkFor(p model.Person) string {
	if p.Tell != nil && len(p.Tell.Devices) > 0 {
		return p.Tell.Devices[len(p.Tell.Devices)-1].Origin
	}
	return ""
}

var tellHTTP = &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
	return errors.New("it redirects elsewhere")
}}

// pushTo sends to one device. One that ended its subscription is taken off the
// list; that is not a failure of the notice.
func (e *Engine) pushTo(ctx context.Context, person string, d model.Device, s push.Subscription, m noticeText) error {
	k, err := e.cfg.Settings.PushKey()
	if err != nil {
		return err
	}
	b, err := pushBody(d.Origin, m, e.waitingFor(person))
	if err != nil {
		return err
	}
	ttl := 12 * time.Hour
	if m.Urgent {
		ttl = 24 * time.Hour
	}
	err = push.Send(ctx, tellHTTP, k, s, push.Message{Body: b, TTL: ttl, Urgent: m.Urgent, Subject: contact(d.Origin)})
	if errors.Is(err, push.ErrGone) {
		return errors.Join(e.cfg.Settings.RemoveDevice(person, d.ID, e.seq.Load()),
			e.noteChange(person, "took %s off the list of devices of %s: it no longer takes notices", d.Name, person))
	}
	return err
}

// contact is who a push service can write to about this sender: the page itself.
// Apple refuses names that only exist on a home network, tested 2026-12-26.
func contact(origin string) string {
	u, err := url.Parse(origin)
	if err == nil {
		if _, bad := netip.ParseAddr(u.Hostname()); bad == nil || strings.Contains(u.Hostname(), ".") && !strings.HasSuffix(u.Hostname(), ".local") {
			return "https://" + u.Host
		}
	}
	return "mailto:notices@example.com"
}

// pushBody is a "declarative" message: a new enough iPhone shows it by itself,
// also if the service worker is gone. Older ones and other browsers hand it to
// sw.js, which reads the same fields.
func pushBody(origin string, m noticeText, badge int) ([]byte, error) {
	cut := func(s string, n int) string { return clipRunes(s, n) }
	x := map[string]any{"title": cut(m.Title, 80), "body": cut(m.Body, 300), "navigate": origin + m.Path, "tag": m.Tag, "lang": "en", "silent": false}
	out := map[string]any{"web_push": 8030, "notification": x}
	if badge >= 0 { // Apple reads the inner one, the standard names the outer one
		out["app_badge"], x["app_badge"] = strconv.Itoa(badge), strconv.Itoa(badge)
	}
	return json.Marshal(out)
}

func clipRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return strings.TrimSpace(string(r[:n-1])) + "…"
	}
	return s
}

// postNtfy sends to a topic. Whoever knows its name can read it, so the name is a
// secret and no error from here contains it.
func postNtfy(ctx context.Context, topic, origin string, m noticeText) error {
	u, err := url.Parse(topic)
	if err != nil {
		return errors.New("the ntfy address is not usable")
	}
	x := map[string]any{"topic": strings.TrimPrefix(u.Path, "/"), "title": clipRunes(m.Title, 80), "message": clipRunes(m.Body, 300)}
	if m.Urgent {
		x["priority"] = 4
	}
	if origin != "" {
		x["click"] = origin + m.Path
	}
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", u.Scheme+"://"+u.Host+"/", bytes.NewReader(b))
	if err != nil {
		return errors.New("the ntfy address is not usable")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := tellHTTP.Do(req)
	if err != nil {
		var x *url.Error
		if errors.As(err, &x) {
			err = x.Err
		}
		return fmt.Errorf("the ntfy server could not be reached: %w", err)
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("the ntfy server answered %d", res.StatusCode)
	}
	return nil
}

// digestOver is how many held notices are told one by one after quiet hours.
// More are told as one.
const digestOver = 3

// digest is one notice for all that came in quiet hours.
func (e *Engine) digest(held []NoticeItem) noticeText {
	count := map[string]int{}
	for _, n := range held {
		count[e.tellKind(n)]++
	}
	var parts []string
	for _, k := range []struct{ kind, one, many string }{
		{model.TellAsks, "1 needs your yes or no", "%d need your yes or no"},
		{model.TellFailed, "1 stopped or went wrong", "%d stopped or went wrong"},
		{model.TellDone, "1 finished", "%d finished"},
		{model.TellChecks, "1 check found something", "%d checks found something"},
	} {
		switch n := count[k.kind]; {
		case n == 1:
			parts = append(parts, k.one)
		case n > 1:
			parts = append(parts, fmt.Sprintf(k.many, n))
		}
	}
	return noticeText{Title: "While it was quiet", Body: strings.Join(parts, ", ") + ".", Path: "/", Badge: -1, Tag: "digest", Urgent: count[model.TellAsks] > 0}
}

// way is one place a notice goes to.
type way struct {
	send func(context.Context) error
	mine bool // a person's own, which keeps their quiet hours
}

// ways are the places a notice goes to besides this machine's own pages. A
// webhook is told only about tasks: one that ended, or needs an answer.
func (e *Engine) ways(n NoticeItem) map[string]way {
	out := map[string]way{}
	if m, ok := e.hookFor(n); ok {
		if at, secret := e.cfg.Settings.Hook(n.Profile); at != "" {
			out["webhook"] = way{send: func(ctx context.Context) error {
				ctx, cancel := context.WithTimeout(ctx, hookTimeout)
				defer cancel()
				return postHook(ctx, at, secret, delivery(n), m)
			}}
		}
	}
	if len(e.cfg.Notify) > 0 && n.Kind != hookEnded {
		out["command"] = way{send: func(ctx context.Context) error { return runNotify(ctx, e.cfg.Notify, n) }}
	}
	if p, ok := e.cfg.Settings.Config().Person(n.Profile); ok && e.wants(p, n) {
		m := e.tellOf(n)
		for name, send := range e.places(p) {
			out[name] = way{mine: true, send: func(ctx context.Context) error { return send(ctx, m) }}
		}
	}
	return out
}

// tellHeld tells what came in quiet hours that are over, as one notice if it is
// more than a few. It returns the notices that need no telling of their own.
func (e *Engine) tellHeld(ctx context.Context, pending []NoticeItem, now time.Time) map[int64]map[string]bool {
	by := map[string][]NoticeItem{}
	cfg := e.cfg.Settings.Config()
	for _, n := range pending {
		p, ok := cfg.Person(n.Profile)
		if ok && e.wants(p, n) && !e.settled(n) && !e.quietUntil(p, n, at(n.TS)).IsZero() && e.quietUntil(p, n, now).IsZero() {
			by[p.Name] = append(by[p.Name], n)
		}
	}
	done := map[int64]map[string]bool{}
	for who, held := range by {
		if len(held) <= digestOver {
			continue
		}
		p, _ := cfg.Person(who)
		for name, send := range e.places(p) {
			var left []NoticeItem
			for _, n := range held {
				if !n.Through[name] {
					left = append(left, n)
				}
			}
			if len(left) <= digestOver || send(ctx, e.digest(left)) != nil {
				continue // told one by one, with the usual tries
			}
			for _, n := range left {
				if done[n.Seq] == nil {
					done[n.Seq] = maps.Clone(n.Through)
					if done[n.Seq] == nil {
						done[n.Seq] = map[string]bool{}
					}
				}
				done[n.Seq][name] = true
			}
		}
	}
	return done
}

// notifyPersonTool is the notify_person tool: ping the task's own person
// right now, on the notice places they set up (phone push, ntfy, Discord).
// It exists because "@duet ping me on my phone when you receive this" had
// no path at all: completion notices only fire for work over a minute,
// and remind is a scheduled notice a seat may not set. Own person only,
// at most three pings a task, and the call itself is in the record like
// every tool call. Quiet hours do not hold it: a ping is asked for in
// the brief, like a reminder's chosen hour.
func (e *Engine) notifyPersonTool(ctx context.Context, t core.Task, text string) (string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return "", errors.New("say what the ping should say")
	}
	pings := 0
	for _, s := range t.Steps {
		for _, c := range s.Calls() {
			if c != nil && c.Tool == "notify_person" && c.Result != nil && c.Result.State == "done" {
				pings++
			}
		}
	}
	if pings >= 3 {
		return "", errors.New("this task has already pinged three times; that is the limit")
	}
	p, ok := e.cfg.Settings.Config().Person(t.Profile)
	if !ok {
		return "", errors.New("there is nobody to ping for this task")
	}
	places := e.places(p)
	if len(places) == 0 {
		return "No phone or other notice place is set up for " + t.Profile +
			" (Settings, Phone and notices), so the ping went nowhere. Tell them that plainly.", nil
	}
	who := "Zmora"
	if t.Spec.Agent != nil {
		who = "@" + t.Spec.Agent.Name
	}
	path := "/tasks/" + t.ID
	if t.Spec.Chat {
		e.mu.Lock()
		path = "/c/" + chatRoot(e.tasks, t.ID) + "#end"
		e.mu.Unlock()
	}
	m := noticeText{Title: "Ping from " + who, Body: Visible(clipRunes(text, 300)),
		Path: path, Urgent: true, Badge: -1, Tag: t.ID + "-ping"}
	var sent []string
	var errs []error
	for name, send := range places {
		if err := send(ctx, m); err != nil {
			errs = append(errs, err)
		} else {
			sent = append(sent, name)
		}
	}
	if len(sent) == 0 {
		return "", fmt.Errorf("the ping could not be sent: %w", errors.Join(errs...))
	}
	return "Pinged " + t.Profile + " (" + strings.Join(sent, ", ") + ").", nil
}
