package hand

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Chromium in the sandbox of a command. It has no network: a relay inside passes what it
// asks for to a socket in its /tmp, and the hand opens public addresses only. It is
// driven over two pipes, so nothing listens for whoever would like to drive it too.

const (
	relayPort = "3128" // in a network of its own, so never taken
	relaySock = "relay.sock"
)

// testReach is the start of an address a browser may open besides the public internet. Only
// the program built for the tests has one, put in by the linker; nothing can set it later.
var testReach string

// FindBrowser is a Chromium on this machine, or "".
func FindBrowser() string {
	for _, n := range []string{"google-chrome-stable", "google-chrome", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(n); err == nil {
			if p, err = filepath.EvalSymlinks(p); err == nil && !strings.HasPrefix(p, "/snap/") && filepath.Base(p) != "snap" {
				return p
			}
		}
	}
	home, _ := os.UserHomeDir()
	found, _ := filepath.Glob(filepath.Join(home, ".cache/ms-playwright/chromium-*/chrome-linux*/chrome"))
	if len(found) == 0 {
		return ""
	}
	slices.Sort(found)
	return found[len(found)-1]
}

func chromeArgs(exe string) []string {
	return []string{exe, "--headless=new", "--remote-debugging-pipe", "--user-data-dir=/tmp/profile",
		"--proxy-server=http://127.0.0.1:" + relayPort, "--proxy-bypass-list=<-loopback>", "--disable-quic",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--no-first-run", "--no-default-browser-check", "--disable-extensions", "--disable-background-networking", "--disable-component-update",
		"--disable-sync", "--disable-gpu", "--mute-audio", "--password-store=basic", "--disable-breakpad", "--hide-scrollbars",
		"--disable-features=Translate,MediaRouter,OptimizationHints,AutofillServerCommunication", "about:blank"}
}

// browser runs inside the sandbox: it opens the relay and makes the command.
func (j *jail) browser() (*exec.Cmd, error) {
	l, err := net.Listen("tcp", "127.0.0.1:"+relayPort)
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				if out, err := net.Dial("unix", "/tmp/"+relaySock); err == nil {
					join(c, out)
				}
			}()
		}
	}()
	c := exec.Command(j.Browser[0], j.Browser[1:]...)
	in, out := os.NewFile(5, "to"), os.NewFile(6, "from")
	syscall.CloseOnExec(5)
	syscall.CloseOnExec(6)
	c.ExtraFiles = []*os.File{in, out}
	return c, nil
}

// join passes bytes both ways until one side ends.
func join(a, b net.Conn) {
	done := make(chan struct{}, 2)
	for _, p := range [][2]net.Conn{{a, b}, {b, a}} {
		go func() { io.Copy(p[0], p[1]); done <- struct{}{} }()
	}
	<-done
	a.Close()
	b.Close()
}

// relay opens what the browser asks for, if check lets it.
func relay(check func(network, address string, c syscall.RawConn) error) http.Handler {
	d := &net.Dialer{Timeout: 10 * time.Second, Control: check}
	t := &http.Transport{DialContext: d.DialContext, DisableCompression: true, MaxIdleConns: 20, IdleConnTimeout: 30 * time.Second}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "CONNECT" {
			out, err := d.DialContext(r.Context(), "tcp", r.Host)
			if err != nil {
				http.Error(w, "not reachable from here", 502)
				return
			}
			in, buf, err := http.NewResponseController(w).Hijack()
			if err != nil {
				out.Close()
				return
			}
			io.WriteString(in, "HTTP/1.1 200 OK\r\n\r\n")
			if n := buf.Reader.Buffered(); n > 0 {
				b, _ := buf.Reader.Peek(n)
				out.Write(b)
			}
			join(in, out)
			return
		}
		if r.URL.Scheme != "http" || r.URL.Host == "" {
			http.Error(w, "only http and https", 400)
			return
		}
		r.RequestURI = ""
		for _, h := range []string{"Proxy-Connection", "Proxy-Authorization", "Connection", "Keep-Alive", "Te", "Trailer", "Upgrade"} {
			r.Header.Del(h)
		}
		resp, err := t.RoundTrip(r)
		if err != nil {
			http.Error(w, "This address cannot be reached from the browser of a task. It opens public addresses only.", 502)
			return
		}
		defer resp.Body.Close()
		for k, v := range resp.Header {
			w.Header()[k] = v
		}
		w.WriteHeader(resp.StatusCode)
		io.Copy(w, resp.Body)
	})
}

// chrome is one running browser and the talk with it (the DevTools protocol).
type chrome struct {
	dir  string
	cmd  *exec.Cmd
	in   *os.File
	web  *http.Server
	gone chan struct{} // closed when it has ended
	why  string        // set before gone is closed

	mu   sync.Mutex
	next int
	wait map[int]chan cdpReply

	event func(session, method string, params json.RawMessage) // must not wait for an answer
}

type cdpReply struct {
	ID        int             `json:"id"`
	Result    json.RawMessage `json:"result"`
	Error     *struct{ Message string }
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId"`
	Params    json.RawMessage `json:"params"`
}

