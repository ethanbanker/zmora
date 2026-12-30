package daemon

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"zmora/internal/core"
)

// The Agent2Agent protocol, version 1.0, over JSON-RPC: another agent finds the card,
// sends a message and gets a task it can follow. It is the same work with the same
// limits as over HTTP and MCP.

const (
	cardPath   = "/.well-known/agent-card.json"
	a2aVersion = "1.0"

	a2aNoTask      = -32001
	a2aNotStopped  = -32002
	a2aNoPush      = -32003
	a2aUnsupported = -32004
	a2aNotText     = -32005
	a2aNoCard      = -32007
	a2aBadVersion  = -32009
	rpcBadParams   = -32602
	rpcNoMethod    = -32601
	rpcInside      = -32603
)

func (e *Engine) version() string { return cmp.Or(e.cfg.Build.Version, "unknown") }

// card says what this is and how to come in. Anybody who can reach the address may read
// it, so it says nothing about the people or the work here.
func (s *web) card(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" && r.Method != "HEAD" {
		refuse(w, 405, "use GET")
		return
	}
	reply(w, 200, map[string]any{
		"name":        s.app,
		"description": "Takes a piece of work in plain words, picks a fitting model, does and checks the work, and gives back the result with what it cost.",
		"version":     s.e.version(),
		"supportedInterfaces": []any{map[string]string{
			"url": s.base(r) + "/api/a2a", "protocolBinding": "JSONRPC", "protocolVersion": a2aVersion}},
		"capabilities":         map[string]bool{"streaming": true, "pushNotifications": false, "extendedAgentCard": false},
		"securitySchemes":      map[string]any{"key": map[string]any{"httpAuthSecurityScheme": map[string]string{"scheme": "Bearer", "description": "The key of an account that a person here made for you"}}},
		"securityRequirements": []any{map[string]any{"schemes": map[string]any{"key": map[string]any{"list": []string{}}}}},
		"defaultInputModes":    []string{"text/plain"},
		"defaultOutputModes":   []string{"text/plain", "application/octet-stream"},
		"skills": []any{map[string]any{"id": "work", "name": "Do a piece of work", "tags": []string{"code", "research", "writing", "files"},
			"description": "Write or change code and check it, look something up, work through files, write a text. Say what the result is for, where the input is, and what would make it wrong.",
			"examples":    []string{"Read sales.csv and write summary.md: totals by month, and the three largest changes.", "Find out why the tests of this folder fail, and mend it."}}},
	})
}

