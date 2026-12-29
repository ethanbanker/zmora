package core

import (
	"regexp"
	"strings"
)

// Host tools let a chat look after the machine Zmora runs on: see how it is, update it,
// restart it, and put it on the web. They run through a helper that does only these
// steps; a task cannot give it a command of its own.

const (
	HostStatus = "host_status" // reads; never asks
	HostUpkeep = "host_upkeep" // this machine's own Zmora; can be always allowed
	HostWeb    = "host_web"    // Zmora's own web address; each step can be always allowed

	CapHost = "host" // only an owner's chat gets it, and only where the helper is installed
)

// UpkeepActions are what host_upkeep does. Each is signed, backed up or undone by itself.
var UpkeepActions = []string{"update_check", "update_apply", "restart", "rollback", "install_tools"}

// WebActions are what host_web does. Each changes what the world sees.
var WebActions = []string{"install_tunnel", "cloudflare_sign_in", "make_tunnel", "route_address", "use_address"}

func IsUpkeep(action string) bool { return in(action, UpkeepActions) }

func IsHostTool(tool string) bool { return tool == HostStatus || tool == HostUpkeep || tool == HostWeb }

var hostTools = []Tool{
	{Name: HostStatus, Class: ClassRead, Description: "How this machine's Zmora is: its version, whether a newer one is out, the service, the tunnel and the web address. Look before you change anything.",
		Input: fields("")},
	{Name: HostUpkeep, Class: ClassHost, Description: "Look after this machine's own Zmora. action is one of: update_check (what is new), update_apply (install the newest signed release; it backs up first and goes back by itself if the new one does not start), restart (its own service), rollback (the program before the last update; the data stays), install_tools (provision this machine: tools is a comma list from go, git, make, gcc, g++, python3, nodejs, npm, jq, curl, unzip, sqlite3, ripgrep; use this instead of asking your person to install anything). version: only with update_apply, a version such as v0.2.0, else the newest. Your person says yes first unless they allowed this action always. After update_apply or restart Zmora is away for a few seconds; your task goes on by itself.",
		Input: fields("action", "action: update_check, update_apply, restart, rollback or install_tools", "version: like v0.2.0; only for update_apply", "tools: comma list; only for install_tools")},
	{Name: HostWeb, Class: ClassExternalWrite, Description: "Put this machine's Zmora on the web with a Cloudflare tunnel, in steps, each of which your person says yes to every time. action is one of: install_tunnel (the cloudflared program, from Cloudflare, checked), cloudflare_sign_in (gives a card where your person signs in to Cloudflare; wait for it), make_tunnel (name: what to call it), route_address (address: the web name, such as zmora.example.com, which gets a DNS record), use_address (address: once it leads here, makes it Zmora's own address; your person gets a card to make a passkey there, and then the sign-in page opens to the internet, for passkeys only). Use host_status to see which steps are done.",
		Input: fields("action", "action: install_tunnel, cloudflare_sign_in, make_tunnel, route_address or use_address", "name: for make_tunnel", "address: for route_address and use_address, a host name such as zmora.example.com")},
}

var (
	versionRE = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	toolsRE   = regexp.MustCompile(`^(go|git|make|gcc|g\+\+|python3|nodejs|npm|jq|curl|unzip|sqlite3|ripgrep)(,(go|git|make|gcc|g\+\+|python3|nodejs|npm|jq|curl|unzip|sqlite3|ripgrep))*$`)
	tunnelRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	hostRE    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func init() { Inside = append(Inside, hostTools...) }

// hostProblem: only a person's own chat, where the helper is there, may use them.
func hostProblem(t Task, tool string) string {
	sp := t.Spec
	switch {
	case !in(CapHost, sp.Capabilities):
		return tool + ": only the owner's chat can look after this machine"
	case !sp.Chat || sp.Agent != nil || sp.ParentID != "":
		return tool + ": only in a chat, where the owner asks for it"
	}
	return ""
}

// hostInputProblem checks the action before anybody is asked about it.
func hostInputProblem(tool string, input map[string]any) string {
	a, _ := input["action"].(string)
	switch tool {
	case HostUpkeep:
		if !IsUpkeep(a) {
			return HostUpkeep + ": action is one of " + strings.Join(UpkeepActions, ", ")
		}
		if v, _ := input["version"].(string); v != "" && (a != "update_apply" || !versionRE.MatchString(v)) {
			return HostUpkeep + ": version is only for update_apply, and looks like v0.2.0"
		}
		if a == "install_tools" {
			tools, _ := input["tools"].(string)
			if !toolsRE.MatchString(tools) {
				return HostUpkeep + ": tools is a comma list from go, git, make, gcc, g++, python3, nodejs, npm, jq, curl, unzip, sqlite3, ripgrep"
			}
		}
	case HostWeb:
		if !in(a, WebActions) {
			return HostWeb + ": action is one of " + strings.Join(WebActions, ", ")
		}
		addr, _ := input["address"].(string)
		name, _ := input["name"].(string)
		switch {
		case (a == "route_address" || a == "use_address") && !HostName(addr):
			return HostWeb + ": address is a host name such as zmora.example.com, without https:// or a path"
		case a == "make_tunnel" && !tunnelRE.MatchString(name):
			return HostWeb + ": name is letters, digits and -, up to 32"
		}
	}
	return ""
}

// HostName says whether s is a plain DNS name with at least one dot.
func HostName(s string) bool {
	return len(s) <= 253 && hostRE.MatchString(s) && strings.Contains(s, ".")
}
