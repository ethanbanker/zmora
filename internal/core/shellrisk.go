package core

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"
)

// Risk-tiered shell approval, decided Dec 30, 2026 (docs/SHELL-CARDS.md).
// Ordinary shell is card-free for a trusted task, and in the jail: deleting
// specific files in the workspace, rm -rf build/, rm *.log, git clean scoped
// to a folder, a plain curl, a git push. A card is only for the broad or
// hard-to-undo shapes a person would want to see first: rm * (everything,
// not specific files), a recursive delete outside the workspace, wiping a
// device, chmod -R on system paths, killall/shutdown, destroying
// credentials or shell history, piping a download into a shell, sending a
// file's contents out, and a detectable spend-shaped API call.
//
// This is a classifier for cards, not a sandbox: it reads the command the
// way a person skimming it would, it does not try to prove what a program
// will do. Quoted text is not a command (echo "rm *" is ordinary), a
// command substitution is (echo $(rm *) is not), and a heredoc fed to cat
// is data while one fed to sh is a script.

// ShellCardReason says why a shell command needs a card, or "" when it is
// ordinary and runs card-free (subject to the jail rules for network_shell).
func ShellCardReason(command string) string {
	if forkBomb.MatchString(command) {
		return "this is a fork bomb: it copies itself until the machine stops"
	}
	st := &shellState{vars: map[string]string{}}
	for _, seg := range shellSegments(command) {
		if why := st.segment(seg); why != "" {
			return why
		}
	}
	return ""
}

var forkBomb = regexp.MustCompile(`:\s*\(\s*\)\s*\{\s*:\s*\|\s*:\s*&\s*\}`)

// CallCardReason is ShellCardReason for a tool call: only the two shell
// tools are classified. Dedicated tools and root_command keep their own
// cards whatever their input says.
func CallCardReason(tool string, input json.RawMessage) string {
	if tool != "shell" && tool != "network_shell" {
		return ""
	}
	var in struct{ Command string }
	if json.Unmarshal(input, &in) != nil {
		return ""
	}
	return ShellCardReason(in.Command)
}

// ApprovalCardReason is CallCardReason for an approval already asked.
func ApprovalCardReason(a Approval) string { return CallCardReason(a.Tool, a.Input) }

// --- reading the command -------------------------------------------------

type shellWord struct {
	text string // unquoted; expansions kept as $NAME, $(...) kept whole
	glob bool   // an unquoted *, ? or [ : the shell expands it
	subs []string
}

type shellRedirect struct {
	op     string // >, >>, <
	target shellWord
}

type shellSegment struct {
	op    string // separator before it: "", ";", "|", "&&", "||", "&"
	words []shellWord
	redir []shellRedirect
}

