package daemon

import (
	"context"
	"encoding/json"
	"net"
	"net/url"
	"strings"

	"zmora/internal/core"
)

// Zmora's own address, fetched with web_get, needs a sign-in and answers 403,
// which tells the model nothing and burns a step (Dec 29 QA: an agent fetched
// the public address to learn the version and got a bare 403). The harness
// knows its own address, so it answers such a fetch itself: read-only
// platform and timeline reads are satisfied from the record, anything else
// gets guidance to the platform and task_timeline tools. No fetch leaves the
// machine, and nothing is answered that those tools would not say.

// ownWebGet is the URL of a web_get call that points at this Zmora itself:
// the configured public address (any path), or this machine's own API paths
// on a loopback name. It is nil for any other call.
func (e *Engine) ownWebGet(c core.Call) *url.URL {
	if c.Tool != "web_get" {
		return nil
	}
	var in struct{ URL string }
	if json.Unmarshal(c.Input, &in) != nil {
		return nil
	}
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if err != nil || u.Host == "" || u.User != nil ||
		(u.Scheme != "http" && u.Scheme != "https") {
		return nil
	}
	host := strings.ToLower(u.Hostname())
	if site := e.cfg.Settings.Config().Public().Address; site != "" {
		if s, err := url.Parse(site); err == nil &&
			host == strings.ToLower(s.Hostname()) {
			return u
		}
	}
	if loopbackName(host) && strings.HasPrefix(u.Path, "/api/") {
		return u
	}
	return nil
}

func loopbackName(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// answerOwnWebGet answers an own-address web_get from the record. The second
// result is false when the call is not one, and it should run as usual.
func (e *Engine) answerOwnWebGet(ctx context.Context, t core.Task, c core.Call) (string, bool) {
	u := e.ownWebGet(c)
	if u == nil {
		return "", false
	}
	head := "That is this Zmora's own address. It is not fetched: it needs a sign-in, " +
		"and the platform and task_timeline tools say more, from the record. " +
		"Use platform for what this Zmora is (version, address, approvals and when YOLO ends, " +
		"providers, chains) and task_timeline for what a task did (route, provider, model, cost); " +
		"host_status for the machine and the next setup step.\n"
	switch {
	case u.Path == "/api/v1/platform":
		b, err := json.MarshalIndent(e.platformState(ctx, t.Profile, nil), "", " ")
		if err != nil {
			break
		}
		return head + "What GET /api/v1/platform would say, answered by the harness:\n" + string(b), true
	case strings.HasPrefix(u.Path, "/api/v1/tasks/") && strings.HasSuffix(u.Path, "/timeline"):
		id := strings.TrimSuffix(strings.TrimPrefix(u.Path, "/api/v1/tasks/"), "/timeline")
		target := t
		if id != "" && id != t.ID {
			kid, ok := e.Task(id)
			if !ok || !e.descendants(t)[id] {
				return head + "That task's timeline is not this task's to read: task_timeline reads " +
					"this task or one of its helpers.", true
			}
			target = kid
		}
		out, err := e.timelineOf(target)
		if err != nil {
			break
		}
		b, err := json.MarshalIndent(out, "", " ")
		if err != nil {
			break
		}
		return head + "That task's timeline, answered by the harness:\n" + string(b), true
	}
	return head + "Nothing was fetched and no sign-in is needed: call platform or task_timeline instead " +
		"of fetching " + u.Host + u.Path + " again.", true
}
