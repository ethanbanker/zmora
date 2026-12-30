// Package skill is the library of versioned skills and playbooks. The library is
// a fold of events: every version's exact text is in the log, so a task can always
// say what it ran, whatever happened to the file since. Scan is the only I/O.
package skill

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"zmora/internal/core"
)

const (
	KindSkill    = "skill"
	KindPlaybook = "playbook"

	Active  = "active"
	Draft   = "draft"
	Retired = "retired"

	Untested = "untested"
	Passed   = "passed"
	Failed   = "failed"

	// MaxBytes bounds one file: its text goes into the log and into prompts.
	MaxBytes = 64 << 10
)

// Skill is one version of one skill. Hash covers the whole file, byte for byte.
type Skill struct {
	Name        string
	Version     string
	Kind        string
	Description string
	Status      string   // as the file says; the library's status can differ
	Tier        string   // the lowest tier that may run it
	Needs       []string // capabilities the brief must already grant
	Evidence    []string // fields a completion must carry
	Author      string
	// Authoring is the model that wrote this version (provider, model,
	// billing), set by the host at skill_write, never by the model.
	// Empty on versions from before provenance was tracked, and on
	// files a person wrote by hand: those are grandfathered.
	Authoring core.Provenance
	Parent    string // version it was made from
	Eval      string
	Source    string // upstream, if the text came from elsewhere
	Licence   string
	Notice    string // licence text that must travel with upstream text
	Body      string

	Hash string
	Text string // the file
}

func (s Skill) Ref() string { return s.Name + "@" + s.Version }

