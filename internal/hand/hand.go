// Package hand is a small HTTP server that executes calls on a machine, and the
// client for it. The four-request shape is borrowed as a design from leech
// (consolelabs/leech, MIT); no code was copied.
//
// Commands written by a model run in a sandbox (see sandbox.go). The hand's own
// tools are programs the machine's owner put there, and run as they are.
//
// Every call is written to a ledger on disk before its command starts, so a
// call id executes at most once for the life of the ledger.
package hand

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"zmora/internal/core"
	"zmora/internal/doctor"
)

const (
	Running = "running"
	Done    = "done"
	FailedS = "failed"
	Stopped = "stopped"
	Lost    = "lost" // the hand restarted while it ran: may have run

	ledgerHeader = "X-Hand-Ledger"
	MaxOutput    = 1 << 20 // returned to the daemon; the hand's file keeps up to maxFile
	maxFile      = 64 << 20

	defaultTimeout = 30 * time.Minute
	keepTmp        = 7 * 24 * time.Hour // a task's /tmp, after its last call

	// Where a tool comes from, as Hello says.
	FromFile    = "tools file"
	FromBrowser = "browser"

	// Reasons for stopping a call that are not the call's fault.
	StopEmergency = "emergency stop"
	StopKilled    = "task killed"
)

type Request struct {
	Tool    string          `json:"tool"`
	Class   string          `json:"class"`
	Command []string        `json:"command,omitempty"` // definition the caller has of a hand's own tool
	Input   json.RawMessage `json:"input"`
	// Files that the command names must still be as they were when a person said yes.
	Files []core.File `json:"files,omitempty"`
	// Hash is core.ApprovalHash of all of the above. The hand works it out again.
	Hash  string   `json:"hash"`
	Task  string   `json:"task,omitempty"` // calls of one task share a private /tmp
	Write []string `json:"write"`          // what may change, relative to Dir
	Dir   string   `json:"dir,omitempty"`  // the part of the workspace that is all of it for this call
	// Copy: the task works on its own copy of the workspace. Land: if this command
	// succeeds, the copy's changes go to the workspace.
	Copy bool `json:"copy,omitempty"`
	Land bool `json:"land,omitempty"`
	// Hide is a folder of the workspace this call must not see, but for Keep.
	Hide string   `json:"hide,omitempty"`
	Keep []string `json:"keep,omitempty"`
	// Busy is what other tasks are writing now, relative to Dir. Read-only for this
	// call, whatever Write says. A copy is not kept over them.
	Busy []string `json:"busy,omitempty"`
	// Spare: files the task does not name are not deleted.
	Spare *Spare `json:"spare,omitempty"`
	// Account holds a key, so it is taken out before anything is written down.
	Account *Account `json:"account,omitempty"`
	// Plugin holds agent-written code; taken out before writing down too.
	Plugin *PluginCall `json:"plugin,omitempty"`
	// Browser is whose browser a call uses, when tasks share one. Otherwise it is Task's.
	Browser string `json:"browser,omitempty"`
	// Given are files a person attached. The hand has them; see given.go.
	Given []core.Attached `json:"given,omitempty"`
	// Trusted: the owner's own work, run on the host (see trusted.go). Only a
	// hand configured to allow it honours this; another runs it sandboxed and
	// says so. Sandboxed is the explicit opposite, for untrusted code. The
	// two together are refused.
	Trusted   bool `json:"trusted,omitempty"`
	Sandboxed bool `json:"sandboxed,omitempty"`
}

// NewRequest seals a request with its hash.
func NewRequest(tool, class string, command []string, input json.RawMessage, files ...core.File) Request {
	r := Request{Tool: tool, Class: class, Command: command, Input: input, Hash: core.ApprovalHash(tool, class, command, input, files...)}
	for _, f := range files {
		r.Files = append(r.Files, core.File{Path: f.Path, Sum: f.Sum})
	}
	return r
}

type Status struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	ExitCode   int    `json:"exit_code"`
	Output     string `json:"output"`
	OutputSize int64  `json:"output_size"`
	Error      string `json:"error,omitempty"`
	// Refused lists what the sandbox did not let happen.
	Refused []string `json:"refused,omitempty"`
	// Notes are plain facts about how the call ran.
	Notes []string `json:"notes,omitempty"`
	// Kept are the files that Spare kept.
	Kept []string `json:"kept,omitempty"`
}