var errBrowserGone = errors.New("the browser has ended")

// startChrome runs Chromium with dir as its persistent profile home (sign-ins
// survive between tasks; it becomes the jail's /tmp) and work as the folder
// downloads and screenshots land in, visible in the workspace.
func startChrome(exe, dir, work string, s *Server, event func(session, method string, params json.RawMessage), trusted bool) (*chrome, error) {
	c := &chrome{dir: dir, gone: make(chan struct{}), wait: map[int]chan cdpReply{}, event: event}
	tmp := dir
	for _, d := range []string{tmp, work} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, err
		}
	}
	// By way of the open folder, because a socket's path must be short.
	at, err := os.Open(tmp)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", fmt.Sprintf("/proc/self/fd/%d/%s", at.Fd(), relaySock))
	at.Close()
	if err != nil {
		return nil, err
	}
	l.(*net.UnixListener).SetUnlinkOnClose(false)
	check := s.reach
	if trusted {
		check = nil // this machine and the local network too; see trusted.go
	} else if check == nil {
		check = publicOnly
	}
	if testReach != "" {
		check = func(network, address string, c syscall.RawConn) error {
			if strings.HasPrefix(address, testReach) {
				return nil
			}
			return publicOnly(network, address, c)
		}
	}
	c.web = &http.Server{Handler: relay(check), ReadHeaderTimeout: time.Minute}
	go c.web.Serve(l)

	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/home/worker"
	}
	j := jail{Root: filepath.Join(s.state, "root"), Work: work, Write: []string{"."}, Tmp: tmp, Home: home,
		Show: []string{filepath.Dir(exe)}, Browser: chromeArgs(exe), Limits: s.opt.Limits}
	var ours, theirs []*os.File
	shut := func(fs []*os.File) {
		for _, f := range fs {
			f.Close()
		}
	}
	for _, in := range []bool{true, false, true, false} { // spec, report, to the browser, from it
		r, w, err := os.Pipe()
		if err != nil {
			shut(ours)
			shut(theirs)
			c.web.Close()
			return nil, err
		}
		if !in {
			r, w = w, r
		}
		theirs, ours = append(theirs, r), append(ours, w)
	}
	c.cmd = j.command()
	c.cmd.ExtraFiles = theirs
	said := &tailWriter{}
	c.cmd.Stdout, c.cmd.Stderr = said, said
	c.cmd.WaitDelay = 2 * time.Second
	err = c.cmd.Start()
	shut(theirs)
	if err != nil {
		shut(ours)
		c.web.Close()
		return nil, err
	}
	go func() { json.NewEncoder(ours[0]).Encode(j); ours[0].Close() }()
	c.in = ours[2]
	go c.read(ours[3])
	go func() {
		b, _ := io.ReadAll(io.LimitReader(ours[1], 1<<16))
		var rep jailReport
		json.Unmarshal(b, &rep)
		c.cmd.Wait()
		ours[1].Close()
		c.web.Close()
		c.mu.Lock()
		c.why = strings.TrimSpace(rep.Error + " " + said.String())
		close(c.gone)
		c.mu.Unlock()
		removeAll(dir)
	}()
	return c, nil
}

// tailWriter keeps the last of what is written.
type tailWriter struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	t.b = t.b[max(0, len(t.b)-600):]
	return len(p), nil
}

func (t *tailWriter) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.ToValidUTF8(string(t.b), "")
}

func (c *chrome) read(f *os.File) {
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		b, err := r.ReadBytes(0)
		if err != nil {
			return
		}
		var m cdpReply
		if json.Unmarshal(b[:len(b)-1], &m) != nil {
			continue
		}
		if m.ID == 0 {
			c.event(m.SessionID, m.Method, m.Params)
			continue
		}
		c.mu.Lock()
		ch := c.wait[m.ID]
		delete(c.wait, m.ID)
		c.mu.Unlock()
		if ch != nil {
			ch <- m
		}
	}
}

// send asks for something without waiting for the answer.
func (c *chrome) send(session, method string, params any) (chan cdpReply, int, error) {
	if params == nil {
		params = struct{}{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.next++
	m := map[string]any{"id": c.next, "method": method, "params": params}
	if session != "" {
		m["sessionId"] = session
	}
	b, err := json.Marshal(m)
	if err != nil {
		return nil, 0, err
	}
	ch := make(chan cdpReply, 1)
	c.wait[c.next] = ch
	c.in.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.in.Write(append(b, 0)); err != nil {
		delete(c.wait, c.next)
		return nil, 0, errBrowserGone
	}
	return ch, c.next, nil
}

func (c *chrome) call(ctx context.Context, session, method string, params, into any) error {
	ch, id, err := c.send(session, method, params)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	select {
	case m := <-ch:
		if m.Error != nil {
			return errors.New(m.Error.Message)
		}
		if into != nil {
			return json.Unmarshal(m.Result, into)
		}
		return nil
	case <-c.gone:
		return errBrowserGone
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.wait, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

func (c *chrome) end() {
	endGroup(c.cmd)
	<-c.gone
	c.in.Close()
}
