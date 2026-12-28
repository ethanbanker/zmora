package daemon

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"zmora/internal/model"
)

// What an import from another program needs of the daemon, on the socket only.

// Persona is a new text for how a person wants to be worked for. Was is what the
// importer saw: if that changed meanwhile, nothing is replaced.
type Persona struct {
	Text, Was string
}

// SetPersona replaces a persona, only if it is still what the caller saw.
func (e *Engine) SetPersona(by, name string, p Persona) error {
	text := strings.TrimSpace(strings.ReplaceAll(p.Text, "\r\n", "\n"))
	err := e.cfg.Settings.Update(func(c *model.Config) error {
		i := slices.IndexFunc(c.People, func(x model.Person) bool { return x.Name == name })
		if i < 0 {
			return errors.New("there is nobody called " + name + " here")
		}
		if c.People[i].Persona != p.Was {
			return errors.New("how " + name + " wants to be worked for was changed meanwhile, so it is left as it is")
		}
		c.People = slices.Clone(c.People)
		c.People[i].Persona = text
		return nil
	}, nil)
	if err != nil {
		return err
	}
	return e.noteChange(by, "changed how %s wants to be worked for", name)
}

func (e *Engine) bringRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /people/{name}/schedules", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, e.Schedules(r.PathValue("name")))
	})
	mux.HandleFunc("POST /people/{name}/persona", act(func(r *http.Request, p Persona) (any, error) {
		return nil, e.SetPersona("this machine", r.PathValue("name"), p)
	}))
}