type Hello struct {
	Name    string      `json:"name"`
	Ledger  string      `json:"ledger"`
	Dir     string      `json:"dir"`
	Tools   []core.Tool `json:"tools"` // its own, beyond core.Builtins
	Version string      `json:"version"`
	PID     int         `json:"pid"` // on its own machine
	// Problems says which tools it could not offer, and why.
	Problems []string `json:"problems,omitempty"`
	// Seen are the folders on its machine that some command can read.
	Seen []string `json:"seen,omitempty"`
	// Trusted: this hand honours trusted execution (the owner's own work on
	// the host). A remote hand says so only when configured to.
	Trusted bool `json:"trusted,omitempty"`
}

// Options configure a hand. Show adds paths commands may read. Credentials are
// readable only by a command that has network, which a person approved. Private
// paths no command may see; the hand proves that before it starts.
type Options struct {
	Name, State, Work, Token string
	Show, Credentials        []string
	Private                  []string
	Tools                    []core.Tool
	Limits                   Limits
	MCP                      []MCPServer
	Browser                  string // the program, or "" for none
	// AllowTrusted honours Request.Trusted. The local hand allows it; a hand
	// other machines reach only when its owner explicitly configures it.
	AllowTrusted  bool
	TrustedLimits Limits // raised limits for trusted commands; zero is the default
	// Network: other machines reach it, over TLS. Then only tokens given to a
	// daemon that joined count, and Token is not needed.
	Network bool
}

type ShellInput struct {
	Command  string `json:"command"`
	TimeoutS int    `json:"timeout_s,omitempty"`
}

type record struct {
	Status
	Request Request `json:"request"`
	Started string  `json:"started"`
}

type Server struct {
	name, state, work, token, ledger string
	opt                              Options

	mu      sync.Mutex
	calls   map[string]*live
	landing sync.Mutex           // one copy at a time goes to the workspace; also guards claims
	claims  map[*copied][]string // files of the copies being checked right now

	mcp      map[string]*mcpTool // by the name a task knows; fixed at the start
	problems []string
	joins    joins
	reach    func(network, address string, c syscall.RawConn) error // what a browser may open; nil is publicOnly

	givenMu   sync.Mutex
	browserMu sync.Mutex
	browsers  map[string]*browser // by the task or conversation that has it
}

type live struct {
	end     context.CancelFunc
	stopped string // why it was ended early
	task    string
	started time.Time
	out     *cappedWriter
}

