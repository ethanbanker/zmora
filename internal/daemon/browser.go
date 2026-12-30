package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"zmora/internal/core"
	"zmora/internal/hand"
)

// The browser of a task, as its person sees it: they watch, take it over, and give it
// back. The hand has the browser; nothing it shows is kept. See docs/DISPLAY.md.

// usesBrowser: it has opened one, or asked to do something in one.
func usesBrowser(t core.Task) bool {
	for _, s := range t.Steps {
		for _, c := range s.Calls() {
			if c != nil && core.IsBrowser(c.Command) {
				return true
			}
		}
	}
	return false
}

// browserKey names the browser of a task: one per person per hand, so their
// sign-ins persist across conversations and tasks. The profile on the hand is
// keyed by this; another person's key never collides with it.
func (e *Engine) browserKey(t core.Task) string {
	sum := sha256.Sum256([]byte(t.Profile + "\x00" + t.Spec.Hand + "\x00" + t.Spec.ByKey))
	return "p_" + hex.EncodeToString(sum[:14])
}

// browsing is the task that has the browser now. In a conversation that is the newest part
// that has not ended, whichever one the page was opened from.
func (e *Engine) browsing(t core.Task) core.Task {
	if t.Spec.Chat {
		key := e.browserKey(t)
		turns := e.Conversation(t.ID)
		for i := len(turns) - 1; i >= 0; i-- {
			if !turns[i].Terminal() && e.browserKey(turns[i]) == key {
				return turns[i]
			}
		}
	}
	return t
}

// endBrowser closes the browser of a task that has ended.
func (e *Engine) endBrowser(t core.Task) {
	if h, err := e.handByID(t.Spec.Hand); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h.Client.UseBrowser(ctx, e.browserKey(t), hand.BrowserInput{Do: "close"}) // it closes by itself after a while
	}
}

var errNotTheirs = errors.New("only the person a task works for can see or use its browser: they may be signed in there")

// useBrowser does what a person asks of a task's browser.
func (e *Engine) useBrowser(ctx context.Context, t core.Task, by string, in hand.BrowserInput) (hand.BrowserState, error) {
	h, err := e.handByID(t.Spec.Hand)
	if err != nil {
		return hand.BrowserState{}, err
	}
	if err := e.mayUse(t.Profile, h); err != nil {
		return hand.BrowserState{}, err
	}
	key := e.browserKey(t)
	t = e.browsing(t)
	done := in.Do == "done"
	if done {
		in.Do = "give"
	}
	if in.Do == "take" || in.Do == "give" {
		was, err := h.Client.Browser(ctx, key)
		if err != nil {
			return was, err
		} else if !was.Open {
			return was, errors.New("the browser is not open any more")
		}
		// Written down first: from here on it may show what is private to them. Between two
		// messages there is no task to write it to; every later one asks as if it was.
		if now := in.Do == "take"; now != was.Held && !t.Terminal() {
			typ := core.EvBrowserGiven
			if now {
				typ = core.EvBrowserTaken
			}
			if err := e.commit(typ, t.Profile, t.ID, core.BrowserTaken{By: by, Browser: key}); err != nil {
				return was, err
			}
		}
	}
	st, err := h.Client.UseBrowser(ctx, key, in)
	if err == nil && done {
		err = e.resolve(ctx, t.ID, core.Resolved{Decision: core.ResolveRetry, By: by, Note: "Done in the browser. It is yours again, so look at the page."}, func(now core.Task) error {
			if browserQuestion(now) == "" {
				return errGone
			}
			return nil
		})
	}
	return st, err
}

// browserQuestion is what a task asked before it stopped, if it has a browser.
func browserQuestion(t core.Task) string {
	if t.State == core.StateBlocked && t.Reason == core.ReasonWorker && usesBrowser(t) {
		return t.Detail
	}
	return ""
}

// BrowserPage is the browser of a task, to watch or to use.
type BrowserPage struct {
	Shell
	T        core.Task
	Chat     string // the conversation it is in, if any
	Question string // what the task waits to hear
}

// watched is the task whose browser is asked for, if this is its person.
func (s *web) watched(r *http.Request) (core.Task, int, error) {
	t, err := s.theirs(r)
	if err != nil {
		return t, 404, err
	}
	me := viewer(r)
	if _, known := s.e.cfg.Settings.Config().Person(t.Profile); me.Name != t.Profile && (known || !me.Owner) {
		return t, 403, errNotTheirs
	}
	return t, 0, nil
}

