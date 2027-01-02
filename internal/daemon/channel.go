package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/model"
	"zmora/internal/name"
)

// Messaging channels: talking to Zmora from an app a person already has,
// instead of only the web page. Telegram is the first transport; the frame
// around it is shared, so the next app (Matrix, a generic webhook bot) is a
// transport plus a model.ChannelKinds entry, not a second system.
//
// The rules that hold for every channel:
//
//   - The credential is with the keys, tried before it is saved, never shown
//     again, and never given to a model or a task. A channel is not an
//     account a model can call.
//   - A credential alone answers nobody. One private conversation pairs with
//     a one-time code shown in Zmora and typed in the app. Group
//     conversations never pair, and unpaired senders get no task, no model
//     call and no information beyond how pairing works.
//   - A paired message is a chat turn like any other: same orchestrator,
//     same budgets, same approval cards. Approving spend, sending or
//     deleting still happens in Zmora, never from the channel: a stolen
//     phone account must not become a yes.
//   - The update offset is stored before messages are acted on, so a crash
//     or restart never answers the same message twice. The price is that a
//     crash in between loses that message; it is still in the app to resend.
//   - Notices go to a paired channel through places(), so quiet hours, the
//     notice choices and notify_person all apply unchanged.

var errChannelBusy = errors.New("the messaging service asked to slow down")

// channelIn is one message from a paired-or-not private conversation.
type channelIn struct {
	ChatID string // the conversation, as the service names it
	FromID string // the sender, as the service names them
	Text   string
}

// channelTransport is one messaging app. Poll must only hand on private
// text messages from people, and must move the offset past everything else.
type channelTransport interface {
	Kind() string
	// Who proves a credential and labels it, before it is saved.
	Who(ctx context.Context, token string) (label string, err error)
	Poll(ctx context.Context, token string, offset int64) (msgs []channelIn, next int64, err error)
	Send(ctx context.Context, token, chatID, text string) error
}

// channelTransports are the apps with a transport here, by kind.
var channelTransports = map[string]func() channelTransport{
	"telegram": telegramTransport,
}

func transportOf(kind string) (channelTransport, bool) {
	make, ok := channelTransports[kind]
	if !ok {
		return nil, false
	}
	return make(), true
}

// pairCodes are the one-time codes that pair a conversation. In memory only,
// so a restart ends them, like the phone sign-in codes.
type pairCodes struct {
	mu sync.Mutex
	by map[string]*pairCode // by hash
}

type pairCode struct {
	person, kind string
	until        time.Time
}

const pairLasts = 15 * time.Minute

func (c *pairCodes) make(person, kind string) string {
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
		c.by = map[string]*pairCode{}
	}
	for h, x := range c.by { // one at a time for a person and app
		if x.person == person && x.kind == kind || time.Now().After(x.until) {
			delete(c.by, h)
		}
	}
	c.by[tokenHash(string(raw))] = &pairCode{person, kind, time.Now().Add(pairLasts)}
	return string(raw[:4]) + "-" + string(raw[4:])
}

// use spends a code: one pairing, then it is gone, right or wrong person.
func (c *pairCodes) use(typed, person, kind string) bool {
	typed = strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' {
			return -1
		}
		return r
	}, strings.ToUpper(typed))
	c.mu.Lock()
	defer c.mu.Unlock()
	h := tokenHash(typed)
	x := c.by[h]
	if x == nil || time.Now().After(x.until) {
		return false
	}
	delete(c.by, h)
	return x.person == person && x.kind == kind
}

// channelRefusals throttles the "not paired" reply, so an unpaired sender
// cannot make the bot talk in a loop.
type channelRefusals struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (r *channelRefusals) may(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string]time.Time{}
	}
	if time.Since(r.last[key]) < time.Minute {
		return false
	}
	r.last[key] = time.Now()
	return true
}