// shellSegments splits a command into simple commands. Quotes, escapes,
// $(...), backticks, process substitution and heredocs are honoured well
// enough that quoted or heredoc text is never read as a command.
func shellSegments(command string) []shellSegment {
	command = stripHeredocs(command)
	var segs []shellSegment
	cur := shellSegment{}
	var word *shellWord
	flushWord := func() {
		if word != nil {
			cur.words = append(cur.words, *word)
			word = nil
		}
	}
	flushSeg := func(op string) {
		flushWord()
		if len(cur.words) > 0 || len(cur.redir) > 0 {
			segs = append(segs, cur)
		}
		cur = shellSegment{op: op}
	}
	start := func() *shellWord {
		if word == nil {
			word = &shellWord{}
		}
		return word
	}
	i, n := 0, len(command)
	for i < n {
		c := command[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
			i++
		case c == '\n' || c == ';':
			flushSeg(";")
			i++
		case c == '#':
			if word == nil { // a comment runs to the end of the line
				for i < n && command[i] != '\n' {
					i++
				}
			} else {
				start().text += "#"
				i++
			}
		case c == '&' || c == '|':
			if i+1 < n && command[i+1] == c {
				flushSeg(string([]byte{c, c}))
				i += 2
			} else if c == '|' && i+1 < n && command[i+1] == '&' {
				flushSeg("|")
				i += 2
			} else if c == '&' && i+1 < n && command[i+1] == '>' {
				// &>file / &>>file: a redirect, handled below by falling
				// through with the & consumed.
				i++
				goto redirect
			} else {
				flushSeg(string(c))
				i++
			}
		case c == '(' || c == ')':
			flushSeg(";")
			i++
		case c == '>' || c == '<':
			goto redirect
		case c == '\'':
			w := start()
			i++
			for i < n && command[i] != '\'' {
				w.text += string(command[i])
				i++
			}
			i++ // closing quote, or past the end
		case c == '"':
			w := start()
			i++
			for i < n && command[i] != '"' {
				if command[i] == '\\' && i+1 < n && strings.ContainsRune(`"$`+"`"+`\`, rune(command[i+1])) {
					w.text += string(command[i+1])
					i += 2
					continue
				}
				if sub, used := substitution(command[i:]); used > 0 {
					w.text += sub
					w.subs = append(w.subs, sub)
					i += used
					continue
				}
				w.text += string(command[i])
				i++
			}
			i++
		case c == '\\':
			w := start()
			if i+1 < n {
				if command[i+1] != '\n' {
					w.text += string(command[i+1])
				}
				i += 2
			} else {
				i++
			}
		case c == '$' || c == '`':
			if sub, used := substitution(command[i:]); used > 0 {
				w := start()
				w.text += sub
				w.subs = append(w.subs, sub)
				i += used
			} else {
				start().text += string(c)
				i++
			}
		default:
			// A digit straight before > or < is a file descriptor: 2>file.
			if c >= '0' && c <= '9' && word == nil && i+1 < n && (command[i+1] == '>' || command[i+1] == '<') {
				i++
				goto redirect
			}
			w := start()
			if c == '*' || c == '?' || c == '[' {
				w.glob = true
			}
			w.text += string(c)
			i++
		}
		continue
	redirect:
		flushWord()
		op := string(command[i])
		i++
		if i < n && command[i] == command[i-1] && (op == ">" || op == "<") {
			op += op
			i++
		}
		if op == "<<" && i < n && command[i] == '<' {
			op, i = "<<<", i+1
		}
		if i < n && command[i] == '&' { // >&1, 2>&1: not a file
			for i < n && !strings.ContainsRune(" \t\n;|&", rune(command[i])) {
				i++
			}
			continue
		}
		if i < n && command[i] == '(' { // process substitution <(...) >(...)
			if sub, used := substitution(command[i-1:]); used > 0 {
				w := shellWord{text: sub, subs: []string{sub}}
				cur.redir = append(cur.redir, shellRedirect{op, w})
				i += used - 1
				continue
			}
		}
		for i < n && (command[i] == ' ' || command[i] == '\t') {
			i++
		}
		// The target is the next word; read it with the main loop by
		// parking it as a one-word segment marker is overkill — read a
		// plain word here (quotes and expansions included).
		var w shellWord
		for i < n && !strings.ContainsRune(" \t\n;|&()<>", rune(command[i])) {
			if command[i] == '\'' || command[i] == '"' {
				q := command[i]
				i++
				for i < n && command[i] != q {
					w.text += string(command[i])
					i++
				}
				i++
				continue
			}
			if sub, used := substitution(command[i:]); used > 0 {
				w.text += sub
				w.subs = append(w.subs, sub)
				i += used
				continue
			}
			if command[i] == '*' || command[i] == '?' {
				w.glob = true
			}
			w.text += string(command[i])
			i++
		}
		cur.redir = append(cur.redir, shellRedirect{op, w})
	}
	flushSeg("")
	return segs
}

// substitution reads $(...), `...`, <(...) or ${...} at the start of s and
// returns its whole text and length, or ("", 0). ${NAME} is a plain
// expansion, returned as $NAME so path rules see one shape.
func substitution(s string) (string, int) {
	if strings.HasPrefix(s, "`") {
		if j := strings.IndexByte(s[1:], '`'); j >= 0 {
			return s[:j+2], j + 2
		}
		return s, len(s)
	}
	if strings.HasPrefix(s, "${") {
		if j := strings.IndexByte(s, '}'); j > 2 {
			name := s[2:j]
			if i := strings.IndexAny(name, ":-=+?/#%"); i >= 0 {
				name = name[:i]
			}
			return "$" + name, j + 1
		}
		return "", 0
	}
	if strings.HasPrefix(s, "$(") || strings.HasPrefix(s, "<(") || strings.HasPrefix(s, ">(") {
		depth := 0
		for i := 1; i < len(s); i++ {
			switch s[i] {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 {
					return s[:i+1], i + 1
				}
			case '\'':
				for i++; i < len(s) && s[i] != '\''; i++ {
				}
			case '"':
				for i++; i < len(s) && s[i] != '"'; i++ {
					if s[i] == '\\' {
						i++
					}
				}
			}
		}
		return s, len(s)
	}
	return "", 0
}

var heredocStart = regexp.MustCompile(`<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)

// stripHeredocs removes heredoc bodies, which are data — unless the command
// feeding on one is an interpreter, in which case the body is a script and
// stays (as its own lines, to be read as commands).
func stripHeredocs(command string) string {
	lines := strings.Split(command, "\n")
	var out []string
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		out = append(out, line)
		m := heredocStart.FindStringSubmatch(line)
		if m == nil || strings.Contains(line, "<<<") {
			continue
		}
		interp := false
		for _, w := range strings.Fields(line[:strings.Index(line, "<<")]) {
			if isInterpreter(path.Base(strings.Trim(w, `"'`))) {
				interp = true
			}
		}
		for i++; i < len(lines); i++ {
			if strings.TrimSpace(lines[i]) == m[1] {
				break
			}
			if interp {
				out = append(out, lines[i])
			}
		}
	}
	return strings.Join(out, "\n")
}

func isInterpreter(name string) bool {
	switch name {
	case "sh", "bash", "zsh", "dash", "ash", "fish", "ksh", "perl", "ruby", "node", "php":
		return true
	}
	return strings.HasPrefix(name, "python")
}

// --- classifying one simple command -------------------------------------

type shellState struct {
	vars  map[string]string // variable -> value it was plainly given
	depth int               // folders below the workspace root, when inside
	out   bool              // cd has taken the command outside the workspace
	tmp   bool              // cd has taken it into a scratch folder under /tmp
	prev  *shellSegment     // previous pipeline segment, for xargs/curl -d @-
	pipe  []string          // argv0s earlier in this pipeline
}

