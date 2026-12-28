package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/daemon"
	"zmora/internal/hand"
)

// watch follows a task until it needs nobody: each step as it is recorded, and
// what a running command prints. All of it passes daemon.Visible, so what a
// command prints cannot move the cursor, clear the screen or set the title of the
// terminal of who follows it.
func watch(w io.Writer, data, id string, every time.Duration) error {
	var t core.Task
	if err := call(data, "GET", "/tasks/"+url.PathEscape(id), nil, &t); err != nil {
		return err
	}
	f := follower{w: w, live: map[string]bool{}}
	for {
		// The task first: the steps read after it include all that led to its state.
		if err := call(data, "GET", "/tasks/"+url.PathEscape(t.ID), nil, &t); err != nil {
			return err
		}
		var evs []core.Event
		if err := call(data, "GET", "/events?task="+url.QueryEscape(t.ID)+"&after="+strconv.FormatInt(f.after, 10), nil, &evs); err != nil {
			return err
		}
		for _, ev := range evs {
			f.event(ev)
		}
		if core.Settled(t) {
			printTask(t)
			return nil
		}
		var l daemon.APILive
		if err := call(data, "GET", "/tasks/"+url.PathEscape(t.ID)+"/live", nil, &l); err != nil {
			return err
		}
		f.output(l)
		time.Sleep(every)
	}
}

type follower struct {
	w     io.Writer
	after int64
	call  string          // whose output was printed last
	upto  int64           // where in that output the printing stopped
	live  map[string]bool // calls whose output was printed while they ran
	away  bool            // the hand did not answer, and that was said
	open  bool            // the last thing printed did not end its line
}

func (f *follower) say(format string, a ...any) {
	fmt.Fprintf(f.w, format, a...)
}

func (f *follower) event(ev core.Event) {
	f.after = ev.Seq
	at := ev.TS
	if len(at) >= 19 {
		at = at[11:19]
	}
	switch ev.Type {
	case core.EvToolRequested:
		var p core.ToolRequested
		json.Unmarshal(ev.Payload, &p)
		f.say("%s runs %s: %s\n", at, daemon.Visible(p.Tool), daemon.Visible(string(p.Input)))
	case core.EvToolFinished:
		var p core.ToolFinished
		json.Unmarshal(ev.Payload, &p)
		f.endLine()
		if !f.live[p.CallID] {
			f.say("%s", daemon.Visible(p.Output))
			f.open = p.Output != "" && !strings.HasSuffix(p.Output, "\n")
			f.endLine()
		} else if p.CallID == f.call && p.OutputSize > f.upto {
			f.rest(p)
		}
		f.say("%s ended: %s, exit code %d\n", at, daemon.Visible(p.State), p.ExitCode)
	default:
		f.say("%s %s\n", at, daemon.Visible(ev.Type))
	}
}

// rest prints what a command printed after the last look, since why it failed is
// mostly in its last lines.
func (f *follower) rest(p core.ToolFinished) {
	text := p.Output
	if p.Artifact != "" {
		b, err := os.ReadFile(p.Artifact)
		if err != nil {
			f.say("[it printed %d bytes more before it ended; the task page has its result]\n", p.OutputSize-f.upto)
			return
		}
		text = string(b)
	}
	// Of a very long output only the end is given back.
	from := int(max(0, f.upto-max(0, p.OutputSize-hand.MaxOutput)))
	from = min(max(from, len(text)-hand.MaxTail), len(text))
	for from < len(text) && !utf8.RuneStart(text[from]) {
		from++
	}
	if left := p.OutputSize - f.upto - int64(len(text)-from); left > 0 {
		f.say("[... %d bytes left out ...]\n", left)
	}
	f.say("%s", daemon.Visible(text[from:]))
	f.open = !strings.HasSuffix(text[from:], "\n")
	f.endLine()
}

func (f *follower) endLine() {
	if f.open {
		f.say("\n")
		f.open = false
	}
}

// output prints what was not printed yet of a running command's output.
func (f *follower) output(l daemon.APILive) {
	switch l.State {
	case daemon.LiveAway:
		if !f.away {
			f.endLine()
			f.say("[the part that runs commands does not answer just now]\n")
		}
		f.away = true
		return
	case daemon.LiveRunning:
		f.away = false
	default:
		return
	}
	if l.CallID != f.call {
		f.call, f.upto = l.CallID, 0
	}
	text := l.Text
	if l.Before > f.upto {
		f.endLine()
		if f.upto > 0 || l.Before > 0 {
			f.say("[... %d bytes left out ...]\n", l.Before-f.upto)
		}
	} else {
		// Where the output was not valid UTF-8 this place can be off by a few bytes.
		skip := min(int(f.upto-l.Before), len(text))
		for skip < len(text) && !utf8.RuneStart(text[skip]) {
			skip++
		}
		text = text[skip:]
	}
	f.upto = max(f.upto, l.Before+int64(len(l.Text)))
	if text == "" {
		return
	}
	f.live[l.CallID] = true
	f.say("%s", daemon.Visible(text))
	f.open = !strings.HasSuffix(text, "\n")
}
