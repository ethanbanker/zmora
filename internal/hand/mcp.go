package hand

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"zmora/internal/core"
)

// Tools of MCP servers that speak over stdio. The hand starts each server, asks
// what it offers, and offers that as tools of its own. What a server says about
// its tools is its own words: it decides nothing. The risk class is what the
// owner wrote in the tools file, and without one a person approves every call.

const (
	FromMCP = "MCP server " // and its name

	mcpMessage = 4 << 20 // the largest message read from a server
	mcpAbout   = 400     // characters of a description from a server
	mcpSchema  = 64 << 10
	mcpTools   = 500
	mcpVersion = "2025-06-18"
)

var mcpStart = 15 * time.Second // to start, and to list its tools

// MCPServer is one server as the tools file names it. It gets no environment
// but Env, and runs in the work folder, outside the sandbox.
type MCPServer struct {
	Name     string            `json:"name"`
	Command  string            `json:"command"`
	Args     []string          `json:"args,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	Class    string            `json:"class,omitempty"`   // of every tool not in Classes
	Classes  map[string]string `json:"classes,omitempty"` // by the server's name of a tool
	TimeoutS int               `json:"timeout_s,omitempty"`
}

var mcpNameRE = regexp.MustCompile(`^[a-z][a-z0-9]{0,19}$`)

// CheckMCP is what a hand checks of its servers before it starts any.
func CheckMCP(servers []MCPServer) error {
	seen := map[string]bool{}
	for _, m := range servers {
		switch {
		case !mcpNameRE.MatchString(m.Name):
			return fmt.Errorf("MCP server %q: a name is lower-case letters and digits, at most 20", m.Name)
		case seen[m.Name]:
			return fmt.Errorf("MCP server %s is named twice", m.Name)
		case !filepath.IsAbs(m.Command):
			return fmt.Errorf("MCP server %s: use an absolute path for %q", m.Name, m.Command)
		case m.Class != "" && !slices.Contains(classes, m.Class):
			return fmt.Errorf("MCP server %s: class %q is not one of %s", m.Name, m.Class, strings.Join(classes, ", "))
		case m.TimeoutS < 0 || m.TimeoutS > int(defaultTimeout/time.Second):
			return fmt.Errorf("MCP server %s: timeout_s is from 1 to %d", m.Name, int(defaultTimeout/time.Second))
		}
		if _, err := exec.LookPath(m.Command); err != nil {
			return fmt.Errorf("MCP server %s: %w", m.Name, err)
		}
		for tool, class := range m.Classes {
			if !slices.Contains(classes, class) {
				return fmt.Errorf("MCP server %s, tool %s: class %q is not one of %s", m.Name, tool, class, strings.Join(classes, ", "))
			}
		}
		seen[m.Name] = true
	}
	return nil
}

var classes = []string{core.ClassRead, core.ClassWork, core.ClassExternalRead, core.ClassExternalWrite, core.ClassDestructive, core.ClassSpend}

// mcpServer is a server for the life of the hand. Its tools are fixed when the
// hand starts; a server that offers others later is not used again.
type mcpServer struct {
	def  MCPServer
	work string

	mu      sync.Mutex
	conn    *mcpConn
	list    string // what it offered at the start
	changed string // why it is not used any more
}

type mcpTool struct {
	srv  *mcpServer
	name string // the server's own
}

// startMCP asks every server for its tools. One that cannot be asked adds no
// tools, and the hand still starts; Problems says why.
func (s *Server) startMCP(servers []MCPServer) error {
	if err := CheckMCP(servers); err != nil {
		return err
	}
	s.mcp = map[string]*mcpTool{}
	taken := map[string]bool{"delegate": true, core.ActComplete: true, core.ActBlocked: true}
	for _, t := range slices.Concat(core.Builtins, core.Inside, s.opt.Tools) {
		taken[t.Name] = true
	}
	for _, def := range servers {
		m := &mcpServer{def: def, work: s.work}
		problem := func(format string, a ...any) {
			p := fmt.Sprintf("MCP server %s: ", def.Name) + fmt.Sprintf(format, a...)
			s.problems = append(s.problems, p)
			fmt.Fprintln(os.Stderr, "hand: "+p)
		}
		ctx, cancel := context.WithTimeout(context.Background(), mcpStart)
		c, tools, list, err := m.dial(ctx)
		cancel()
		if err != nil {
			problem("it offers no tools, as it could not be asked: %v", err)
			continue
		}
		m.conn, m.list = c, list
		known := map[string]bool{}
		for _, t := range tools {
			known[t.Name] = true
			name := def.Name + "_" + strings.Map(func(r rune) rune {
				if r < 128 && (unicode.IsLower(r) || unicode.IsDigit(r) || r == '_') {
					return r
				}
				if r < 128 && unicode.IsUpper(r) {
					return unicode.ToLower(r)
				}
				return '_'
			}, t.Name)
			class := def.Classes[t.Name]
			if class == "" {
				class = def.Class
			}
			if class == "" {
				class = core.ClassExternalWrite
			}
			var schema struct{ Type string }
			switch {
			case len(name) > 41 || !core.ToolName(name):
				problem("its tool %q cannot be offered: the name would be %s, which does not fit", clip(t.Name, 60), clip(name, 60))
			case taken[name]:
				problem("its tool %q cannot be offered: the name %s is taken", clip(t.Name, 60), name)
			case len(t.InputSchema) > mcpSchema || json.Unmarshal(t.InputSchema, &schema) != nil || schema.Type != "object":
				problem("its tool %q cannot be offered: what it takes is not a JSON schema of type object", clip(t.Name, 60))
			default:
				taken[name] = true
				about := fmt.Sprintf("Tool %q of the MCP server %q. What the server says it does, not checked: %s", clip(t.Name, 60), def.Name, clip(t.Description, mcpAbout))
				s.opt.Tools = append(s.opt.Tools, core.Tool{Name: name, Class: class, Description: about, Input: t.InputSchema,
					Command: append([]string{def.Command}, def.Args...), From: FromMCP + def.Name})
				s.mcp[name] = &mcpTool{m, t.Name}
			}
		}
		for tool := range def.Classes {
			if !known[tool] {
				problem("the tools file gives a class to %s, which it does not offer", tool)
			}
		}
	}
	return nil
}

func clip(s string, n int) string {
	s = strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

type mcpToolDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// dial starts the server, introduces the hand and lists the tools. list sums up
// the tools, so that a change shows.
func (m *mcpServer) dial(ctx context.Context) (c *mcpConn, tools []mcpToolDef, list string, err error) {
	c, err = startConn(m.def, m.work)
	if err != nil {
		return nil, nil, "", err
	}
	started := c
	defer func() {
		if err != nil {
			started.kill()
		}
	}()
	init, err := c.request(ctx, "initialize", map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "zmora", "version": version}})
	var hello struct{ ProtocolVersion string }
	if err == nil && (json.Unmarshal(init, &hello) != nil || hello.ProtocolVersion == "") {
		err = errors.New("its answer to initialize says no protocol version")
	}
	if err == nil {
		err = c.notify("notifications/initialized", nil)
	}
	cursor := ""
	for err == nil {
		var params any
		if cursor != "" {
			params = map[string]string{"cursor": cursor}
		}
		var page struct {
			Tools      []mcpToolDef
			NextCursor string
		}
		var b json.RawMessage
		if b, err = c.request(ctx, "tools/list", params); err != nil {
			break
		}
		if err = json.Unmarshal(b, &page); err != nil {
			err = errors.New("its list of tools cannot be read")
			break
		}
		tools = append(tools, page.Tools...)
		if len(tools) > mcpTools {
			err = fmt.Errorf("it offers more than %d tools", mcpTools)
		}
		if cursor = page.NextCursor; cursor == "" {
			break
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("it did not answer within %s", mcpStart)
	}
	if err != nil {
		return nil, nil, "", err
	}
	slices.SortFunc(tools, func(a, b mcpToolDef) int { return strings.Compare(a.Name, b.Name) })
	var sum bytes.Buffer
	for _, t := range tools {
		var schema bytes.Buffer
		json.Compact(&schema, t.InputSchema)
		json.NewEncoder(&sum).Encode([]string{t.Name, t.Description, schema.String()})
	}
	h := sha256.Sum256(sum.Bytes())
	return c, tools, hex.EncodeToString(h[:]), nil
}

// ready gives the running server, or starts it again after it ended. A server
// whose tools have changed is not used: the owner restarts the hand to take
// the new ones, having looked at them.
func (m *mcpServer) ready() (*mcpConn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed == "" && m.conn != nil && m.conn.changed() {
		m.changed = "it said its tools changed"
	}
	if m.changed != "" {
		return nil, fmt.Errorf("the MCP server %s is not used any more: %s since the hand started. Restart the hand to take its new tools", m.def.Name, m.changed)
	}
	if m.conn != nil && m.conn.alive() {
		return m.conn, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), mcpStart)
	defer cancel()
	c, _, list, err := m.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("the MCP server %s did not start again: %w", m.def.Name, err)
	}
	if list != m.list {
		c.kill()
		m.changed = "it offers other tools"
		return nil, fmt.Errorf("the MCP server %s is not used any more: it offers other tools than when the hand started. Restart the hand to take them", m.def.Name)
	}
	m.conn = c
	return c, nil
}

func (m *mcpServer) timeout() time.Duration {
	if m.def.TimeoutS > 0 {
		return time.Duration(m.def.TimeoutS) * time.Second
	}
	return defaultTimeout
}

// runner calls the tool once. Once the call went to the server it may have
// done something, so a call that breaks off then is lost, never repeated.
func (t *mcpTool) runner(input json.RawMessage) runner {
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		var args map[string]json.RawMessage
		if json.Unmarshal(input, &args) != nil || args == nil {
			return result{code: -1, err: "nothing was run: the input is not a JSON object"}
		}
		c, err := t.srv.ready()
		if err != nil {
			return result{code: -1, err: "nothing was run: " + err.Error()}
		}
		b, err := c.request(ctx, "tools/call", map[string]any{"name": t.name, "arguments": args})
		if err != nil {
			var said serverError
			switch {
			case errors.As(err, &said):
				return result{code: 1, err: err.Error()}
			case ctx.Err() != nil:
				c.kill() // it could still be at work
				return result{code: -1, err: "the call was ended, and the server with it, as it may have been at work"}
			}
			c.kill()
			return result{code: -1, lost: true, err: fmt.Sprintf("the MCP server %s broke off during this call, so it may have done some or all of it: %v", t.srv.def.Name, err)}
		}
		return writeMCP(b, out)
	}
}

// writeMCP writes what a tool answered as text.
func writeMCP(b json.RawMessage, out io.Writer) result {
	var r struct {
		Content []struct {
			Type, Text string
			Resource   struct{ URI, Text string }
		}
		StructuredContent json.RawMessage
		IsError           bool
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return result{code: -1, lost: true, err: "the server's answer cannot be read, so what it did is not known"}
	}
	for _, x := range r.Content {
		switch {
		case x.Type == "text":
			io.WriteString(out, x.Text+"\n")
		case x.Type == "resource" && x.Resource.Text != "":
			io.WriteString(out, x.Resource.Text+"\n")
		default:
			fmt.Fprintf(out, "[%s, not shown]\n", clip(x.Type, 30))
		}
	}
	if len(r.Content) == 0 && len(r.StructuredContent) > 0 {
		out.Write(append(r.StructuredContent, '\n'))
	}
	if r.IsError {
		return result{code: 1}
	}
	return result{}
}

// mcpConn is one running server.
type mcpConn struct {
	cmd *exec.Cmd
	in  io.WriteCloser

	wmu     sync.Mutex
	mu      sync.Mutex
	next    int64
	pending map[int64]chan mcpReply
	err     error // why it ended
	done    chan struct{}
	newList bool
	killed  bool
}

type mcpReply struct {
	Result json.RawMessage
	Error  *struct {
		Code    int
		Message string
	}
}

type serverError string

func (e serverError) Error() string { return string(e) }

func startConn(def MCPServer, work string) (*mcpConn, error) {
	cmd := exec.Command(def.Command, def.Args...)
	cmd.Dir, cmd.Env = work, []string{}
	for k, v := range def.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stderr = &firstPart{w: os.Stderr, left: 64 << 10}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGKILL}
	cmd.WaitDelay = 2 * time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	outR, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &mcpConn{cmd: cmd, in: in, pending: map[int64]chan mcpReply{}, done: make(chan struct{})}
	go c.read(outR)
	return c, nil
}

// read takes the server's messages until it ends or says something that is not
// one, which ends it.
func (c *mcpConn) read(r io.Reader) {
	br := bufio.NewReaderSize(r, 64<<10)
	var err error
	for err == nil {
		var line []byte
		if line, err = readLine(br); err != nil {
			break
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var m struct {
			ID     *int64
			Method string
			mcpReply
		}
		if json.Unmarshal(line, &m) != nil {
			err = errors.New("it wrote something that is not JSON-RPC")
			break
		}
		switch {
		case m.Method == "notifications/tools/list_changed":
			c.mu.Lock()
			c.newList = true
			c.mu.Unlock()
		case m.Method != "" && m.ID != nil: // it asks something of the hand: nothing is offered
			c.send(map[string]any{"jsonrpc": "2.0", "id": *m.ID, "error": map[string]any{"code": -32601, "message": "not offered by this client"}})
		case m.Method == "" && m.ID != nil:
			c.mu.Lock()
			ch := c.pending[*m.ID]
			delete(c.pending, *m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m.mcpReply
			}
		}
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("it ended")
	}
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	close(c.done)
	c.kill()
}

func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		part, err := br.ReadSlice('\n')
		line = append(line, part...)
		if len(line) > mcpMessage {
			return nil, fmt.Errorf("it answered with more than %d MB at once", mcpMessage>>20)
		}
		if !errors.Is(err, bufio.ErrBufferFull) {
			return line, err
		}
	}
}

func (c *mcpConn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err = c.in.Write(append(b, '\n'))
	return err
}

func (c *mcpConn) notify(method string, params any) error {
	m := map[string]any{"jsonrpc": "2.0", "method": method}
	if params != nil {
		m["params"] = params
	}
	return c.send(m)
}

func (c *mcpConn) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	ch := make(chan mcpReply, 1)
	c.mu.Lock()
	c.next++
	id := c.next
	c.pending[id] = ch
	c.mu.Unlock()
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	// A server that stopped reading would hold the write for ever. Whoever's time
	// is up ends the server anyway.
	free := context.AfterFunc(ctx, c.kill)
	err := c.send(m)
	free()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	} else if err != nil {
		return nil, c.why(err)
	}
	select {
	case r := <-ch:
		if r.Error != nil {
			return nil, serverError("the server says: " + clip(r.Error.Message, 300))
		}
		return r.Result, nil
	case <-c.done:
		return nil, c.why(nil)
	case <-ctx.Done():
		c.notify("notifications/cancelled", map[string]any{"requestId": id, "reason": "ended by the hand"})
		return nil, ctx.Err()
	}
}

func (c *mcpConn) why(err error) error {
	select {
	case <-c.done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.err
	case <-time.After(100 * time.Millisecond):
		return err
	}
}

func (c *mcpConn) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *mcpConn) changed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.newList
}

// kill ends the server and everything it started. It is waited for, so that no
// process is left behind.
func (c *mcpConn) kill() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.killed {
		return
	}
	c.killed = true
	endGroup(c.cmd)
	c.in.Close()
	go c.cmd.Wait()
}

// firstPart passes on the first part of what a server writes to its stderr.
type firstPart struct {
	w    io.Writer
	left int
}

func (l *firstPart) Write(p []byte) (int, error) {
	if n := min(len(p), l.left); n > 0 {
		l.w.Write(p[:n])
		l.left -= n
	}
	return len(p), nil
}
