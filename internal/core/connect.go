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
	Description: "Ask your person to connect an account you need, such as GitHub. They get a card right here in the chat, where they add the key or sign in; you never see the key. Wait for it: once they have connected it, its tools are yours in this task. service: one of github, gitlab, todoist, notion, homeassistant; or address: the address of an MCP server (https://, or http:// on the own network). why: one sentence for them.",
	Input:       fields("why", "service: github, gitlab, todoist, notion or homeassistant", "address: an MCP server's https address, instead of service", "why: what you need it for, in one sentence")}

var serviceRE = regexp.MustCompile(`^[a-z][a-z0-9]{1,30}$`)

func init() { Inside = append(Inside, connectTool) }

// connectProblem: only in a person's own chat that may use their accounts.
func connectProblem(t Task) string {
	sp := t.Spec
	switch {
	case !in(CapConnect, sp.Capabilities):
		return ConnectAccount + ": this task may not ask for an account"
	case !sp.Chat || sp.Agent != nil || sp.ParentID != "":
		return ConnectAccount + ": only in a chat, where your person asks for it"
	}
	return ""
}

func connectInputProblem(input map[string]any) string {
	svc, _ := input["service"].(string)
	addr, _ := input["address"].(string)
	switch {
	case (svc == "") == (addr == ""):
		return ConnectAccount + ": give service or address, one of them"
	case svc != "" && !serviceRE.MatchString(svc):
		return ConnectAccount + ": service is a name such as github"
	case addr != "" && (len(addr) > 300 || !strings.HasPrefix(addr, "https://") && !strings.HasPrefix(addr, "http://")):
		return ConnectAccount + ": address starts with https://, or http:// for one on the own network"
	}
	return ""
}
