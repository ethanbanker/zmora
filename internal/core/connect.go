package core

import (
	"regexp"
	"strings"
)

// ConnectAccount asks the person, on a card in their chat, to connect an account. The
// key or the sign-in goes from them to where keys are kept; the task never sees it, and
// the card is their yes. Once it is connected, its tools join the task.
const ConnectAccount = "connect_account"

// CapConnect lets a chat ask its person to connect an account. The tools of what they
// connect join that task only; other tasks use accounts when the chat ticks it.
const CapConnect = "connect"

var connectTool = Tool{Name: ConnectAccount, Class: ClassRead,
	Description: "Connect an account (GitHub, mail, calendar, web API). Your person gets a card for the key or sign-in; you never see it. Once connected, its tools are yours here. service: github, gitlab, todoist, notion, homeassistant, gmail, icloudmail/calendar/contacts, fastmail (+calendar/contacts), or mail/calendar/contacts (own server); telegram: messaging channel, no tools; or address: an MCP server; or api: any other web API's https address (header: where its key goes, if not Authorization: Bearer). For api read its documentation first; give name, about (useful paths) and test (a harmless read path) — that builds and remembers a connector. A public API needing no key that only reads connects at once in a trusted owner's task, no card: api, name, about, test, no header. A key, sending, or the own network still gets a card.",
	Input:       fields("why", "service: a known service id, as in the description", "address: an MCP server's https address, instead of service", "api: the https address of another web API that takes a key, instead of service", "header: where its key goes, if not Authorization; leave out if no key", "name: for api, what to call it", "about: for api, its useful paths, up to 600 characters", "test: for api, a harmless read path starting with /", "send: true only if it must change things; then a card asks", "why: what you need it for, in one sentence")}

// ConnectAsk is what a connect_account call wants, for the card decision.
type ConnectAsk struct {
	Service, Address, API, Header, Test string
	Send                                bool
}

// ConnectCardWhy says why connecting this needs the person's card, or "" when
// it may be installed at once. Card-free is narrow and fails closed: a public
// https API, no key (no header named, and the caller proves it with an
// unauthenticated read of Test), read-only GET only, no spend (no account to
// bill), and a trusted owner's task — the line skill_write draws. A known
// service wants a key or sign-in; an MCP server's tools are unknown until
// listed and choosing them is the person's; the own network is an owner's to
// allow. Anything unsure gets the card.
func ConnectCardWhy(a ConnectAsk, trustedOwner bool) string {
	switch {
	case a.Service != "":
		return "a known service needs its key or a sign-in, which only its person can give"
	case a.Address != "":
		return "a connector server's tools are not known until it lists them, and choosing them is its person's"
	case a.API == "":
		return "nothing was named to connect"
	case !strings.HasPrefix(a.API, "https://"):
		return "it is not a public https address; one on the own network is an owner's to allow"
	case a.Header != "":
		return "it takes a key, which only its person can give"
	case a.Send:
		return "it may change things there, so its person says yes first"
	case a.Test == "":
		return "no harmless read path was given to prove it needs no key"
	case !trustedOwner:
		return "only a trusted owner's task connects without a card"
	}
	return ""
}

func sendSays(v any) bool {
	if _, ok := v.(bool); ok {
		return true
	}
	s, ok := v.(string)
	return ok && (s == "true" || s == "false")
}

// ConnectSend reads the send field of a connect_account input.
func ConnectSend(v any) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	s, _ := v.(string)
	return s == "true"
}

var serviceRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

var headerRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{1,40}$`)

func init() { Inside = append(Inside, connectTool) }

// connectProblem: in a person's own chat, or in a trusted task that was given
// the connect capability (an owner's helper, a full-access seat's brief). The
// card is still filled in by the person; the task never sees the key.
func connectProblem(t Task) string {
	sp := t.Spec
	switch {
	case Small(t.Tier):
		// Parity with skill_write/plugin_write: a small worker does the
		// work; connecting an account is standing power the task that
		// briefed it (or the person's chat) asks for.
		return ConnectAccount + ": a small worker does the work; the task that briefed it connects accounts"
	case sp.ParentID != "":
		return ConnectAccount + ": a helper leaves connecting accounts to the task that briefed it"
	case !in(CapConnect, sp.Capabilities):
		return ConnectAccount + ": this task may not ask for an account. If the work needs one, use blocked now and name the service, so your person can connect it or grant the connect capability; do not improvise through a sign-in page or a web UI instead"
	case !sp.Chat && !sp.IsTrusted():
		return ConnectAccount + ": only in a chat, or in a trusted task given the connect capability"
	case sp.Agent != nil && !sp.IsTrusted():
		return ConnectAccount + ": only in a chat, or in a trusted task given the connect capability"
	}
	return ""
}

func connectInputProblem(input map[string]any) string {
	svc, _ := input["service"].(string)
	addr, _ := input["address"].(string)
	api, _ := input["api"].(string)
	header, _ := input["header"].(string)
	about, _ := input["about"].(string)
	test, _ := input["test"].(string)
	given := 0
	for _, s := range []string{svc, addr, api} {
		if s != "" {
			given++
		}
	}
	switch {
	case given != 1:
		return ConnectAccount + ": give service, address or api, one of them"
	case api != "" && (len(api) > 300 || !strings.HasPrefix(api, "https://") && !strings.HasPrefix(api, "http://")):
		return ConnectAccount + ": api starts with https://, or http:// for one on the own network"
	case header != "" && !headerRE.MatchString(header):
		return ConnectAccount + ": header is a name such as X-Api-Key"
	case header != "" && api == "":
		return ConnectAccount + ": header goes with api"
	case len(about) > 600:
		return ConnectAccount + ": about is up to 600 characters"
	case test != "" && (api == "" || !strings.HasPrefix(test, "/") || len(test) > 300):
		return ConnectAccount + ": test is a read path starting with /, for api"
	case input["send"] != nil && !sendSays(input["send"]):
		return ConnectAccount + ": send is true or left out"
	case input["send"] != nil && api == "" && svc == "":
		return ConnectAccount + ": send goes with api or service"
	case svc != "" && !serviceRE.MatchString(svc):
		return ConnectAccount + ": service is a name such as github"
	case addr != "" && (len(addr) > 300 || !strings.HasPrefix(addr, "https://") && !strings.HasPrefix(addr, "http://")):
		return ConnectAccount + ": address starts with https://, or http:// for one on the own network"
	}
	return ""
}
