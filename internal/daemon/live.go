package daemon

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
)

// Live output is what a running command has printed so far. It is asked of the
// hand when somebody looks and is never kept: the log, the task and its result
// are the same whether anybody looked or not.

const (
	liveFresh   = time.Second     // all who look within this share one read
	liveReaders = 4               // reads of the hand at once, for all commands
	liveWait    = 2 * time.Second // the most one read may take
	liveForget  = time.Minute
)

// What a person is told about a running command's output.
const (
	LiveRunning = "running"
	LiveNone    = "none"        // it runs no command of the hand now
	LiveAway    = "unreachable" // the hand does not answer
	LiveBusy    = "busy"        // too many reads at once; try again soon
)

// LiveOutput is the end of the output of the command a task runs now.
type LiveOutput struct {
	TaskID, CallID string
	State          string
	Stopping       bool // the task was ended, or everything was stopped
	hand.Tail
}

var errLiveBusy = errors.New("too many reads of live output at once")

// liveReads lets everybody who looks at one command within liveFresh share one
// read of the hand, and holds the reads at once to liveReaders. Nobody waits for
// a slot: without one, the last answer is given again, or none.
type liveReads struct {
	mu    sync.Mutex
	reads map[string]*liveRead
	busy  int
}

type liveRead struct {
	done chan struct{}
	at   time.Time // when it was answered; zero while it is asked
	tail hand.Tail
	err  error
}

func (c *liveReads) get(ctx context.Context, key string, read func(context.Context) (hand.Tail, error)) (hand.Tail, error) {
	c.mu.Lock()
	if c.reads == nil {
		c.reads = map[string]*liveRead{}
	}
	r := c.reads[key]
	if r != nil && (r.at.IsZero() || time.Since(r.at) < liveFresh) {
		c.mu.Unlock()
		select {
		case <-r.done:
			return r.tail, r.err
		case <-ctx.Done():
			return hand.Tail{}, ctx.Err()
		}
	}
	if c.busy >= liveReaders {
		c.mu.Unlock()
		if r != nil {
			return r.tail, r.err
		}
		return hand.Tail{}, errLiveBusy
	}
	c.busy++
	next := &liveRead{done: make(chan struct{})}
	c.reads[key] = next
	c.mu.Unlock()

	// Not the asker's context: others may be waiting for this answer.
	rctx, cancel := context.WithTimeout(context.Background(), liveWait)
	next.tail, next.err = read(rctx)
	cancel()

	c.mu.Lock()
	next.at = time.Now()
	c.busy--
	for k, x := range c.reads {
		if !x.at.IsZero() && time.Since(x.at) > liveForget {
			delete(c.reads, k)
		}
	}
	c.mu.Unlock()
	close(next.done)
	return next.tail, next.err
}

// runningCall is the command of the hand that a task has started and that has not
// ended as far as the log knows.
func runningCall(t core.Task) (core.Call, bool) {
	for i := len(t.Steps) - 1; i >= 0; i-- {
		for _, c := range t.Steps[i].Calls() {
			if c != nil && c.State == core.CallStarted && !core.IsInside(c.Tool) {
				return *c, true
			}
		}
		if t.Steps[i].Call != nil {
			return *t.Steps[i].Call, false
		}
	}
	return core.Call{}, false
}

// Live asks the hand what the command the task runs now has printed so far. It
// is nil when the task runs none, or the hand says that command has ended. The
// caller must have checked that the person may see the task.
func (e *Engine) Live(ctx context.Context, t core.Task) *LiveOutput {
	c, ok := runningCall(t)
	if !ok {
		return nil
	}
	tl, err := e.live.get(ctx, t.ID+"/"+c.CallID, func(ctx context.Context) (hand.Tail, error) {
		h, err := e.handByID(t.Spec.Hand)
		if err != nil {
			return hand.Tail{}, err
		}
		return h.Client.Tail(ctx, c.CallID, t.ID)
	})
	out := &LiveOutput{TaskID: t.ID, CallID: c.CallID, State: LiveRunning, Tail: tl,
		Stopping: t.State == core.StateKilled || e.Halted() != nil}
	switch {
	case errors.Is(err, errLiveBusy):
		out.State = LiveBusy
	case ctx.Err() != nil:
		return nil
	case err != nil:
		out.State = LiveAway
	case !tl.Running:
		return nil
	}
	return out
}

// APILive is live output as a program sees it.
type APILive struct {
	State    string `json:"state"` // running, none, unreachable or busy
	CallID   string `json:"call_id,omitempty"`
	Text     string `json:"text"`
	Before   int64  `json:"before"`  // bytes printed before text
	Kept     int64  `json:"kept"`    // bytes kept; text is the end of these
	Printed  int64  `json:"printed"` // bytes printed in all
	Started  string `json:"started,omitempty"`
	Last     string `json:"last_printed,omitempty"` // when it last printed something
	Stopping bool   `json:"stopping,omitempty"`
}

func apiLive(l *LiveOutput) APILive {
	if l == nil {
		return APILive{State: LiveNone}
	}
	return APILive{State: l.State, CallID: l.CallID, Text: l.Text, Before: l.Before, Kept: l.Size, Printed: l.Printed, Started: l.Started, Last: l.Wrote, Stopping: l.Stopping}
}

// liveRoutes: the part of a task page that shows live output, and the same for
// programs with a key. Who may see the task is checked on every request.
func (s *web) liveRoutes() {
	s.mux.HandleFunc("GET /tasks/{id}/live", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.theirs(r)
		if err != nil {
			s.message(w, r, 404, "Not found", "There is no such task.")
			return
		}
		var b strings.Builder
		if l := s.e.Live(r.Context(), t); l != nil {
			if err := uiPages.ExecuteTemplate(&b, "ui-tail", l); err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write([]byte(b.String()))
	})
	s.api.HandleFunc("GET /api/v1/tasks/{id}/live", func(w http.ResponseWriter, r *http.Request) {
		if t, err := s.theirs(r); err != nil {
			refuse(w, 404, errNoTask.Error())
		} else {
			reply(w, 200, apiLive(s.e.Live(r.Context(), t)))
		}
	})
}

// liveAPI is the same on the socket of this machine's user, for zmora watch.
func (e *Engine) liveAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /tasks/{id}/live", func(w http.ResponseWriter, r *http.Request) {
		if t, ok := e.Task(r.PathValue("id")); ok {
			reply(w, 200, apiLive(e.Live(r.Context(), t)))
		} else {
			refuse(w, 404, "unknown task")
		}
	})
}
