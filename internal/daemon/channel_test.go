package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"zmora/internal/core"
	"zmora/internal/fake"
	"zmora/internal/model"
)

// mockTelegram is the Bot API, locally: getMe, a queue of updates, and a
// record of everything sent. No account, no network, no public address.
type mockTelegram struct {
	mu      sync.Mutex
	updates []map[string]any
	sent    []string
	chats   []int64
}

func (m *mockTelegram) server(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /bot<token>/<method>
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		m.mu.Lock()
		defer m.mu.Unlock()
		switch method {
		case "getMe":
			if !strings.Contains(r.URL.Path, "good-token") {
				w.WriteHeader(401)
				fmt.Fprint(w, `{"ok":false,"description":"Unauthorized"}`)
				return
			}
			fmt.Fprint(w, `{"ok":true,"result":{"id":7,"is_bot":true,"first_name":"Zmora","username":"zmora_test_bot"}}`)
		case "getUpdates":
			offset := int64(0)
			if v, ok := in["offset"].(float64); ok {
				offset = int64(v)
			}
			var out []map[string]any
			for _, u := range m.updates {
				if int64(u["update_id"].(float64)) >= offset {
					out = append(out, u)
				}
			}
			b, _ := json.Marshal(map[string]any{"ok": true, "result": out})
			w.Write(b)
		case "sendMessage":
			m.sent = append(m.sent, in["text"].(string))
			m.chats = append(m.chats, int64(in["chat_id"].(float64)))
			fmt.Fprint(w, `{"ok":true,"result":{"message_id":1}}`)
		default:
			w.WriteHeader(404)
			fmt.Fprint(w, `{"ok":false,"description":"no such method"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func update(id int64, chatID int64, chatType, text string, fromBot bool) map[string]any {
	return map[string]any{"update_id": float64(id), "message": map[string]any{
		"message_id": float64(id), "text": text,
		"chat": map[string]any{"id": float64(chatID), "type": chatType},
		"from": map[string]any{"id": float64(99), "is_bot": fromBot},
	}}
}

const testToken = "123456:good-token-that-is-long-enough"

func TestTelegramTransportAgainstAMock(t *testing.T) {
	m := &mockTelegram{updates: []map[string]any{
		update(1, 42, "private", "hello", false),
		update(2, -5, "group", "group words", false), // never handed on
		update(3, 42, "private", "bot words", true),  // other bots neither
		update(4, 42, "private", "second", false),
	}}
	tr := telegram{base: m.server(t).URL}
	ctx := context.Background()

	label, err := tr.Who(ctx, testToken)
	if err != nil || label != "@zmora_test_bot" {
		t.Fatalf("Who = %q, %v", label, err)
	}
	if _, err := tr.Who(ctx, "123456:wrong-token-that-is-long"); err == nil ||
		strings.Contains(err.Error(), "wrong-token") {
		t.Fatalf("a refused token must error without naming it: %v", err)
	}

	msgs, next, err := tr.Poll(ctx, testToken, 0)
	if err != nil || next != 5 || len(msgs) != 2 || msgs[0].Text != "hello" || msgs[1].Text != "second" {
		t.Fatalf("Poll = %+v, next %d, %v", msgs, next, err)
	}
	// The offset steps over what was filtered, so it is not seen again.
	if msgs, _, err = tr.Poll(ctx, testToken, next); err != nil || len(msgs) != 0 {
		t.Fatalf("Poll again = %+v, %v", msgs, err)
	}

	long := strings.Repeat("word ", 2000) // 10,000 chars, over Telegram's limit
	if err := tr.Send(ctx, testToken, "42", long); err != nil {
		t.Fatal(err)
	}
	if len(m.sent) < 3 {
		t.Fatalf("long text sent in %d parts", len(m.sent))
	}
	for _, s := range m.sent {
		if len([]rune(s)) > telegramMaxText {
			t.Fatalf("a part is %d chars, over the limit", len([]rune(s)))
		}
	}
}

func channelEngine(t *testing.T) (*Engine, *model.Router, string) {
	t.Helper()
	r, d := settings(t)
	e, err := Open(Config{DataDir: filepath.Join(d, "data"), Settings: r}, fake.Model{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	if err := r.SetChannel("ada", model.Channel{Kind: "telegram", Label: "@zmora_test_bot"}, testToken); err != nil {
		t.Fatal(err)
	}
	return e, r, d
}

func TestChannelPairingThenATurnAndItsAnswer(t *testing.T) {
	e, r, d := channelEngine(t)
	m := &mockTelegram{}
	srv := m.server(t)
	old := telegramBase
	telegramBase = srv.URL
	defer func() { telegramBase = old }()
	tr := telegram{base: srv.URL}
	ctx := context.Background()
	said := func(chat, text string) {
		e.channelSaid(ctx, "ada", "telegram", tr, testToken, channelIn{ChatID: chat, FromID: "99", Text: text})
	}

	// The token is with the keys, not in the config the page is built from.
	if b, _ := os.ReadFile(filepath.Join(d, "config.json")); strings.Contains(string(b), "good-token") {
		t.Fatal("the bot token is in config.json")
	}

	// Unpaired: no task, one plain refusal, and a repeat is throttled.
	said("42", "do something")
	said("42", "do something")
	if len(e.Tasks()) != 0 {
		t.Fatal("an unpaired sender made a task")
	}
	if len(m.sent) != 1 || !strings.Contains(m.sent[0], "not paired") {
		t.Fatalf("unpaired replies: %q", m.sent)
	}

	// A wrong code pairs nobody; the right one pairs this conversation once.
	said("42", "/pair XXXX-XXXX")
	if p, _ := r.Config().Person("ada"); p.Channels[0].Paired() {
		t.Fatal("a wrong code paired")
	}
	code := e.pair.make("ada", "telegram")
	said("42", "/pair "+strings.ToLower(code))
	p, _ := r.Config().Person("ada")
	if !p.Channels[0].Paired() || p.Channels[0].ChatID != "42" {
		t.Fatalf("after pairing: %+v", p.Channels[0])
	}
	if e.pair.use(code, "ada", "telegram") {
		t.Fatal("a pairing code worked twice")
	}
	// Another conversation cannot take the pairing over.
	said("43", "/pair "+e.pair.make("ada", "telegram"))
	if p, _ := r.Config().Person("ada"); p.Channels[0].ChatID != "42" {
		t.Fatal("a second conversation stole the pairing")
	}

	// A paired message is a chat turn, and the channel awaits its answer.
	said("42", "count the files")
	p, _ = r.Config().Person("ada")
	ch := p.Channels[0]
	if ch.Conversation == "" || ch.Awaiting == "" {
		t.Fatalf("no turn awaiting: %+v", ch)
	}
	turns := e.Conversation(ch.Conversation)
	if len(turns) != 1 || turns[0].Profile != "ada" || !turns[0].Spec.Chat {
		t.Fatalf("conversation: %+v", turns)
	}
	// While it runs, another message is told to wait, not queued as a turn.
	said("42", "and then this")
	if len(e.Conversation(ch.Conversation)) != 1 {
		t.Fatal("a second turn started while the first runs")
	}

	// Notices have a telegram place now, under the same choices.
	if _, ok := e.places(p)["telegram"]; !ok {
		t.Fatal("no telegram notice place for a paired channel")
	}

	// The finished answer goes back, once, and the awaiting clears.
	e.mu.Lock()
	task := e.tasks[ch.Awaiting]
	task.State = core.StateDone
	task.Result = &core.Completed{Summary: "There are 12 files."}
	e.tasks[ch.Awaiting] = task
	e.mu.Unlock()
	before := len(m.sent)
	e.deliverChannelReplies(ctx)
	e.deliverChannelReplies(ctx)
	if len(m.sent) != before+1 || m.sent[len(m.sent)-1] != "There are 12 files." {
		t.Fatalf("replies: %q", m.sent[before:])
	}
	if p, _ := r.Config().Person("ada"); p.Channels[0].Awaiting != "" {
		t.Fatal("awaiting not cleared after the answer")
	}

	// Removing the channel forgets the token with it.
	if err := r.RemoveChannel("ada", "telegram"); err != nil {
		t.Fatal(err)
	}
	if r.ChannelToken("ada", "telegram") != "" {
		t.Fatal("the token survived removal")
	}
	if b, _ := os.ReadFile(filepath.Join(d, "keys.json")); strings.Contains(string(b), "good-token") {
		t.Fatal("the token is still in keys.json after removal")
	}
}

func TestPairCodesAreBoundAndSingleUse(t *testing.T) {
	var codes pairCodes
	code := codes.make("ada", "telegram")
	if codes.use(code, "ben", "telegram") {
		t.Fatal("ada's code paired ben")
	}
	// Spent by the attempt, even the wrong person's.
	if codes.use(code, "ada", "telegram") {
		t.Fatal("a spent code worked")
	}
	code = codes.make("ada", "telegram")
	if !codes.use(strings.ReplaceAll(code, "-", " "), "ada", "telegram") {
		t.Fatal("the right code, typed with a space, refused")
	}
}

func TestChannelCardWaitsForPairing(t *testing.T) {
	e, r, _ := channelEngine(t)
	m := &mockTelegram{}
	srv := m.server(t)
	old := telegramBase
	telegramBase = srv.URL
	defer func() { telegramBase = old }()

	// Already paired is answered at once, with no card.
	if err := r.UpdateChannel("ada", "telegram", func(c *model.Channel) error {
		c.ChatID = "42"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	out, err := e.channelCardTool(context.Background(), core.Task{ID: "t1", Profile: "ada"},
		core.Call{CallID: "c1"}, "telegram", "")
	if err != nil || !strings.Contains(out, "already paired") {
		t.Fatalf("paired card tool: %q, %v", out, err)
	}

	// Unpaired: a card opens, pairing in the app completes the call.
	if err := r.UpdateChannel("ada", "telegram", func(c *model.Channel) error {
		c.ChatID = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	done := make(chan string, 1)
	go func() {
		out, err := e.channelCardTool(context.Background(), core.Task{ID: "t2", Profile: "ada"},
			core.Call{CallID: "c2"}, "telegram", "so notices reach you")
		if err != nil {
			done <- "error: " + err.Error()
			return
		}
		done <- out
	}()
	var cards []Card
	for range 100 {
		if cards = e.Cards("t2"); len(cards) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(cards) != 1 || cards[0].Kind != CardChannel || cards[0].Channel != "telegram" {
		t.Fatalf("open cards: %+v", cards)
	}
	code := e.pair.make("ada", "telegram")
	e.channelSaid(context.Background(), "ada", "telegram", telegram{base: srv.URL}, testToken,
		channelIn{ChatID: "42", FromID: "99", Text: "/pair " + code})
	if out := <-done; !strings.Contains(out, "is paired") {
		t.Fatalf("card tool after pairing: %q", out)
	}
}