func (st *shellState) segment(seg shellSegment) string {
	if seg.op != "|" {
		st.pipe = nil
		st.prev = nil
	}
	// A substitution runs whatever the outer command is.
	for _, w := range append(append([]shellWord{}, seg.words...), redirWords(seg)...) {
		for _, sub := range w.subs {
			if inner := subInner(sub); inner != "" {
				if why := ShellCardReason(inner); why != "" {
					return why
				}
			}
		}
	}
	for _, r := range seg.redir {
		if r.op == ">" || r.op == ">>" {
			if why := st.writeTarget(r.target); why != "" {
				return why
			}
		}
	}
	words := seg.words
	// Assignments and prefixes, remembering plain values so a later
	// rm -rf "$d" can be judged by what $d was given (mktemp, a folder
	// in the workspace, or nothing known).
	sudo := false
	for len(words) > 0 {
		w := words[0].text
		if name, val, ok := assignment(w); ok {
			st.vars[name] = val
			words = words[1:]
			continue
		}
		switch path.Base(w) {
		case "export", "local", "declare", "readonly", "typeset":
			words = words[1:]
			continue
		case "sudo", "doas":
			sudo = true
			words = words[1:]
			for len(words) > 0 && strings.HasPrefix(words[0].text, "-") {
				words = words[1:]
			}
			continue
		case "command", "builtin", "exec", "nohup", "nice", "time", "stdbuf", "busybox":
			words = words[1:]
			continue
		case "env":
			words = words[1:]
			for len(words) > 0 && (strings.HasPrefix(words[0].text, "-") || isAssignment(words[0].text)) {
				if name, val, ok := assignment(words[0].text); ok {
					st.vars[name] = val
				}
				words = words[1:]
			}
			continue
		}
		break
	}
	if len(words) == 0 {
		st.prev = &seg
		return ""
	}
	argv0 := path.Base(words[0].text)
	args := words[1:]
	why := st.command(argv0, args, seg, sudo)
	st.pipe = append(st.pipe, argv0)
	prev := seg
	st.prev = &prev
	return why
}

func redirWords(seg shellSegment) []shellWord {
	var out []shellWord
	for _, r := range seg.redir {
		out = append(out, r.target)
	}
	return out
}

func subInner(sub string) string {
	if strings.HasPrefix(sub, "$(") || strings.HasPrefix(sub, "<(") || strings.HasPrefix(sub, ">(") {
		return strings.TrimSuffix(sub[2:], ")")
	}
	if strings.HasPrefix(sub, "`") {
		return strings.Trim(sub, "`")
	}
	return ""
}

func assignment(w string) (string, string, bool) {
	name, val, ok := strings.Cut(w, "=")
	if !ok || name == "" {
		return "", "", false
	}
	for _, r := range name {
		if r != '_' && (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return "", "", false
		}
	}
	return name, val, true
}

func isAssignment(w string) bool { _, _, ok := assignment(w); return ok }

// writeTarget: a redirect that truncates or appends to a system file, a
// credential, shell history or a device.
func (st *shellState) writeTarget(w shellWord) string {
	t := st.resolve(w.text)
	switch {
	case isDevice(t):
		return "this writes straight to the device " + t
	case isCredential(t):
		return "this overwrites " + t + ", which holds credentials or shell history"
	case isSystemPath(t):
		return "this writes to the system file " + t
	}
	return ""
}

