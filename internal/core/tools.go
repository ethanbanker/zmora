package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

func commandInput() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"]}`)
}

// Builtins are the tools every hand has.
var Builtins = []Tool{
	{Name: "shell", Class: ClassWork, Description: "Run a command. In a trusted task (an owner's, not sandboxed) it runs on this machine as its service user, with the network, the real filesystem and home, starting in the workspace. In a sandboxed task it runs shut in: workspace only, no network, writes only in scope. Ordinary commands run at once, deleting specific files included; a broad or destructive shape (rm *, a recursive delete outside the workspace, curl piped into sh, sending a file out, a spend-shaped call) gets your person a card first, so prefer scoped commands.", Input: commandInput()},
	// Without the rest of this, a local model that had just found the answer in the file
	// fetched the page again in 29 of 32 tries. With it, in 0 of 32.
	{Name: "web_get", Class: ClassExternalRead, Description: "Fetch a web page and return its title and text. A trusted task may also fetch this machine and the local network; a sandboxed one only the public internet. Of a long page you see the ends, and all of it is put in a file that shell can search. Fetch a page once.",
		Input: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`)},
	{Name: "file_read", Class: ClassRead, Description: "Read a workspace file with line numbers, instead of shell cat/head/sed. Workspace-relative paths.",
		Input: fields("path", "path: workspace-relative, such as notes/a.md", "#from: first line, 1-based; leave out for the start", "#lines: how many lines; leave out for up to 400")},
	{Name: "file_list", Class: ClassRead, Description: "List a workspace folder, newest first, instead of shell ls/find.",
		Input: fields("", "path: folder, workspace-relative; leave out for the workspace root", "#depth: levels to descend, 1-4; leave out for 1")},
	{Name: "file_search", Class: ClassRead, Description: "Search workspace text for a phrase; matching lines with path and line number, instead of shell grep.",
		Input: fields("query", "query: plain text to find, not a pattern", "path: folder or file to search in; leave out for the whole workspace")},
	{Name: "file_write", Class: ClassWork, Description: "Write a whole workspace file (create or replace), instead of shell echo/heredoc. Parent folders are made; sandboxed, only scope/output paths; own-copy, it lands with the copy. Result: created or replaced, with a diff summary.",
		Input: fields("path", "path: workspace-relative, such as notes/a.md", "content: the whole new text; may be empty")},
	{Name: "file_edit", Class: ClassWork, Description: "Change one exact piece of text in a workspace file, instead of shell sed. old must match exactly once — no match or several is refused, nothing changes — so include surrounding lines to make it unique. Result carries a diff summary.",
		Input: fields("path old", "path: workspace-relative, such as notes/a.md", "old: exact text to replace, as file_read shows it", "new: what replaces it; leave out or empty to remove old")},
	{Name: "document_make", Class: ClassWork, Description: "Make a deliverable locally, no key: .docx/.pdf/.pptx from markdown text (# headings, - bullets, | tables |; slides: each # a slide), .xlsx from sheets JSON. Link the made file in your reply.",
		Input: fields("path", "path: ending .docx, .xlsx, .pptx or .pdf", "title: or leave out for the first heading", "text: the document in markdown (.xlsx: a table works too)", "sheets: .xlsx JSON [{name,rows:[[cell]]}] or bare rows; =cell is a formula")},
	{Name: "document_read", Class: ClassRead, Description: "Read the words in a workspace PDF, office file or picture (OCR where tesseract is installed), instead of shell pdftotext/unzip. Sound is transcribe.",
		Input: fields("path", "path: workspace-relative")},
	{Name: "image_edit", Class: ClassWork, Description: "Resize, crop square or convert a workspace PNG/JPEG/GIF to .png/.jpg/.gif, locally. One side is a target size; both, a box to fit. Link the result.",
		Input: fields("path out", "path: the picture", "out: ending .png, .jpg or .gif; may be path", "#width: pixels", "#height: pixels", "crop: square or leave out", "#quality: JPEG 1-100, default 88")},
	{Name: "transcribe", Class: ClassWork, Description: "Transcribe a workspace sound file locally (whisper.cpp + model where installed; no key, nothing sent out). If unavailable, report that plainly.",
		Input: fields("path", "path: the sound file (.wav, or more where ffmpeg is installed)", "lang: like en; leave out to detect")},
	{Name: "speak", Class: ClassWork, Description: "Speak text into a workspace .wav locally (piper voice or espeak-ng; no key). Link the file. If unavailable, report that plainly.",
		Input: fields("text", "text: what to say, up to 5000 characters", "out: ending .wav; default spoken.wav", "voice: like en-us; leave out for default", "#rate: words a minute 80-400")},
	{Name: "network_shell", Class: ClassExternalWrite, Description: "Run a command that needs the network, such as git push or curl. In a trusted task shell already has the network, so this is the same as shell. In a sandboxed task a person sees the exact command first and may say no or change it, and it starts with an empty home and /tmp, so put what it needs in the work folder. The same broad-or-destructive card as shell applies.",
		Input: commandInput()},
}

func fields(required string, props ...string) json.RawMessage {
	p := map[string]any{}
	for _, x := range props {
		name, about, _ := strings.Cut(x, ": ")
		typ := "string"
		if strings.HasPrefix(name, "#") {
			name, typ = name[1:], "number"
		}
		p[name] = map[string]string{"type": typ, "description": about}
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": p, "required": strings.Fields(required)})
	return b
}

// Inside are the tools the harness runs itself, never a hand: what they may
// reach is decided by the task's grants and not by a sandbox.
var Inside = []Tool{
	{Name: "recall", Class: ClassRead, Description: "Search what earlier tasks left behind. Results are memory with a source and an age: check what matters before relying on it.",
		Input: fields("query", "query: a few words")},
	{Name: "remember", Class: ClassWork, Description: "Keep one fact for later tasks. Source defaults to this task, so what your person just said can be kept now. Subject and value go together: give both, or neither — half a pair is refused and nothing is stored. A correction supersedes the old fact instead of disputing it: give quote (their words, verbatim) and corrects (the old fact's id from recall), or status corrected with quote and the same subject. Without a quote a correction is refused.",
		Input: fields("claim", "claim: one sentence", "source: id of the task it comes from; leave out for this task", "#confidence: above 0, at most 1; leave out if unsure", "subject: what it is about, such as deploy target; needs value too", "value: what it says about the subject; needs subject too", "quote: verbatim words showing it, needed for a correction", "corrects: id of the fact this replaces", "status: said, planned, done, corrected or uncertain")},
	{Name: "retract", Class: ClassWork, Description: "Take remembered records out of memory, with a reason. Only an owner's task or a full-access seat has this. One record: give id, as recall gave it. Several at once (bulk): give exactly one scope — ids (comma separated) or query (records whose words include every query word) — plus expected_count, how many records that scope should match, confirmed by counting first; a mismatch retracts nothing. A retracted fact's verbatim chunks are suppressed with it. Records stay in the log with who retracted them and why, and restore undoes it.",
		Input: fields("", "id: one record, such as f_0123abcd", "ids: bulk scope, comma separated record ids", "query: bulk scope, words every matched record must contain", "#expected_count: bulk only, how many records the scope should match", "reason: why it is wrong, in a few words; required for bulk")},
	{Name: "restore", Class: ClassWork, Description: "Undo a retraction: bring one retracted record back into memory by its id, with a reason. Evidence suppressed only through it comes back with it. Only an owner's task or a full-access seat has this.",
		Input: fields("id", "id: the retracted record, such as f_0123abcd", "reason: why it comes back, in a few words")},
	{Name: "remind", Class: ClassWork, Description: "Set a reminder notice for a time, only when asked. Their clock counts.",
		Input: fields("text time repeat", "text: what to say then, in their words", "time: like 09:00, 24-hour", "date: like 2026-01-31, for a reminder that comes once; without it, the next time it is that time", "repeat: one of: once, every day, every weekday, every monday (or another day), on the first of every month")},
	{Name: "reminders", Class: ClassWork, Description: "List set reminders with ids; remove takes one away.", Input: fields("", "remove: id to take away")},
	{Name: "notify_person", Class: ClassWork, Description: "Ping your person now on their phone/notice places. Only if asked; max 3 a task; own person only.",
		Input: fields("text", "text: short message")},
	{Name: "tool_catalogue", Class: ClassRead, Description: "Every tool this task holds and how to get what is missing. Call when unsure a tool exists, instead of shell improvisation or claiming you cannot.",
		Input: fields("", "query: a few words about the job, such as weather or email; leave out for all")},
	{Name: "web_search", Class: ClassExternalRead, Description: "Search the web: titles, addresses, snippets. Then web_get the best one. Never shell-scrape a search page.",
		Input: fields("query", "query: what to search for", "#count: how many results, 1-10; leave out for 6")},
	{Name: "weather", Class: ClassExternalRead, Description: "Current weather and 3-day forecast for a place. Use instead of searching for weather.",
		Input: fields("place", "place: town or city, such as Upland, California")},
	{Name: "image_search", Class: ClassExternalRead, Description: "Find pictures to show your person. When they ask for pictures/photos/images, complete [[gallery:drop=<bad rows>;count=<wanted>]]; harness inserts exact rows/grid/sources. Never recopy. Never say you cannot show images, link a search page, or scrape with shell. Safe defaults moderate, off in a model-locked chat.",
		Input: fields("query", "query: what to find pictures of", "#count: how many, 1-12; leave out for 8", "safe: strict, moderate or off; leave out for the default")},
	{Name: "note_list", Class: ClassRead, Description: "List the notes this task may read.", Input: fields("")},
	{Name: "note_read", Class: ClassRead, Description: "Read a note. Returns its text and its hash.", Input: fields("path", "path: as note_list gives it")},
	{Name: "note_search", Class: ClassRead, Description: "Search the notes this task may read. Returns up to 8 passages, each with its note, heading and hash.",
		Input: fields("query", "query: a few telling words")},
	{Name: "platform", Class: ClassRead, Description: "This Zmora: version, address, approvals/YOLO, trusted or sandboxed, providers, models, chains.",
		Input: fields("")},
	{Name: "task_timeline", Class: ClassRead, Description: "What a task did: route, tools, approvals, cost, evidence. Omit task for this task.",
		Input: fields("", "task: the id of a helper of this task; leave out for this task itself")},
	{Name: "skill_list", Class: ClassRead, Description: "List kept skills with versions and tallies; with name, read one in full.",
		Input: fields("", "name: one skill to read; leave out to list")},
	{Name: "skill_write", Class: ClassWork, Description: "Keep how to do recurring work as a skill for later tasks and helpers (name it in a brief's skills). Body: concrete steps, exact commands that worked, pitfalls, how you tell it worked. Paid-model authorship for a trusted owner goes into use at once; free/local authorship stays a proposal under Skills.",
		Input: fields("name description body why", "name: lower-case and -, such as swarm-research", "description: one line, when to use it", "body: the instructions; playbook steps are - [ ] lines", "why: one sentence, what taught this", "kind: skill (default) or playbook", "tier: lowest tier: helpers, small, orchestrator (default), deep", "needs: comma separated: read, work, external-read, external-write", "evidence: completion fields, comma separated", "tasks: finished task ids showing it works; leave out for this task")}, {Name: "plugin_list", Class: ClassRead, Description: "List kept plugins; with name, read one in full.",
		Input: fields("", "name: one to read; leave out to list")},
	{Name: "plugin_write", Class: ClassWork, Description: "Build a plugin: one Python 3 file (stdlib only) giving later tasks new tools, jailed, sandbox-tested first. Paid-authored local compute for a trusted owner installs at once; free/local authorship, or network/send/spend, cards.",
		Input: fields("name description tools code test why", "name: lower-case and -", "description: one line", "tools: JSON [{name, about, class, input}]; class: read, work, external-read, external-write, destructive or spend; input: a JSON-schema object", "code: the whole file; argv[1] is the tool, input JSON on stdin, result on stdout", "test: JSON {tool, input, expect}; expect is a plain output substring", "why: one sentence", "permissions: network, send, spend")},
	{Name: "plugin_disable", Class: ClassWork, Description: "Switch a kept plugin off; its tools stop at once. Trusted only, recorded.",
		Input: fields("name why", "name: the plugin", "version: leave out for the one that is on", "why: why it stops")},
	{Name: "plugin_delete", Class: ClassWork, Description: "Delete a kept plugin, every version. Trusted only, recorded.",
		Input: fields("name why", "name: the plugin", "why: why it goes")},
	{Name: "connector_list", Class: ClassRead, Description: "List connected accounts/connectors (no keys). Trusted only.",
		Input: fields("")},
	{Name: "connector_remove", Class: ClassWork, Description: "Remove a connector and its key, by id or name. Trusted only, recorded.",
		Input: fields("why", "id: from connector_list", "name: or this, if unambiguous", "why: why it goes")},
	{Name: "note_write", Class: ClassWork, Description: "Replace a note with a new full text, or create one. The changelog gets a line by itself.",
		Input: fields("path text what", "path: the note", "text: the whole new text", "hash: from note_read; leave out for a new note", "what: what changes, in a few words")},
	{Name: "skill_revoke", Class: ClassWork, Description: "Retire a kept skill or drop its waiting proposal, with a reason. Owner's task or full-access seat only; recorded, reversible under Skills.",
		Input: fields("name why", "name: the skill", "why: why it stops being used")},
	{Name: "kb_list", Class: ClassRead, Description: "List knowledge base notes; stale ones (wrong Zmora version, untouched 90+ days) are flagged.",
		Input: fields("")},
	{Name: "kb_read", Class: ClassRead, Description: "Read a knowledge base note; returns text and hash.",
		Input: fields("path", "path: as kb_list gives it")},
	{Name: "kb_search", Class: ClassRead, Description: "Search knowledge base notes; matching passages with paths.",
		Input: fields("query", "query: telling words")},
	{Name: "kb_write", Class: ClassWork, Description: "Create a knowledge base note. Trusted only; recorded in the changelog.",
		Input: fields("path text what", "path: ending .md", "text: the whole text", "what: what it records")},
	{Name: "kb_update", Class: ClassWork, Description: "Replace a knowledge base note with a corrected text and its evidence; the diff is recorded. Trusted only.",
		Input: fields("path text hash what", "path: the note", "text: the whole new text", "hash: from kb_read", "what: what changes, and the evidence")},
	{Name: "site_publish", Class: ClassWork, Description: "Publish a page at /sites/<name>, behind the sign-in: a dashboard/report that stays live. Same name republishes in place. One self-contained HTML page, inline CSS/JS only. For live numbers give data and poll fetch(window.__ZMORA_SITE__.dataUrl); site_data refreshes only the numbers. Link it in your reply.",
		Input: fields("name html", "name: lower-case and -, such as morning-board", "title: one line", "html: the whole page", "data: optional data.json, one JSON value")},
	{Name: "site_data", Class: ClassWork, Description: "Replace only a published site's data.json; an open page polling it redraws. How a schedule keeps a dashboard fresh.",
		Input: fields("name data", "name: as site_list gives it", "data: the whole new data.json, one JSON value")},
	{Name: "site_list", Class: ClassRead, Description: "List this person's published sites.", Input: fields("")},
	{Name: "site_unpublish", Class: ClassWork, Description: "Take a published site down. Never a helper.",
		Input: fields("name", "name: as site_list gives it")},
	{Name: "kb_archive", Class: ClassWork, Description: "Move a knowledge base note under Archive/; never deleted. Trusted only.",
		Input: fields("path why", "path: the note", "why: why it is done with")},
}

// IsInside reports whether the harness runs this tool itself.
func IsInside(tool string) bool {
	if IsPIMTool(tool) {
		return true
	}
	for _, x := range Inside {
		if x.Name == tool {
			return true
		}
	}
	return false
}

func insideProblem(t Task, tool string) string {
	sp := t.Spec
	if IsHostTool(tool) {
		return hostProblem(t, tool)
	}
	if tool == ConnectAccount {
		return connectProblem(t)
	}
	if IsPasskeyTool(tool) {
		return passkeyProblem(t, tool)
	}
	if IsPIMTool(tool) {
		return pimProblem(t, tool)
	}
	switch {
	case (tool == "platform" || tool == "task_timeline") && Small(t.Tier):
		return tool + ": a small helper does not need to look at the harness itself"
	case (tool == "remind" || tool == "reminders") && (!sp.Chat || sp.Agent != nil):
		return tool + ": only in a chat, where the person asks for it"
	case tool == "notify_person" && sp.ParentID != "":
		return tool + ": a helper leaves pinging the person to the task that briefed it"
	case tool == "image_search" && sp.ParentID != "" && !in(ClassExternalRead, sp.Capabilities) && !in("web-read", sp.Capabilities):
		return tool + ": a helper needs the external-read capability to search the web for pictures"
	case (tool == "web_search" || tool == "weather") && sp.ParentID != "" && !in(ClassExternalRead, sp.Capabilities) && !in("web-read", sp.Capabilities):
		return tool + ": a helper needs the external-read capability to look things up on the web"
	case (tool == "web_search" || tool == "weather") && sp.Private():
		return tool + ": the agent that started this has no web search"
	case tool == "image_search" && sp.Private():
		return tool + ": the agent that started this has no web search"
	case (tool == "recall" || tool == "remember" || tool == "retract" || tool == "restore") && sp.Private():
		return tool + ": the agent that started this has no access to memory"
	case tool == "remember" && sp.Outside():
		return "remember: not in work with attached files, so that nothing written in one is taken for a fact"
	case (tool == "retract" || tool == "restore") && sp.ParentID != "":
		// Parity with kb_*/skill_revoke: a helper (the small local model
		// included) never takes memory away or brings it back, trusted
		// or not; the task that briefed it decides.
		return tool + ": a helper leaves taking memory away and bringing it back to the task that briefed it"
	case (tool == "retract" || tool == "restore") && !sp.IsTrusted():
		// An owner's own task, or an owner's full-access seat: the daemon
		// re-checks at call time, so revoking full access revokes this too.
		return tool + ": only an owner's task or a full-access seat can take memory away or bring it back"
	case tool == "recall" && !in("memory", sp.Capabilities) && (sp.ParentID != "" || t.Tier == TierHelpers && !sp.IsTrusted()):
		// A helper needs the memory capability in its brief, trusted or
		// not: trust is the owner's, not the helper model's to spend on
		// memory it was not granted. The owner's own task is unchanged.
		return "recall: a helper gets what it needs in its brief, unless the brief grants the memory capability"
	case tool == "remember" && !in("memory", sp.Capabilities) && (sp.ParentID != "" || !sp.IsTrusted()):
		// A brief's capability list is for its helpers; it must not lock the
		// owner (or their full-access seat) out of their own memory. A
		// helper, though, needs the grant however trusted its parent is.
		return "remember needs the memory capability, which this task was not granted"
	case (tool == "note_list" || tool == "note_read" || tool == "note_search") && len(sp.Notes) == 0:
		return tool + ": this task was not granted any notes"
	case (tool == "skill_list" || tool == "skill_write" || tool == "skill_revoke") && sp.Private():
		return tool + ": the agent that started this has no access to skills"
	case tool == "skill_write" && sp.Outside():
		return "skill_write: not in work with attached files, so that nothing written in one becomes standing instructions"
	case tool == "skill_write" && Small(t.Tier):
		return "skill_write: a small helper does the work; the task that briefed it keeps the skill"
	case tool == "skill_revoke" && !sp.IsTrusted():
		// Like retract: the daemon re-checks at call time, so revoking
		// full access revokes this too. A plain seat is refused here.
		return "skill_revoke: only an owner's task or a full-access seat can retire a skill"
	case (strings.HasPrefix(tool, "kb_") || tool == "skill_revoke") && sp.ParentID != "":
		return tool + ": a helper leaves the knowledge base and skills to the task that briefed it"
	case strings.HasPrefix(tool, "kb_") && sp.Private():
		return tool + ": the agent that started this has no access to the knowledge base"
	case (tool == "kb_write" || tool == "kb_update" || tool == "kb_archive") && !sp.IsTrusted():
		// Reading the knowledge base is for any seat with memory; changing
		// it is the trusted owner's (or their full-access seat's) alone.
		// The daemon re-checks at call time.
		return tool + ": only an owner's task or a full-access seat can change the knowledge base"
	case (tool == "plugin_list" || tool == "plugin_write" || tool == "plugin_disable" || tool == "plugin_delete") && sp.Private():
		return tool + ": the agent that started this has no access to plugins"
	case (tool == "plugin_disable" || tool == "plugin_delete" || tool == "connector_list" || tool == "connector_remove") && !sp.IsTrusted():
		// Standing code and connected accounts are the trusted owner's
		// (or their full-access seat's) to switch off or remove; the
		// daemon re-checks at call time, so revoking full access revokes
		// this too. A plain seat is refused here.
		return tool + ": only an owner's task or a full-access seat can do this"
	case (tool == "plugin_disable" || tool == "plugin_delete" || tool == "connector_remove") && sp.ParentID != "":
		return tool + ": a helper leaves plugins and accounts to the task that briefed it"
	case tool == "plugin_write" && sp.Outside():
		return "plugin_write: not in work with attached files, so that nothing written in one becomes standing code"
	case tool == "plugin_write" && Small(t.Tier):
		return "plugin_write: a small helper does the work; the task that briefed it keeps the plugin"
	case strings.HasPrefix(tool, "site_") && sp.Private():
		return tool + ": the agent that started this has no access to published sites"
	case tool == "site_unpublish" && sp.ParentID != "":
		return "site_unpublish: a helper leaves taking a site down to the task that briefed it"
	case tool == "note_write" && len(sp.NotesWrite) == 0:
		return "note_write: this task may not change notes"
	}
	return ""
}

var classes = []string{ClassRead, ClassWork, ClassExternalRead, ClassExternalWrite, ClassDestructive, ClassSpend}

// AskClasses are the ones configuration may put behind a yes. The other three
// always need one, and nothing can configure that away. AskMadeUp is not a class
// of tools but of web_get calls; unlike the others it asks unless set to auto.
var AskClasses = []string{ClassWork, ClassExternalRead, AskMadeUp}

// AskMadeUp puts a web address the model may have made up behind a yes.
const AskMadeUp = "made-up-address"

// OwnTool reports whether Zmora has a tool of that name itself.
func OwnTool(name string) bool {
	for _, t := range Builtins {
		if t.Name == name {
			return true
		}
	}
	return IsInside(name) || name == "delegate" || name == ActComplete || name == ActBlocked || name == Browse || name == BrowseAct
}

// ToolName reports whether a name can be a tool's.
func ToolName(s string) bool { return toolRE.MatchString(s) }

// CheckTools validates a hand's own tools.
func CheckTools(tools []Tool) error {
	seen := map[string]bool{"delegate": true, ActComplete: true, ActBlocked: true}
	for _, t := range append(append([]Tool(nil), Builtins...), Inside...) {
		seen[t.Name] = true
	}
	for _, t := range tools {
		var schema struct {
			Type       string
			Properties map[string]any
		}
		switch {
		case !toolRE.MatchString(t.Name):
			return fmt.Errorf("tool %q: a name is lower-case letters, digits and _", t.Name)
		case seen[t.Name]:
			return fmt.Errorf("tool %s: the name is taken", t.Name)
		case !in(t.Class, classes):
			return fmt.Errorf("tool %s: class %q is not one of %s", t.Name, t.Class, strings.Join(classes, ", "))
		case len(t.Command) == 0 || t.Command[0] == "":
			return fmt.Errorf("tool %s: command is missing", t.Name)
		case strings.TrimSpace(t.Description) == "":
			return fmt.Errorf("tool %s: description is missing", t.Name)
		case json.Unmarshal(t.Input, &schema) != nil || schema.Type != "object":
			return fmt.Errorf("tool %s: input must be a JSON schema of type object", t.Name)
		}
		seen[t.Name] = true
	}
	return nil
}

func findTool(t Task, name string) (Tool, bool) {
	for _, list := range [][]Tool{Builtins, Inside, t.Tools} {
		for _, x := range list {
			if x.Name == name {
				return x, true
			}
		}
	}
	return Tool{}, false
}

// ToolsFor lists the hand tools this task may use.
func ToolsFor(t Task) []Tool {
	var out []Tool
	for _, x := range append(append(append([]Tool(nil), Builtins...), Inside...), t.Tools...) {
		if ToolProblem(t, x.Name) == "" {
			out = append(out, x)
		}
	}
	return out
}

// leadMayUse is the whole toolset of an orchestrator (lead) task besides
// delegate and the complete/blocked actions: harness- and person-facing
// tools only, never work. The exceptions exist because a worker cannot do
// them at all — remind/notify are chat-only, retract/restore and the
// standing-power removals are helper-forbidden, connect/host/passkey put a
// card in front of the person — or because briefing and checking need
// them: memory, what this Zmora is, what a worker did, what tools exist.
// Everything that fetches, searches, reads or changes the world is a
// worker's: shell, files, web_get/search, weather, image_search, browse,
// notes, knowledge base, skills/plugins writing, sites, mail/calendar.
func leadMayUse(tool string) bool {
	if tool == ConnectAccount || IsHostTool(tool) || IsPasskeyTool(tool) {
		return true
	}
	switch tool {
	case "recall", "remember", "retract", "restore",
		"remind", "reminders", "notify_person",
		"platform", "task_timeline", "tool_catalogue",
		"skill_list", "plugin_list", "connector_list",
		"skill_revoke", "plugin_disable", "plugin_delete",
		"connector_remove", "site_unpublish":
		return true
	}
	return false
}

// small tiers do as they are told: they hand nothing on and ask for nothing risky.
// Small: a model that is cheap and guesses. It gets less time, and deletes only what is named.
func Small(tier string) bool { return tier == TierHelpers || tier == TierSmall || IsRole(tier) }

// ToolProblem says why a task may not use a tool. The model is not consulted.
func ToolProblem(t Task, tool string) string {
	if t.Spec.Job != nil {
		return "this work has no tools: everything it needs is in the records"
	}
	if AnswerOnlyWork(t) {
		return tool + ": this is answer-only work with no tools: everything it needs is in the brief, and the summary is the whole result. Complete with the answer in the shape the brief names, or blocked naming what the brief lacks"
	}
	if tool == "delegate" {
		if t.Spec.Job != nil {
			return "this work has no tools: everything it needs is in the records"
		}
		// An orchestrator task that fell through to the helpers tier on a tiny
		// budget is still a worker task: it may spawn helpers, and the
		// explicit cap they inherit falls them through to free too.
		// Only work that was meant for a small tier (routed there, and
		// running there) is a leaf. A chat may always hand work out.
		if Small(t.Tier) && !t.Spec.Chat {
			if routed, _ := TierFor(t); Small(routed) {
				return t.Tier + " workers cannot delegate"
			}
		}
		// What a person started may: its helpers write to the real files, which it sees, and
		// their edits and its own are joined at the end. One of several attempts may not:
		// what its helpers did would stay when another attempt wins.
		if t.Spec.OwnCopy && t.Spec.ParentID != "" {
			return "a worker with its own copy of the files cannot delegate: what its helpers do would stay if its own work is not kept"
		}
		return ""
	}
	if t.Spec.IsLead() && !leadMayUse(tool) {
		// The orchestrator holds no work tools at all — not shell, files,
		// web, search, images, browser, mail or plugins. Workers do the
		// work; it briefs, checks and presents. This used to deny only
		// hand tools, so Inside tools (image_search, web_search) slipped
		// through and the orchestrator fetched dog pictures itself
		// (Ethan, Jan 1 2027: it should have no tools and delegate).
		return tool + ": the orchestrator has no work tools; delegate this to a worker and present what it returns"
	}
	x, ok := findTool(t, tool)
	if !ok {
		var near []string
		for _, y := range ToolsFor(t) {
			if strings.Contains(y.Name, tool) || strings.Contains(tool, y.Name) || strings.HasPrefix(y.Name, firstWord(tool)) {
				near = append(near, y.Name)
			}
		}
		if len(near) > 6 {
			near = near[:6]
		}
		if len(near) > 0 {
			return fmt.Sprintf("unknown tool %q; close ones here: %s. tool_catalogue lists everything this task holds", tool, strings.Join(near, ", "))
		}
		return fmt.Sprintf("unknown tool %q; tool_catalogue lists everything this task holds", tool)
	}
	if IsInside(tool) {
		return insideProblem(t, tool)
	}
	if t.Spec.OwnCopy && x.Class == ClassWork && len(x.Command) > 0 {
		return tool + " changes the real files, and this task works on its own copy"
	}
	caps := t.Spec.Capabilities
	if _, _, ok := AccountOf(x.Command); ok && !in(CapAccounts, caps) && !in(tool, t.Joined) {
		return tool + " needs the accounts capability, which this task was not granted"
	} else if ok && x.Class == ClassExternalRead {
		return ""
	}
	if _, _, _, _, ok := PluginOf(x.Command); ok && in(tool, t.Joined) {
		return "" // installed in this task; its class still decides approvals
	}
	switch x.Class {
	case ClassRead, ClassWork, ClassExternalWrite:
		if in(x.Class, caps) {
			return ""
		}
	case ClassExternalRead:
		if in(ClassExternalRead, caps) || in("web-read", caps) {
			return ""
		}
	case ClassDestructive, ClassSpend:
		// No brief can grant these. They may be asked for, one call at a time,
		// by a model whose judgment is worth a person's attention.
		if !Small(t.Tier) {
			return ""
		}
		return fmt.Sprintf("%s is %s, which a %s worker may not ask for", tool, x.Class, t.Tier)
	}
	return fmt.Sprintf("%s needs the %s capability, which this task was not granted", tool, x.Class)
}

// inputProblem checks required fields, so nobody is asked to approve nonsense.
func inputProblem(x Tool, input json.RawMessage) string {
	var got map[string]json.RawMessage
	if json.Unmarshal(input, &got) != nil || got == nil {
		return x.Name + ": input is not a JSON object"
	}
	var schema struct {
		Required   []string
		Properties map[string]struct{ Type string }
	}
	json.Unmarshal(x.Input, &schema)
	for _, k := range schema.Required {
		var s string
		if v, ok := got[k]; !ok || (schema.Properties[k].Type == "string" && (json.Unmarshal(v, &s) != nil || strings.TrimSpace(s) == "")) {
			return fmt.Sprintf("%s: %s is missing", x.Name, k)
		}
	}
	if IsHostTool(x.Name) {
		var m map[string]any
		json.Unmarshal(input, &m)
		if msg := hostInputProblem(x.Name, m); msg != "" {
			return msg
		}
	}
	if x.Name == ConnectAccount {
		var m map[string]any
		json.Unmarshal(input, &m)
		if msg := connectInputProblem(m); msg != "" {
			return msg
		}
	}
	if x.Name == BrowseAct && IsBrowser(x.Command) {
		if _, err := ReadSteps(input); err != nil {
			return err.Error()
		}
	}
	return ""
}

// IsTrusted: this task runs on the host, not in the jail. See Spec.Trusted.
func (sp Spec) IsTrusted() bool { return sp.Trusted && !sp.Sandboxed }

// NeedsApproval fails closed: a class it does not know needs a person. It is
// the class alone; CallNeedsApproval knows the tool, and a trusted task's
// shell, web reading and own-machine upkeep do not ask although their classes
// can (network_shell and host_web are external-write, root is host).
func NeedsApproval(t Task, class string) bool {
	switch class {
	case ClassRead:
		return false
	case ClassWork, ClassExternalRead:
		if t.Spec.IsTrusted() {
			return false
		}
		return in(class, t.Ask)
	}
	return true
}

// CallNeedsApproval is NeedsApproval for one call. It also asks before web_get
// opens an address the model may have made up, which could carry data out in
// it, if the task was dispatched with AskMadeUp. Older tasks were not.
//
// Shell is risk-tiered, refined Dec 30, 2026 (docs/SHELL-CARDS.md) after the
// owner was prompted for ordinary rm commands and said not every rm is bad:
// rm in the workspace is fine, rm * is not. Ordinary shell and network_shell
// run card-free in a trusted task (an owner's, or an owner's full-access
// seat's, not sandboxed) — deleting specific files, rm -rf build/, rm *.log,
// a scoped git clean, a plain curl, a git push — and only a broad or
// destructive shape (ShellCardReason) gets a card, with the reason on it.
// The same card applies in the jail, where ordinary shell is also card-free
// and network_shell still asks for leaving the jail at all. Approve-all and
// YOLO waive the shell card (mode.go); an always-allow cannot cover it
// (grant.go), so a standing "always allow shell" never waves rm * through.
//
// What still asks, every time, unchanged: a dedicated spending, deleting or
// sending-out tool (an account's send tool, browse_act, any other
// external-write tool), and a root command. Signing in to Cloudflare still
// asks: that step is the person's own sign-in, on a card. YOLO waives even
// those; approve-all lifts the root and shell cards and what an
// always-allow could cover.
func CallNeedsApproval(t Task, c ToolRequested) bool {
	// Ordinary picture search never cards: the query goes only to
	// image_search's fixed public sources, and a card here is what sent
	// a helper inventing a Wikimedia API address instead (Jan 1).
	if c.Tool == "image_search" && c.Class == ClassExternalRead {
		return false
	}
	// The shell card is about the command's shape, so it is settled before
	// trust: trusted, jailed and non-owner tasks all ask for rm *, and
	// none of them asks for rm old.txt. Only the two shell tools, in
	// their own classes, are classified; a shell-shaped call claiming a
	// spend class still follows its class.
	if (c.Tool == "shell" && c.Class == ClassWork || c.Tool == "network_shell" && c.Class == ClassExternalWrite) &&
		CallCardReason(c.Tool, c.Input) != "" {
		return true
	}
	if t.Spec.IsTrusted() {
		// A helper, or a small tier doing its own work, opens only
		// addresses it was given (in the brief, passed on unchanged, or
		// on a page it fetched) without a card; an address it made up
		// could carry data out in it, and the small local model is the
		// one most easily talked into inventing one by a page it read.
		// The owner's own chat stays card-free, whatever tier serves it.
		// Not gated on AskMadeUp in t.Ask: a task that fell through to a
		// small tier after dispatch was never dispatched asking, and
		// replay never re-decides a call that already ran.
		if MadeUpCard(t) && MadeUp(t, c) {
			return true
		}
		switch c.Class {
		case ClassRead, ClassWork, ClassExternalRead:
			return false
		case ClassExternalWrite:
			if c.Tool == "network_shell" {
				return false // trusted shell already has the network
			}
			if c.Tool == HostWeb {
				var in struct{ Action string }
				json.Unmarshal(c.Input, &in)
				return in.Action == "cloudflare_sign_in"
			}
			return true
		case ClassHost:
			// Only Zmora's own upkeep is card-free. Root asks, and so
			// does any other host-class tool: an unknown one must not
			// inherit upkeep's exemption by class alone.
			return c.Tool != HostUpkeep
		}
		return true // spend, destructive, and anything unknown
	}
	// In the jail, ordinary shell needs no card: the sandbox is the
	// guardrail (workspace only, no network, writes only in scope), and
	// asking a person to approve each command inside it only blocks work
	// that cannot escape. Cards remain for the broad shell shapes above,
	// what leaves the jail, a made-up web address, spending and deleting.
	// Measured Dec 29: an ordinary shell command in a sandboxed task
	// card-blocked in ask mode, because shell is class work and work was
	// in the ask list — every command asked, rm or not.
	if c.Tool == "shell" && c.Class == ClassWork {
		return false
	}
	// The same for the dedicated file writes: the jail's scope, copy and
	// merge machinery bound them exactly as they bound shell, so a card
	// per edit would only push the model back to sed.
	if (c.Tool == "file_write" || c.Tool == "file_edit" || c.Tool == "document_make" || c.Tool == "image_edit" || c.Tool == "speak" || c.Tool == "transcribe") && c.Class == ClassWork {
		return false
	}
	return NeedsApproval(t, c.Class) || in(AskMadeUp, t.Ask) && MadeUp(t, c)
}

// MadeUpCard reports whether a trusted task still cards a made-up web
// address: every helper, and a small tier that is not the person's own
// chat. The daemon also records AskMadeUp for such a task at dispatch.
func MadeUpCard(t Task) bool {
	return t.Spec.ParentID != "" || Small(t.Tier) && !t.Spec.Chat
}

// MadeUp reports a web_get or browse of an address that is not word for word in the task's
// own brief, a page it fetched or an address a person said yes to. A brief handed
// out by another task gives only what that one was given, and a follow-up only what
// the person wrote: a model wrote the rest.
func MadeUp(t Task, c ToolRequested) bool {
	look := c.Tool == Browse && IsBrowser(c.Command)
	if c.Tool != "web_get" && !look {
		return false
	}
	var req struct{ URL string }
	if json.Unmarshal(c.Input, &req) != nil || req.URL == "" {
		return !look // which goes on from the page that is open
	}
	for _, g := range given(t, c.CallID) {
		if g == req.URL {
			return false
		}
	}
	return true
}

// given are the addresses a task did not make up. One call can be left out.
func given(t Task, but string) []string {
	given := append(Addresses(personal(t.Spec)+"\n"+t.Spec.ProjectSays), t.Spec.Given...)
	for _, s := range t.Steps {
		for _, x := range s.Calls() {
			if x != nil && (x.Tool == "web_get" || IsBrowser(x.Command)) && x.CallID != but {
				if x.Result != nil {
					given = append(given, Addresses(x.Result.Output)...)
				}
				var was struct{ URL string }
				if approved(*x) && json.Unmarshal(x.Input, &was) == nil && was.URL != "" {
					given = append(given, was.URL)
				}
			}
		}
	}
	return given
}

// PassedOn are the addresses in a brief that whoever hands it out was given and did
// not change, so whoever gets it was given them too.
func PassedOn(from Task, sp Spec) (out []string) {
	had := given(from, "")
	for _, a := range Addresses(sp.Goal + "\n" + sp.Brief) {
		if in(a, had) && !in(a, out) {
			out = append(out, a)
		}
	}
	return out
}

// followsMark starts what a follow-up's brief says of the task before, which a
// model wrote. If it is not found, none of the brief counts.
const followsMark = "\n\nThis follows an earlier task."

// personal is the text of a brief that a person or their program wrote.
func personal(sp Spec) string {
	if sp.ParentID != "" || sp.Job != nil {
		return ""
	}
	if sp.Follows != "" {
		own, _, found := strings.Cut(sp.Brief, followsMark)
		if !found {
			return ""
		}
		return own
	}
	return sp.Goal + "\n" + sp.Brief
}

// Said is what the person wrote themselves in their part of a conversation.
func Said(sp Spec) string {
	if sp.Follows == "" {
		return sp.Brief
	}
	own, _, _ := strings.Cut(sp.Brief, followsMark)
	return own
}

// SaidAddresses are the web addresses a person wrote up to and with this task of a
// conversation. The next one was given them too; what a model wrote does not count.
func SaidAddresses(sp Spec) []string {
	out := append([]string(nil), sp.Given...)
	for _, a := range Addresses(personal(sp)) {
		if !in(a, out) {
			out = append(out, a)
		}
	}
	return out
}

var addressRE = regexp.MustCompile(`(?i)\bhttps?://[^\s"'<>\[\]{}` + "`" + `]+`)

// Addresses are the web addresses in a text, as whole words. Punctuation at the
// end of a sentence, or a bracket that closes around one, is not part of it.
func Addresses(text string) []string {
	var out []string
	for _, a := range addressRE.FindAllString(text, -1) {
		for {
			if b := strings.TrimRight(a, ".,;:!?"); b != a {
				a = b
			} else if strings.HasSuffix(a, ")") && strings.Count(a, ")") > strings.Count(a, "(") {
				a = a[:len(a)-1]
			} else {
				break
			}
		}
		out = append(out, a)
	}
	return out
}

// ApprovalHash covers everything that decides what runs. Files are the ones the
// command names, by what is in them.
func ApprovalHash(tool, class string, command []string, input json.RawMessage, files ...File) string {
	all := []any{tool, class, command, input}
	if len(files) > 0 {
		var sums [][2]string
		for _, f := range files {
			sums = append(sums, [2]string{f.Path, f.Sum})
		}
		all = append(all, sums)
	}
	b, _ := json.Marshal(all)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func approved(c Call) bool {
	return c.Approval != nil && c.Approval.Decision == Approve &&
		c.Approval.Hash == ApprovalHash(c.Tool, c.Class, c.Command, c.Input, c.Approval.Files...)
}

// Writable is what a task may change, relative to the workspace.
func Writable(sp Spec) []string {
	if sp.Output == ReadOnly {
		return nil
	}
	return append(append([]string(nil), sp.Scope...), sp.Output)
}

// InlineOutput is how much of an output goes into the log and to the model.
const InlineOutput = 4096

// OutputPath is where a task's own later commands find the full output of a call.
func OutputPath(callID string) string { return "/tmp/outputs/" + callID + ".txt" }

// NoticeReminder is the kind of a notice the person asked for themselves.
const NoticeReminder = "reminder"

// NoticeFor says whether an event is something a person should hear about. t is
// the task after the event. Being pure, it lets the log itself be the outbox.
func NoticeFor(ev Event, t Task) (Notice, bool) {
	n := Notice{Profile: ev.Profile, Kind: ev.Type, TaskID: ev.TaskID}
	switch ev.Type {
	case EvApprovalRequested:
		p, _ := decode[Approval](ev)
		n.Text = fmt.Sprintf("Approval needed (%s, %s): %s", p.Class, p.Tool, t.Spec.Goal)
	case EvToolLost:
		if t.State != StateBlocked {
			return n, false
		}
		n.Text = "A command may or may not have run, please decide: " + t.Spec.Goal
	case EvTaskBlocked, EvBudgetExceeded:
		p, _ := decode[Blocked](ev)
		t.State, t.Reason = StateBlocked, p.Reason
		if escalateTo(t) != "" || p.Reason == ReasonParentEnded ||
			(t.Spec.ParentID != "" && t.Spec.Lifetime != Board && p.Reason != ReasonApproval && p.Reason != ReasonPerson) {
			return n, false // it continues by itself, or its parent deals with it
		}
		if p.Reason == ReasonPerson {
			// Only the person can answer, parent or no parent.
			who := "An agent"
			if t.Spec.Agent != nil && t.Spec.Agent.Name != "" {
				who = "@" + t.Spec.Agent.Name
			}
			n.Text = fmt.Sprintf("%s needs you: %s", who, clip(p.Detail, 300))
			break
		}
		n.Text = fmt.Sprintf("Stopped: %s. %s: %s", t.Spec.Goal, p.Reason, clip(p.Detail, 300))
	case EvWork:
		p, _ := decode[WorkChanged](ev)
		switch {
		case p.Agent != "" && p.Work.State == WorkAsks && p.What == "asks":
			n.Text = p.By + " needs you for: " + p.Work.Title
		case p.Agent != "" && p.Work.State == WorkLook && p.Work.Lands:
			return n, false // there is nothing to look at until it is live; zmora land says when
		case p.Agent != "" && p.Work.State == WorkLook:
			n.Text = p.By + " is done, please look: " + p.Work.Title
		case p.What == "landed":
			n.Text = "Live now: " + p.Work.Title + ". " + clip(p.Note, 300)
		case p.What == "stuck":
			n.Text = "Needs you, it did not go live: " + p.Work.Title + ". " + clip(p.Note, 300)
		default:
			return n, false
		}
	case EvCredit:
		p, _ := decode[Credit](ev)
		if p.Unused <= 0 {
			return n, false
		}
		n.Text = fmt.Sprintf("%s can still use $%.0f of its own credit today, and loses what is left. ", p.Name, p.Unused)
		if p.Free > 0 {
			n.Text += "There is work on the list: tell it to take some."
		} else {
			n.Text += "There is nothing on the list for it. Add something first."
		}
	case EvAuthFailed:
		p, _ := decode[struct{ Name, Detail string }](ev)
		n.Text = fmt.Sprintf("%s does not work: %s", p.Name, clip(p.Detail, 300))
	case EvAuthExpiring:
		p, _ := decode[AuthExpiring](ev)
		n.Text = fmt.Sprintf("The sign-in of %s expires on %s. %s", p.Name, p.Expires, p.Fix)
		if p.Stage == "shared" {
			n.Text = fmt.Sprintf("The sign-in of %s may be shared with another program. %s", p.Name, p.Fix)
			if p.Expires != "" {
				n.Text += " It expires on " + p.Expires + "."
			}
			return n, true
		}
		if p.Stage == "ended" {
			n.Text = fmt.Sprintf("The sign-in of %s has ended (it expired on %s). Work that used it moves to the next provider or waits. %s", p.Name, p.Expires, p.Fix)
		}
		if p.Unknown {
			n.Text = fmt.Sprintf("It is not known when the sign-in of %s ends, so no warning can come before it does. %s", p.Name, p.Fix)
		}
		if p.Shared {
			n.Text += " This sign-in folder is not one Zmora made for it alone, so another program may be using the same sign-in; when it is renewed, either copy can stop working. Signing in again in Zmora gives it a folder of its own and leaves the other program's copy as it is."
		}
	case EvAccount:
		p, _ := decode[AccountChanged](ev)
		if !p.Alert {
			return n, false
		}
		n.Text = strings.ToUpper(p.What[:min(1, len(p.What))]) + p.What[min(1, len(p.What)):] + ". If that was not you, open People and sign out everywhere, then tell whoever runs this."
	case EvSpendStopped:
		p, _ := decode[struct{ Why string }](ev)
		n.Text = "Nothing more is spent today. " + p.Why
	case EvSpendNear:
		p, _ := decode[struct{ Why string }](ev)
		n.Text = "Today's money is nearly used up. " + p.Why
	case EvLogTidied:
		p, _ := decode[Tidied](ev)
		if p.Error == "" {
			return n, false
		}
		n.Text = "Old records could not be archived. Nothing was lost. " + clip(p.Error, 300)
	case EvBackedUp:
		p, _ := decode[BackedUp](ev)
		if p.Error == "" {
			return n, false
		}
		n.Text = "No backup was made. " + clip(p.Error, 300)
	case EvScheduleRan:
		p, _ := decode[ScheduleRan](ev)
		if p.Reminds == "" {
			return n, false
		}
		n.Kind, n.Text = NoticeReminder, p.Reminds
	case EvHeartbeat:
		p, _ := decode[Heartbeat](ev)
		if p.Quiet() {
			return n, false
		}
		n.Text = p.Text()
	case EvFallback:
		p, _ := decode[Fallback](ev)
		if p.From == p.To {
			return n, false
		}
		paid := ""
		if p.Billing == "metered" {
			paid = fmt.Sprintf(", which COSTS MONEY: up to $%.3f for this call, and $%.2f of today's $%.2f are used", p.CallUSD, p.SpentUSD, p.CapUSD)
		}
		n.Text = fmt.Sprintf("Fallback: the %s now runs on %s (%s)%s. %s", WorkName(p.Tier), p.To, p.Model, paid, clip(p.Why, 300))
	default:
		return n, false
	}
	return n, true
}

func firstWord(s string) string {
	if i := strings.Index(s, "_"); i > 0 {
		return s[:i]
	}
	return s
}
