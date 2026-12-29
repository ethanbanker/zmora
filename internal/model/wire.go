package model

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// unreachable: the provider did not answer, or not to the end.
type unreachable struct {
	why  string
	sent bool // it may have worked on the request, and may charge for it
}

func (u *unreachable) Error() string { return u.why }

// refusal is an answer other than 200. Nothing was generated.
type refusal struct {
	status int
	text   string
}

func (r *refusal) Error() string {
	return fmt.Sprintf("%d %s: %s", r.status, http.StatusText(r.status), short(r.text))
}

// free reports whether a failed call certainly cost nothing.
func free(err error) bool {
	var u *unreachable
	var no *refusal
	var p *Problem
	return errors.As(err, &no) || errors.As(err, &p) || (errors.As(err, &u) && !u.sent)
}

func (r *Router) send(ctx context.Context, method, to string, headers map[string]string, body []byte) (*http.Response, error) {
	hr, err := http.NewRequestWithContext(ctx, method, to, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hr.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		hr.Header.Set(k, v)
	}
	resp, err := r.http.Do(hr)
	if err != nil {
		return nil, &unreachable{why: "no answer: " + plain(err), sent: !strings.Contains(err.Error(), "dial")}
	}
	if resp.StatusCode == 200 {
		return resp, nil
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	no := &refusal{resp.StatusCode, string(raw)}
	if resp.StatusCode >= 500 {
		return nil, &unreachable{why: no.Error()}
	}
	return resp, no
}

// plain drops the address from a network error; it says nothing new and may
// hold a key.
func plain(err error) string {
	var name *net.DNSError
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		return "nothing is listening at that address and port"
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return "that machine cannot be reached from here"
	case errors.As(err, &name):
		return "no machine by that name was found"
	case errors.Is(err, context.DeadlineExceeded):
		return "it took too long"
	}
	var u interface{ Unwrap() error }
	if errors.As(err, &u) && u.Unwrap() != nil {
		return u.Unwrap().Error()
	}
	return err.Error()
}

// blame turns a refusal that is about the account into a Problem.
func blame(p Provider, resp *http.Response, err error, now time.Time) error {
	var no *refusal
	if !errors.As(err, &no) {
		return err
	}
	switch no.status {
	case 401, 403:
		return &Problem{Provider: p.ID, Why: "the key was refused: " + short(no.text), LoggedOut: true}
	case 402:
		return &Problem{Provider: p.ID, Until: now.Add(time.Hour), Why: "the account is out of credit"}
	case 404:
		// The address or the model name is wrong there. Resting it briefly lets
		// the chain fall through to its next step instead of asking the same
		// missing thing again until the task blocks.
		return &Problem{Provider: p.ID, Until: now.Add(2 * time.Minute), Why: "it answered 404, so the address or model name is wrong there: " + short(no.text)}
	case 429:
		wait := 20 * time.Second
		if s, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64); err == nil && s >= 0 {
			wait = min(time.Duration(s*float64(time.Second)), 24*time.Hour)
		} else if at, err := http.ParseTime(resp.Header.Get("Retry-After")); err == nil {
			wait = at.Sub(now)
		}
		if strings.Contains(no.text, "insufficient_quota") {
			wait = time.Hour
		}
		return &Problem{Provider: p.ID, Until: now.Add(wait), Why: "too many requests"}
	}
	return no
}

func headersFor(k Kind, key string) map[string]string {
	switch {
	case k.Speaks == speakAnthropic:
		return map[string]string{"x-api-key": key, "anthropic-version": "2023-06-01"}
	case key != "":
		return map[string]string{"Authorization": "Bearer " + key}
	}
	return nil
}

// list asks for the models, which also shows that address and key are good. full
// asks a second question where the list says little.
func (r *Router) list(ctx context.Context, p Provider, k Kind, key string, full bool) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if k.checkPath != "" {
		resp, err := r.send(ctx, "GET", p.address()+k.checkPath, headersFor(k, key), nil)
		if err != nil {
			return nil, blame(p, resp, err, r.now())
		}
		resp.Body.Close()
	}
	path := "/models"
	if k.Speaks == speakAnthropic {
		path += "?limit=100"
	}
	resp, err := r.send(ctx, "GET", p.address()+path, headersFor(k, key), nil)
	var no *refusal
	if errors.As(err, &no) && (no.status == 404 || no.status == 405) && k.URL == "" {
		if u, err := url.Parse(p.address()); err == nil && strings.Trim(u.Path, "/") == "" {
			return nil, errors.New("something answers there, but not as a model server; the address usually ends in /v1")
		}
		return nil, nil // some servers have no list; the model name is typed in
	} else if err != nil {
		err = blame(p, resp, err, r.now())
		var gone *Problem
		if errors.As(err, &gone) {
			err = errors.New(gone.Why)
		}
		return nil, err
	}
	defer resp.Body.Close()
	b, err := readAll(resp)
	if err != nil {
		return nil, errors.New("its list of models broke off")
	}
	models, llama, err := readModels(b)
	if llama && full && len(models) == 1 {
		r.props(ctx, p, key, models)
	}
	return models, err
}
