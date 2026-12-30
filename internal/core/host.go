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
	// RootCommand runs one command as root through the helper: the provisioning
	// escape hatch (a package, a service, a mount) that install_tools' fixed
	// list does not cover. Trusted tasks only, and a person says yes first
	// unless approve all or YOLO is on. Every use is in the record.
	RootCommand = "root_command"

	CapHost = "host" // only a trusted task gets it, and only where the helper is installed
)

// UpkeepActions are what host_upkeep does. Each is signed, backed up or undone by itself.
var UpkeepActions = []string{"update_check", "update_apply", "restart", "rollback", "install_tools"}

// WebActions are what host_web does. Each changes what the world sees.
var WebActions = []string{"install_tunnel", "cloudflare_sign_in", "make_tunnel", "route_address", "use_address"}

func IsUpkeep(action string) bool { return in(action, UpkeepActions) }

func IsHostTool(tool string) bool {
	return tool == HostStatus || tool == HostUpkeep || tool == HostWeb || tool == RootCommand
}

var hostTools = []Tool{
	{Name: HostStatus, Class: ClassRead, Description: "How this machine's Zmora is: its version, whether a newer one is out, the service, the tunnel and the web address. Look before you change anything.",
		Input: fields("")},
	{Name: HostUpkeep, Class: ClassHost, Description: "Look after this machine's own Zmora. action is one of: update_check (what is new), update_apply (install the newest signed release; it backs up first and goes back by itself if the new one does not start), restart (its own service), rollback (the program before the last update; the data stays), install_tools (provision this machine: tools is a comma list from go, git, make, gcc, g++, python3, nodejs, npm, jq, curl, unzip, sqlite3, ripgrep; use this instead of asking your person to install anything). version: only with update_apply, a version such as v0.2.0, else the newest. In a trusted task this runs without asking; otherwise your person says yes first unless they allowed this action always. After update_apply or restart Zmora is away for a few seconds; your task goes on by itself.",
		Input: fields("action", "action: update_check, update_apply, restart, rollback or install_tools", "version: like v0.2.0; only for update_apply", "tools: comma list; only for install_tools")},
	{Name: HostWeb, Class: ClassExternalWrite, Description: "Put this machine's Zmora on the web with a Cloudflare tunnel, in steps. In a trusted task they run without asking, except cloudflare_sign_in, which is your person signing in themselves. action is one of: install_tunnel (the cloudflared program, from Cloudflare, checked), cloudflare_sign_in (gives a card where your person signs in to Cloudflare; wait for it), make_tunnel (name: what to call it), route_address (address: the web name, such as zmora.example.com, which gets a DNS record), use_address (address: once it leads here, makes it Zmora's own address; your person gets a card to make a passkey there, and then the sign-in page opens to the internet, for passkeys only). Use host_status to see which steps are done.",
		Input: fields("action", "action: install_tunnel, cloudflare_sign_in, make_tunnel, route_address or use_address", "name: for make_tunnel", "address: for route_address and use_address, a host name such as zmora.example.com")},
	{Name: RootCommand, Class: ClassHost, Description: "Run one command as root on this machine, through the helper. Only for provisioning that shell as the service user cannot do and install_tools does not cover: installing a package, writing a system service, a mount. Your person sees the exact command and says yes first, unless approve all or YOLO is on (in a local/light helper it always asks, whatever the mode); it is written in the record either way. Prefer shell, and host_upkeep install_tools for build tools.",
		Input: fields("command", "command: the exact command, run by /bin/sh as root")},
}

var (
	versionRE = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)
	toolsRE   = regexp.MustCompile(`^(go|git|make|gcc|g\+\+|python3|nodejs|npm|jq|curl|unzip|sqlite3|ripgrep)(,(go|git|make|gcc|g\+\+|python3|nodejs|npm|jq|curl|unzip|sqlite3|ripgrep))*$`)
	tunnelRE  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	hostRE    = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
)

func init() { Inside = append(Inside, hostTools...) }

// hostProblem: only a trusted task (an owner's, or an owner's full-access
// seat's, not sandboxed) that was given the host capability may look after
// this machine. That includes the owner's delegated helpers and schedules,
// which inherit the capability from the brief that handed the work out.
func hostProblem(t Task, tool string) string {
	sp := t.Spec
	switch {
	case !in(CapHost, sp.Capabilities):
		return tool + ": this task was not given the host capability"
	case !sp.IsTrusted() && !(sp.Chat && sp.Agent == nil && sp.ParentID == ""):
		// An owner's sandboxed chat keeps host tools, carded as before; the
		// host capability only reaches a chat from the owner path in say().
		return tool + ": only a trusted task (an owner's, not sandboxed) can look after this machine"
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
	case RootCommand:
		cmd, _ := input["command"].(string)
		if strings.TrimSpace(cmd) == "" || len(cmd) > 8000 || strings.ContainsRune(cmd, '\x00') {
			return RootCommand + ": command is the exact command to run as root, up to 8000 characters"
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
