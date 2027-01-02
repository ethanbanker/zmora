package daemon

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/memory"
)

// The Model Context Protocol, over HTTP: an agent that speaks it gets the tools below.
// Two generations are answered. Since 2026-07-28 every request stands by itself; before
// that a client said hello first. Nothing is kept between requests for either.

const mcpNow = "2026-07-28"

var mcpBefore = []string{"2025-11-25", "2025-06-18", "2025-03-26"}

type rpcIn struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func rpcReply(w http.ResponseWriter, status int, id json.RawMessage, result any, e *rpcError) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	out := map[string]any{"jsonrpc": "2.0", "id": id}
	if e != nil {
		out["error"] = e
	} else {
		out["result"] = result
	}
	reply(w, status, out)
}

// rpcRead reads one JSON-RPC message, or answers why it cannot.
func rpcRead(w http.ResponseWriter, r *http.Request) (in rpcIn, ok bool) {
	b, ok := body(w, r)
	if !ok {
		return in, false
	}
	if !json.Valid(b) {
		rpcReply(w, 400, nil, nil, &rpcError{Code: -32700, Message: "this is not JSON"})
		return in, false
	}
	if json.Unmarshal(b, &in) != nil || in.Version != "2.0" || in.Method == "" {
		rpcReply(w, 400, nil, nil, &rpcError{Code: -32600, Message: "send one JSON-RPC 2.0 request at a time"})
		return in, false
	}
	return in, true
}