func (st *shellState) command(argv0 string, args []shellWord, seg shellSegment, sudo bool) string {
	// Scraping a page for links or images with shell is what web_get and
	// image_search exist for (Dec 30: a local model ran a command to scrape
	// an image instead of showing one). A plain curl of an API is ordinary;
	// curl piped into extraction of href/src/img shapes is a card.
	if seg.op == "|" {
		switch argv0 {
		case "grep", "egrep", "fgrep", "sed", "awk", "perl":
			for _, p := range st.pipe {
				if p != "curl" && p != "wget" && p != "fetch" {
					continue
				}
				for _, a := range args {
					low := strings.ToLower(a.text)
					if strings.Contains(low, "href") || strings.Contains(low, "src") ||
						strings.Contains(low, "<img") || strings.Contains(low, "image") {
						return "this scrapes a web page for links or images with shell; use web_get to read a page and image_search to show pictures"
					}
				}
			}
		}
	}
	// Piping a download into an interpreter runs whatever the site sends.
	if seg.op == "|" && isInterpreter(argv0) {
		for _, p := range st.pipe {
			if p == "curl" || p == "wget" || p == "fetch" {
				return "this pipes a download straight into " + argv0 + ": whatever the site sends would run"
			}
		}
	}
	if sudo {
		switch argv0 {
		case "rm", "rmdir", "unlink", "shred", "chmod", "chown", "chgrp", "dd", "killall", "shutdown", "reboot", "poweroff", "halt":
			return "this runs " + argv0 + " as root through sudo; root_command is the carded way to do that"
		}
		if strings.HasPrefix(argv0, "mkfs") {
			return "this runs " + argv0 + " as root through sudo; root_command is the carded way to do that"
		}
	}
	switch {
	case argv0 == "rm" || argv0 == "rmdir" || argv0 == "unlink" || argv0 == "shred":
		return st.delete(argv0, args)
	case argv0 == "truncate":
		for _, a := range operands(args) {
			if why := st.destroyTarget(a, false); why != "" {
				return why
			}
		}
	case argv0 == "find":
		return st.find(args)
	case argv0 == "xargs":
		return st.xargs(args)
	case argv0 == "git":
		return st.git(args)
	case strings.HasPrefix(argv0, "mkfs") || argv0 == "wipefs" || argv0 == "blkdiscard":
		return argv0 + " wipes a filesystem or device"
	case argv0 == "dd":
		for _, a := range args {
			if v, ok := strings.CutPrefix(a.text, "of="); ok {
				if isDevice(v) {
					return "dd writes straight to the device " + v
				}
				if why := st.writeTarget(shellWord{text: v}); why != "" {
					return why
				}
			}
		}
	case argv0 == "chmod" || argv0 == "chown" || argv0 == "chgrp":
		return st.chmod(argv0, args)
	case argv0 == "killall":
		return "killall stops every process with that name, not one process"
	case argv0 == "shutdown" || argv0 == "reboot" || argv0 == "poweroff" || argv0 == "halt" || argv0 == "telinit":
		return argv0 + " stops or restarts the whole machine"
	case argv0 == "init" && len(args) > 0 && (args[0].text == "0" || args[0].text == "6"):
		return "init " + args[0].text + " stops or restarts the whole machine"
	case argv0 == "systemctl" && len(args) > 0:
		switch args[0].text {
		case "reboot", "poweroff", "halt", "kexec", "suspend", "hibernate":
			return "systemctl " + args[0].text + " stops or restarts the whole machine"
		}
	case argv0 == "history":
		for _, a := range args {
			if a.text == "-c" || a.text == "-w" {
				return "this clears or overwrites the shell history"
			}
		}
	case argv0 == "cd":
		st.cd(args)
	case argv0 == "curl" || argv0 == "wget" || argv0 == "fetch":
		return st.fetch(argv0, args, seg)
	case argv0 == "dig" || argv0 == "nslookup" || argv0 == "host":
		return dnsLookup(argv0, args)
	case argv0 == "scp" || argv0 == "rsync" || argv0 == "sftp":
		return st.copyOut(argv0, args)
	case argv0 == "nc" || argv0 == "ncat" || argv0 == "netcat" || argv0 == "socat":
		for _, r := range seg.redir {
			if r.op == "<" {
				return "this sends the file " + r.target.text + " out over the network with " + argv0
			}
		}
		if seg.op == "|" && st.prevReadsFile() {
			return "this sends a file's contents out over the network with " + argv0
		}
	case argv0 == "eval" || argv0 == "source" || argv0 == ".":
		for _, a := range args {
			for _, sub := range a.subs {
				if inner := strings.TrimSpace(subInner(sub)); strings.HasPrefix(inner, "curl") || strings.HasPrefix(inner, "wget") {
					return "this runs whatever a download sends, through " + argv0
				}
			}
		}
	case isInterpreter(argv0):
		for _, a := range args {
			for _, sub := range a.subs {
				if inner := strings.TrimSpace(subInner(sub)); strings.HasPrefix(inner, "curl") || strings.HasPrefix(inner, "wget") {
					return "this runs whatever a download sends, through " + argv0
				}
			}
		}
		if why := inlineCode(argv0, args); why != "" {
			return why
		}
	case argv0 == "stripe":
		for _, a := range args {
			if a.text == "create" || a.text == "confirm" || a.text == "capture" {
				return "this is a Stripe call that can move money"
			}
		}
	}
	return ""
}

func (st *shellState) cd(args []shellWord) {
	target := "~"
	if len(args) > 0 {
		target = st.resolve(args[0].text)
	}
	switch {
	case target == "-" || target == "~" || strings.HasPrefix(target, "~/") || target == "$HOME" || strings.HasPrefix(target, "$HOME/"):
		st.out, st.tmp, st.depth = true, false, 0
	case strings.HasPrefix(target, "/tmp/") || strings.HasPrefix(target, "/var/tmp/"):
		st.out, st.tmp, st.depth = false, true, 1
	case strings.HasPrefix(target, "/"):
		st.out, st.tmp, st.depth = true, false, 0
	default:
		clean := path.Clean(target)
		ups := 0
		for clean == ".." || strings.HasPrefix(clean, "../") {
			ups++
			clean = strings.TrimPrefix(strings.TrimPrefix(clean, ".."), "/")
		}
		if st.out {
			return
		}
		if st.tmp {
			if ups > st.depth {
				st.out, st.tmp = true, false
			} else {
				st.depth -= ups
			}
			return
		}
		if ups > st.depth {
			st.out, st.depth = true, 0
			return
		}
		st.depth = st.depth - ups
		if clean != "." && clean != "" {
			st.depth += len(strings.Split(clean, "/"))
		}
	}
}

// delete is rm and its kin. Specific files and scoped folders in the
// workspace are ordinary; everything-at-once, the workspace or home
// itself, and a recursive delete outside the workspace get a card.
func (st *shellState) delete(argv0 string, args []shellWord) string {
	recursive := argv0 == "rmdir"
	for _, a := range args {
		if a.text == "--no-preserve-root" {
			return "rm --no-preserve-root removes the guard that stops deleting the whole filesystem"
		}
		if a.text == "--recursive" || (strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.ContainsAny(a.text, "rR")) {
			recursive = true
		}
	}
	for _, a := range operands(args) {
		if why := st.destroyTarget(a, recursive); why != "" {
			return why
		}
	}
	return ""
}

