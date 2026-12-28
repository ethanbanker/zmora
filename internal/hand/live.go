package hand

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// What a running command has printed so far. Reading it only reads the file the
// command writes to: it never waits for the command and changes nothing. Nothing
// is done for it while nobody asks.

// MaxTail is the most of the end of an output that one answer holds.
const MaxTail = 16 << 10

// Tail is the end of the output of a call that is running now. Anything else,
// such as a call that ended, was never started or is of another task, is the
// empty Tail.
type Tail struct {
	Running bool   `json:"running"`
	Text    string `json:"text"`
	Before  int64  `json:"before"`  // bytes printed before Text
	Size    int64  `json:"size"`    // bytes kept; Text is the end of these
	Printed int64  `json:"printed"` // bytes printed in all, also past what is kept
	Started string `json:"started,omitempty"`
	Wrote   string `json:"wrote,omitempty"` // when it last printed something
}

// Cut says that the command printed more than is kept, so Text is not the end
// of what it printed.
func (t Tail) Cut() bool { return t.Printed > t.Size }

// tail reads the end of a running call's output. The task must be the call's own.
func (s *Server) tail(id, task string) Tail {
	if task == "" || !taskRE.MatchString(task) {
		return Tail{}
	}
	s.mu.Lock()
	l := s.calls[id]
	s.mu.Unlock()
	if l == nil || l.task != task {
		return Tail{}
	}
	f, err := os.Open(s.path(id, ".out"))
	if err != nil {
		return Tail{}
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Tail{}
	}
	t := Tail{Running: true, Size: fi.Size(), Started: l.started.UTC().Format(time.RFC3339Nano)}
	if l.out != nil {
		t.Printed = max(t.Size, l.out.printed.Load())
		if last := l.out.last.Load(); last > 0 {
			t.Wrote = time.Unix(0, last).UTC().Format(time.RFC3339Nano)
		}
	}
	if t.Size == 0 {
		return t
	}
	if t.Wrote == "" {
		t.Wrote = fi.ModTime().UTC().Format(time.RFC3339Nano)
	}
	t.Printed = max(t.Printed, t.Size)
	off := max(0, t.Size-MaxTail)
	b := make([]byte, t.Size-off)
	n, err := f.ReadAt(b, off)
	if err != nil && !errors.Is(err, io.EOF) {
		return t
	}
	var skip int
	t.Text, skip = cut(b[:n], off > 0)
	t.Before = off + int64(skip)
	return t
}

// cut makes a part of an output start where a line starts, or else at least
// where a character does, and end after its last whole character. It says how
// many bytes it left out at the start. A part that is the whole output from its
// first byte is not cut at the start.
func cut(b []byte, cutStart bool) (string, int) {
	skip := 0
	if cutStart {
		if i := bytes.IndexByte(b, '\n'); i >= 0 && i < len(b)-1 {
			skip = i + 1
		} else {
			for skip < len(b) && skip < utf8.UTFMax-1 && !utf8.RuneStart(b[skip]) {
				skip++
			}
		}
	}
	b = b[skip:]
	// The command may be in the middle of writing a character.
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if !utf8.FullRune(b[i:]) {
				b = b[:i]
			}
			break
		}
	}
	return strings.ToValidUTF8(string(b), "�"), skip
}

func (s *Server) tailRoute(mux *http.ServeMux, call func(http.ResponseWriter, *http.Request) (string, bool)) {
	mux.HandleFunc("GET /calls/{id}/tail", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := call(w, r); ok {
			reply(w, 200, s.tail(id, r.URL.Query().Get("task")))
		}
	})
}

// Tail asks for the end of what a running call of task has printed so far. A
// hand that does not know this request, or speaks another version, gives the
// empty Tail and no error: it only means there is nothing to show.
func (c *Client) Tail(ctx context.Context, id, task string) (Tail, error) {
	var t Tail
	err := c.do(ctx, "GET", "/calls/"+url.PathEscape(id)+"/tail?task="+url.QueryEscape(task), nil, &t)
	var never ErrNeverSeen
	var other ErrOtherVersion
	if errors.As(err, &never) || errors.As(err, &other) {
		return Tail{}, nil
	}
	if err != nil {
		return Tail{}, err
	}
	if !t.Running {
		return Tail{}, nil
	}
	if n := len(t.Text) - MaxTail; n > 0 { // a hand that does not keep to it
		t.Text, t.Before = strings.ToValidUTF8(t.Text[n:], ""), t.Before+int64(n)
	}
	return t, nil
}
