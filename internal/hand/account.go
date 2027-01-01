package hand

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"zmora/internal/core"
)

// Account is what a call on a connected account needs beyond what was approved. It
// goes to the hand with the request and is never part of the hand's records.
type Account struct {
	Secret string            `json:"secret"`
	Header string            `json:"header"`           // the one that carries it
	Prefix string            `json:"prefix,omitempty"` // before it, such as "Bearer "
	Extra  map[string]string `json:"extra,omitempty"`
	// Local: an owner said it is at home. It then goes to a private address and to
	// nothing else; otherwise to a public one and to nothing else.
	Local bool `json:"local,omitempty"`
	// Open: a public API that needs no key. No secret is sent, and only a
	// read (GET) is run, whatever the call says.
	Open bool `json:"open,omitempty"`
}

const accountTime = 45 * time.Second

func atHome(_, address string, _ syscall.RawConn) error {
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	if a := ap.Addr().Unmap(); !a.IsPrivate() && !a.IsLoopback() && !tailscale.Contains(a) {
		return fmt.Errorf("%s is not on the local network", a)
	}
	return nil
}

// AccountDialer dials where a connected account lives, with the same
// fence as an account call: a public address, or, when an owner said the
// account is at home, a private one and nothing else. The daemon's own
// mail/calendar/contacts calls use it, so a password is never dialled
// anywhere the key of an API account would not go.
func AccountDialer(local bool) *net.Dialer {
	check := publicOnly
	if local {
		check = atHome
	}
	return &net.Dialer{Timeout: 10 * time.Second, Control: check}
}

// AccountBase checks the address a key is for. Everything the key is used on is below it.
func AccountBase(s string, local bool) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || dots(u.Path) {
		return nil, errors.New("that is not an address such as https://api.example.com")
	}
	if u.Scheme != "https" && !(u.Scheme == "http" && local) {
		return nil, errors.New("the address has to start with https, so that nobody on the way can read the key")
	}
	return u, nil
}

func dots(p string) bool {
	return slices.ContainsFunc(strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }), func(s string) bool { return s == "." || s == ".." })
}

// below puts a path under a base. A path a model wrote cannot lead out of it.
func below(base *url.URL, path string) (string, error) {
	path = strings.TrimSpace(path)
	whole := strings.TrimSuffix(base.String(), "/")
	if rest, ok := strings.CutPrefix(path, whole); ok { // the whole address is fine too
		path = "/" + strings.TrimPrefix(rest, "/")
		if rest != "" && !strings.ContainsAny(rest[:1], "/?") {
			return "", fmt.Errorf("that is not below %s", whole)
		}
	}
	p, err := url.Parse(path)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || p.Host != "" || p.Scheme != "" || dots(p.Path) {
		return "", fmt.Errorf("path has to start with / and stay below %s", whole)
	}
	p.Fragment, p.RawFragment = "", ""
	return whole + p.String(), nil
}

// hidden blanks out a key wherever an answer repeats it, also in the ways it is
// usually written: in an address, in JSON and in base64.
func hidden(b []byte, a *Account) []byte {
	quoted, _ := json.Marshal(a.Secret)
	for _, s := range []string{a.Secret, url.QueryEscape(a.Secret), url.PathEscape(a.Secret), string(quoted[1 : len(quoted)-1]),
		base64.StdEncoding.EncodeToString([]byte(a.Secret)), base64.RawURLEncoding.EncodeToString([]byte(a.Secret))} {
		if len(s) >= 6 {
			b = bytes.ReplaceAll(b, []byte(s), []byte("[key hidden]"))
		}
	}
	return b
}

type accountInput struct{ Method, Path, Body string }

var methodRE = regexp.MustCompile(`^(POST|PUT|PATCH|DELETE)$`)