// destroyTarget judges one thing being deleted or truncated.
func (st *shellState) destroyTarget(w shellWord, recursive bool) string {
	t := st.resolve(w.text)
	if w.glob && bareGlob(t) {
		return "deleting " + w.text + " takes everything in the folder, not specific files (a scoped pattern like *.log is fine)"
	}
	if isCredential(t) {
		return "this destroys " + t + ", which holds credentials or shell history"
	}
	if isDevice(t) {
		return "this destroys the device " + t
	}
	if broadRoot(t) {
		return "deleting " + w.text + " takes a whole folder tree from its root, not a scoped part of the workspace"
	}
	if recursive {
		switch {
		case unknownVar(t):
			return "a recursive delete of " + w.text + ", whose value is not known here, could take anything"
		case st.outside(t):
			if isTmpSpecific(t) {
				return ""
			}
			return "a recursive delete outside the workspace: " + w.text
		case st.out:
			return "a recursive delete outside the workspace: " + w.text + " (after cd out of it)"
		case escapes(t, st.depth):
			return "a recursive delete outside the workspace: " + w.text
		}
		return ""
	}
	if isSystemPath(t) {
		return "this deletes the system file " + t
	}
	return ""
}

func (st *shellState) find(args []shellWord) string {
	var roots []shellWord
	scoped, deletes := false, false
	for i, a := range args {
		switch a.text {
		case "-name", "-iname", "-path", "-ipath", "-regex":
			scoped = true
		case "-delete":
			deletes = true
		case "-exec", "-execdir":
			for _, b := range args[i+1:] {
				if path.Base(b.text) == "rm" || path.Base(b.text) == "shred" || path.Base(b.text) == "unlink" {
					deletes = true
				}
				if b.text == ";" || b.text == "+" {
					break
				}
			}
		default:
			if !strings.HasPrefix(a.text, "-") && len(roots) == 0 {
				roots = append(roots, a)
			}
		}
	}
	if !deletes {
		return ""
	}
	if len(roots) == 0 {
		roots = []shellWord{{text: "."}}
	}
	for _, r := range roots {
		t := st.resolve(r.text)
		if isCredential(t) || isDevice(t) || broadRoot(t) && t != "." && t != "./" {
			return "find deletes under " + r.text + ", outside a scoped part of the workspace"
		}
		if st.outside(t) && !isTmpSpecific(t) {
			return "find deletes outside the workspace, under " + r.text
		}
		if (t == "." || t == "./") && !scoped {
			return "find . with a delete and no name pattern takes everything in the workspace"
		}
		if st.out && !scoped {
			return "find deletes outside the workspace (after cd out of it)"
		}
	}
	return ""
}

func (st *shellState) xargs(args []shellWord) string {
	for i, a := range args {
		if path.Base(a.text) != "rm" && path.Base(a.text) != "shred" && path.Base(a.text) != "unlink" {
			continue
		}
		// find build -name '*.o' | xargs rm is scoped by the find;
		// ls | xargs rm deletes whatever happens to be listed.
		if st.prev != nil {
			for _, w := range st.prev.words {
				if w.text == "-name" || w.text == "-iname" || (w.glob && !bareGlob(w.text)) {
					return ""
				}
				if w.text == "ls-files" {
					return ""
				}
			}
		}
		_ = i
		return "xargs " + path.Base(a.text) + " deletes whatever the pipeline lists, which is not named here"
	}
	return ""
}

func (st *shellState) git(args []shellWord) string {
	// Skip git's own options (-C dir, -c k=v) to find the subcommand.
	i := 0
	for i < len(args) && strings.HasPrefix(args[i].text, "-") {
		if args[i].text == "-C" || args[i].text == "-c" {
			i++
		}
		i++
	}
	if i >= len(args) {
		return ""
	}
	switch args[i].text {
	case "remote":
		// Adding a remote is standing state a later push can send the
		// repository to; listing/showing remotes is ordinary.
		ops := operands(args[i+1:])
		if len(ops) > 0 && ops[0].text == "add" {
			return "git remote add points this repository at another place it can be pushed to"
		}
		return ""
	case "push":
		// A plain push, and pushing to origin, are ordinary. Pushing
		// anywhere else sends the repository out to a place a person
		// has not already chosen.
		rest := args[i+1:]
		for j, a := range rest {
			if v, ok := strings.CutPrefix(a.text, "--repo="); ok && v != "origin" {
				return "git push to " + v + ", not origin, sends this repository somewhere else"
			}
			if a.text == "--repo" && j+1 < len(rest) && rest[j+1].text != "origin" {
				return "git push to " + rest[j+1].text + ", not origin, sends this repository somewhere else"
			}
		}
		// A lone refspec (HEAD, HEAD:main) pushes to the default
		// remote and is ordinary; a URL or another remote's name is not.
		if ops := pushOperands(rest); len(ops) > 0 && ops[0] != "origin" &&
			ops[0] != "HEAD" && !(strings.Contains(ops[0], ":") && !strings.Contains(ops[0], "@") && !strings.Contains(ops[0], "://")) {
			return "git push to " + ops[0] + ", not origin, sends this repository somewhere else"
		}
		return ""
	case "clean":
	default:
		return ""
	}
	force, dry, scoped := false, false, false
	for _, a := range args[i+1:] {
		switch {
		case a.text == "--":
		case strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--"):
			force = force || strings.Contains(a.text, "f")
			dry = dry || strings.Contains(a.text, "n")
		case strings.HasPrefix(a.text, "--"):
			force = force || a.text == "--force"
			dry = dry || a.text == "--dry-run"
		default:
			if broadRoot(st.resolve(a.text)) || (a.glob && bareGlob(a.text)) {
				return "git clean of " + a.text + " takes every untracked file there, not a scoped folder"
			}
			scoped = true
		}
	}
	if force && !dry && !scoped {
		return "git clean with no folder named takes every untracked file in the repository (name a folder, like git clean -fd build/)"
	}
	return ""
}