type a2aPart struct {
	Text      *string         `json:"text,omitempty"`
	URL       string          `json:"url,omitempty"`
	Raw       string          `json:"raw,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
	Filename  string          `json:"filename,omitempty"`
	MediaType string          `json:"mediaType,omitempty"`
}

type a2aMessage struct {
	MessageID string    `json:"messageId"`
	ContextID string    `json:"contextId,omitempty"`
	TaskID    string    `json:"taskId,omitempty"`
	Role      string    `json:"role"`
	Parts     []a2aPart `json:"parts"`
}

type a2aStatus struct {
	State     string      `json:"state"`
	Message   *a2aMessage `json:"message,omitempty"`
	Timestamp string      `json:"timestamp,omitempty"`
}

type a2aArtifact struct {
	ID    string    `json:"artifactId"`
	Name  string    `json:"name,omitempty"`
	Parts []a2aPart `json:"parts"`
}

type a2aTask struct {
	ID        string         `json:"id"`
	ContextID string         `json:"contextId"`
	Status    a2aStatus      `json:"status"`
	Artifacts []a2aArtifact  `json:"artifacts,omitempty"`
	History   []a2aMessage   `json:"history,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

var a2aStates = map[string]string{"queued": "TASK_STATE_SUBMITTED", "working": "TASK_STATE_WORKING", asksAgent: "TASK_STATE_INPUT_REQUIRED", asksPerson: "TASK_STATE_AUTH_REQUIRED",
	"done": "TASK_STATE_COMPLETED", "failed": "TASK_STATE_FAILED", "stopped": "TASK_STATE_CANCELED"}

// a2aContext is the first of the tasks this one goes on from.
func (e *Engine) a2aContext(k APIKey, t core.Task) string {
	for t.Spec.Follows != "" {
		up, ok := e.Task(t.Spec.Follows)
		if !ok || up.Profile != t.Profile || !k.mine(up) {
			break
		}
		t = up
	}
	return t.ID
}

func text(s string) []a2aPart { return []a2aPart{{Text: &s, MediaType: "text/plain"}} }

func (s *web) a2aStatus(k APIKey, t core.Task) a2aStatus {
	st, note := s.e.outsideOf(t)
	x := a2aStatus{State: a2aStates[st], Timestamp: t.UpdatedAt}
	if note != "" {
		x.Message = &a2aMessage{MessageID: t.ID + "-" + strconv.Itoa(core.StepCount(t)), Role: "ROLE_AGENT", TaskID: t.ID, ContextID: s.e.a2aContext(k, t), Parts: text(note)}
	}
	return x
}

// a2aArtifacts: what it reports, and where each of its files can be had with the same key.
func (s *web) a2aArtifacts(r *http.Request, t core.Task) (out []a2aArtifact) {
	if t.Result == nil || t.State != core.StateDone {
		return nil
	}
	out = []a2aArtifact{{ID: "report", Name: "What was done", Parts: text(t.Result.Summary)}}
	for i, f := range t.Result.Artifacts {
		out = append(out, a2aArtifact{ID: "file-" + strconv.Itoa(i), Name: f, Parts: []a2aPart{{URL: s.fileURL(r, t, i), Filename: path.Base(f), MediaType: mimeOf(f)}}})
	}
	return out
}

func (s *web) a2aTask(r *http.Request, t core.Task, history *int) a2aTask {
	k := usedKey(r)
	t = s.e.soFar(t)
	x := a2aTask{ID: t.ID, ContextID: s.e.a2aContext(k, t), Status: s.a2aStatus(k, t), Artifacts: s.a2aArtifacts(r, t),
		Metadata: map[string]any{"cost_usd": t.Usage.CostUSD + t.ChildCost, "title": t.Spec.Goal}}
	if history == nil || *history > 0 {
		x.History = []a2aMessage{{MessageID: t.ID + "-asked", TaskID: t.ID, ContextID: x.ContextID, Role: "ROLE_USER", Parts: text(t.Spec.Brief)}}
	}
	return x
}

func a2aError(code int, reason, msg string) *rpcError {
	e := &rpcError{Code: code, Message: msg}
	if reason != "" {
		e.Data = []any{map[string]string{"@type": "type.googleapis.com/google.rpc.ErrorInfo", "reason": reason, "domain": "a2a-protocol.org"}}
	}
	return e
}

func (s *web) a2a(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		refuse(w, 405, "this is an A2A endpoint; send a POST")
		return
	}
	in, ok := rpcRead(w, r)
	if !ok {
		return
	}
	fail := func(e *rpcError) { rpcReply(w, 200, in.ID, nil, e) }
	if v := cmp.Or(r.Header.Get("A2A-Version"), r.URL.Query().Get("A2A-Version"), "0.3"); v != a2aVersion {
		fail(a2aError(a2aBadVersion, "VERSION_NOT_SUPPORTED", "this speaks A2A "+a2aVersion+"; say so in the header A2A-Version"))
		return
	}
	var p struct {
		ID      string     `json:"id"`
		Message a2aMessage `json:"message"`
		Config  struct {
			AtOnce  bool            `json:"returnImmediately"`
			History *int            `json:"historyLength"`
			Push    json.RawMessage `json:"taskPushNotificationConfig"`
		} `json:"configuration"`
		History   *int   `json:"historyLength"`
		ContextID string `json:"contextId"`
		Status    string `json:"status"`
		Size      int    `json:"pageSize"`
		Token     string `json:"pageToken"`
		Since     string `json:"statusTimestampAfter"`
		Artifacts bool   `json:"includeArtifacts"`
	}
	if len(in.Params) > 0 {
		if err := json.Unmarshal(in.Params, &p); err != nil {
			fail(a2aError(rpcBadParams, "", "the params cannot be read: "+err.Error()))
			return
		}
	}
	k := usedKey(r)
	find := func() (core.Task, bool) {
		t, ok := s.e.Task(p.ID)
		if !ok || t.Profile != k.Person || !k.mine(t) {
			fail(a2aError(a2aNoTask, "TASK_NOT_FOUND", errNoTask.Error()))
			return t, false
		}
		return t, true
	}
	switch in.Method {
	case "SendMessage", "SendStreamingMessage":
		if len(p.Config.Push) > 0 && string(p.Config.Push) != "null" {
			fail(a2aError(a2aNoPush, "PUSH_NOTIFICATION_NOT_SUPPORTED", "there are no push notifications; use SubscribeToTask"))
			return
		}
		t, e := s.a2aSend(r, k, p.Message)
		if e != nil {
			fail(e)
			return
		}
		if in.Method == "SendStreamingMessage" {
			s.a2aStream(w, r, in.ID, t)
			return
		}
		if !p.Config.AtOnce {
			for s.e.busyOf(t) && r.Context().Err() == nil {
				t = s.e.waitFor(r.Context(), t, time.Minute)
			}
		}
		rpcReply(w, 200, in.ID, map[string]any{"task": s.a2aTask(r, t, p.Config.History)}, nil)
	case "GetTask":
		if t, ok := find(); ok {
			rpcReply(w, 200, in.ID, s.a2aTask(r, t, p.History), nil)
		}
	case "SubscribeToTask":
		t, ok := find()
		if !ok {
			return
		}
		if t.Terminal() {
			fail(a2aError(a2aUnsupported, "UNSUPPORTED_OPERATION", "this task has ended; use GetTask"))
			return
		}
		s.a2aStream(w, r, in.ID, t)
	case "CancelTask":
		t, ok := find()
		if !ok {
			return
		}
		if err := s.stopByKey(k, t, ""); err != nil {
			fail(a2aError(a2aNotStopped, "TASK_NOT_CANCELABLE", err.Error()))
			return
		}
		t, _ = s.e.Task(t.ID)
		rpcReply(w, 200, in.ID, s.a2aTask(r, t, nil), nil)
	case "ListTasks":
		size, zero := cmp.Or(p.Size, 50), 0
		from, err := strconv.Atoi(cmp.Or(p.Token, "0"))
		if size < 1 || size > 100 || err != nil || from < 0 {
			fail(a2aError(rpcBadParams, "", "pageSize is from 1 to 100, and pageToken one that this gave out"))
			return
		}
		if p.History == nil {
			p.History = &zero
		}
		out, total := []a2aTask{}, 0
		ts := s.e.Tasks()
		slices.SortStableFunc(ts, func(a, b core.Task) int { return at(b.UpdatedAt).Compare(at(a.UpdatedAt)) })
		for _, t := range ts {
			st, _ := s.e.outsideOf(t)
			if t.Profile != k.Person || !k.mine(t) || t.Spec.Job != nil || p.Status != "" && p.Status != a2aStates[st] ||
				p.ContextID != "" && s.e.a2aContext(k, t) != p.ContextID || p.Since != "" && !at(t.UpdatedAt).After(at(p.Since)) {
				continue
			}
			if total++; total <= from || len(out) == size {
				continue
			}
			x := s.a2aTask(r, t, p.History)
			if !p.Artifacts {
				x.Artifacts = nil
			}
			out = append(out, x)
		}
		next := ""
		if from+len(out) < total {
			next = strconv.Itoa(from + len(out))
		}
		rpcReply(w, 200, in.ID, map[string]any{"tasks": out, "nextPageToken": next, "pageSize": size, "totalSize": total}, nil)
	case "GetExtendedAgentCard":
		fail(a2aError(a2aNoCard, "EXTENDED_AGENT_CARD_NOT_CONFIGURED", "there is only the public card"))
	case "CreateTaskPushNotificationConfig", "GetTaskPushNotificationConfig", "ListTaskPushNotificationConfigs", "DeleteTaskPushNotificationConfig":
		fail(a2aError(a2aNoPush, "PUSH_NOTIFICATION_NOT_SUPPORTED", "there are no push notifications; use SubscribeToTask"))
	default:
		fail(&rpcError{Code: rpcNoMethod, Message: "there is no method " + Visible(core.Ends(in.Method, 80))})
	}
}

