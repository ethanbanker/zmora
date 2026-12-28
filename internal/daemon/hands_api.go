package daemon

import (
	"net/http"
	"strings"

	"zmora/internal/model"
)

// Hands on the local socket, for the command line and doctor. The line to join
// comes in the body, never in a path or an argument.

// HandChange is a change of a hand as somebody makes it.
type HandChange struct {
	As     string `json:"as"`
	Line   string `json:"line,omitempty"`
	Name   string `json:"name,omitempty"`
	Off    bool   `json:"off,omitempty"`
	Person string `json:"person,omitempty"`
	Yes    bool   `json:"yes,omitempty"`
}

// findHand is a joined hand by its id or its name.
func (e *Engine) findHand(key string) (handRef, error) {
	for _, h := range e.allHands() {
		if !h.First && (h.ID == key || strings.EqualFold(h.Name, key)) {
			return h, nil
		}
	}
	return handRef{}, errNoHand
}

func (e *Engine) handsAPI(mux *http.ServeMux) {
	mux.HandleFunc("GET /hands", func(w http.ResponseWriter, r *http.Request) {
		// Without a name it is the machine's own user, as for doctor: who can open
		// the socket can do all of this anyway.
		me, err := model.Person{Owner: true}, error(nil)
		if as := r.URL.Query().Get("as"); as != "" {
			me, err = e.someone(as)
		}
		if err != nil {
			refuse(w, 409, err.Error())
			return
		}
		reply(w, 200, e.handViews(me))
	})
	mux.HandleFunc("POST /hands/join", act(func(r *http.Request, in HandChange) (any, error) {
		me, err := e.someone(in.As)
		if err != nil {
			return nil, err
		}
		h, err := e.JoinHand(r.Context(), me, in.Line, in.Name)
		return map[string]string{"id": h.ID, "name": h.Name}, err
	}))
	change := func(path string, do func(r *http.Request, me model.Person, in HandChange, id string) error) {
		mux.HandleFunc("POST /hands/{id}/"+path, act(func(r *http.Request, in HandChange) (any, error) {
			me, err := e.someone(in.As)
			if err != nil {
				return nil, err
			}
			h, err := e.findHand(r.PathValue("id"))
			if err != nil {
				return nil, err
			}
			return struct{}{}, do(r, me, in, h.ID)
		}))
	}
	change("rename", func(_ *http.Request, me model.Person, in HandChange, id string) error {
		return e.RenameHand(me, id, in.Name)
	})
	change("off", func(_ *http.Request, me model.Person, in HandChange, id string) error {
		return e.TurnHand(me, id, in.Off)
	})
	change("allow", func(_ *http.Request, me model.Person, in HandChange, id string) error {
		return e.AllowHand(me, id, in.Person, in.Yes)
	})
	change("remove", func(r *http.Request, me model.Person, in HandChange, id string) error {
		return e.RemoveHand(r.Context(), me, id)
	})
}
