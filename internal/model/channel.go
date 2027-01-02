package model

import (
	"errors"
	"slices"
	"strings"
)

// Messaging channels: a person talks to Zmora from an app they already have
// (Telegram first), and notices can go there too. A channel is harness-level,
// not an account a model can call: the credential (a bot token) is with the
// keys, never in a task, a brief or a model. What is kept here is only what
// the page may show and what the poller needs to not replay messages.
//
// A channel is paired to exactly one private conversation in that app. The
// pairing is made with a one-time code shown in Zmora and typed in the app,
// so whoever holds the app account is who Zmora answers as. Group
// conversations are never paired: anyone in a group would speak as the
// person.

// ChannelKind is a messaging app Zmora knows how to talk to. Adding one is a
// transport in the daemon plus an entry here; pairing, conversations,
// notices and the setup page are shared.
type ChannelKind struct {
	ID, Name string
	// Get is where a person makes the credential, Where is what to do there.
	Get, Where string
	// Credential is what the form asks for, in the person's words.
	Credential string
}

var ChannelKinds = []ChannelKind{
	{ID: "telegram", Name: "Telegram",
		Get:        "https://t.me/BotFather",
		Where:      "Open BotFather in Telegram, send /newbot, pick a name and a username ending in bot. It gives you a token. Paste that token here; it is tried before it is saved and never shown again. No public address is needed: Zmora asks Telegram for new messages itself, so nothing has to reach this machine from outside.",
		Credential: "Bot token from BotFather"},
}

func ChannelKindOf(id string) (ChannelKind, bool) {
	for _, k := range ChannelKinds {
		if k.ID == id {
			return k, true
		}
	}
	return ChannelKind{}, false
}

// Channel is one person's connection to one messaging app.
type Channel struct {
	Kind string `json:"kind"`
	// Label is who the credential belongs to there, such as the bot's
	// username, as the service itself reported it. Safe to show.
	Label string `json:"label,omitempty"`
	// ChatID is the paired private conversation. Empty until paired: a
	// credential alone answers nobody.
	ChatID string `json:"chat_id,omitempty"`
	// Conversation is the Zmora conversation this channel continues.
	Conversation string `json:"conversation,omitempty"`
	// Awaiting is the turn whose answer still has to be sent back.
	Awaiting string `json:"awaiting,omitempty"`
	// Noted is the awaiting turn already told about as waiting for a
	// yes or no, so it is said once.
	Noted string `json:"noted,omitempty"`
	// Offset is the next update the service should hand over. Kept so a
	// restart does not answer old messages again.
	Offset int64 `json:"offset,omitempty"`
	// Since is the last event before it was set.
	Since int64 `json:"since,omitempty"`
}

func (c Channel) Paired() bool { return c.ChatID != "" }

func (c Channel) check() error {
	if _, ok := ChannelKindOf(c.Kind); !ok {
		return errors.New("there is no such messaging app: " + c.Kind)
	}
	if len(c.Label) > 80 || len(c.ChatID) > 64 {
		return errors.New("that channel name is too long")
	}
	return nil
}

// ChannelOf is a person's channel of a kind, if they set one up.
func (p Person) ChannelOf(kind string) (Channel, bool) {
	for _, c := range p.Channels {
		if c.Kind == kind {
			return c, true
		}
	}
	return Channel{}, false
}

const channelKey = "channel:" // and kind, a colon, and the person

func channelSecretID(kind, person string) string { return channelKey + kind + ":" + person }

// channelKeeps says if a secret of this file is still used, and if it is one.
func channelKeeps(c Config, id string) (keep, is bool) {
	rest, ok := strings.CutPrefix(id, channelKey)
	if !ok {
		return false, false
	}
	kind, person, ok := strings.Cut(rest, ":")
	if !ok {
		return false, true
	}
	p, found := c.Person(person)
	if !found {
		return false, true
	}
	_, has := p.ChannelOf(kind)
	return has, true
}

// ChannelToken is the credential for a person's channel, or nothing. It is a
// secret: whoever has it can speak as the bot.
func (r *Router) ChannelToken(person, kind string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.secrets[channelSecretID(kind, person)]
}

// SetChannel stores a channel and its credential together, replacing any of
// the same kind. An empty token keeps the credential already stored, which
// is how pairing and offset updates go through UpdateChannel instead.
func (r *Router) SetChannel(person string, ch Channel, token string) error {
	if err := ch.check(); err != nil {
		return err
	}
	if token != "" && (len(token) < 20 || strings.ContainsAny(token, " \t\r\n")) {
		return errors.New("that does not look like a bot token")
	}
	keys := map[string]string{}
	if token != "" {
		keys[channelSecretID(ch.Kind, person)] = token
	}
	return r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		channels := slices.Clone(c.People[i].Channels)
		if j := slices.IndexFunc(channels, func(x Channel) bool { return x.Kind == ch.Kind }); j >= 0 {
			channels[j] = ch
		} else {
			channels = append(channels, ch)
		}
		c.People[i].Channels = channels
		return nil
	}, keys)
}

// UpdateChannel changes one channel in place. It is a no-op error if the
// channel is gone, so a poller racing a disconnect stops quietly.
func (r *Router) UpdateChannel(person, kind string, change func(*Channel) error) error {
	return r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		j := slices.IndexFunc(c.People[i].Channels, func(x Channel) bool { return x.Kind == kind })
		if j < 0 {
			return errors.New("that channel is not set up any more")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Channels = slices.Clone(c.People[i].Channels)
		return change(&c.People[i].Channels[j])
	}, nil)
}

// RemoveChannel takes a channel and its credential away.
func (r *Router) RemoveChannel(person, kind string) error {
	return r.Update(func(c *Config) error {
		i := slices.IndexFunc(c.People, func(p Person) bool { return p.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Channels = slices.DeleteFunc(slices.Clone(c.People[i].Channels),
			func(x Channel) bool { return x.Kind == kind })
		return nil
	}, map[string]string{channelSecretID(kind, person): ""})
}
