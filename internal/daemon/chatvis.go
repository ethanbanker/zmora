package daemon

import (
	"errors"
	"fmt"
	"net/http"

	"zmora/internal/core"
)

// A chat's place on its person's home view: shown (""), hidden, or
// archived. Hidden removes it from home and search; archived removes it
// from home but keeps it searchable and restorable from the archived
// list. Per person: one person hiding a chat never hides it for another.
// Every change is an EvSettings event, so the log is the record and
// replay folds it like chat choices.
const (
	ChatShown    = ""
	ChatHidden   = "hidden"
	ChatArchived = "archived"
)

type chatVis struct {
	Chat  string `json:"chat"`
	State string `json:"state,omitempty"` // hidden, archived, or "" for shown again
}

// ChatVisibility is where a chat stands for a person: "", "hidden" or
// "archived".
func (e *Engine) ChatVisibility(person, chat string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.chatVis[person+"\x00"+chat]
}

// chatVisMap snapshots one person's hidden/archived chats by root id.
func (e *Engine) chatVisMap(person string) map[string]string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := map[string]string{}
	prefix := person + "\x00"
	for k, v := range e.chatVis {
		if len(k) > len(prefix) && k[:len(prefix)] == prefix {
			out[k[len(prefix):]] = v
		}
	}
	return out
}

// SetChatVisibility moves a person's own chat between shown, hidden and
// archived. Somebody else's chat does not exist, as far as they can tell.
func (e *Engine) SetChatVisibility(person, chat, state string) error {
	if state != ChatShown && state != ChatHidden && state != ChatArchived {
		return fmt.Errorf("a chat can be shown, hidden or archived, not %q", state)
	}
	turns := e.Conversation(chat)
	if len(turns) == 0 || turns[0].Profile != person || turns[0].ID != chat {
		return errors.New("there is no such conversation")
	}
	what := map[string]string{
		ChatShown:    "chat shown on home again",
		ChatHidden:   "chat hidden from home",
		ChatArchived: "chat archived",
	}[state]
	return e.commit(core.EvSettings, person, "", chatChange{What: what, Vis: &chatVis{Chat: chat, State: state}})
}

// chatVisRoutes is the swipe/menu endpoint. Plain form posts work without
// JavaScript (redirect home); fetch posts get JSON for the undo toast.
func (s *web) chatVisRoutes() {
	s.mux.HandleFunc("POST /c/{id}/visibility", func(w http.ResponseWriter, r *http.Request) {
		if !form(w, r) {
			return
		}
		state := r.PostForm.Get("state")
		if err := s.e.SetChatVisibility(viewer(r).Name, r.PathValue("id"), state); err != nil {
			if r.Header.Get("X-Requested-With") == "fetch" {
				refuse(w, 409, err.Error())
				return
			}
			s.message(w, r, 409, "Not done", err.Error())
			return
		}
		if r.Header.Get("X-Requested-With") == "fetch" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"chat":%q,"state":%q}`, r.PathValue("id"), state)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
}