func (st *shellState) chmod(argv0 string, args []shellWord) string {
	recursive := false
	for _, a := range args {
		if a.text == "--recursive" || (strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && strings.Contains(a.text, "R")) {
			recursive = true
		}
	}
	ops := operands(args)
	if len(ops) > 0 {
		ops = ops[1:] // the mode or owner
	}
	for _, a := range ops {
		t := st.resolve(a.text)
		if isCredential(t) {
			return argv0 + " on " + t + ", which holds credentials or shell history"
		}
		if recursive && (broadRoot(t) || isSystemPath(t) || st.outside(t) && !isTmpSpecific(t) || st.out) {
			return argv0 + " -R on " + a.text + " changes a whole tree outside a scoped part of the workspace"
		}
		if !recursive && isSystemPath(t) {
			return argv0 + " on the system path " + t
		}
	}
	return ""
}

// fetch is curl/wget: sending a file's contents out, or a spend-shaped
// call, gets a card. Reading a page and posting plain data do not.
func (st *shellState) fetch(argv0 string, args []shellWord, seg shellSegment) string {
	// A substitution in a URL's query sends whatever it expands to to
	// that site, on an otherwise ordinary-looking read.
	for _, a := range args {
		if _, query, ok := strings.Cut(a.text, "?"); ok && strings.Contains(a.text, "://") && hasSubstitution(query) {
			return "this " + argv0 + " address carries a substitution in its query, so whatever it expands to goes to that site"
		}
	}
	method, mutating := "", false
	var urls []string
	for i, a := range args {
		next := ""
		if i+1 < len(args) {
			next = args[i+1].text
		}
		switch {
		case a.text == "-X" || a.text == "--request":
			method = strings.ToUpper(next)
		case strings.HasPrefix(a.text, "-X") && len(a.text) > 2:
			method = strings.ToUpper(a.text[2:])
		case isDataFlag(a.text):
			mutating = true
			if v := flagValue(a.text, next); strings.HasPrefix(v, "@") && v != "@-" || strings.Contains(v, "=@") {
				return "this sends the contents of " + v[strings.Index(v, "@")+1:] + " out with " + argv0
			} else if v == "@-" && seg.op == "|" && st.prevReadsFile() {
				return "this sends a file's contents out with " + argv0
			}
		case a.text == "-T" || a.text == "--upload-file" || strings.HasPrefix(a.text, "--upload-file="):
			mutating = true
			if v := flagValue(a.text, next); v == "-" && seg.op == "|" && st.prevReadsFile() {
				return "this sends a file's contents out with " + argv0
			} else if v != "" && v != "-" {
				return "this uploads the file " + v + " with " + argv0
			}
		case a.text == "--post-file" || strings.HasPrefix(a.text, "--post-file="):
			return "this sends the contents of " + flagValue(a.text, next) + " out with " + argv0
		case strings.HasPrefix(a.text, "http://") || strings.HasPrefix(a.text, "https://"):
			urls = append(urls, a.text)
		}
		// Combined short flags carrying data: -d@file, -Ffile=@x, -Tfile.
		if strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") {
			if j := strings.Index(a.text, "@"); j > 1 && strings.ContainsAny(a.text[:j], "dFT") {
				if a.text[j:] != "@-" {
					return "this sends a file's contents out with " + argv0
				}
			}
		}
	}
	if method != "" && method != "GET" && method != "HEAD" {
		mutating = true
	}
	if !mutating {
		// Downloading pictures or an image-search page with shell, or
		// mirroring a site, is scraping: image_search shows pictures in
		// chat and web_get reads pages. Approving the card is still the
		// way to really download a file the person asked to keep.
		for _, a := range args {
			if a.text == "-r" || a.text == "-m" || a.text == "--recursive" || a.text == "--mirror" ||
				(strings.HasPrefix(a.text, "-") && !strings.HasPrefix(a.text, "--") && argv0 == "wget" && strings.ContainsAny(a.text, "rm")) {
				return "this mirrors or recursively downloads a site with " + argv0 + "; use web_get to read a page and image_search to show pictures"
			}
		}
		for _, u := range urls {
			low := strings.ToLower(u)
			pathPart := low
			if i := strings.IndexAny(pathPart, "?#"); i >= 0 {
				pathPart = pathPart[:i]
			}
			for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".bmp"} {
				if strings.HasSuffix(pathPart, ext) {
					return "this downloads a picture with " + argv0 + "; image_search shows pictures in chat (approve only to keep the file itself)"
				}
			}
			if strings.Contains(low, "duckduckgo.com/i.js") || strings.Contains(low, "bing.com/images") ||
				strings.Contains(low, "google.") && strings.Contains(low, "/search") && strings.Contains(low, "tbm=isch") ||
				strings.Contains(low, "ia=images") || strings.Contains(low, "iax=images") {
				return "this scrapes an image search with " + argv0 + "; image_search is the way to show pictures"
			}
		}
		return ""
	}
	for _, u := range urls {
		if spendShaped(u) {
			return "this looks like a call that spends money: " + methodOr(method, "POST") + " " + u
		}
	}
	return ""
}

func methodOr(m, d string) string {
	if m == "" {
		return d
	}
	return m
}