// a2aSend does what a message says: starts a task, answers the question of one, or goes
// on from the last one of its context.
func (s *web) a2aSend(r *http.Request, k APIKey, m a2aMessage) (core.Task, *rpcError) {
	var none core.Task
	if m.MessageID == "" || len(m.Parts) == 0 {
		return none, a2aError(rpcBadParams, "", "a message needs a messageId and at least one part")
	}
	var words []string
	for _, p := range m.Parts {
		switch {
		case p.Text != nil:
			words = append(words, *p.Text)
		case len(p.Data) > 0:
			words = append(words, string(p.Data))
		case p.Raw != "" && strings.HasPrefix(p.MediaType, "text/"):
			b, err := base64.StdEncoding.DecodeString(p.Raw)
			if err != nil {
				return none, a2aError(rpcBadParams, "", "a part's raw is not base64")
			}
			words = append(words, "FILE "+cmp.Or(p.Filename, "without a name")+":\n"+string(b))
		default:
			return none, a2aError(a2aNotText, "CONTENT_TYPE_NOT_SUPPORTED", "only text can be sent; put a file's text in a part, or say where it is")
		}
	}
	say := strings.Join(words, "\n\n")
	if m.TaskID != "" {
		t, ok := s.e.Task(m.TaskID)
		if !ok || t.Profile != k.Person || !k.mine(t) {
			return none, a2aError(a2aNoTask, "TASK_NOT_FOUND", errNoTask.Error())
		}
		if m.ContextID != "" && m.ContextID != s.e.a2aContext(k, t) {
			return none, a2aError(rpcBadParams, "", "the task is not in that context")
		}
		if err := s.e.AnswerByKey(r.Context(), k, t, say); err != nil {
			hint := ""
			if t.Terminal() {
				hint = ". To go on from its result, send a message with its contextId and no taskId"
			}
			return none, a2aError(a2aUnsupported, "UNSUPPORTED_OPERATION", err.Error()+hint)
		}
		t, _ = s.e.Task(t.ID)
		return t, nil
	}
	do := func() (string, error) {
		// The protocol has no words for what a task may do, so it is all the account may.
		a := Ask{Request: say}
		if g := k.Agent; g != nil {
			a.Files, a.Web, a.Send = g.Files, g.Web, g.Send
		}
		return s.e.AskByKey(k, a)
	}
	if m.ContextID != "" {
		var last core.Task
		for _, t := range s.e.Tasks() {
			if t.Profile == k.Person && k.mine(t) && t.Spec.ParentID == "" && t.Spec.Job == nil && s.e.a2aContext(k, t) == m.ContextID {
				last = t
			}
		}
		if last.ID == "" {
			return none, a2aError(rpcBadParams, "", "there is no such context; leave contextId out to begin a new one")
		}
		if !last.Terminal() {
			return none, a2aError(a2aUnsupported, "UNSUPPORTED_OPERATION", "the task "+last.ID+" of this context has not ended")
		}
		do = func() (string, error) { return s.e.FollowByKey(k, last, say) }
	}
	t, err := s.startOnce(k, "a2a "+m.MessageID, do)
	var bad BriefError
	switch {
	case errors.As(err, &bad) || errors.Is(err, errPace):
		return none, a2aError(rpcBadParams, "", err.Error())
	case err != nil:
		return none, &rpcError{Code: rpcInside, Message: "the task could not be saved: " + err.Error()}
	}
	return t, nil
}

