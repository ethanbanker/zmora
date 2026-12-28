package hand

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"zmora/internal/core"
)

// Connectors: MCP servers on the web, spoken to over streamable HTTP with the key of an
// account. Every call is a session of its own, so nothing is kept between two of them.

const (
	connectorTime   = 3 * time.Minute
	connectorTools  = 200
	connectorSchema = 16 << 10 // a tool that takes more to describe is not offered
)

// webMCP is one session.
type webMCP struct {
	a              Account
	to             *url.URL
	http           *http.Client
	session, speak string
	next           int64
}

func newWebMCP(a Account, to *url.URL) *webMCP {
	check := publicOnly
	if a.Local {
		check = atHome
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: check}
	return &webMCP{a: a, to: to, http: &http.Client{Transport: &http.Transport{DialContext: d.DialContext},
		// The key would go along, and a call could happen twice.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

// refused is an answer that says nothing was done.
type refused string

func (e refused) Error() string { return string(e) }

// ErrWho: the server wants to know who asks, and nobody told it.
var ErrWho error = refused("it wants a key or a sign-in")

const notTaken = " does not take this key (401)"

// NotTaken says if a call came back because its key is no good any more.
func NotTaken(why string) bool { return strings.Contains(why, notTaken) }

func (m *webMCP) do(ctx context.Context, method string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, m.to.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for k, v := range m.a.Extra {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "zmora/2")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	if m.speak != "" {
		req.Header.Set("MCP-Protocol-Version", m.speak)
	}
	if m.session != "" {
		req.Header.Set("Mcp-Session-Id", m.session)
	}
	if m.a.Secret != "" {
		req.Header.Set(m.a.Header, m.a.Prefix+m.a.Secret)
	}
	return m.http.Do(req)
}

func (m *webMCP) send(ctx context.Context, msg map[string]any) (*http.Response, error) {
	msg["jsonrpc"] = "2.0"
	b, err := json.Marshal(msg)
	if err != nil {
		return nil, refused(err.Error())
	}
	resp, err := m.do(ctx, "POST", b)
	if err != nil {
		var op *net.OpError
		if errors.As(err, &op) && op.Op == "dial" {
			return nil, refused(fmt.Sprintf("%s could not be reached: %v", m.to.Host, op.Err))
		}
		return nil, err
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	switch c := resp.StatusCode; {
	case c == 401 && m.a.Secret == "":
		return nil, ErrWho
	case c == 403 && m.a.Secret == "":
		return nil, refused(fmt.Sprintf("%s wants a key (%d)", m.to.Host, c))
	case c == 401:
		return nil, refused(m.to.Host + notTaken + ". Part of it may be missing, or it has ended")
	case c == 403:
		return nil, refused(fmt.Sprintf("%s takes this key, but not for this (%d)", m.to.Host, c))
	case c < 500:
		return nil, refused(fmt.Sprintf("%s answered %d. Is this the address of an MCP server?", m.to.Host, c))
	}
	return nil, fmt.Errorf("%s answered %d", m.to.Host, resp.StatusCode)
}

// request asks and waits for the answer, which comes alone or in a stream of events. What
// else the server says on the way, or wants to know from us, is passed over.
func (m *webMCP) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	m.next++
	resp, err := m.send(ctx, map[string]any{"id": m.next, "method": method, "params": params})
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if s := resp.Header.Get("Mcp-Session-Id"); method == "initialize" {
		m.session = s
	}
	mine := func(b []byte) (json.RawMessage, bool, error) {
		var r struct {
			ID     json.RawMessage
			Method string
			mcpReply
		}
		if json.Unmarshal(b, &r) != nil || r.Method != "" || string(r.ID) != fmt.Sprint(m.next) {
			return nil, false, nil
		}
		if r.Error != nil {
			return nil, true, serverError(clip(fmt.Sprintf("the server says: %s (%d)", r.Error.Message, r.Error.Code), 500))
		}
		return r.Result, true, nil
	}
	kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	body := &io.LimitedReader{R: resp.Body, N: mcpMessage}
	if kind != "text/event-stream" {
		b, err := io.ReadAll(body)
		if err != nil {
			return nil, err
		}
		if r, ok, err := mine(b); ok {
			return r, err
		}
		return nil, errors.New(m.to.Host + " did not answer as an MCP server does")
	}
	lines := bufio.NewScanner(body)
	lines.Buffer(make([]byte, 64<<10), mcpMessage)
	var data []byte
	for lines.Scan() {
		if v, ok := bytes.CutPrefix(lines.Bytes(), []byte("data:")); ok {
			data = append(append(data, bytes.TrimPrefix(v, []byte(" "))...), '\n')
		} else if len(lines.Bytes()) == 0 {
			if r, ok, err := mine(data); ok {
				return r, err
			}
			data = data[:0]
		}
	}
	if err := lines.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("the answer broke off")
}

func (m *webMCP) hello(ctx context.Context) (name string, err error) {
	b, err := m.request(ctx, "initialize", map[string]any{"protocolVersion": mcpVersion, "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "zmora", "version": version}})
	if err != nil {
		return "", err
	}
	var hi struct {
		ProtocolVersion string
		ServerInfo      struct{ Name, Title string }
	}
	if json.Unmarshal(b, &hi) != nil || hi.ProtocolVersion == "" {
		return "", errors.New(m.to.Host + " did not answer as an MCP server does")
	}
	m.speak = hi.ProtocolVersion
	resp, err := m.send(ctx, map[string]any{"method": "notifications/initialized"})
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	if hi.ServerInfo.Title != "" {
		return clip(hi.ServerInfo.Title, 60), nil
	}
	return clip(hi.ServerInfo.Name, 60), nil
}

// bye ends the session. Nobody waits long for it.
func (m *webMCP) bye() {
	if m.session != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if resp, err := m.do(ctx, "DELETE", nil); err == nil {
			resp.Body.Close()
		}
	}
	m.http.CloseIdleConnections()
}

// ListConnector asks a server what it offers. left counts what cannot be offered here. The
// error is for a person.
func ListConnector(ctx context.Context, a Account, id, base string) (name string, tools []core.ServiceTool, left int, err error) {
	u, err := AccountBase(base, a.Local)
	if err != nil {
		return "", nil, 0, err
	}
	m := newWebMCP(a, u)
	defer m.bye()
	defer func() {
		if err != nil && !errors.Is(err, ErrWho) {
			err = errors.New(string(hidden([]byte(err.Error()), &a)))
		}
	}()
	if name, err = m.hello(ctx); err != nil {
		return "", nil, 0, err
	}
	seen, cursor := map[string]bool{}, ""
	for page := 0; page < 50; page++ {
		params := map[string]string{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		b, err := m.request(ctx, "tools/list", params)
		if err != nil {
			return "", nil, 0, err
		}
		var list struct {
			Tools []struct {
				mcpToolDef
				Annotations struct{ ReadOnlyHint bool }
			}
			NextCursor string
		}
		if json.Unmarshal(b, &list) != nil {
			return "", nil, 0, errors.New("its list of tools cannot be read")
		}
		for _, t := range list.Tools {
			var schema struct{ Type string }
			as := core.ServiceToolName(id, t.Name)
			if !core.ServiceToolFits(id, t.Name) || seen[as] || len(t.InputSchema) > connectorSchema || json.Unmarshal(t.InputSchema, &schema) != nil || schema.Type != "object" || len(tools) == connectorTools {
				left++
				continue
			}
			seen[as] = true
			var in bytes.Buffer
			json.Compact(&in, hidden(t.InputSchema, &a))
			tools = append(tools, core.ServiceTool{Name: t.Name, About: string(hidden([]byte(clip(t.Description, mcpAbout)), &a)), Input: in.Bytes(), Reads: t.Annotations.ReadOnlyHint})
		}
		if cursor = list.NextCursor; cursor == "" {
			break
		}
	}
	if len(tools) == 0 {
		return "", nil, left, errors.New(u.Host + " offers no tools that can be used here")
	}
	return name, tools, left, nil
}

// connector prepares a call of one tool of a server.
func connector(req Request, base, tool string) (runner, time.Duration, error) {
	if req.Class != core.ClassExternalRead && req.Class != core.ClassExternalWrite {
		return nil, 0, fmt.Errorf("a connector has no %s tool", req.Class)
	}
	var args map[string]json.RawMessage
	if json.Unmarshal(req.Input, &args) != nil || args == nil {
		return nil, 0, errors.New("the input is not a JSON object")
	}
	u, err := AccountBase(base, req.Account.Local)
	if err != nil {
		return nil, 0, err
	}
	a, reads := *req.Account, req.Class == core.ClassExternalRead
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		ctx, cancel := context.WithTimeout(ctx, connectorTime-5*time.Second)
		defer cancel()
		m := newWebMCP(a, u)
		defer m.bye()
		said := func(err error) string { return string(hidden([]byte(err.Error()), &a)) }
		if _, err := m.hello(ctx); err != nil {
			return result{code: 1, err: "nothing was run: " + said(err)}
		}
		b, err := m.request(ctx, "tools/call", map[string]any{"name": tool, "arguments": args})
		if err != nil {
			var no refused
			var says serverError
			if reads || errors.As(err, &no) || errors.As(err, &says) {
				return result{code: 1, err: said(err)}
			}
			return result{code: -1, lost: true, err: "the answer did not arrive, so it may have been done: " + said(err)}
		}
		var text bytes.Buffer
		r := writeMCP(b, &text)
		out.Write(hidden(text.Bytes(), &a))
		r.lost = r.lost && !reads
		if r.err != "" {
			r.err = said(errors.New(r.err))
		}
		return r
	}, connectorTime, nil
}