func isDataFlag(s string) bool {
	switch s {
	case "-d", "--data", "--data-binary", "--data-raw", "--data-urlencode", "--data-ascii", "-F", "--form", "--form-string":
		return true
	}
	return strings.HasPrefix(s, "--data=") || strings.HasPrefix(s, "--data-binary=") ||
		strings.HasPrefix(s, "--data-raw=") || strings.HasPrefix(s, "--form=")
}

func flagValue(flag, next string) string {
	if _, v, ok := strings.Cut(flag, "="); ok {
		return v
	}
	return next
}

var paymentHosts = []string{"stripe.com", "paypal.com", "squareup.com", "checkout.com", "adyen.com", "braintreegateway.com", "paddle.com", "lemonsqueezy.com"}

func spendShaped(url string) bool {
	rest := strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(url), "https://"), "http://")
	host, pathPart, _ := strings.Cut(rest, "/")
	host = strings.TrimPrefix(host, "api.")
	for _, h := range paymentHosts {
		if host == h || strings.HasSuffix(host, "."+h) {
			return true
		}
	}
	for _, seg := range strings.Split("/"+pathPart, "/") {
		switch seg {
		case "charge", "charges", "payment", "payments", "checkout", "payout", "payouts", "refund", "refunds":
			return true
		}
	}
	return false
}

// copyOut: scp/rsync sending local files to another machine. Downloading,
// and a local rsync, are ordinary.
func (st *shellState) copyOut(argv0 string, args []shellWord) string {
	ops := operands(args)
	if len(ops) < 2 {
		return ""
	}
	dest := ops[len(ops)-1].text
	if remotePath(dest) {
		return "this copies files out to " + dest + " with " + argv0
	}
	return ""
}

func remotePath(s string) bool {
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "~/") {
		return false
	}
	host, rest, ok := strings.Cut(s, ":")
	if !ok || rest == "" || strings.Contains(host, "/") {
		return false
	}
	return strings.Contains(host, "@") || strings.Contains(host, ".")
}

// prevReadsFile: the previous pipeline segment reads a named file, so what
// flows on is its contents (cat x | curl -d @-), not a literal (echo hi |).
func (st *shellState) prevReadsFile() bool {
	if st.prev == nil || len(st.prev.words) == 0 {
		return false
	}
	switch path.Base(st.prev.words[0].text) {
	case "cat", "head", "tail", "base64", "tar", "gzip", "zip", "xxd", "od", "dd":
		return len(operands(st.prev.words[1:])) > 0 || path.Base(st.prev.words[0].text) == "tar"
	}
	return false
}

var inlineDestructive = regexp.MustCompile(`(shutil\.rmtree|os\.removedirs|FileUtils\.rm_rf|fs\.rmSync|fs\.rmdirSync)\s*\(\s*['"]([^'"]*)['"]`)

// inlineNetwork are the network modules an inline interpreter snippet
// must not quietly use: the connection it opens is invisible to the
// curl/wget rules above.
var inlineNetwork = regexp.MustCompile(`(^|[^A-Za-z0-9_.])(urllib|requests|socket|http\.client)([^A-Za-z0-9_]|$)`)

func inlineCode(argv0 string, args []shellWord) string {
	for i, a := range args {
		if a.text != "-c" && a.text != "-e" {
			continue
		}
		if i+1 >= len(args) {
			return ""
		}
		code := args[i+1].text
		if m := inlineNetwork.FindStringSubmatch(code); m != nil {
			return argv0 + " inline code using " + m[2] + " opens its own network connection, out of sight of the fetch rules"
		}
		if m := inlineDestructive.FindStringSubmatch(code); m != nil {
			t := m[2]
			if broadRoot(t) || strings.HasPrefix(t, "/") && !isTmpSpecific(t) || strings.HasPrefix(t, "~") || strings.HasPrefix(t, "../") {
				return argv0 + " code recursively deletes " + t + ", outside a scoped part of the workspace"
			}
		}
		if strings.Contains(code, "os.system") || strings.Contains(code, "subprocess") {
			if why := ShellCardReason(code); why != "" {
				return why
			}
		}
	}
	return ""
}

// --- paths ---------------------------------------------------------------

// resolve substitutes a variable the command itself plainly set, so
// d=$(mktemp -d); rm -rf "$d" is judged as the scratch folder it is, and
// an unset or inherited variable stays unknown.
func (st *shellState) resolve(t string) string {
	for i := 0; i < 4; i++ {
		if !strings.HasPrefix(t, "$") {
			return t
		}
		name, rest := t[1:], ""
		if j := strings.IndexByte(name, '/'); j >= 0 {
			name, rest = name[:j], name[j:]
		}
		if name == "HOME" || name == "PWD" || name == "TMPDIR" {
			return t
		}
		v, ok := st.vars[name]
		if !ok {
			return t
		}
		if strings.Contains(v, "mktemp") {
			return "/tmp/scratch" + rest
		}
		if v == "" {
			return t
		}
		t = v + rest
	}
	return t
}

func unknownVar(t string) bool {
	return strings.HasPrefix(t, "$") && !strings.HasPrefix(t, "$HOME") && !strings.HasPrefix(t, "$PWD") && !strings.HasPrefix(t, "$TMPDIR")
}

// outside: an absolute or home path, or one escaping with ../ past the
// workspace root from where the command now stands.
func (st *shellState) outside(t string) bool {
	if strings.HasPrefix(t, "/") || t == "~" || strings.HasPrefix(t, "~/") || strings.HasPrefix(t, "$HOME") {
		return true
	}
	return escapes(t, st.depth)
}