func (s *web) browserRoutes() {
	s.mux.HandleFunc("GET /tasks/{id}/browser", func(w http.ResponseWriter, r *http.Request) {
		t, code, err := s.watched(r)
		if err != nil {
			s.message(w, r, code, "Not shown", uiSentence(err.Error()))
			return
		}
		put(w, 200, BrowserPage{Shell: s.shell(s.scope(r), "Browser"), T: t, Chat: s.chatOf(t), Question: browserQuestion(s.e.browsing(t))})
	})
	s.mux.HandleFunc("GET /tasks/{id}/browser/state", func(w http.ResponseWriter, r *http.Request) {
		t, code, err := s.watched(r)
		if err != nil {
			refuse(w, code, err.Error())
			return
		}
		h, err := s.e.handByID(t.Spec.Hand)
		if err == nil {
			err = s.e.mayUse(t.Profile, h)
		}
		if err != nil {
			refuse(w, 409, err.Error())
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 6*time.Second)
		defer cancel()
		st, err := h.Client.Browser(ctx, s.e.browserKey(t))
		if err != nil {
			refuse(w, 502, "the machine it is on does not answer")
			return
		}
		st.URL, st.Title = Visible(st.URL), Visible(st.Title)
		if st.Dialog != nil {
			st.Dialog.Text = Visible(st.Dialog.Text)
		}
		reply(w, 200, struct {
			hand.BrowserState
			Question string `json:"question,omitempty"`
		}{st, Visible(browserQuestion(s.e.browsing(t)))})
	})
	s.mux.HandleFunc("GET /tasks/{id}/browser/picture", func(w http.ResponseWriter, r *http.Request) {
		t, _, err := s.watched(r)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		h, err := s.e.handByID(t.Spec.Hand)
		if err == nil {
			err = s.e.mayUse(t.Profile, h)
		}
		var img []byte
		if err == nil {
			img, err = h.Client.BrowserPicture(r.Context(), s.e.browserKey(t))
		}
		if err != nil || http.DetectContentType(img) != "image/jpeg" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Write(img)
	})
	s.mux.HandleFunc("POST /tasks/{id}/browser", func(w http.ResponseWriter, r *http.Request) {
		t, code, err := s.watched(r)
		if err != nil {
			refuse(w, code, err.Error())
			return
		}
		var in hand.BrowserInput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<17)).Decode(&in); err != nil {
			refuse(w, 400, "that could not be read")
			return
		}
		st, err := s.e.useBrowser(r.Context(), t, viewer(r).Name, in)
		if err != nil {
			refuse(w, 409, err.Error())
			return
		}
		reply(w, 200, st)
	})
}

// uiSteps is a list of steps on a page as its person reads it, one to a line. All that will
// be typed is in it.
func uiSteps(in core.BrowseSteps) string {
	var out []string
	for _, s := range in.Steps {
		// A line break inside would look like another step.
		says, text := Visible(strings.ReplaceAll(s.Says, "\n", "⏎")), Visible(strings.ReplaceAll(s.Text, "\n", "⏎"))
		switch s.Do {
		case "type":
			if text == "" {
				out = append(out, "Empty “"+says+"”")
			} else {
				out = append(out, "Type “"+text+"” into “"+says+"”")
			}
		case "choose":
			out = append(out, "Choose “"+text+"” in “"+says+"”")
		case "enter":
			out = append(out, "Press Enter in “"+says+"”")
		default:
			out = append(out, "Press “"+says+"”")
		}
	}
	return strings.Join(out, "\n")
}

// uiAskSteps fills in the question about steps on a page. A person sees the same words the
// hand checks before each step.
func uiAskSteps(a *uiAsk) {
	in, err := core.ReadSteps(a.Input)
	if err != nil {
		return // shown as it is
	}
	host := uiLine(120, in.Site)
	a.Title = "Do this on " + host + "?"
	a.Class.Help = "It is done on the page as if by you, and cannot be called back. Nothing is done if the page is not the one it saw."
	steps := field{Name: "steps", Text: uiSteps(in)}
	a.Fields = []uiField{{field: steps, Label: uiCount(len(in.Steps), "step"), Code: uiCode(steps.Text), Main: true}}
	a.Preview = uiLine(140, host+": "+strings.ReplaceAll(steps.Text, "\n", " · "))
	a.Command, a.Editable, a.Yes = nil, false, "Yes, do it"
}
