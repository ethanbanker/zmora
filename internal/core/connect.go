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
	Description: "Ask your person to connect an account you need, such as GitHub, or to keep a key for a web API. They get a card right here in the chat, where they add the key or sign in; you never see the key, and never ask for one in the chat. Wait for it: once they have connected it, its tools are yours in this task. service: one of github, gitlab, todoist, notion, homeassistant; or address: the address of an MCP server (https://, or http:// on the own network); or api: the https address of any other web API that takes a key, which Zmora then sends there, and only there, for you (header: its header if not Authorization: Bearer). For api, first read its documentation, then give name, about (the useful paths, as you found them, so later tasks know them) and test (a harmless read path that proves the key works); that is how a new connector is built and remembered. why: one sentence for them.",
	Input:       fields("why", "service: github, gitlab, todoist, notion or homeassistant", "address: an MCP server's https address, instead of service", "api: the https address of another web API that takes a key, instead of service", "header: for api, the header the key goes in, if not Authorization", "name: for api, what to call it", "about: for api, its useful paths from its documentation, up to 600 characters", "test: for api, a harmless read path starting with / that proves the key", "why: what you need it for, in one sentence")}

var serviceRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

var headerRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{1,40}$`)

func init() { Inside = append(Inside, connectTool) }

// connectProblem: in a person's own chat, or in a trusted task that was given
// the connect capability (an owner's helper, a full-access seat's brief). The
// card is still filled in by the person; the task never sees the key.
func connectProblem(t Task) string {
	sp := t.Spec
	switch {
	case !in(CapConnect, sp.Capabilities):
		return ConnectAccount + ": this task may not ask for an account"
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
	case svc != "" && !serviceRE.MatchString(svc):
		return ConnectAccount + ": service is a name such as github"
	case addr != "" && (len(addr) > 300 || !strings.HasPrefix(addr, "https://") && !strings.HasPrefix(addr, "http://")):
		return ConnectAccount + ": address starts with https://, or http:// for one on the own network"
	}
	return ""
}
