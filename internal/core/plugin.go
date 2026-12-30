package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Plugins are code the agent builds for itself: one Python 3 file (standard
// library only) that gives later tasks new tools. The protocol is the whole
// format: run jailed as `python3 plugin.py TOOL`, JSON input on stdin, the
// result on stdout, a non-zero exit on error. A plugin is always jailed,
// trusted task or not — it was written by an agent and is reused by other
// tasks, so the jail is the boundary — and it gets the network only when
// that permission was declared and approved. It never sees credential paths.
//
// Permissions are exactly network, send and spend, and they must match the
// tool classes exactly: external-read needs network, external-write needs
// network and send, spend needs spend, destructive needs a card. An unused
// or undeclared permission is a problem, not a detail: what the person
// approved is what runs.

const (
	PluginMaxEnabled  = 20
	PluginMaxVersions = 5
	PluginMaxTools    = 20
	PluginMaxCode     = 32 << 10
	PluginMaxInput    = 64 << 10
	PluginMaxSchema   = 16 << 10
)

var pluginNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
var pluginToolRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,40}$`)
var pluginVersionRE = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)

type PluginToolDef struct {
	Name  string          `json:"name"`
	About string          `json:"about"`
	Class string          `json:"class"`
	Input json.RawMessage `json:"input,omitempty"` // JSON schema object
}

type PluginEvidence struct {
	Tool     string `json:"tool"`
	Input    string `json:"input"`
	Output   string `json:"output"`
	ExitCode int    `json:"exit_code"`
	Sandbox  string `json:"sandbox"`
	At       string `json:"at"`
}

type Plugin struct {
	Name        string          `json:"name"`
	Version     string          `json:"version"`
	Description string          `json:"description"`
	Permissions []string        `json:"permissions,omitempty"`
	Tools       []PluginToolDef `json:"tools"`
	Code        string          `json:"code"`
	Enabled     bool            `json:"enabled"`
	InstalledBy string          `json:"installed_by"`
	InstalledAt string          `json:"installed_at"`
	Why         string          `json:"why"`
	Evidence    PluginEvidence  `json:"evidence"`
	CardFree    bool            `json:"card_free"`
	CardWhy     string          `json:"card_why,omitempty"`
	// Author is the model that wrote this version (provider, model,
	// billing), recorded at install. Empty on plugins installed before
	// provenance was tracked; those are grandfathered and stay on.
	Author Provenance `json:"author,omitempty"`
}

func (p Plugin) HasPermission(perm string) bool { return in(perm, p.Permissions) }

func (p Plugin) Tool(name string) (PluginToolDef, bool) {
	for _, td := range p.Tools {
		if td.Name == name {
			return td, true
		}
	}
	return PluginToolDef{}, false
}

// ToolName is what tasks call: plugin name with underscores, then the tool.
func (p Plugin) ToolName(tool string) string {
	return strings.ReplaceAll(p.Name, "-", "_") + "_" + tool
}

// CodeHash binds the code; Hash binds manifest and code together, so an
// approval or a call names exactly what was approved.
func (p Plugin) CodeHash() string {
	sum := sha256.Sum256([]byte(p.Code))
	return hex.EncodeToString(sum[:])
}

func (p Plugin) Hash() string {
	b, _ := json.Marshal(struct {
		Name, Version, Description string
		Permissions                []string
		Tools                      []PluginToolDef
		Code                       string
	}{p.Name, p.Version, p.Description, p.Permissions, p.Tools, p.Code})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Command is the tool definition tasks carry; the code itself is fetched at
// call time and checked against the hash, so disabling revokes at once.
func (p Plugin) Command(tool string) []string {
	return []string{"plugin-tool", p.Name, p.Version, tool, p.Hash()}
}

// PluginOf reads a plugin tool command back.
func PluginOf(command []string) (name, version, tool, hash string, ok bool) {
	if len(command) == 5 && command[0] == "plugin-tool" {
		return command[1], command[2], command[3], command[4], true
	}
	return "", "", "", "", false
}

// PluginProblem says why a manifest may not be installed. Fail closed.
func PluginProblem(p Plugin) string {
	switch {
	case !pluginNameRE.MatchString(p.Name):
		return "a plugin name is lower-case letters, numbers and -, starting with a letter"
	case !pluginVersionRE.MatchString(p.Version):
		return "a plugin version looks like 1.0.0"
	case strings.TrimSpace(p.Description) == "" || len(p.Description) > 200:
		return "a plugin needs a one-line description"
	case len(p.Tools) == 0 || len(p.Tools) > PluginMaxTools:
		return fmt.Sprintf("a plugin has between 1 and %d tools", PluginMaxTools)
	case len(p.Code) == 0 || len(p.Code) > PluginMaxCode:
		return fmt.Sprintf("plugin code is one Python file of at most %d KiB", PluginMaxCode>>10)
	}
	seen := map[string]bool{}
	need := map[string]bool{}
	for _, td := range p.Tools {
		switch {
		case !pluginToolRE.MatchString(td.Name):
			return "a tool name is lower-case letters, numbers and _, starting with a letter: " + td.Name
		case seen[td.Name]:
			return "two tools are both called " + td.Name
		case strings.TrimSpace(td.About) == "" || len(td.About) > 300:
			return "tool " + td.Name + " needs a one-line about"
		case !in(td.Class, classes):
			return "tool " + td.Name + ": class " + td.Class + " is not one of " + strings.Join(classes, ", ")
		case len(td.Input) > PluginMaxSchema:
			return "tool " + td.Name + ": its input schema is too big"
		}
		seen[td.Name] = true
		if len(td.Input) > 0 {
			var schema map[string]any
			if json.Unmarshal(td.Input, &schema) != nil {
				return "tool " + td.Name + ": its input is not a JSON schema object"
			}
		}
		switch td.Class {
		case ClassExternalRead:
			need["network"] = true
		case ClassExternalWrite:
			need["network"], need["send"] = true, true
		case ClassSpend:
			need["spend"] = true
		}
	}
	for _, perm := range p.Permissions {
		if !in(perm, []string{"network", "send", "spend"}) {
			return "permissions are network, send and spend, not " + perm
		}
		if !need[perm] {
			return "permission " + perm + " is declared but no tool needs it; declare exactly what the tools need"
		}
	}
	for perm := range need {
		if !p.HasPermission(perm) {
			return "a tool needs the " + perm + " permission, which is not declared"
		}
	}
	return ""
}

// PluginCardWhy says why installing needs the person's card, or "" when it
// may install at once: pure local compute (read/work tools, no permissions)
// from a trusted owner's task, written by a paid model. The authoring
// model is part of the line, not just the tier label: a free/local model
// serving a worker-tier task on fallback or a model lock cards its plugin
// for a person, like skill_write staying a proposal. Network, send,
// spend, destructive, or anybody else's task gets a card too. Per-call
// approvals still apply after install, by tool class.
func PluginCardWhy(p Plugin, trustedOwner bool) string {
	if !trustedOwner {
		return "only a trusted owner's task installs a plugin without a card"
	}
	if !p.Author.Paid() {
		if p.Author.Free() {
			return "it was " + p.Author.Plain() + ", so a person approves standing code from the local model first"
		}
		if p.Author.Known() {
			return "the model that wrote it cannot be shown to be a paid one (" + p.Author.Plain() + "), so a person approves it first"
		}
		return "which model wrote it is not on record, so a person approves it first"
	}
	for _, td := range p.Tools {
		switch td.Class {
		case ClassRead, ClassWork:
		case ClassExternalRead:
			return "it reads the network"
		case ClassExternalWrite:
			return "it sends or changes things elsewhere"
		case ClassSpend:
			return "it spends"
		case ClassDestructive:
			return "it can destroy"
		default:
			return "a tool class is not known"
		}
	}
	if len(p.Permissions) > 0 {
		return "it asks for " + strings.Join(p.Permissions, ", ")
	}
	return ""
}