// account prepares a call on a connected account.
func account(req Request) (runner, time.Duration, error) {
	_, base, ok := core.AccountOf(req.Command)
	tool, connects := core.ServiceToolOf(req.Command)
	if !ok || req.Account == nil || req.Account.Secret == "" && !connects && !req.Account.Open {
		return nil, 0, errors.New("the account is not connected any more, its sign-in has ended, or this was switched off")
	}
	if req.Account.Open && (connects || req.Class != core.ClassExternalRead || req.Account.Secret != "" || req.Account.Local) {
		return nil, 0, errors.New("one that needs no key only reads, from a public address, with nothing sent")
	}
	if connects {
		return connector(req, base, tool)
	}
	var in accountInput
	if err := json.Unmarshal(req.Input, &in); err != nil {
		return nil, 0, err
	}
	switch in.Method = strings.ToUpper(strings.TrimSpace(in.Method)); req.Class {
	case core.ClassExternalRead:
		in.Method, in.Body = "GET", "" // whatever it says: nobody was asked
	case core.ClassExternalWrite:
		if !methodRE.MatchString(in.Method) {
			return nil, 0, errors.New("method has to be POST, PUT, PATCH or DELETE")
		}
	default:
		return nil, 0, fmt.Errorf("a connected account has no %s tool", req.Class)
	}
	u, err := AccountBase(base, req.Account.Local)
	if err != nil {
		return nil, 0, err
	}
	to, err := below(u, in.Path)
	if err != nil {
		return nil, 0, err
	}
	a := *req.Account
	return func(ctx context.Context, out io.Writer, _ func() bool) result {
		status, kind, b, err := callAccount(ctx, a, u, in.Method, to, in.Body)
		if err != nil {
			said := string(hidden([]byte(err.Error()), &a))
			var op *net.OpError
			if in.Method != "GET" && !(errors.As(err, &op) && op.Op == "dial") {
				return result{code: -1, lost: true, err: "the answer did not arrive, so it may have been done: " + said}
			}
			return result{code: 1, err: said}
		}
		if !utf8.Valid(b) {
			b = fmt.Appendf(nil, "(%d bytes that are not text)", len(b))
		} else if strings.Contains(kind, "html") {
			b = []byte(pageText(string(b)))
		}
		fmt.Fprintf(out, "HTTP %d %s, %s\n\n%s\n", status, http.StatusText(status), kind, b)
		if status >= 300 {
			return result{code: 1, err: fmt.Sprintf("%s answered %d", u.Host, status)}
		}
		return result{}
	}, accountTime, nil
}

func callAccount(ctx context.Context, a Account, base *url.URL, method, to, body string) (status int, kind string, b []byte, err error) {
	check := publicOnly
	if a.Local {
		check = atHome
	}
	ctx, cancel := context.WithTimeout(ctx, accountTime-5*time.Second)
	defer cancel()
	var send io.Reader
	if body != "" {
		send = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, to, send)
	if err != nil {
		return 0, "", nil, err
	}
	d := &net.Dialer{Timeout: 10 * time.Second, Control: check}
	client := &http.Client{Transport: &http.Transport{DialContext: d.DialContext, DisableKeepAlives: true},
		// The key goes along, so only within the place it is for, and nothing is sent twice.
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if _, err := below(base, next.URL.String()); err != nil || method != "GET" || len(via) > 5 {
				return http.ErrUseLastResponse
			}
			return nil
		}}
	for k, v := range a.Extra {
		req.Header.Set(k, v)
	}
	req.Header.Set("User-Agent", "zmora/2")
	req.Header.Set("Accept", "application/json, */*;q=0.5")
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if a.Secret != "" {
		req.Header.Set(a.Header, a.Prefix+a.Secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer resp.Body.Close()
	if b, err = io.ReadAll(io.LimitReader(resp.Body, 4<<20)); err != nil {
		return 0, "", nil, err
	}
	return resp.StatusCode, string(hidden([]byte(resp.Header.Get("Content-Type")), &a)), hidden(b, &a), nil
}

// TryAccount uses a key once, on a page that only reads. With Open it proves
// the opposite: that a read answers with no key at all. Anything but a plain
// answer fails closed. The status it answered is returned as evidence, so
// an install can show the probe path and status it rests on instead of
// only saying it worked. The error is for a person.
func TryAccount(ctx context.Context, a Account, base, path string) (int, error) {
	u, err := AccountBase(base, a.Local)
	if err != nil {
		return 0, err
	}
	to, err := below(u, path)
	if err != nil {
		return 0, err
	}
	status, _, _, err := callAccount(ctx, a, u, "GET", to, "")
	switch {
	case err != nil:
		return 0, fmt.Errorf("%s could not be reached: %s", u.Host, hidden([]byte(err.Error()), &a))
	case a.Open && (status == 401 || status == 403):
		return status, fmt.Errorf("%s wants a key (%d), so it is not one that needs none", u.Host, status)
	case status == 401 || status == 403:
		return status, fmt.Errorf("%s does not take this key (%d). Check that all of it was copied, and that it may read", u.Host, status)
	case a.Open && status >= 300:
		return status, fmt.Errorf("%s answered %d at %s, so it is not known whether it reads without a key", u.Host, status, path)
	case status >= 300:
		return status, fmt.Errorf("%s answered %d at %s, so it is not known whether the key works", u.Host, status, path)
	}
	return status, nil
}