func escapes(t string, depth int) bool {
	clean := path.Clean(t)
	ups := 0
	for clean == ".." || strings.HasPrefix(clean, "../") {
		ups++
		clean = strings.TrimPrefix(strings.TrimPrefix(clean, ".."), "/")
	}
	return ups > depth
}

// broadRoot: the thing itself is a root — workspace, parent, home,
// filesystem — rather than a scoped part of one.
func broadRoot(t string) bool {
	switch strings.TrimSuffix(path.Clean(t), "/") {
	case ".", "..", "~", "/", "$HOME", "$PWD", "*", "./*":
		return true
	}
	return t == "~/" || t == "$HOME/" || t == "/*" || t == "~/*" || t == "$HOME/*" || t == "../*"
}

// bareGlob: a wildcard with nothing specific in it — *, ./*, **, .*,
// */ — as against a scoped pattern like *.log, foo* or build/*.
func bareGlob(t string) bool {
	clean := strings.TrimSuffix(t, "/")
	if i := strings.LastIndexByte(clean, '/'); i >= 0 {
		dir, base := clean[:i], clean[i+1:]
		if dir != "." && dir != "" && dir != "~" && dir != "$HOME" && dir != ".." {
			return false // build/* is scoped to build
		}
		clean = base
	}
	rest := strings.NewReplacer("*", "", "?", "", "[", "", "]", "", "!", "", "^", "").Replace(clean)
	return strings.Trim(rest, ".") == ""
}

func isTmpSpecific(t string) bool {
	for _, p := range []string{"/tmp/", "/var/tmp/"} {
		if strings.HasPrefix(t, p) {
			rest := strings.TrimPrefix(t, p)
			return rest != "" && rest != "*" && !strings.HasPrefix(rest, "*/")
		}
	}
	return strings.HasPrefix(t, "$TMPDIR/")
}

var systemPrefixes = []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/boot", "/sys", "/proc", "/root", "/var", "/opt", "/srv"}

func isSystemPath(t string) bool {
	if t == "/" {
		return true
	}
	for _, p := range systemPrefixes {
		if t == p || strings.HasPrefix(t, p+"/") {
			if strings.HasPrefix(t, "/var/tmp/") {
				return false
			}
			return true
		}
	}
	return false
}

func isDevice(t string) bool {
	if !strings.HasPrefix(t, "/dev/") {
		return false
	}
	switch t {
	case "/dev/null", "/dev/zero", "/dev/stdout", "/dev/stderr", "/dev/stdin", "/dev/full", "/dev/random", "/dev/urandom", "/dev/tty":
		return false
	}
	return !strings.HasPrefix(t, "/dev/fd/")
}

func isCredential(t string) bool {
	low := strings.ToLower(t)
	for _, part := range []string{"/.ssh", "/.aws", "/.gnupg", "/.zmora", ".bash_history", ".zsh_history", ".sh_history", ".python_history", ".node_repl_history", "/.netrc", "authorized_keys", "/.config/gh/", "/.docker/config.json", "/.kube/config"} {
		if strings.Contains(low, part) {
			return true
		}
	}
	base := path.Base(low)
	switch base {
	case "id_rsa", "id_ed25519", "id_ecdsa", "id_dsa", ".netrc", "credentials", "keys.json":
		return strings.Contains(low, "/") || strings.HasPrefix(low, "~") || strings.HasPrefix(low, ".")
	}
	return false
}

// operands are the non-flag arguments, honouring --.
func operands(args []shellWord) []shellWord {
	var out []shellWord
	rest := false
	for _, a := range args {
		if rest {
			out = append(out, a)
			continue
		}
		if a.text == "--" {
			rest = true
			continue
		}
		if strings.HasPrefix(a.text, "-") && a.text != "-" {
			continue
		}
		out = append(out, a)
	}
	return out
}

// pushOperands are git push's non-flag arguments (remote, then
// refspecs), skipping the values of flags that take one.
func pushOperands(args []shellWord) []string {
	var out []string
	rest := false
	for i := 0; i < len(args); i++ {
		a := args[i].text
		switch {
		case rest:
			out = append(out, a)
		case a == "--":
			rest = true
		case a == "-o" || a == "--push-option" || a == "--repo" || a == "--receive-pack" || a == "--exec":
			i++ // its value is not the remote
		case strings.HasPrefix(a, "-") && a != "-":
		default:
			out = append(out, a)
		}
	}
	return out
}

// hasSubstitution: a $NAME, ${...} (normalised to $NAME by the
// reader), $(...) or backtick expansion is in the word, so what it
// carries out is whatever that expands to, not what is written here.
func hasSubstitution(text string) bool {
	if strings.Contains(text, "`") {
		return true
	}
	for i := 0; i+1 < len(text); i++ {
		if text[i] != '$' {
			continue
		}
		c := text[i+1]
		if c == '(' || c == '{' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			return true
		}
	}
	return false
}

// dnsLookup is dig/nslookup/host with a substitution in the name: the
// lookup itself carries the expanded value to a resolver, which is a
// way out that no file-send rule sees. A plain lookup is ordinary.
func dnsLookup(argv0 string, args []shellWord) string {
	for _, a := range args {
		if hasSubstitution(a.text) {
			return argv0 + " with a substitution in the name sends whatever it expands to out in a DNS lookup"
		}
	}
	return ""
}