// a2aStream tells how a task goes on until it ends or needs somebody.
func (s *web) a2aStream(w http.ResponseWriter, r *http.Request, id json.RawMessage, t core.Task) {
	k := usedKey(r)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	out := http.NewResponseController(w)
	send := func(what string, v any) bool {
		b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{what: v}})
		if err == nil {
			_, err = fmt.Fprintf(w, "data: %s\n\n", b)
		}
		return err == nil && out.Flush() == nil
	}
	if !send("task", s.a2aTask(r, t, nil)) {
		return
	}
	was, _ := s.e.outsideOf(t)
	for quiet := time.Now(); s.e.busyOf(t); {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		if _, ok := s.keys.has(k.ID); !ok {
			return // the account was taken away meanwhile
		}
		t, _ = s.e.Task(t.ID)
		if now, _ := s.e.outsideOf(t); now != was && s.e.busyOf(t) {
			was, quiet = now, time.Now()
			if !send("statusUpdate", map[string]any{"taskId": t.ID, "contextId": s.e.a2aContext(k, t), "status": s.a2aStatus(k, t)}) {
				return
			}
		} else if time.Since(quiet) > 15*time.Second {
			quiet = time.Now()
			if _, err := fmt.Fprint(w, ": still working\n\n"); err != nil || out.Flush() != nil {
				return
			}
		}
	}
	ctx := s.e.a2aContext(k, t)
	for _, a := range s.a2aArtifacts(r, t) {
		if !send("artifactUpdate", map[string]any{"taskId": t.ID, "contextId": ctx, "artifact": a, "lastChunk": true}) {
			return
		}
	}
	send("statusUpdate", map[string]any{"taskId": t.ID, "contextId": ctx, "status": s.a2aStatus(k, t), "metadata": map[string]any{"cost_usd": t.Usage.CostUSD + t.ChildCost}})
}
