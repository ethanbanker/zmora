package daemon

import (
	"fmt"
	"slices"
	"time"

	"zmora/internal/core"
)

// Blocked on a card, said out loud. A card wait used to leave the task reading
// "working" to every seat: an agent watching could not tell a five-minute wait
// on its person from work. Now a task with an open card reads needs_person
// with the card named, on the platform view, task lists and timelines alike,
// and waiting on it returns at once instead of holding the watcher.

func ago(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// blockedOn names the open card a task is waiting on, or "" when it is not.
func (e *Engine) blockedOn(t core.Task) string {
	cards := e.Cards(t.ID)
	if len(cards) == 0 || t.Terminal() {
		return ""
	}
	x := cards[0]
	note := fmt.Sprintf("Blocked on a card for %s: %s", t.Profile, x.Title)
	if x.Text != "" {
		note += " — " + core.Ends(x.Text, 200)
	}
	note += " (open " + ago(time.Since(x.Shown))
	if !x.Expires.IsZero() {
		if left := time.Until(x.Expires); left > 0 {
			note += ", closes in " + ago(left)
		} else {
			note += ", closing now"
		}
	}
	return note + "; only " + t.Profile + " or an owner can answer it, in the chat — an agent cannot)"
}

// outsideOf is outside(), plus the card a task is blocked on.
func (e *Engine) outsideOf(t core.Task) (state, note string) {
	blocked := e.blockedOn(t)
	if blocked == "" {
		return outside(t)
	}
	state, note = outside(t)
	if state == asksPerson && note != "" {
		return asksPerson, blocked + " It also wants a yes: " + note
	}
	return asksPerson, blocked
}

func (e *Engine) agentTaskOf(t core.Task) AgentTask {
	x := agentTask(t)
	if blocked := e.blockedOn(t); blocked != "" {
		x.Status, x.Note, x.BlockedOn = asksPerson, blocked, blocked
	}
	return x
}

func (e *Engine) apiTaskOf(t core.Task) APITask {
	x := apiTask(t)
	if blocked := e.blockedOn(t); blocked != "" {
		x.Status, x.Note, x.BlockedOn = asksPerson, blocked, blocked
	}
	return x
}

func (e *Engine) taskTextOf(t core.Task) string {
	x := e.agentTaskOf(t)
	s := fmt.Sprintf("%s: %s", x.ID, replaceUnderscores(x.Status))
	if x.Note != "" {
		s += "\n" + x.Note
	}
	if x.Summary != "" {
		s += "\n" + x.Summary
	}
	for i, f := range x.Files {
		s += fmt.Sprintf("\nfile %d: %s", i, f)
	}
	return s + fmt.Sprintf("\nused $%.3f", x.CostUSD)
}

func replaceUnderscores(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c == '_' {
			out[i] = ' '
		}
	}
	return string(out)
}

// busyOf is busy(), except a task blocked on a card is not busy: whoever is
// waiting on it hears needs_person at once, not after the card's window.
func (e *Engine) busyOf(t core.Task) bool {
	if e.blockedOn(t) != "" {
		return false
	}
	st, _ := outside(t)
	return st == "working" || st == "queued"
}

type blockedCard struct {
	Task    string `json:"task_id"`
	Profile string `json:"profile"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Note    string `json:"note"`
	Since   string `json:"since"`
	Expires string `json:"expires,omitempty"`
}

// blockedCards lists open cards for the platform view: a person's own, or
// everyone's for an owner. Capped, oldest first.
func (e *Engine) blockedCards(person string, owner bool) []blockedCard {
	e.cardMu.Lock()
	var cards []Card
	for _, x := range e.cards {
		cards = append(cards, *x)
	}
	e.cardMu.Unlock()
	slices.SortFunc(cards, func(a, b Card) int { return a.Shown.Compare(b.Shown) })
	var out []blockedCard
	for _, x := range cards {
		t, ok := e.Task(x.Task)
		if !ok || t.Terminal() || !owner && t.Profile != person {
			continue
		}
		b := blockedCard{Task: x.Task, Profile: t.Profile, Kind: x.Kind, Title: x.Title,
			Note: e.blockedOn(t), Since: stamp(x.Shown)}
		if !x.Expires.IsZero() {
			b.Expires = stamp(x.Expires)
		}
		out = append(out, b)
		if len(out) >= 20 {
			break
		}
	}
	return out
}
