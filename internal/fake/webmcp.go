package fake

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
)

// WebMCP is a scripted MCP server on the web. It wants Key as a bearer, unless that is empty.
type WebMCP struct {
	Key    string
	SignIn *SignIn // wants its tokens instead of Key
	Stream bool    // answers come as events, with something else before them

	mu    sync.Mutex
	tools []map[string]any
	seen  []string
	open  int
	next  int
}

func (s *WebMCP) Offer(tools ...map[string]any) { s.mu.Lock(); s.tools = tools; s.mu.Unlock() }

// Seen lists the tools called, each with what it was given.
func (s *WebMCP) Seen() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.seen, "\n")
}

// Open counts the sessions nobody ended.
func (s *WebMCP) Open() int { s.mu.Lock(); defer s.mu.Unlock(); return s.open }

// WebTool describes a tool that takes one text.
func WebTool(name, about string, reads bool) map[string]any {
	return map[string]any{"name": name, "description": about, "annotations": map[string]bool{"readOnlyHint": reads},
		"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"text": map[string]string{"type": "string"}}, "required": []string{"text"}}}
}

func (s *WebMCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s.SignIn != nil {
		if s.SignIn.serve(w, r) {
			return
		}
	} else if s.Key != "" && r.Header.Get("Authorization") != "Bearer "+s.Key {
		http.Error(w, "who are you", 401)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.Method == "DELETE" {
		s.open--
		return
	}
	var m struct {
		ID     json.RawMessage
		Method string
		Params struct {
			Name, Cursor string
			Arguments    json.RawMessage
		}
	}
	if json.NewDecoder(r.Body).Decode(&m) != nil || !strings.Contains(r.Header.Get("Accept"), "text/event-stream") {
		http.Error(w, "not a message", 400)
		return
	}
	if m.Method != "initialize" && (r.Header.Get("Mcp-Session-Id") == "" || r.Header.Get("MCP-Protocol-Version") == "") {
		http.Error(w, "no session", 400)
		return
	}
	answer := map[string]any{"jsonrpc": "2.0", "id": m.ID}
	switch m.Method {
	case "initialize":
		s.open, s.next = s.open+1, s.next+1
		w.Header().Set("Mcp-Session-Id", fmt.Sprint("s", s.next))
		answer["result"] = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "serverInfo": map[string]string{"name": "fake"}}
	case "tools/list": // one to a page
		at := 0
		fmt.Sscan(m.Params.Cursor, &at)
		page := map[string]any{"tools": s.tools[min(at, len(s.tools)):min(at+1, len(s.tools))]}
		if at+1 < len(s.tools) {
			page["nextCursor"] = fmt.Sprint(at + 1)
		}
		answer["result"] = page
	case "tools/call":
		s.seen = append(s.seen, m.Params.Name+" "+string(m.Params.Arguments))
		switch m.Params.Name {
		case "breaks": // after the work was done
			panic(http.ErrAbortHandler)
		case "refuses":
			answer["error"] = map[string]any{"code": -32602, "message": "not like that"}
		default:
			answer["result"] = map[string]any{"content": []map[string]string{{"type": "text", "text": m.Params.Name + " did it for " + r.Header.Get("Authorization")}}}
		}
	default:
		w.WriteHeader(202)
		return
	}
	b, _ := json.Marshal(answer)
	if !s.Stream {
		w.Header().Set("Content-Type", "application/json")
		w.Write(b)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	fmt.Fprintf(w, ": hello\r\n\r\nevent: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\"}\n\nid: 7\ndata: %s\n\n", b)
}
