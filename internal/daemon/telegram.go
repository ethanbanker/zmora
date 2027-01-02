package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Telegram as a messaging channel, over the Bot API. Zmora long-polls
// getUpdates: every connection is outbound to api.telegram.org, so a home
// install needs no public address, no tunnel and no open port for this.
// The bot token is in the request path, so no error from here contains the
// address, the same rule as the webhook and Discord senders.

// telegramBase is where the Bot API lives. Tests point it at a local mock;
// nothing else may.
var telegramBase = "https://api.telegram.org"

const (
	telegramPollWait  = 25 // seconds the server holds a getUpdates open
	telegramMaxText   = 4096
	telegramChunkText = 3900 // under the limit, with room for a part marker
)

type telegram struct{ base string }

func telegramTransport() channelTransport { return telegram{base: telegramBase} }

func (telegram) Kind() string { return "telegram" }

type telegramReply struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description"`
	Result      json.RawMessage `json:"result"`
}

// call is one Bot API method. The token never appears in an error.
func (t telegram) call(ctx context.Context, token, method string, in any, out any) error {
	var body bytes.Buffer
	if in != nil {
		if err := json.NewEncoder(&body).Encode(in); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, "POST", t.base+"/bot"+token+"/"+method, &body)
	if err != nil {
		return errors.New("the Telegram address is not usable")
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: (telegramPollWait + 15) * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("it redirects elsewhere") }}
	res, err := client.Do(req)
	if err != nil {
		// The outer error names the address, and the address holds the token.
		return errors.New("Telegram could not be reached")
	}
	defer res.Body.Close()
	var reply telegramReply
	if err := json.NewDecoder(res.Body).Decode(&reply); err != nil {
		return fmt.Errorf("Telegram answered %d, in a shape not understood here", res.StatusCode)
	}
	if !reply.OK {
		switch res.StatusCode {
		case 401, 404:
			return errors.New("Telegram does not know that bot token. Copy it again from BotFather, whole")
		case 409:
			return errors.New("another program is already asking Telegram for this bot's messages, or a webhook is set on it. Stop that one, or make a new bot")
		case 429:
			return errChannelBusy
		}
		return fmt.Errorf("Telegram refused: %s", clipRunes(Visible(reply.Description), 200))
	}
	if out != nil {
		return json.Unmarshal(reply.Result, out)
	}
	return nil
}

// Who proves a token and says whose it is, as "@name", before it is saved.
func (t telegram) Who(ctx context.Context, token string) (string, error) {
	var me struct {
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
		IsBot     bool   `json:"is_bot"`
	}
	if err := t.call(ctx, token, "getMe", nil, &me); err != nil {
		return "", err
	}
	if !me.IsBot || me.Username == "" {
		return "", errors.New("that token is not a bot's")
	}
	return "@" + me.Username, nil
}

type telegramUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		MessageID int64  `json:"message_id"`
		Text      string `json:"text"`
		Chat      struct {
			ID   int64  `json:"id"`
			Type string `json:"type"`
		} `json:"chat"`
		From *struct {
			ID    int64 `json:"id"`
			IsBot bool  `json:"is_bot"`
		} `json:"from"`
	} `json:"message"`
}

// Poll asks for the next updates after offset and returns them with the
// offset to ask from next time. Only private text messages from a person
// are handed on; everything else (groups, other bots, stickers, edits) is
// stepped over, and the offset still moves past it.
func (t telegram) Poll(ctx context.Context, token string, offset int64) ([]channelIn, int64, error) {
	var updates []telegramUpdate
	err := t.call(ctx, token, "getUpdates", map[string]any{
		"offset": offset, "timeout": telegramPollWait, "allowed_updates": []string{"message"},
	}, &updates)
	if err != nil {
		return nil, offset, err
	}
	var out []channelIn
	next := offset
	for _, u := range updates {
		if u.UpdateID >= next {
			next = u.UpdateID + 1
		}
		m := u.Message
		if m == nil || m.Chat.Type != "private" || m.From == nil || m.From.IsBot || strings.TrimSpace(m.Text) == "" {
			continue
		}
		out = append(out, channelIn{
			ChatID: strconv.FormatInt(m.Chat.ID, 10),
			FromID: strconv.FormatInt(m.From.ID, 10),
			Text:   m.Text,
		})
	}
	return out, next, nil
}

// Send posts one message, in parts if it is long. Plain text only: model
// output must stay text, with no markup a person did not ask for.
func (t telegram) Send(ctx context.Context, token, chatID, text string) error {
	id, err := strconv.ParseInt(chatID, 10, 64)
	if err != nil {
		return errors.New("that Telegram chat is not known here")
	}
	parts := chunkText(Visible(strings.TrimSpace(text)), telegramChunkText)
	if len(parts) == 0 {
		return nil
	}
	for i, part := range parts {
		if len(parts) > 1 {
			part = fmt.Sprintf("(%d/%d) %s", i+1, len(parts), part)
		}
		err := t.call(ctx, token, "sendMessage", map[string]any{
			"chat_id": id, "text": part, "disable_web_page_preview": true,
		}, nil)
		if err != nil {
			return err
		}
	}
	return nil
}

// chunkText splits on paragraph, then line, then space boundaries where it
// can, so a long answer arrives readable rather than cut mid-word.
func chunkText(text string, most int) []string {
	var out []string
	for len([]rune(text)) > most {
		rs := []rune(text)
		cut := -1
		for _, sep := range []string{"\n\n", "\n", " "} {
			if i := strings.LastIndex(string(rs[:most]), sep); i > most/2 {
				cut = len([]rune(string(rs[:most])[:i]))
				break
			}
		}
		if cut < 0 {
			cut = most
		}
		out = append(out, strings.TrimSpace(string(rs[:cut])))
		text = strings.TrimSpace(string(rs[cut:]))
	}
	if text != "" {
		out = append(out, text)
	}
	return out
}
