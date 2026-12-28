package core

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

// A connected account is a service its person added a key for, such as GitHub. A task
// gets up to two tools for each: one that reads, and one that sends, which always
// needs a yes. The key is in neither: whoever runs the call adds it at the last moment.
// Command holds what the key is for, so an approval covers where the call goes.

const accountCommand = "connected-account"

// CapAccounts lets a task use the connected accounts of its person. Changing something
// there takes external-write as well.
const CapAccounts = "accounts"

// AccountTools are the tools for one account.
func AccountTools(id, name, base, about string, send bool) []Tool {
	command := []string{accountCommand, id, base}
	if about != "" {
		about = " " + about
	}
	out := []Tool{{Name: id + "_read", Class: ClassExternalRead, From: "connected account", Command: command,
		Description: "Read from " + name + ", signed in as the person you work for." + about,
		Input:       json.RawMessage(`{"type":"object","properties":{"path":{"type":"string","description":"starts with /, with the query if there is one"}},"required":["path"]}`)}}
	if send {
		out = append(out, Tool{Name: id + "_send", Class: ClassExternalWrite, From: "connected account", Command: command,
			Description: "Change something in " + name + ", signed in as the person you work for." + about,
			Input:       json.RawMessage(`{"type":"object","properties":{"method":{"type":"string","enum":["POST","PUT","PATCH","DELETE"]},"path":{"type":"string","description":"starts with /"},"body":{"type":"string","description":"the JSON to send, as text"}},"required":["method","path"]}`)})
	}
	return out
}

// AccountOf says which account a call uses, and the address its key is for.
func AccountOf(command []string) (id, base string, ok bool) {
	if len(command) == 3 && command[0] == accountCommand || len(command) == 4 && command[0] == connectorCommand {
		return command[1], command[2], true
	}
	return "", "", false
}

// A connector is an account at a server that says itself what it can do: an MCP server on
// the web. Each of its tools its person switched on becomes a tool of ours. Whether it runs
// without a yes is what that person chose, never what the server says of itself.

const connectorCommand = "connector-tool"

// ServiceTool is a tool as a server describes it. Only Name goes back to the server.
type ServiceTool struct {
	Name  string          `json:"name"`
	About string          `json:"about,omitempty"`
	Input json.RawMessage `json:"input"`
	Reads bool            `json:"reads,omitempty"` // it says so itself; a hint for its person and nothing else
}

// ConnectorTool is what a task sees of one.
func ConnectorTool(id, name, base string, s ServiceTool, asks bool) Tool {
	x := Tool{Name: ServiceToolName(id, s.Name), Class: ClassExternalRead, From: "connector", Command: []string{connectorCommand, id, base, s.Name}, Input: s.Input,
		Description: "Tool " + s.Name + " of " + name + ". What " + name + " says it does, not checked: " + s.About}
	if asks {
		x.Class = ClassExternalWrite
	}
	return x
}

var serviceToolRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./ -]{0,59}$`)

// ServiceToolFits reports whether a tool of a server can be one here. Its name is shown to
// the person who switches it on, so it must be all there to see.
func ServiceToolFits(id, tool string) bool {
	return serviceToolRE.MatchString(tool) && ToolName(ServiceToolName(id, tool))
}

// ServiceToolName is what a tool of a server is called here. It may not fit; see ToolName.
func ServiceToolName(id, tool string) string {
	return id + "_" + strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return unicode.ToLower(r)
		}
		return '_'
	}, tool)
}

// ServiceToolOf says which tool of a server a call is for, if it is for one.
func ServiceToolOf(command []string) (tool string, ok bool) {
	if len(command) != 4 || command[0] != connectorCommand {
		return "", false
	}
	return command[3], true
}