var (
	nameRE    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	versionRE = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})(\.(0|[1-9][0-9]{0,8})){2}$`)
	fieldRE   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	keyRE     = regexp.MustCompile(`^([a-z_]+):(.*)$`)
	stepRE    = regexp.MustCompile(`^- \[(.)\] (.*\S)\s*$`)

	tiers = []string{core.TierHelpers, core.TierSmall, core.TierOrchestrator, core.TierDeep}
	// Destructive and spend are missing on purpose: no brief can grant them, so
	// no skill can ask for them.
	needs = []string{core.ClassRead, core.ClassWork, core.ClassExternalRead, core.ClassExternalWrite}

	listFields = map[string]bool{"needs": true, "evidence": true}
	fields     = strings.Fields("name version kind description status tier needs evidence author author_provider author_model author_billing parent eval source licence notice")
)

func in(s string, list []string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func Hash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// Parse reads a skill file strictly and reports everything wrong with it at once.
func Parse(text string) (Skill, error) {
	front, body, err := split(text)
	if err != nil {
		return Skill{}, err
	}
	vals, bad := frontmatter(front, fields)
	s := Skill{Hash: Hash(text), Text: text, Body: body,
		Name: vals["name"].s, Version: vals["version"].s, Kind: vals["kind"].s, Description: vals["description"].s,
		// NormalizeTier: a skill written before the rename names the old tier.
		Status: vals["status"].s, Tier: core.NormalizeTier(vals["tier"].s), Needs: vals["needs"].list, Evidence: vals["evidence"].list,
		Author: vals["author"].s, Parent: vals["parent"].s, Eval: vals["eval"].s,
		Authoring: core.Provenance{Provider: vals["author_provider"].s, Model: vals["author_model"].s, Billing: vals["author_billing"].s},
		Source:    vals["source"].s, Licence: vals["licence"].s, Notice: vals["notice"].s}
	bad = append(bad, problems(s)...)
	if len(bad) > 0 {
		return Skill{}, errors.New(strings.Join(bad, "; "))
	}
	return s, nil
}

func problems(s Skill) []string {
	var bad []string
	add := func(field, msg string) { bad = append(bad, field+": "+msg) }
	oneOf := func(field, v string, list ...string) {
		if !in(v, list) {
			add(field, fmt.Sprintf("%q is not one of %s", v, strings.Join(list, ", ")))
		}
	}
	if !nameRE.MatchString(s.Name) {
		add("name", "must be lower-case letters, digits and -")
	}
	if !versionRE.MatchString(s.Version) {
		add("version", "must be three numbers like 1.2.0")
	}
	if s.Parent != "" && !versionRE.MatchString(s.Parent) {
		add("parent", "must be a version like 1.2.0")
	}
	oneOf("kind", s.Kind, KindSkill, KindPlaybook)
	oneOf("status", s.Status, Active, Draft, Retired)
	oneOf("tier", s.Tier, tiers...)
	oneOf("eval", s.Eval, Untested, Passed, Failed)
	if s.Description == "" || len(s.Description) > 300 {
		add("description", "must be one line of at most 300 characters")
	}
	if s.Author == "" {
		add("author", "missing")
	}
	if b := s.Authoring.Billing; b != "" && b != core.BillingFree && b != core.BillingSubscription && b != core.BillingMetered {
		add("author_billing", fmt.Sprintf("%q is not free, subscription or metered", b))
	}
	if len(s.Authoring.Provider) > 120 || len(s.Authoring.Model) > 120 {
		add("author_model", "provider and model are at most 120 characters")
	}
	unique := func(field string, list []string) {
		for i, x := range list {
			if in(x, list[:i]) {
				add(field, x+" is listed twice")
			}
		}
	}
	unique("needs", s.Needs)
	unique("evidence", s.Evidence)
	for _, n := range s.Needs {
		if n == core.ClassDestructive || n == core.ClassSpend {
			add("needs", n+" cannot be granted to a task, so a skill cannot need it")
		} else if !in(n, needs) {
			add("needs", fmt.Sprintf("%q is not one of %s", n, strings.Join(needs, ", ")))
		}
	}
	for _, e := range s.Evidence {
		if !fieldRE.MatchString(e) {
			add("evidence", fmt.Sprintf("%q must be lower-case letters, digits and _", e))
		}
	}
	if n := btoi(s.Source != "") + btoi(s.Licence != "") + btoi(s.Notice != ""); n != 0 && n != 3 {
		add("source", "upstream text needs source, licence and notice together")
	}
	if strings.TrimSpace(s.Body) == "" {
		add("body", "empty")
	}
	// Text wraps a body in <skill>; one that closes it could pose as the harness.
	if strings.Contains(strings.ToLower(s.Body), "</skill") {
		add("body", "must not contain </skill")
	}
	if s.Kind == KindPlaybook {
		if steps, err := Steps(s.Body); err != nil {
			add("body", err.Error())
		} else if len(steps) == 0 {
			add("body", "a playbook needs steps written as - [ ] text")
		}
	}
	return bad
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// Steps returns a playbook's checklist verbatim, including indented lines that
// continue a step. Examples inside code fences are not steps.
func Steps(body string) ([]string, error) {
	var out []string
	fence, open := false, false
	for _, l := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fence, open = !fence, false
			continue
		}
		m := stepRE.FindStringSubmatch(l)
		switch {
		case fence:
		case m != nil && m[1] != " ":
			return nil, fmt.Errorf("step %q is already ticked", m[2])
		case m != nil:
			out, open = append(out, m[2]), true
		case open && strings.HasPrefix(l, "  ") && strings.TrimSpace(l) != "":
			out[len(out)-1] += "\n" + l
		default:
			open = false
		}
	}
	return out, nil
}

// split separates frontmatter from body, and refuses text a person could not
// review by looking at it.
func split(text string) (front, body string, err error) {
	switch {
	case len(text) > MaxBytes:
		return "", "", fmt.Errorf("larger than %d bytes", MaxBytes)
	case !utf8.ValidString(text):
		return "", "", errors.New("not valid UTF-8")
	}
	text = strings.ReplaceAll(text, "\r\n", "\n")
	for _, r := range text {
		// Joiners are ordinary in some scripts; other format characters hide or
		// reorder text.
		if (unicode.Is(unicode.Cc, r) && r != '\n' && r != '\t') || (unicode.Is(unicode.Cf, r) && r != '\u200c' && r != '\u200d') {
			return "", "", fmt.Errorf("contains the invisible character U+%04X", r)
		}
	}
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return "", "", errors.New("no frontmatter: the first line must be ---")
	}
	front, body, ok = strings.Cut("\n"+rest, "\n---\n")
	if !ok {
		return "", "", errors.New("the frontmatter is not closed with ---")
	}
	return strings.TrimPrefix(front, "\n"), body, nil
}

type value struct {
	s    string
	list []string
}

// frontmatter reads the subset of YAML skills use: key: text, lists of texts, and
// | blocks. Whatever YAML would read differently is refused, not guessed at.
func frontmatter(src string, known []string) (map[string]value, []string) {
	out := map[string]value{}
	var bad []string
	lines := strings.Split(src, "\n")
	for i := 0; i < len(lines); i++ {
		l, n := lines[i], i+2 // the opening --- is line 1
		if strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") {
			continue
		}
		m := keyRE.FindStringSubmatch(l)
		if m == nil || (m[2] != "" && m[2][0] != ' ') {
			bad = append(bad, fmt.Sprintf("line %d: expected field: value", n))
			continue
		}
		key, raw := m[1], strings.TrimSpace(m[2])
		var v value
		var err error
		switch {
		case raw == "|":
			var block []string
			for i+1 < len(lines) && (lines[i+1] == "" || strings.HasPrefix(lines[i+1], "  ")) {
				i++
				block = append(block, strings.TrimPrefix(lines[i], "  "))
			}
			v.s = strings.TrimRight(strings.Join(block, "\n"), "\n")
		case raw == "":
			for i+1 < len(lines) && strings.HasPrefix(strings.TrimLeft(lines[i+1], " "), "- ") {
				i++
				var x string
				if x, err = scalar(strings.TrimSpace(strings.TrimLeft(lines[i], " ")[2:])); err != nil {
					break
				}
				v.list = append(v.list, x)
			}
			if err == nil && len(v.list) == 0 {
				err = errors.New("empty; leave the field out instead")
			}
		case strings.HasPrefix(raw, "["):
			v.list, err = flow(raw)
		default:
			v.s, err = scalar(raw)
		}
		_, dup := out[key]
		switch {
		case !in(key, known):
			bad = append(bad, key+": unknown field")
		case dup:
			bad = append(bad, key+": given twice")
		case err != nil:
			bad = append(bad, fmt.Sprintf("%s: %v", key, err))
		case listFields[key] && v.s != "":
			bad = append(bad, key+": must be a list, like [a, b]")
		case !listFields[key] && v.list != nil:
			bad = append(bad, key+": must be text, not a list")
		case key != "notice" && strings.Contains(v.s, "\n"):
			bad = append(bad, key+": must be one line")
		}
		out[key] = v
	}
	return out, bad
}

func flow(raw string) ([]string, error) {
	inner, ok := strings.CutSuffix(raw[1:], "]")
	if !ok {
		return nil, errors.New("the list is not closed on its line")
	}
	out := []string{}
	if strings.TrimSpace(inner) == "" {
		return out, nil
	}
	for _, x := range strings.Split(inner, ",") {
		s, err := scalar(strings.TrimSpace(x))
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

func scalar(raw string) (string, error) {
	if strings.HasPrefix(raw, `"`) {
		var s string
		if json.Unmarshal([]byte(raw), &s) != nil {
			return "", errors.New("bad quoting")
		}
		for _, r := range s { // escapes must not smuggle in what split refuses
			if unicode.Is(unicode.Cc, r) || unicode.Is(unicode.Cf, r) {
				return "", fmt.Errorf("contains the invisible character U+%04X", r)
			}
		}
		return s, nil
	}
	switch {
	case raw == "":
		return "", errors.New("empty")
	case strings.ContainsRune("&*!|>%@`{}[]'#?,", rune(raw[0])) || raw == "-" || strings.HasPrefix(raw, "- "):
		return "", fmt.Errorf("a value starting with %q has to be in double quotes", raw[:1])
	case strings.Contains(raw, ": ") || strings.Contains(raw, " #") || strings.HasSuffix(raw, ":"):
		return "", errors.New(`text with ": " or " #" has to be in double quotes`)
	}
	return raw, nil
}

