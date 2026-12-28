package daemon

import (
	"io"
	"net/http"
	"slices"
)

// The Hands page: the machines commands run on. Everybody sees those they may use;
// owners see all, join new ones and change them.

type HandsPage struct {
	Shell
	Hands []HandItem
}

// HandItem is a hand and, for an owner, who else may use it.
type HandItem struct {
	HandView
	Others []HandUser
}

type HandUser struct {
	Name string
	May  bool
}

func renderHands(w io.Writer, p HandsPage) error { return uiExec(w, "ui-hands", p) }

func (s *web) handsPage(sc scope) HandsPage {
	p := HandsPage{Shell: s.shell(sc, "Hands")}
	for _, v := range s.e.handViews(sc.me) {
		it := HandItem{HandView: v}
		for _, x := range s.e.cfg.Settings.Config().People {
			if sc.me.Owner && !v.First && !x.Owner {
				it.Others = append(it.Others, HandUser{x.Name, slices.Contains(v.Users, x.Name)})
			}
		}
		p.Hands = append(p.Hands, it)
	}
	return p
}

func (s *web) handRoutes() {
	s.mux.HandleFunc("GET /hands", func(w http.ResponseWriter, r *http.Request) {
		if err := renderHands(w, s.handsPage(s.scope(r))); err != nil {
			http.Error(w, err.Error(), 500)
		}
	})
	s.post("/hands/join", func(r *http.Request) (string, error) {
		_, err := s.e.JoinHand(r.Context(), viewer(r), r.PostForm.Get("line"), r.PostForm.Get("name"))
		return "/hands", err
	})
	on := func(path string, do func(r *http.Request, id string) error) {
		s.post("/hands/{id}/"+path, func(r *http.Request) (string, error) {
			if err := owner(r); err != nil {
				return "", err
			}
			h, err := s.e.findHand(r.PathValue("id"))
			if err != nil {
				return "", err
			}
			return "/hands#" + h.ID, do(r, h.ID)
		})
	}
	on("rename", func(r *http.Request, id string) error { return s.e.RenameHand(viewer(r), id, r.PostForm.Get("name")) })
	on("off", func(r *http.Request, id string) error {
		return s.e.TurnHand(viewer(r), id, r.PostForm.Get("off") == "1")
	})
	on("allow", func(r *http.Request, id string) error {
		return s.e.AllowHand(viewer(r), id, r.PostForm.Get("person"), r.PostForm.Get("yes") == "1")
	})
	on("remove", func(r *http.Request, id string) error { return s.e.RemoveHand(r.Context(), viewer(r), id) })
}