// NewServer opens (or creates) the ledger in the state directory. Calls left
// running by a previous process are marked lost: they may have run, in full or
// in part.
func NewServer(o Options) (*Server, error) {
	if o.Network {
		o.Token = "" // readable on its own machine, so not enough from another
	} else if o.Token == "" {
		return nil, errors.New("hand needs a token")
	}
	if err := CheckTools(o.Tools); err != nil {
		return nil, err
	}
	o.Tools = append([]core.Tool(nil), o.Tools...)
	for i := range o.Tools {
		o.Tools[i].From = FromFile
	}
	if o.Browser != "" {
		for _, t := range core.BrowserTools {
			if !slices.ContainsFunc(o.Tools, func(x core.Tool) bool { return x.Name == t.Name }) {
				t.From = FromBrowser
				o.Tools = append(o.Tools, t)
			}
		}
	}
	state, err := realDir(o.State, 0o700)
	if err != nil {
		return nil, err
	}
	work, err := realDir(o.Work, 0o755)
	if err != nil {
		return nil, err
	}
	if core.Within(state, []string{work}) || core.Within(work, []string{state}) {
		return nil, fmt.Errorf("the hand's own files (%s) and the workspace (%s) must be apart", state, work)
	}
	if strings.ContainsAny(state+work, `,:\`) {
		return nil, errors.New("the paths of a hand cannot contain a comma, colon or backslash")
	}
	if err := unseen(o, work); err != nil {
		return nil, err
	}
	for _, d := range []string{"calls", "tmp", "root"} {
		if err := os.MkdirAll(filepath.Join(state, d), 0o700); err != nil {
			return nil, err
		}
	}
	o.Limits = o.Limits.orDefault()
	s := &Server{name: o.Name, state: state, work: work, token: o.Token, opt: o, calls: map[string]*live{}}
	idFile := filepath.Join(state, "ledger-id")
	id, err := os.ReadFile(idFile)
	if errors.Is(err, os.ErrNotExist) {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		id = []byte(hex.EncodeToString(b))
		err = writeDurable(idFile, id)
		if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	s.ledger = strings.TrimSpace(string(id))
	if err := s.loadJoined(); err != nil {
		return nil, fmt.Errorf("the tokens of daemons that joined: %w", err)
	}

	files, err := filepath.Glob(filepath.Join(state, "calls", "*.json"))
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		r, err := s.load(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil {
			return nil, fmt.Errorf("ledger record %s: %w", f, err)
		}
		if r.State == Running {
			r.State, r.Error = Lost, "the command runner restarted while this was running"
			if err := s.save(r); err != nil {
				return nil, err
			}
		}
	}
	s.sweep()
	if err := s.selfTest(); err != nil {
		return nil, sandboxFailed(err, doctor.Here())
	}
	if err := s.startMCP(o.MCP); err != nil {
		return nil, err
	}
	return s, nil
}

// CheckTools is what a hand checks of its own tools before it starts.
func CheckTools(tools []core.Tool) error {
	if err := core.CheckTools(tools); err != nil {
		return err
	}
	for _, t := range tools {
		if !filepath.IsAbs(t.Command[0]) {
			return fmt.Errorf("tool %s: use an absolute path for %s", t.Name, t.Command[0])
		}
		if _, err := exec.LookPath(t.Command[0]); err != nil {
			return fmt.Errorf("tool %s: %w", t.Name, err)
		}
	}
	return nil
}

// sandboxFailed says why, as far as the doctor can tell, with the fixes.
func sandboxFailed(err error, m doctor.Machine) error {
	return fmt.Errorf("the sandbox does not work on this machine, so this hand will not start: %w%s", err, doctor.Explain(m))
}

func writeDurable(path string, b []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func (s *Server) path(id, ext string) string { return filepath.Join(s.state, "calls", id+ext) }

func (s *Server) load(id string) (record, error) {
	var r record
	b, err := os.ReadFile(s.path(id, ".json"))
	if err != nil {
		return r, err
	}
	return r, json.Unmarshal(b, &r)
}

func (s *Server) save(r record) error {
	r.Output = "" // lives in the .out file
	r.Request.Account, r.Request.Plugin = nil, nil
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return writeDurable(s.path(r.ID, ".json"), b)
}

func (s *Server) status(r record) Status {
	st := r.Status
	if st.State == Running {
		return st
	}
	f, err := os.Open(s.path(r.ID, ".out"))
	if err != nil {
		return st
	}
	defer f.Close()
	if fi, err := f.Stat(); err == nil {
		st.OutputSize = fi.Size()
		if fi.Size() > MaxOutput { // the end of the output is where the verdict is
			f.Seek(-MaxOutput, io.SeekEnd)
		}
	}
	b, _ := io.ReadAll(io.LimitReader(f, MaxOutput))
	st.Output = strings.ToValidUTF8(string(b), "\uFFFD")
	return st
}

// cappedWriter stops writing at a limit but keeps draining the pipe. It counts
// all that passes, and when, for whoever looks while it runs.
type cappedWriter struct {
	f    *os.File
	left int64

	printed, last atomic.Int64 // bytes in all; unix nanoseconds of the last write
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	w.printed.Add(int64(len(p)))
	w.last.Store(time.Now().UnixNano())
	n := int64(len(p))
	if n > w.left {
		n = w.left
	}
	if n > 0 {
		if _, err := w.f.Write(p[:n]); err != nil {
			return 0, err
		}
		w.left -= n
	}
	return len(p), nil
}

var idRE = regexp.MustCompile(`^[a-f0-9]{32}$`)

// ValidCallID says whether id is a call id this hand would accept, so a
// caller making one up (a plugin sandbox test, say) can be checked in
// tests against the real rule instead of a copy of it.
func ValidCallID(id string) bool { return idRE.MatchString(id) }

// start begins a call once. A repeat of a known id changes nothing.
func (s *Server) start(id string, req Request) (record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r, err := s.load(id); err == nil {
		return r, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return record{}, err
	}
	r := record{Status: Status{ID: id, State: Running}, Request: req, Started: time.Now().UTC().Format(time.RFC3339Nano)}
	r.Request.Account, r.Request.Plugin = nil, nil
	run, timeout, err := s.prepare(id, req)
	if err != nil {
		r.State, r.ExitCode, r.Error = FailedS, -1, "nothing was run: "+err.Error()
		return r, s.save(r)
	}
	out, err := os.OpenFile(s.path(id, ".out"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return record{}, err
	}
	// Ledger first, command second.
	if err := s.save(r); err != nil {
		out.Close()
		return record{}, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	l := &live{end: cancel, task: req.Task, started: time.Now(), out: &cappedWriter{f: out, left: maxFile}}
	s.calls[id] = l
	timer := time.AfterFunc(timeout, func() { s.stopCall(id, fmt.Sprintf("timed out after %s", timeout)) })
	go func() {
		stopped := func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return l.stopped != ""
		}
		res := run(ctx, l.out, stopped)
		cancel()
		timer.Stop()
		out.Close()
		s.share(id, req.Task)
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.calls, id)
		r.State, r.ExitCode, r.Error, r.Refused, r.Notes, r.Kept = Done, res.code, res.err, res.refused, res.notes, res.kept[:min(len(res.kept), maxRefused)]
		if l.stopped != "" && !res.landed {
			r.State, r.Error = Stopped, l.stopped
		} else if res.lost {
			r.State = Lost // as after a restart: a person decides
		} else if r.ExitCode != 0 || r.Error != "" {
			r.State = FailedS
		}
		if err := s.save(r); err != nil {
			// The record still says running, so a restart reports it as lost.
			fmt.Fprintf(os.Stderr, "hand: cannot record result of %s: %v\n", id, err)
		}
	}()
	return r, nil
}

// stopCall ends a call. One that was never seen is recorded as stopped, so a
// late request to start it does nothing.
func (s *Server) stopCall(id, why string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l := s.calls[id]; l != nil {
		if l.stopped == "" {
			l.stopped = why
		}
		l.end()
		return nil
	}
	_, err := s.load(id)
	if errors.Is(err, os.ErrNotExist) {
		return s.save(record{Status: Status{ID: id, State: Stopped, ExitCode: -1, Error: why}})
	}
	return err
}

// stopAll ends every running call and says how many that was.
func (s *Server) stopAll(why string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, l := range s.calls {
		if l.stopped == "" {
			l.stopped = why
		}
		l.end()
	}
	return len(s.calls)
}

func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /hello", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, Hello{s.name, s.ledger, s.work, s.opt.Tools, version, os.Getpid(), s.problems, s.seen(), s.opt.AllowTrusted})
	})
	call := func(w http.ResponseWriter, r *http.Request) (string, bool) {
		id := r.PathValue("id")
		if !idRE.MatchString(id) {
			reply(w, 400, map[string]string{"error": "bad call id"})
			return "", false
		}
		return id, true
	}
	mux.HandleFunc("POST /calls/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := call(w, r)
		if !ok {
			return
		}
		var req Request
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
			reply(w, 400, map[string]string{"error": err.Error()})
			return
		}
		rec, err := s.start(id, req)
		if err != nil {
			reply(w, 500, map[string]string{"error": err.Error()})
			return
		}
		reply(w, 200, s.status(rec))
	})
	get := func(w http.ResponseWriter, id string) {
		s.mu.Lock()
		rec, err := s.load(id)
		s.mu.Unlock()
		if errors.Is(err, os.ErrNotExist) {
			reply(w, 404, map[string]string{"error": "never seen"})
		} else if err != nil {
			reply(w, 500, map[string]string{"error": err.Error()})
		} else {
			reply(w, 200, s.status(rec))
		}
	}
	mux.HandleFunc("GET /calls/{id}", func(w http.ResponseWriter, r *http.Request) {
		if id, ok := call(w, r); ok {
			get(w, id)
		}
	})
	s.tailRoute(mux, call)
	s.browserRoutes(mux)
	s.givenRoutes(mux)
	mux.HandleFunc("POST /calls/{id}/stop", func(w http.ResponseWriter, r *http.Request) {
		var why struct{ Reason string }
		json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&why)
		if why.Reason == "" {
			why.Reason = "stopped by request"
		}
		if id, ok := call(w, r); ok {
			if err := s.stopCall(id, why.Reason); err != nil {
				reply(w, 500, map[string]string{"error": err.Error()})
				return
			}
			get(w, id)
		}
	})
	mux.HandleFunc("POST /stop", func(w http.ResponseWriter, r *http.Request) {
		n := s.stopAll(StopEmergency)
		s.endBrowsers()
		reply(w, 200, map[string]int{"stopped": n})
	})
	mux.HandleFunc("POST /leave", func(w http.ResponseWriter, r *http.Request) {
		if err := s.leave(r.Header.Get("Authorization")); err != nil {
			reply(w, 500, map[string]string{"error": err.Error()})
			return
		}
		reply(w, 200, struct{}{})
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" && r.URL.Path == "/join" {
			w.Header().Set(ledgerHeader, s.ledger)
			w.Header().Set(versionHeader, version)
			s.join(w, r)
			return
		}
		if !s.allowed(r.Header.Get("Authorization")) {
			reply(w, 401, map[string]string{"error": "bad token"})
			return
		}
		w.Header().Set(ledgerHeader, s.ledger)
		w.Header().Set(versionHeader, version)
		mux.ServeHTTP(w, r)
	})
}

// version changes with every change of what a request can say.
const version, versionHeader = "12", "X-Hand-Version"

// ProtocolVersion is what a hand answers in X-Hand-Version.
const ProtocolVersion = version

// Client talks to one hand.
type Client struct {
	URL, Token string
	HTTP       *http.Client
	// Pin is the SHA-256 of the certificate of a hand on another machine. Remote
	// says its paths are not ours, wherever it listens.
	Pin    string
	Remote bool
}

func NewClient(url, token string) *Client {
	c := &Client{URL: strings.TrimRight(url, "/"), Token: token}
	c.HTTP = c.transport()
	return c
}

// Local reports whether the hand is on this machine, so its paths are ours too.
func (c *Client) Local() bool {
	u, err := url.Parse(c.URL)
	if err != nil || c.Remote {
		return false
	}
	ip := net.ParseIP(u.Hostname())
	return u.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}

// ErrNeverSeen carries the ledger that has no record of the call.
type ErrNeverSeen struct{ Ledger string }

func (e ErrNeverSeen) Error() string { return "hand ledger " + e.Ledger + " has never seen this call" }

func (c *Client) do(ctx context.Context, method, path string, in, out any) error {
	if err := c.safe(); err != nil {
		return err
	}
	body, err := bodyOf(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	// Whatever else may listen there must not pass for a command that ran, and a
	// hand of another version could ignore a limit it does not know about.
	if resp.StatusCode != 401 && resp.Header.Get(ledgerHeader) == "" {
		return errors.New("what answers at " + c.URL + " is not a hand")
	}
	if v := resp.Header.Get(versionHeader); resp.StatusCode != 401 && v != version {
		return ErrOtherVersion{c.URL, v}
	}
	if resp.StatusCode == 404 && resp.Header.Get(ledgerHeader) != "" {
		return ErrNeverSeen{resp.Header.Get(ledgerHeader)}
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 500))
		return fmt.Errorf("hand: %s: %s", resp.Status, strings.TrimSpace(strings.ToValidUTF8(string(b), "?")))
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return err
	}
	if len(b) > maxAnswer {
		return fmt.Errorf("the hand at %s sent an answer of more than %d MB, which is not read", c.URL, maxAnswer>>20)
	}
	return json.Unmarshal(b, out)
}

// ErrOtherVersion is a hand of an older or newer program.
type ErrOtherVersion struct{ URL, Version string }

func (e ErrOtherVersion) Error() string {
	return fmt.Sprintf("the hand at %s speaks version %q, not %s", e.URL, e.Version, version)
}

func (c *Client) Hello(ctx context.Context) (h Hello, err error) {
	err = c.do(ctx, "GET", "/hello", nil, &h)
	return h, err
}
func (c *Client) Start(ctx context.Context, id string, r Request) (s Status, err error) {
	return c.call(ctx, "POST", id, "", r)
}
func (c *Client) Get(ctx context.Context, id string) (s Status, err error) {
	return c.call(ctx, "GET", id, "", nil)
}
func (c *Client) Stop(ctx context.Context, id, why string) (s Status, err error) {
	return c.call(ctx, "POST", id, "/stop", map[string]string{"reason": why})
}

func (c *Client) call(ctx context.Context, method, id, what string, in any) (s Status, err error) {
	if err = c.do(ctx, method, "/calls/"+id+what, in, &s); err != nil {
		return s, err
	}
	switch s.State {
	case Running, Done, FailedS, Stopped, Lost:
		if s.ID == id {
			return s, nil
		}
	}
	return s, fmt.Errorf("the hand gave no usable status for call %s: id %q, state %q", id, s.ID, s.State)
}

// StopAll is the emergency stop.
func (c *Client) StopAll(ctx context.Context) (n int, err error) {
	var out struct{ Stopped int }
	err = c.do(ctx, "POST", "/stop", nil, &out)
	return out.Stopped, err
}