// Render writes the file for a skill. Parse(Render(s)) gives s back.
func Render(s Skill) string {
	var b strings.Builder
	put := func(k, v string) {
		if v != "" {
			q, _ := json.Marshal(v)
			fmt.Fprintf(&b, "%s: %s\n", k, q)
		}
	}
	list := func(k string, v []string) {
		if len(v) > 0 {
			fmt.Fprintf(&b, "%s: [%s]\n", k, strings.Join(v, ", "))
		}
	}
	fmt.Fprintf(&b, "---\nname: %s\nversion: %s\nkind: %s\n", s.Name, s.Version, s.Kind)
	put("description", s.Description)
	fmt.Fprintf(&b, "status: %s\ntier: %s\n", s.Status, s.Tier)
	list("needs", s.Needs)
	list("evidence", s.Evidence)
	put("author", s.Author)
	put("author_provider", s.Authoring.Provider)
	put("author_model", s.Authoring.Model)
	put("author_billing", s.Authoring.Billing)
	if s.Parent != "" {
		fmt.Fprintf(&b, "parent: %s\n", s.Parent)
	}
	fmt.Fprintf(&b, "eval: %s\n", s.Eval)
	put("source", s.Source)
	put("licence", s.Licence)
	if s.Notice != "" {
		b.WriteString("notice: |\n")
		for _, l := range strings.Split(strings.TrimRight(s.Notice, "\n"), "\n") {
			b.WriteString(strings.TrimRight("  "+l, " ") + "\n")
		}
	}
	b.WriteString("---\n" + s.Body)
	return b.String()
}

// Newer reports whether version a is higher than b.
func Newer(a, b string) bool { return slices.Compare(parts(a), parts(b)) > 0 }

func parts(v string) []int {
	out := make([]int, 3)
	for i, p := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(p)
	}
	return out
}