type mcpTool struct {
	Name        string          `json:"name"`
	Title       string          `json:"title"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Annotations map[string]bool `json:"annotations,omitempty"`
}

const taskArg = `"task_id":{"type":"string","description":"From start_task or list_tasks"}`

var waitArg = fmt.Sprintf(`"wait_seconds":{"type":"integer","minimum":0,"maximum":%d,"description":"Answer as soon as it ends or needs somebody, at the latest after this long. Default 25"}`, waitMost)

var mcpTools = []mcpTool{
	{"start_task", "Start a task", "Hand over a piece of work in plain words. A fitting model is picked, the work is done and checked, and you get the result with what it cost. Say what the result is for, where the input is and what would make it wrong. One result per task; several can run at once.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["request"],"properties":{"request":{"type":"string","description":"What should be done, and how to know it is right"},"title":{"type":"string","description":"One line. Optional"},"files":{"type":"boolean","description":"It may make and change files"},"web":{"type":"boolean","description":"It may read web pages"},"send":{"type":"boolean","description":"It may ask to send something out; a person confirms each time"},"harder":{"type":"boolean","description":"Start with the strongest model. Costs more"},"sandboxed":{"type":"boolean","description":"Run it shut in, no network, for untrusted code. Default: an owner full-access seat runs trusted on the machine; other seats are always sandboxed"},"check":{"type":"string","description":"A command that must succeed before it counts as done, starting with $, such as: $ go test ./..."},"max_usd":{"type":"number","description":"The most this one may use"},"attach":{"type":"array","maxItems":20,"items":{"type":"string"},"description":"Files sent before with POST /api/v1/given?name=NAME and the same key, each by the file field of that answer"},"request_id":{"type":"string","description":"A name of your own for this request. Sent again with the same one, it gives the same task instead of a second"},"work_id":{"type":"string","description":"The work of the shared list it is a part of, if you have taken it"},` + waitArg + `}}`), nil},
	{"get_task", "See a task", "How a task stands, and its result once it is done. Waits for it, so there is no need to ask often.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id"],"properties":{` + taskArg + `,` + waitArg + `}}`), map[string]bool{"readOnlyHint": true}},
	{"list_tasks", "Your tasks", "The tasks you started, newest first.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{"limit":{"type":"integer","minimum":1,"maximum":100}}}`), map[string]bool{"readOnlyHint": true}},
	{"answer_task", "Answer its question", "Answer a task whose status is needs_answer. It goes on from there. If it lists choices, send the label of one, or an answer of your own.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id","text"],"properties":{` + taskArg + `,"text":{"type":"string"},` + waitArg + `}}`), nil},
	{"continue_task", "Go on from a result", "Start a new task that goes on from one that has ended, knowing what it was and what came of it.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id","text"],"properties":{` + taskArg + `,"text":{"type":"string","description":"What should be done next"},"request_id":{"type":"string"},` + waitArg + `}}`), nil},
	{"stop_task", "Stop a task", "Stop a task that has not ended, and what it started.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id"],"properties":{` + taskArg + `,"reason":{"type":"string"}}}`), map[string]bool{"destructiveHint": true, "idempotentHint": true}},
	{"read_file", "Read a file of a result", "The text of a file listed in a task's result.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id","number"],"properties":{` + taskArg + `,"number":{"type":"integer","minimum":0,"description":"Its place in the result's list, from 0"}}}`), map[string]bool{"readOnlyHint": true}},
	{"my_account", "What you may do", "What your account may do here, and what is left of today's budget.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`), map[string]bool{"readOnlyHint": true}},
	{"platform", "What this Zmora is", "Version, address, approvals mode, whether execution is trusted or sandboxed, providers, chains, task counts and the next setup step. Check before acting on the machine instead of guessing.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`), map[string]bool{"readOnlyHint": true}},
	{"observability", "People, seats, schedules, disk, knowledge bases, always-allows", "Full access only, read-only: the people and their agent seats with access levels and budgets, the schedules, disk space, each knowledge base's path and mount state, recent knowledge-base changes, and the standing always-allow grants. No keys or other secrets. The look is put in the record.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{}}`), map[string]bool{"readOnlyHint": true}},
	{"task_timeline", "What a task did", "A task's route and steps: tier, provider, model, billing, fallbacks, tools, approvals, cost and evidence. Full access sees every task of its person, and everything when the seat is an owner's.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["task_id"],"properties":{` + taskArg + `}}`), map[string]bool{"readOnlyHint": true}},
	{"schedules", "Schedules", "Full access only: list, create, update, run or remove schedules, as the Schedules page does. Create needs name and cron (or once, an RFC 3339 time); kind task with goal and brief, or reminder with text. Update changes only the fields given. Changes are put in the record.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["action"],"properties":{"action":{"type":"string","enum":["list","create","update","run","remove"]},"id":{"type":"string"},"profile":{"type":"string","description":"Whose; default your person"},"name":{"type":"string"},"cron":{"type":"string","description":"Like 0 3 * * *"},"zone":{"type":"string"},"kind":{"type":"string","enum":["task","reminder","heartbeat","memory","trouble"]},"text":{"type":"string","description":"A reminder's words"},"once":{"type":"string"},"enabled":{"type":"boolean"},"goal":{"type":"string"},"brief":{"type":"string"},"full":{"type":"boolean","description":"Accepted; lists always carry briefs and next_run"}}}`), nil},
	{"retract_memory", "Retract a memory", "Full access only: take one remembered record out of memory by its id (from GET /api/v1/admin/memory?q=...), with a reason. Its linked verbatim chunks are suppressed with it. It stays in the log with who retracted it and why, and restore_memory undoes it.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["id"],"properties":{"id":{"type":"string"},"profile":{"type":"string"},"reason":{"type":"string"}}}`), map[string]bool{"destructiveHint": true}},
	{"restore_memory", "Restore a memory", "Full access only: undo a retraction by id (retracted records list at GET /api/v1/admin/memory?retracted=1), with a reason. Evidence suppressed only through it comes back with it.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["id"],"properties":{"id":{"type":"string"},"profile":{"type":"string"},"reason":{"type":"string"}}}`), nil},
	{"retract_memory_bulk", "Retract memories in bulk", "Full access only: take many records out under a confirmed scope. Give exactly one scope — ids, or query (records whose words include every query word) — plus expected_count, how many records that scope should match, confirmed by counting first; a mismatch retracts nothing and says the real count. A reason is required.",
		json.RawMessage(`{"type":"object","additionalProperties":false,"required":["expected_count","reason"],"properties":{"ids":{"type":"array","items":{"type":"string"}},"query":{"type":"string"},"expected_count":{"type":"integer","minimum":1},"profile":{"type":"string"},"reason":{"type":"string"}}}`), map[string]bool{"destructiveHint": true}},
}

const mcpHelp = "Hand work over with start_task and follow it with get_task, which waits for you. needs_answer: use answer_task. needs_person: a person has to say yes or look in the web page; tell them, you cannot. You see the tasks you started; a full-access seat sees every task of its person, and everything when the seat is an owner's. platform says what this Zmora is and whether execution is trusted or sandboxed; task_timeline says what a task did and which model did it; observability (full access only) says the people, seats, schedules, disk, knowledge bases, recent kb changes and always-allow grants; schedules (full access only) lists, creates, updates, runs and removes them; retract_memory (full access only) takes a wrong record out of memory, retract_memory_bulk does many under a confirmed scope and count, and restore_memory undoes a retraction. Other agents work for the same person: look at list_work before you begin anything of your own, and take_work what you do."

func (s *web) mcp(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.Header().Set("Allow", "POST")
		refuse(w, 405, "this is an MCP endpoint; send a POST")
		return
	}
	in, ok := rpcRead(w, r)
	if !ok {
		return
	}
	var p struct {
		Meta struct {
			Version string          `json:"io.modelcontextprotocol/protocolVersion"`
			Can     json.RawMessage `json:"io.modelcontextprotocol/clientCapabilities"`
		} `json:"_meta"`
		Version string          `json:"protocolVersion"`
		Name    string          `json:"name"`
		Args    json.RawMessage `json:"arguments"`
	}
	if len(in.Params) > 0 && json.Unmarshal(in.Params, &p) != nil {
		rpcReply(w, 400, in.ID, nil, &rpcError{Code: -32602, Message: "the params cannot be read"})
		return
	}
	said := r.Header.Get("MCP-Protocol-Version")
	modern := p.Meta.Version != "" || said != "" && !slices.Contains(mcpBefore, said) || r.Header.Get("Mcp-Method") != ""
	if e := mcpHeaders(r, in.Method, p.Name, p.Meta.Version, len(p.Meta.Can) > 0); modern && e != nil {
		rpcReply(w, 400, in.ID, nil, e)
		return
	}
	if len(in.ID) == 0 { // a notification: there is nothing to do for any
		w.WriteHeader(202)
		return
	}
	about := map[string]any{"name": s.app, "version": s.e.version()}
	answer := func(m map[string]any, keep bool) {
		if modern {
			m["resultType"] = "complete"
			if keep {
				m["ttlMs"], m["cacheScope"] = 300_000, "private"
			}
		}
		rpcReply(w, 200, in.ID, m, nil)
	}
	switch {
	case in.Method == "server/discover" && modern:
		answer(map[string]any{"supportedVersions": append([]string{mcpNow}, mcpBefore...), "capabilities": map[string]any{"tools": map[string]any{}}, "instructions": mcpHelp,
			"_meta": map[string]any{"io.modelcontextprotocol/serverInfo": about}}, true)
	case in.Method == "initialize" && !modern:
		v := p.Version
		if !slices.Contains(mcpBefore, v) {
			v = mcpBefore[0]
		}
		answer(map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": about, "instructions": mcpHelp}, false)
	case in.Method == "ping" && !modern:
		answer(map[string]any{}, false)
	case in.Method == "tools/list":
		answer(map[string]any{"tools": mcpTools}, true)
	case in.Method == "tools/call":
		if !slices.ContainsFunc(mcpTools, func(t mcpTool) bool { return t.Name == p.Name }) {
			rpcReply(w, 200, in.ID, nil, &rpcError{Code: -32602, Message: "there is no tool called " + Visible(core.Ends(p.Name, 80))})
			return
		}
		text, data, err := s.mcpCall(r, p.Name, p.Args)
		m := map[string]any{}
		if err != nil {
			text, m["isError"] = err.Error(), true
		} else if data != nil {
			m["structuredContent"] = data
		}
		m["content"] = []any{map[string]string{"type": "text", "text": text}}
		answer(m, false)
	default:
		status := 200
		if modern {
			status = 404
		}
		rpcReply(w, status, in.ID, nil, &rpcError{Code: -32601, Message: "there is no method " + Visible(core.Ends(in.Method, 80))})
	}
}

// mcpHeaders: what the headers say must be what the body says, so that a proxy that
// looks only at the headers cannot be fooled.
func mcpHeaders(r *http.Request, method, name, version string, can bool) *rpcError {
	h := r.Header
	if v := h.Get("MCP-Protocol-Version"); v != "" && v == version && v != mcpNow || v != "" && version == "" && v != mcpNow {
		return &rpcError{Code: -32022, Message: "Unsupported protocol version", Data: map[string]any{"supported": append([]string{mcpNow}, mcpBefore...), "requested": v}}
	}
	for _, x := range []struct{ name, body string }{{"MCP-Protocol-Version", version}, {"Mcp-Method", method}, {"Mcp-Name", name}} {
		if x.name == "Mcp-Name" && method != "tools/call" {
			continue
		}
		v := h.Get(x.name)
		if enc, ok := strings.CutPrefix(v, "=?base64?"); ok && x.name == "Mcp-Name" {
			b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(enc, "?="))
			if err != nil || !strings.HasSuffix(enc, "?=") {
				return &rpcError{Code: -32020, Message: "Header mismatch: Mcp-Name cannot be decoded"}
			}
			v = string(b)
		}
		if v == "" || v != x.body {
			return &rpcError{Code: -32020, Message: fmt.Sprintf("Header mismatch: %s is missing or not what the body says", x.name)}
		}
	}
	if !can {
		return &rpcError{Code: -32602, Message: "_meta has no io.modelcontextprotocol/clientCapabilities"}
	}
	return nil
}

func (s *web) mcpCall(r *http.Request, name string, args json.RawMessage) (string, any, error) {
	var a struct {
		Ask
		TaskID string `json:"task_id"`
		Text   string `json:"text"`
		Reason string `json:"reason"`
		Number int    `json:"number"`
		Limit  int    `json:"limit"`
		Wait   *int   `json:"wait_seconds"`
		SentAs string `json:"request_id"`

		About   string   `json:"about"`
		Project string   `json:"project"`
		Areas   []string `json:"areas"`
		Look    bool     `json:"look"`
		SizeUSD float64  `json:"size_usd"`
		State   string   `json:"state"`
		Note    string   `json:"note"`
		UsedUSD float64  `json:"used_usd"`

		Action string   `json:"action"`
		ID     string   `json:"id"`
		IDs    []string `json:"ids"`
		Query  string   `json:"query"`
		// ExpectedCount confirms a bulk scope's size before it runs.
		ExpectedCount int    `json:"expected_count"`
		Profile       string `json:"profile"`
		Name          string `json:"name"`
		Cron          string `json:"cron"`
		Zone          string `json:"zone"`
		Kind          string `json:"kind"`
		Once          string `json:"once"`
		Enabled       *bool  `json:"enabled"`
		Goal          string `json:"goal"`
		Brief         string `json:"brief"`
		Full          bool   `json:"full"`

		Summary   string          `json:"summary"`
		Evidence  json.RawMessage `json:"evidence"`
		Artifacts []string        `json:"artifacts"`
		Question  string          `json:"question"`
		Choices   core.Choices    `json:"choices"`
	}
	if len(args) > 0 {
		d := json.NewDecoder(bytes.NewReader(args))
		d.DisallowUnknownFields()
		if err := d.Decode(&a); err != nil {
			return "", nil, errors.New("the arguments are not as the tool describes them: " + err.Error())
		}
	}
	k := usedKey(r)
	wait := 25
	if a.Wait != nil {
		wait = max(0, min(*a.Wait, waitMost))
	}
	show := func(t core.Task, err error) (string, any, error) {
		if err != nil {
			return "", nil, err
		}
		t = s.e.waitFor(r.Context(), t, time.Duration(wait)*time.Second)
		t = s.e.soFar(t)
		return s.e.taskTextOf(t), s.e.agentTaskOf(t), nil
	}
	switch name {
	case "start_task":
		return show(s.startOnce(k, a.SentAs, func() (string, error) { return s.e.AskByKey(k, a.Ask) }))
	case "list_tasks":
		var b strings.Builder
		out := []AgentTask{}
		for _, t := range slices.Backward(s.e.Tasks()) {
			if (t.Profile != k.Person && !(k.Agent != nil && k.Agent.Full && s.e.ownerPerson(k.Person))) || !k.mine(t) || t.Spec.Job != nil {
				continue
			}
			if len(out) == min(100, max(a.Limit, 0)) && a.Limit > 0 || len(out) == 20 && a.Limit <= 0 {
				break
			}
			x := s.e.agentTaskOf(s.e.soFar(t))
			x.Summary, x.Files = "", nil
			out = append(out, x)
			fmt.Fprintf(&b, "%s  %s  $%.3f  %s\n", x.ID, x.Status, x.CostUSD, x.Title)
			if x.BlockedOn != "" {
				fmt.Fprintf(&b, "    %s\n", x.BlockedOn)
			}
		}
		if len(out) == 0 {
			b.WriteString("You have not started any.")
		}
		return b.String(), map[string]any{"tasks": out}, nil
	case "inbox", "heartbeat", "claim_task", "progress_task", "report_task":
		return s.inboxCall(k, name, a.TaskID, a.Note, Report{State: a.State, Summary: a.Summary, Evidence: a.Evidence, Artifacts: a.Artifacts, Reason: a.Reason, Question: a.Question, Note: a.Note, Choices: a.Choices})
	case "list_work", "take_work", "update_work", "add_work":
		return s.workCall(k, name, a.Work, WorkForm{Title: a.Title, About: a.About, Project: a.Project, Areas: a.Areas, Look: a.Look, SizeUSD: a.SizeUSD},
			WorkSays{State: a.State, Note: a.Note, UsedUSD: a.UsedUSD, Areas: a.Areas})
	case "platform":
		text, _ := s.e.hostStatus(r.Context(), k.Person)
		_, mode := s.e.ModeOf(k.Person)
		execution := "sandboxed"
		if s.e.ownerPerson(k.Person) {
			execution = "trusted unless a task asks to be sandboxed"
		}
		counts := map[string]int{}
		for _, t := range s.e.Tasks() {
			if t.Profile == k.Person || k.Agent != nil && k.Agent.Full && s.e.ownerPerson(k.Person) {
				counts[t.State]++
			}
		}
		data := map[string]any{"version": s.e.version(), "approvals": mode, "execution": execution,
			"approvals_detail": s.e.approvalsDetail(k.Person),
			"helper":           HostHere(), "tasks_by_state": counts, "status": text}
		if blocked := s.e.blockedCards(k.Person, s.e.fullSeat(k)); len(blocked) > 0 {
			data["blocked_on_card"] = blocked
		}
		if plugins := s.e.pluginSummary(k.Person); len(plugins) > 0 {
			data["plugins"] = plugins
		}
		if s.e.fullSeat(k) {
			_ = s.e.auditObservability(k)
			data["observability"] = s.e.observabilityOf()
		}
		if data["approvals"] == "" {
			data["approvals"] = "ask"
		}
		return text, data, nil
	case "observability":
		if !s.e.fullSeat(k) {
			return "", nil, errors.New("this is for an owner's full-access seat; an owner can give full access under People")
		}
		if err := s.e.auditObservability(k); err != nil {
			return "", nil, errors.New("the look could not be put in the record, so it was not answered")
		}
		out := s.e.observabilityOf()
		return fmt.Sprintf("%d people, %d seats, %d schedules, %d knowledge bases; disk and the rest are in the structured answer.",
			len(out.People), len(out.Seats), len(out.Schedules), len(out.KnowledgeBases)), out, nil
	case "my_account":
		if k.Agent == nil {
			return "This key is one for programs. It acts as " + k.Person + ", without a limit of its own.", nil, nil
		}
		x := s.e.self(k)
		return fmt.Sprintf("You are %s and work for %s. You can: %s Left today: $%.2f.", k.Name, k.Person, k.Agent.words(s.e.placeOf(k)), x.LeftUSD), x, nil
	case "schedules":
		in := scheduleIn{Profile: a.Profile, ID: a.ID, Name: a.Name, Cron: a.Cron, Zone: a.Zone,
			Kind: a.Kind, Text: a.Text, Once: a.Once, Enabled: a.Enabled, Goal: a.Goal, Full: a.Full}
		if a.Brief != "" {
			in.Brief, _ = json.Marshal(a.Brief)
		}
		out, err := s.e.scheduleBySeat(k, a.Action, in)
		if err != nil {
			return "", nil, err
		}
		b, _ := json.Marshal(out)
		return string(b), out, nil
	case "retract_memory":
		if err := s.e.retractBySeat(k, a.ID, a.Profile, a.Reason); err != nil {
			return "", nil, err
		}
		return "retracted " + a.ID, map[string]any{"id": a.ID, "retracted": true}, nil
	case "restore_memory":
		if err := s.e.restoreBySeat(k, a.ID, a.Profile, a.Reason); err != nil {
			return "", nil, err
		}
		return "restored " + a.ID, map[string]any{"id": a.ID, "restored": true}, nil
	case "retract_memory_bulk":
		ids, suppressed, err := s.e.retractBulkBySeat(k,
			memory.BulkScope{Query: strings.TrimSpace(a.Query), IDs: a.IDs},
			a.ExpectedCount, a.Profile, a.Reason)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("retracted %d records; %d suppressed in all, linked evidence included", len(ids), suppressed),
			map[string]any{"retracted": ids, "count": len(ids), "suppressed": suppressed}, nil
	}
	t, ok := s.e.Task(a.TaskID)
	if !ok || (t.Profile != k.Person && !(k.Agent != nil && k.Agent.Full && s.e.ownerPerson(k.Person))) || !k.mine(t) {
		return "", nil, errNoTask
	}
	switch name {
	case "task_timeline":
		evs, err := s.e.EventsOf(t)
		if err != nil {
			return "", nil, errors.New("the steps could not be read")
		}
		steps := s.e.displaySteps(routeOf(evs))
		var cost, children float64
		var b strings.Builder
		for _, st := range steps {
			switch st.Kind {
			case "model":
				cost += st.CostUSD
			case "returned":
				children += st.CostUSD
			}
			fmt.Fprintf(&b, "%s %s %s %s %s\n", st.TS, st.Kind, st.Tool, st.Provider+"/"+cmp.Or(st.ModelDisplay, st.Model), st.Detail)
		}
		return b.String(), map[string]any{"task": s.e.agentTaskOf(s.e.soFar(t)), "timeline": steps,
			"routes": s.e.routesLineOf(evs), "model_cost_usd": cost, "children_cost_usd": children,
			"total_cost_usd": cost + children}, nil
	case "answer_task":
		if err := s.e.AnswerByKey(r.Context(), k, t, a.Text); err != nil {
			return "", nil, err
		}
		t, _ = s.e.Task(t.ID)
	case "continue_task":
		return show(s.startOnce(k, a.SentAs, func() (string, error) { return s.e.FollowByKey(k, t, a.Text) }))
	case "stop_task":
		if err := s.stopByKey(k, t, a.Reason); err != nil {
			return "", nil, err
		}
		t, _ = s.e.Task(t.ID)
		wait = 0
	case "read_file":
		file, b, err := s.e.ReadFile(r.Context(), t, a.Number)
		if err != nil {
			return "", nil, err
		}
		if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
			return "", nil, fmt.Errorf("%s is not text. Get it from %s", file, s.fileURL(r, t, a.Number))
		}
		return string(b), nil, nil
	}
	return show(t, nil)
}

func (s *web) fileURL(r *http.Request, t core.Task, n int) string {
	return fmt.Sprintf("%s/api/v1/tasks/%s/files/%d", s.base(r), t.ID, n)
}

func (s *web) stopByKey(k APIKey, t core.Task, reason string) error {
	if t.Terminal() {
		return errors.New("this task has ended already")
	}
	why := "with the key " + k.Name
	if reason = strings.TrimSpace(reason); reason != "" {
		why += ": " + reason
	}
	if err := s.e.Kill(t.ID, core.Killed{By: k.Person, Reason: why}); err != nil {
		return errors.New("it could not be stopped: " + err.Error())
	}
	return nil
}

// AgentTask is what an agent needs to know of a task, and no more: it pays for each word.
type AgentTask struct {
	ID     string `json:"task_id"`
	Title  string `json:"title"`
	Status string `json:"status"`
	Note   string `json:"note,omitempty"`
	// BlockedOn names the card this task is waiting on, when it is.
	BlockedOn string       `json:"blocked_on,omitempty"`
	Choices   core.Choices `json:"choices,omitempty"` // ready answers; the text of one answers it
	Summary   string       `json:"summary,omitempty"`
	Files     []string     `json:"files,omitempty"`
	CostUSD   float64      `json:"cost_usd"`
}

func agentTask(t core.Task) AgentTask {
	st, note := outside(t)
	x := AgentTask{ID: t.ID, Title: t.Spec.Goal, Status: st, Note: note, Choices: t.Choices, CostUSD: t.Usage.CostUSD + t.ChildCost}
	if t.Result != nil && st == "done" {
		x.Summary, x.Files = t.Result.Summary, t.Result.Artifacts
	}
	return x
}

func taskText(t core.Task) string {
	x := agentTask(t)
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", x.ID, strings.ReplaceAll(x.Status, "_", " "))
	if x.Note != "" {
		b.WriteString("\n" + x.Note)
	}
	if x.Summary != "" {
		b.WriteString("\n" + x.Summary)
	}
	for i, f := range x.Files {
		fmt.Fprintf(&b, "\nfile %d: %s", i, f)
	}
	fmt.Fprintf(&b, "\nused $%.3f", x.CostUSD)
	return b.String()
}

func mimeOf(name string) string {
	if m := mime.TypeByExtension(path.Ext(name)); m != "" {
		return m
	}
	return "application/octet-stream"
}
