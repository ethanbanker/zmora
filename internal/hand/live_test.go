package hand

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCutStartsAtALineOrACharacter(t *testing.T) {
	for _, c := range []struct {
		in       string
		cutStart bool
		want     string
		skip     int
	}{
		{"whole\noutput\n", false, "whole\noutput\n", 0},
		{"rt of a line\nnext\nlast", true, "next\nlast", 13},
		{"\xa9t\xc3\xa9", true, "té", 1},          // no line: at a character
		{"\x80\x80\x80\x80x", true, "�" + "x", 3}, // never more than a character's worth
		{"long line\n", true, "long line\n", 0},   // the only newline ends it
		{"ab\xe2\x82", false, "ab", 0},            // half a character is still being written
		{"a\xffb\n", false, "a�b\n", 0},
	} {
		got, skip := cut([]byte(c.in), c.cutStart)
		if got != c.want || skip != c.skip {
			t.Errorf("cut(%q, %v) = %q, %d; want %q, %d", c.in, c.cutStart, got, skip, c.want, c.skip)
		}
	}
}

// fakeRunning is a server with one call that runs as far as tail can tell.
func fakeRunning(t testing.TB, out []byte, size int64) (*Server, string) {
	d := t.TempDir()
	os.MkdirAll(filepath.Join(d, "calls"), 0o700)
	id := strings.Repeat("a", 32)
	s := &Server{state: d, token: "tok", ledger: "l", calls: map[string]*live{id: {task: "t1", started: time.Now().Add(-time.Minute)}}}
	f, err := os.Create(s.path(id, ".out"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := f.Truncate(size - int64(len(out))); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteAt(out, size-int64(len(out))); err != nil {
		t.Fatal(err)
	}
	return s, id
}

func TestTailOfAHundredMegabyteLine(t *testing.T) {
	end := []byte(strings.Repeat("é", 20000) + "\x1b]0;title\x07")
	s, id := fakeRunning(t, end, 100<<20)
	tl := s.tail(id, "t1")
	if !tl.Running || tl.Size != 100<<20 || len(tl.Text) > MaxTail || !utf8.ValidString(tl.Text) || !strings.HasSuffix(tl.Text, "\x07") {
		t.Fatalf("running %v, size %d, %d bytes, valid %v", tl.Running, tl.Size, len(tl.Text), utf8.ValidString(tl.Text))
	}
	if tl.Before+int64(len(tl.Text)) != tl.Size || tl.Started == "" || tl.Wrote == "" {
		t.Fatalf("before %d + %d != %d; %q %q", tl.Before, len(tl.Text), tl.Size, tl.Started, tl.Wrote)
	}
	// Past what the hand keeps, it says so, and when the command last printed.
	w := &cappedWriter{}
	w.printed.Store(300 << 20)
	w.last.Store(time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).UnixNano())
	s.calls[id].out = w
	if got := s.tail(id, "t1"); !got.Cut() || got.Printed != 300<<20 || got.Wrote != "2030-01-02T03:04:05Z" || got.Text != tl.Text {
		t.Fatalf("%v %d %q", got.Cut(), got.Printed, got.Wrote)
	}
	if got := s.tail(id, "t2"); got.Running || got.Text != "" {
		t.Fatal("another task sees it")
	}
	if got := s.tail(id, ""); got.Running {
		t.Fatal("a request without a task sees it")
	}
	if got := s.tail(strings.Repeat("b", 32), "t1"); got.Running {
		t.Fatal("a call that is not running has output")
	}
}

// Measured: what one look costs with an output file of 100 MB.
func BenchmarkTail100MB(b *testing.B) {
	s, id := fakeRunning(b, []byte(strings.Repeat("line of output\n", 2000)), 100<<20)
	b.ResetTimer()
	for range b.N {
		if s.tail(id, "t1").Text == "" {
			b.Fatal("nothing")
		}
	}
}

func TestTailOfARunningCommand(t *testing.T) {
	b := newBench(t, nil)
	ctx := context.Background()
	req := NewRequest("shell", "work", nil, json.RawMessage(`{"command":"seq 1 5000; sleep 30"}`))
	req.Task = "t1"
	id := strings.Repeat("c", 32)
	if _, err := b.c.Start(ctx, id, req); err != nil {
		t.Fatal(err)
	}
	var tl Tail
	for end := time.Now().Add(20 * time.Second); !strings.HasSuffix(tl.Text, "\n5000\n"); time.Sleep(20 * time.Millisecond) {
		var err error
		if tl, err = b.c.Tail(ctx, id, "t1"); err != nil || time.Now().After(end) {
			t.Fatalf("%v: %+v", err, tl)
		}
	}
	// 5000 lines are 23893 bytes: the last 16 kB, from the start of a line.
	if tl.Size != 23893 || tl.Printed != tl.Size || tl.Cut() || tl.Wrote == "" || tl.Before == 0 || tl.Before+int64(len(tl.Text)) != tl.Size || len(tl.Text) > MaxTail || tl.Started == "" {
		t.Fatalf("%d %d %d %q", tl.Size, tl.Before, len(tl.Text), tl.Started)
	}
	if first, _, _ := strings.Cut(tl.Text, "\n"); len(first) != 4 {
		t.Fatalf("does not start with a whole line: %q", first)
	}
	record := func() string { s, _ := os.ReadFile(filepath.Join(b.state, "calls", id+".json")); return string(s) }
	was := record()
	for _, task := range []string{"t2", "", "../t1"} {
		if got, err := b.c.Tail(ctx, id, task); err != nil || got.Running || got.Text != "" {
			t.Fatalf("task %q: %v %+v", task, err, got)
		}
	}
	if got, err := b.c.Tail(ctx, strings.Repeat("d", 32), "t1"); err != nil || got.Running {
		t.Fatalf("never started: %v %+v", err, got)
	}
	if record() != was {
		t.Fatal("looking changed the record")
	}
	if st, _ := b.c.Get(ctx, id); st.State != Running {
		t.Fatalf("looking ended it: %s", st.State)
	}
	b.c.Stop(ctx, id, "enough")
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if st, _ := b.c.Get(ctx, id); st.State != Running {
			break
		} else if time.Now().After(end) {
			t.Fatal("still running")
		}
	}
	if got, err := b.c.Tail(ctx, id, "t1"); err != nil || got.Running || got.Text != "" {
		t.Fatalf("ended: %v %+v", err, got)
	}
}

// A hand of an older version does not know the request.
func TestAnOlderHandGivesNoLiveOutput(t *testing.T) {
	for _, v := range []string{version, "5"} {
		old := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set(ledgerHeader, "old")
			w.Header().Set(versionHeader, v)
			http.NotFound(w, r)
		}))
		got, err := NewClient(old.URL, "tok").Tail(context.Background(), strings.Repeat("a", 32), "t1")
		old.Close()
		if err != nil || got.Running {
			t.Fatalf("version %s: %v %+v", v, err, got)
		}
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	if _, err := NewClient(gone.URL, "tok").Tail(context.Background(), strings.Repeat("a", 32), "t1"); err == nil {
		t.Fatal("a hand that does not answer looks like one with nothing to show")
	}
}
