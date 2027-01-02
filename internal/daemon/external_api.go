package daemon

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// The inbox over HTTP, for an external agent seat with its key.
// Polling is presence: every inbox call says the agent is here.

func (s *web) inboxAPI(m *http.ServeMux) {
	seat := func(w http.ResponseWriter, r *http.Request) (APIKey, bool) {
		k := usedKey(r)
		if k.Agent == nil {
			refuse(w, 403, "only an agent with an account of its own has an inbox")
			return k, false
		}
		s.e.touchSeat(k.ID)
		return k, true
	}
	fail := func(w http.ResponseWriter, err error) {
		if errors.Is(err, errNoInbox) {
			refuse(w, 404, err.Error())
			return
		}
		refuse(w, 409, err.Error())
	}
	m.HandleFunc("GET /api/v1/inbox", func(w http.ResponseWriter, r *http.Request) {
		k, ok := seat(w, r)
		if !ok {
			return
		}
		// ?wait=50 long-polls until work is waiting, like task follow.
		wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
		wait = min(max(wait, 0), inboxWaitMax)
		end := time.Now().Add(time.Duration(wait) * time.Second)
		for {
			items := s.e.inboxOf(k)
			waiting := false
			for _, it := range items {
				waiting = waiting || it.State == "waiting"
			}
			if waiting || time.Now().After(end) {
				if items == nil {
					items = []InboxItem{}
				}
				reply(w, 200, map[string]any{"agent": k.Name, "external": k.Agent.External, "inbox": items})
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
			s.e.touchSeat(k.ID)
		}
	})
	m.HandleFunc("POST /api/v1/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		k, ok := seat(w, r)
		if !ok {
			return
		}
		items := s.e.HeartbeatInbox(k)
		if items == nil {
			items = []InboxItem{}
		}
		reply(w, 200, map[string]any{"agent": k.Name, "online": true, "inbox": items})
	})
	m.HandleFunc("POST /api/v1/inbox/{id}/claim", func(w http.ResponseWriter, r *http.Request) {
		k, ok := seat(w, r)
		if !ok {
			return
		}
		it, err := s.e.ClaimInbox(k, r.PathValue("id"))
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, 200, it)
	})
	m.HandleFunc("POST /api/v1/inbox/{id}/progress", func(w http.ResponseWriter, r *http.Request) {
		k, ok := seat(w, r)
		if !ok {
			return
		}
		var in struct {
			Note string `json:"note"`
		}
		if !s.readBody(w, r, &in) {
			return
		}
		it, err := s.e.ProgressInbox(k, r.PathValue("id"), in.Note)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, 200, it)
	})
	m.HandleFunc("POST /api/v1/inbox/{id}/report", func(w http.ResponseWriter, r *http.Request) {
		k, ok := seat(w, r)
		if !ok {
			return
		}
		var in Report
		if !s.readBody(w, r, &in) {
			return
		}
		t, err := s.e.ReportInbox(k, r.PathValue("id"), in)
		if err != nil {
			fail(w, err)
			return
		}
		reply(w, 200, s.e.apiTaskOf(t))
	})
}

// MCP: the same inbox, as tools. An external agent connected as a
// connector claims and reports its own work with these.
var inboxTools = []mcpTool{
	{"inbox", "Your inbox", "External agent seats only: work handed to you (@mention, delegation) waiting for you to claim, and work you have claimed. Poll this, or heartbeat. Claiming is how the work reaches you; nothing runs here in your name.",
		[]byte(`{"type":"object","additionalProperties":false,"properties":{}}`), map[string]bool{"readOnlyHint": true}},
	{"heartbeat", "Say you are here", "External agent seats only: presence, and renews the lease on everything you have claimed. Send it every few minutes while you work.",
		[]byte(`{"type":"object","additionalProperties":false,"properties":{}}`), nil},
	{"claim_task", "Claim inbox work", "External agent seats only: take one waiting inbox task under a lease. The brief is in the answer. Progress and heartbeat renew the lease; a lease that runs out puts it back in the inbox.",
		[]byte(`{"type":"object","additionalProperties":false,"required":["task_id"],"properties":{` + taskArg + `}}`), nil},
	{"progress_task", "Say how it goes", "External agent seats only: a progress note on claimed work, shown in the chat and timeline. Renews your lease.",
		[]byte(`{"type":"object","additionalProperties":false,"required":["task_id","note"],"properties":{` + taskArg + `,"note":{"type":"string"}}}`), nil},
	{"report_task", "Report claimed work", "External agent seats only: report on claimed work. state done with summary (what the person reads), failed with reason, give_back to return it to the inbox, or needs_person with question (only your person can answer; choices become buttons) — the answer puts it back in your inbox to claim again, with the answer on it.",
		[]byte(`{"type":"object","additionalProperties":false,"required":["task_id","state"],"properties":{` + taskArg + `,"state":{"type":"string","enum":["done","failed","give_back","needs_person"]},"summary":{"type":"string"},"reason":{"type":"string"},"question":{"type":"string"},"note":{"type":"string"},"choices":{"type":"array","items":{"type":"object","properties":{"label":{"type":"string"},"about":{"type":"string"}}}},"evidence":{"type":"object"},"artifacts":{"type":"array","items":{"type":"string"}}}}`), nil},
}

func init() { mcpTools = append(mcpTools, inboxTools...) }

func (s *web) inboxCall(k APIKey, name, id, note string, rep Report) (string, any, error) {
	if k.Agent == nil {
		return "", nil, errors.New("only an agent with an account of its own has an inbox")
	}
	s.e.touchSeat(k.ID)
	switch name {
	case "inbox":
		items := s.e.inboxOf(k)
		if len(items) == 0 {
			return "Your inbox is empty.", map[string]any{"inbox": []InboxItem{}}, nil
		}
		text := ""
		for _, it := range items {
			text += it.ID + "  " + it.State + "  " + it.Goal + "\n"
			if it.Question != "" {
				text += "  waiting for your person: " + it.Question + "\n"
			}
			for _, a := range it.Answers {
				text += "  " + strings.ReplaceAll(a, "\n", "\n  ") + "\n"
			}
		}
		return text, map[string]any{"inbox": items}, nil
	case "heartbeat":
		items := s.e.HeartbeatInbox(k)
		return "Here. " + plural(len(items), "thing") + " in your inbox.", map[string]any{"inbox": items}, nil
	case "claim_task":
		it, err := s.e.ClaimInbox(k, id)
		if err != nil {
			return "", nil, err
		}
		if it.State == "needs_person" {
			return "Still waiting for your person: " + it.Question, it, nil
		}
		text := "Claimed. The brief:\n\n" + it.Brief
		for _, a := range it.Answers {
			text += "\n\n" + a
		}
		return text, it, nil
	case "progress_task":
		it, err := s.e.ProgressInbox(k, id, note)
		return "Noted; lease renewed.", it, err
	case "report_task":
		t, err := s.e.ReportInbox(k, id, rep)
		if err != nil {
			return "", nil, err
		}
		return "Reported: " + t.State + ".", s.e.apiTaskOf(t), nil
	}
	return "", nil, errors.New("no such tool")
}
