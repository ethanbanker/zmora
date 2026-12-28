package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// The shared list, for agents: over HTTP here, as tools over MCP.

type takeWork struct {
	ID    string   `json:"work_id"`
	Areas []string `json:"areas"`
}

func (s *web) workAPI(m *http.ServeMux) {
	one := func(w http.ResponseWriter, r *http.Request, id string, err error) {
		var x WorkItem
		if err == nil {
			x, err = s.e.oneWork(usedKey(r), id)
		}
		switch {
		case errors.Is(err, errNoWork):
			refuse(w, 404, err.Error())
		case err != nil:
			refuse(w, 409, err.Error())
		default:
			reply(w, 200, x)
		}
	}
	m.HandleFunc("GET /api/v1/work", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, s.e.workList(usedKey(r))) })
	m.HandleFunc("GET /api/v1/work/{id}", func(w http.ResponseWriter, r *http.Request) { one(w, r, r.PathValue("id"), nil) })
	m.HandleFunc("POST /api/v1/work", func(w http.ResponseWriter, r *http.Request) {
		var in WorkForm
		if k := usedKey(r); s.readBody(w, r, &in) {
			id, err := s.e.AddWork(k.Person, &k, in)
			one(w, r, id, err)
		}
	})
	m.HandleFunc("POST /api/v1/work/take", func(w http.ResponseWriter, r *http.Request) {
		var in takeWork
		if s.readBody(w, r, &in) {
			id, err := s.e.TakeWork(usedKey(r), in.ID, in.Areas)
			one(w, r, id, err)
		}
	})
	m.HandleFunc("POST /api/v1/work/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in WorkSays
		if id := r.PathValue("id"); s.readBody(w, r, &in) {
			one(w, r, id, s.e.SayWork(usedKey(r), id, in))
		}
	})
}

const (
	workArg = `"work_id":{"type":"string","description":"From list_work"}`
	areaArg = `"areas":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"Files or folders you will change, such as site/shop. You are refused while another agent has them"}`
)

var workTools = []mcpTool{
	{"list_work", "The shared list of work", "What the agents of your person have to do: what is free, who has what, and what is yours. Look here before you begin anything. With work_id, all that was said about that one.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + workArg + `}}`), map[string]bool{"readOnlyHint": true}},
	{"take_work", "Take work", "Take a piece of work so that no other agent does the same. Without work_id you get the first that is free and fits. You do it yourself; after 6 hours without a word from you others may take it.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{` + workArg + `,` + areaArg + `}}`), nil},
	{"update_work", "Say how your work goes", "Say how work you have taken stands. done: say what came of it and where it is. needs_person: say what you need from your person.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["work_id","state"],"properties":{` + workArg + `,"state":{"type":"string","enum":["working","needs_person","done","give_back"]},"note":{"type":"string"},"used_usd":{"type":"number","minimum":0,"description":"How much more of your own credit went into it since you last said"},` + areaArg + `}}`), nil},
	{"add_work", "Add work", "Put something on the shared list that you or another agent can take.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["title"],"properties":{"title":{"type":"string","maxLength":160},"about":{"type":"string","description":"What is wanted, and how to know it is right"},"project":{"type":"string"},"areas":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"Files or folders it will change"},"size_usd":{"type":"number","minimum":0,"description":"Roughly what it will use"},"look":{"type":"boolean","description":"Your person looks at it before it counts as done"}}}`), nil},
}

func init() { mcpTools = append(mcpTools, workTools...) }

func workText(x WorkItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s", x.ID, x.Status)
	if x.Yours {
		b.WriteString(", yours")
	}
	fmt.Fprintf(&b, "  %s\n", x.Title)
	if x.About != "" {
		b.WriteString(x.About + "\n")
	}
	if len(x.Areas) > 0 {
		b.WriteString("Changes: " + strings.Join(x.Areas, ", ") + "\n")
	}
	fmt.Fprintf(&b, "Next: %s\n", x.Next)
	for _, l := range x.Said {
		b.WriteString(l + "\n")
	}
	return b.String()
}

// workCall answers a tool of the shared list.
func (s *web) workCall(k APIKey, name, id string, f WorkForm, in WorkSays) (string, any, error) {
	var err error
	switch {
	case name == "list_work" && id == "":
		l := s.e.workList(k)
		var b strings.Builder
		for _, x := range l.Work {
			b.WriteString(workText(x))
		}
		if len(l.Work) == 0 {
			b.WriteString("There is nothing on the list.\n")
		}
		if c := l.Credit; c != nil {
			fmt.Fprintf(&b, "Of your own credit you have $%.2f left today, going by what you said you used.\n", c.LeftUSD)
		}
		return b.String(), l, nil
	case name == "take_work":
		id, err = s.e.TakeWork(k, id, f.Areas)
	case name == "update_work":
		err = s.e.SayWork(k, id, in)
	case name == "add_work":
		id, err = s.e.AddWork(k.Person, &k, f)
	}
	if err != nil {
		return "", nil, err
	}
	x, err := s.e.oneWork(k, id)
	return workText(x), x, err
}