// watchChannels keeps one poller per set-up channel and sends back answers
// that finished. It reconciles against the settings every few seconds, so
// saving, pairing or removing a channel in the page needs no restart.
func (e *Engine) watchChannels(ctx context.Context) error {
	pollers := map[string]context.CancelFunc{}
	defer func() {
		for _, stop := range pollers {
			stop()
		}
	}()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	for {
		want := map[string]bool{}
		for _, p := range e.cfg.Settings.Config().People {
			for _, ch := range p.Channels {
				if _, ok := transportOf(ch.Kind); !ok || e.cfg.Settings.ChannelToken(p.Name, ch.Kind) == "" {
					continue
				}
				key := p.Name + "/" + ch.Kind
				want[key] = true
				if _, on := pollers[key]; !on {
					pctx, stop := context.WithCancel(ctx)
					pollers[key] = stop
					go e.pollChannel(pctx, p.Name, ch.Kind)
				}
			}
		}
		for key, stop := range pollers {
			if !want[key] {
				stop()
				delete(pollers, key)
			}
		}
		e.deliverChannelReplies(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// pollChannel is one channel's long-poll loop.
func (e *Engine) pollChannel(ctx context.Context, person, kind string) {
	transport, _ := transportOf(kind)
	rest := time.Second
	for ctx.Err() == nil {
		p, ok := e.cfg.Settings.Config().Person(person)
		ch, has := p.ChannelOf(kind)
		token := e.cfg.Settings.ChannelToken(person, kind)
		if !ok || !has || token == "" {
			return
		}
		msgs, next, err := transport.Poll(ctx, token, ch.Offset)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// A refused token will not fix itself by asking faster.
			wait := rest
			if errors.Is(err, errChannelBusy) {
				wait = 30 * time.Second
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			rest = min(rest*2, time.Minute)
			continue
		}
		rest = time.Second
		if next != ch.Offset {
			// Stored before acting: never answer a message twice.
			_ = e.cfg.Settings.UpdateChannel(person, kind, func(c *model.Channel) error {
				if next > c.Offset {
					c.Offset = next
				}
				return nil
			})
		}
		for _, in := range msgs {
			e.channelSaid(ctx, person, kind, transport, token, in)
		}
	}
}

// channelSaid is one incoming message: pair, a channel command, or a turn.
func (e *Engine) channelSaid(ctx context.Context, person, kind string, transport channelTransport, token string, in channelIn) {
	p, ok := e.cfg.Settings.Config().Person(person)
	ch, has := p.ChannelOf(kind)
	if !ok || !has {
		return
	}
	text := strings.TrimSpace(in.Text)
	say := func(s string) { _ = transport.Send(ctx, token, in.ChatID, s) }

	if !ch.Paired() || ch.ChatID != in.ChatID {
		if code, isPair := strings.CutPrefix(text, "/pair "); isPair {
			switch {
			case ch.Paired():
				say("This bot is already paired with another conversation. Unpair it in " + name.App + " first (Phone and notices), then pair this one.")
			case e.pair.use(code, person, kind):
				err := e.cfg.Settings.UpdateChannel(person, kind, func(c *model.Channel) error {
					c.ChatID, c.Conversation, c.Awaiting, c.Noted = in.ChatID, "", "", ""
					return nil
				})
				if err != nil {
					say("Pairing did not save. Make a new code in " + name.App + " and try again.")
					return
				}
				_ = e.noteChange(person, "paired %s with a %s conversation", person, kind)
				say("Paired. Talk to me here like in " + name.App + ": I answer in this conversation, and notices come here too. /new starts a fresh conversation, /status says what I am doing. Approvals still happen in " + name.App + " itself.")
			default:
				say("That code is not right, or it has run out. Make a new one in " + name.App + " under Phone and notices; it lasts 15 minutes.")
			}
			return
		}
		if e.refusals.may(person + "/" + kind + "/" + in.ChatID) {
			say("This is a private bot and this conversation is not paired with it, so I cannot help here. Its owner can pair it from " + name.App + ", under Phone and notices.")
		}
		return
	}

	switch {
	case text == "/new":
		_ = e.cfg.Settings.UpdateChannel(person, kind, func(c *model.Channel) error {
			c.Conversation, c.Awaiting, c.Noted = "", "", ""
			return nil
		})
		say("Fresh conversation. What shall we do?")
		return
	case text == "/status":
		say(e.channelStatus(person, ch))
		return
	case text == "/help" || text == "/start":
		say("Just write what you need, like in " + name.App + ". /new starts a fresh conversation. /status says what I am doing. When something needs your yes or no, I will say so here and you answer in " + name.App + ".")
		return
	case strings.HasPrefix(text, "/pair"):
		say("Already paired with this conversation.")
		return
	}

	if ch.Awaiting != "" {
		if t, ok := e.Task(ch.Awaiting); ok && !t.Terminal() {
			say("Still working on the last one. /status says where it is; the answer lands here when it is done.")
			return
		}
	}
	root, err := e.Say(ctx, person, ch.Conversation, "", text, allMay)
	if err != nil {
		say(clipRunes(Visible(err.Error()), 500))
		return
	}
	turn := ""
	if turns := e.Conversation(root); len(turns) > 0 {
		turn = turns[len(turns)-1].ID
	}
	_ = e.cfg.Settings.UpdateChannel(person, kind, func(c *model.Channel) error {
		c.Conversation, c.Awaiting, c.Noted = root, turn, ""
		return nil
	})
}

func (e *Engine) channelStatus(person string, ch model.Channel) string {
	if ch.Awaiting != "" {
		if t, ok := e.Task(ch.Awaiting); ok && !t.Terminal() {
			return "Working on: " + title(t.Spec.Goal) + " (" + t.State + ")."
		}
	}
	if n := e.waitingFor(person); n > 0 {
		return fmt.Sprintf("Nothing running from here. %d thing(s) wait for you in %s.", n, name.App)
	}
	return "Nothing running. Write what you need."
}

// deliverChannelReplies sends finished answers back and says once when a
// turn waits for a yes or no. A failed send keeps the turn awaiting, so the
// next round tries again.
func (e *Engine) deliverChannelReplies(ctx context.Context) {
	for _, p := range e.cfg.Settings.Config().People {
		for _, ch := range p.Channels {
			if !ch.Paired() || ch.Awaiting == "" {
				continue
			}
			transport, ok := transportOf(ch.Kind)
			token := e.cfg.Settings.ChannelToken(p.Name, ch.Kind)
			t, found := e.Task(ch.Awaiting)
			if !ok || token == "" || !found {
				continue
			}
			switch {
			case t.Terminal():
				if err := transport.Send(ctx, token, ch.ChatID, channelAnswer(t)); err != nil {
					continue
				}
				_ = e.cfg.Settings.UpdateChannel(p.Name, ch.Kind, func(c *model.Channel) error {
					if c.Awaiting == t.ID {
						c.Awaiting, c.Noted = "", ""
					}
					return nil
				})
			case (t.State == core.StateWaiting || t.State == core.StateBlocked) && ch.Noted != t.ID:
				what := "needs your yes or no"
				if t.State == core.StateBlocked {
					what = "stopped and waits for you"
				}
				msg := "That " + what + " in " + name.App + " before it can go on: " + title(t.Spec.Goal)
				if err := transport.Send(ctx, token, ch.ChatID, msg); err != nil {
					continue
				}
				_ = e.cfg.Settings.UpdateChannel(p.Name, ch.Kind, func(c *model.Channel) error {
					c.Noted = t.ID
					return nil
				})
			}
		}
	}
}

// channelAnswer is a finished turn as the channel reads it.
func channelAnswer(t core.Task) string {
	switch t.State {
	case core.StateDone:
		if t.Result != nil && strings.TrimSpace(t.Result.Summary) != "" {
			out := Visible(strings.TrimSpace(t.Result.Summary))
			if len(t.Result.Artifacts) > 0 {
				out += "\n\nFiles: " + strings.Join(t.Result.Artifacts, ", ") + " (in " + name.App + ")"
			}
			return out
		}
		return "Done."
	case core.StateKilled:
		return "That was stopped before it finished."
	default:
		why := strings.TrimSpace(t.Detail)
		if why == "" {
			why = strings.TrimSpace(t.Reason)
		}
		if why == "" {
			return "That did not work out. The details are in " + name.App + "."
		}
		return "That did not work out: " + clipRunes(Visible(why), 500)
	}
}

// channelFingerprint names a credential without showing it, for telling
// whether the one just pasted is the one already stored.
func channelFingerprint(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:6])
}

// ChannelItem is one messaging app on the Phone and notices page.
type ChannelItem struct {
	Kind, Name, Get, Where, Credential string
	Label                              string // the bot, once set up
	Paired                             bool
	Code                               string // a pairing code, just made
}

func (s *web) channelItems(person string) []ChannelItem {
	p, _ := s.e.cfg.Settings.Config().Person(person)
	var out []ChannelItem
	for _, k := range model.ChannelKinds {
		if _, ok := transportOf(k.ID); !ok {
			continue
		}
		item := ChannelItem{Kind: k.ID, Name: k.Name, Get: k.Get, Where: k.Where, Credential: k.Credential}
		if ch, has := p.ChannelOf(k.ID); has {
			item.Label, item.Paired = ch.Label, ch.Paired()
		}
		out = append(out, item)
	}
	return out
}

// channelRoutes: the setup card on Phone and notices. The credential goes
// from this form to the keys, as with accounts; it is tried first and never
// shown again.
func (s *web) channelRoutes() {
	s.mux.HandleFunc("POST /phone/channel/{kind}", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		kind, who := r.PathValue("kind"), viewer(r).Name
		code, err := s.setChannel(r, who, kind)
		if err != nil {
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		if code == "" {
			http.Redirect(w, r, "/phone", http.StatusSeeOther)
			return
		}
		pg := s.phonePage(r, scope{me: viewer(r)})
		for i := range pg.Channels {
			if pg.Channels[i].Kind == kind {
				pg.Channels[i].Code = code
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		Render(w, pg)
	})
}

// setChannel does what the form asks and returns a pairing code, if it made one.
func (s *web) setChannel(r *http.Request, who, kind string) (string, error) {
	k, known := model.ChannelKindOf(kind)
	transport, hasTransport := transportOf(kind)
	if !known || !hasTransport {
		return "", errors.New("there is no such messaging app here")
	}
	set := s.e.cfg.Settings
	p, _ := set.Config().Person(who)
	ch, has := p.ChannelOf(kind)
	switch op := r.PostForm.Get("op"); op {
	case "off":
		if err := set.RemoveChannel(who, kind); err != nil {
			return "", err
		}
		return "", s.e.noteChange(who, "stopped the %s channel of %s", k.Name, who)
	case "unpair":
		if !has {
			return "", errors.New("there is no " + k.Name + " channel to unpair")
		}
		if err := set.UpdateChannel(who, kind, func(c *model.Channel) error {
			c.ChatID, c.Conversation, c.Awaiting, c.Noted = "", "", "", ""
			return nil
		}); err != nil {
			return "", err
		}
		return "", s.e.noteChange(who, "unpaired the %s conversation of %s", k.Name, who)
	case "test":
		if !has || !ch.Paired() {
			return "", errors.New("pair a conversation first, then a test can go there")
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		return "", transport.Send(ctx, set.ChannelToken(who, kind), ch.ChatID,
			"A test from "+name.App+". Notices and answers arrive here.")
	case "pair":
		if !has {
			return "", errors.New("save the " + k.Credential + " first, then pair")
		}
		if ch.Paired() {
			return "", errors.New("already paired. Unpair first to pair another conversation")
		}
		return s.e.pair.make(who, kind), nil
	case "save", "":
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		return s.e.saveChannel(ctx, who, kind, strings.TrimSpace(r.PostForm.Get("token")))
	default:
		return "", errors.New("there is no such thing to do")
	}
}

// saveChannel tries a credential, stores it with the keys, and returns a
// pairing code if the channel is not paired yet. The page card and the
// in-chat card both come through here, so neither can save what the other
// would refuse. The same credential again keeps its pairing; a different
// one starts unpaired, because the old pairing belongs to the old bot.
func (e *Engine) saveChannel(ctx context.Context, who, kind, token string) (string, error) {
	k, known := model.ChannelKindOf(kind)
	transport, hasTransport := transportOf(kind)
	if !known || !hasTransport {
		return "", errors.New("there is no such messaging app here")
	}
	if token == "" {
		return "", errors.New("paste the " + k.Credential)
	}
	label, err := transport.Who(ctx, token)
	if err != nil {
		return "", err
	}
	set := e.cfg.Settings
	p, _ := set.Config().Person(who)
	next := model.Channel{Kind: kind, Label: label, Since: e.seq.Load()}
	if ch, has := p.ChannelOf(kind); has &&
		channelFingerprint(set.ChannelToken(who, kind)) == channelFingerprint(token) {
		next = ch // same bot: pairing and offset stand
		next.Label = label
	}
	if err := set.SetChannel(who, next, token); err != nil {
		return "", err
	}
	if err := e.noteChange(who, "set up a %s channel (%s) for %s", k.Name, label, who); err != nil {
		return "", err
	}
	if next.Paired() {
		return "", nil
	}
	return e.pair.make(who, kind), nil
}

// channelCardTool is connect_account for a messaging channel: the person
// gets the same card as on Phone and notices, in the chat, and the call
// waits until a conversation is paired. It gives the task no tools: a
// channel is how the person talks to Zmora, not something a model calls.
func (e *Engine) channelCardTool(ctx context.Context, t core.Task, c core.Call, kind, why string) (string, error) {
	k, _ := model.ChannelKindOf(kind)
	paired := func() (model.Channel, bool) {
		p, ok := e.cfg.Settings.Config().Person(t.Profile)
		if !ok {
			return model.Channel{}, false
		}
		ch, has := p.ChannelOf(kind)
		return ch, has && ch.Paired()
	}
	if ch, ok := paired(); ok {
		return k.Name + " is already paired (" + ch.Label + "): " + t.Profile +
			" can talk and get notices there. It gives you no tools.", nil
	}
	if strings.TrimSpace(why) == "" {
		why = "So you can talk to " + name.App + " and get notices in " + k.Name + "."
	}
	outcome := e.cardUntil(ctx, t, c, Card{Kind: CardChannel, Channel: kind,
		Title: "Talk from " + k.Name, Text: core.Ends(why, 300), Site: k.Name},
		func() bool { _, ok := paired(); return ok })
	switch outcome {
	case cardSkipped:
		return "", errors.New("your person chose not to set up " + k.Name + " now. Go on without it")
	case cardTimedOut:
		if _, ok := paired(); !ok {
			return "", errors.New("the card to set up " + k.Name + " sat unanswered until its time ran out, so nothing was paired. It can be finished under Phone and notices")
		}
	}
	ch, ok := paired()
	if !ok {
		return "", errors.New("the task was stopped before " + k.Name + " was paired")
	}
	return k.Name + " is paired (" + ch.Label + "): " + t.Profile +
		" can now write to the bot and get notices there. Approvals still happen in " +
		name.App + ". It gives you no tools.", nil
}
