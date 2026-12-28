package skill

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

// Brought is one file of a folder of skills from elsewhere, as an import would
// take it. Text is the converted file; Why, if set, is why it is not taken.
type Brought struct {
	Path, Name, Text, Why string
	Notes                 []string // what was changed or left out on the way
}

// Origin says what is known of a folder of skills. Up is for text from someone
// else; Own, for text a person wrote for another program, is used only where
// the text names no licence of its own.
type Origin struct {
	Up    Upstream
	Own   string // author of own text; empty means every file needs Up
	About string // how the folder is named in what Why says
}

var licenceFiles = []string{"LICENSE", "LICENSE.md", "LICENSE.txt", "LICENCE", "LICENCE.md", "LICENCE.txt", "COPYING"}

// Bring converts the skills under dir. It only reads. Every result is a draft:
// a person reads it and makes it active, never the import.
func Bring(dir string, o Origin) ([]Brought, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	files, bad := Scan(dir)
	var out []Brought
	for _, b := range bad {
		out = append(out, Brought{Path: b.Path, Why: b.Why})
	}
	// A folder with a SKILL.md is one skill; its other files are its references.
	skillDirs := map[string]string{}
	for _, f := range files {
		if strings.EqualFold(path.Base(f.Path), "SKILL.md") {
			skillDirs[path.Dir(f.Path)] = f.Path
		}
	}
	taken := map[string]string{}
	for _, f := range files {
		if owner := within(f.Path, skillDirs); (owner != "" && owner != f.Path) || slices.Contains(licenceFiles, path.Base(f.Path)) {
			continue
		}
		b := bring(root, f, o, skillDirs)
		if strings.HasPrefix(b.Why, "neither frontmatter") {
			b.Why = "not a skill: it has neither a frontmatter with a name and description nor a # Playbook: heading"
		}
		if b.Why == "" {
			if first, dup := taken[b.Name]; dup {
				b.Text, b.Why = "", "the name "+b.Name+" is taken by "+first
			} else {
				taken[b.Name] = b.Path
			}
		}
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b Brought) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

// within finds the SKILL.md of the skill folder a file is in, if it is in one.
func within(p string, dirs map[string]string) string {
	for d := path.Dir(p); ; d = path.Dir(d) {
		if s, ok := dirs[d]; ok {
			return s
		}
		if d == "." || d == "/" {
			return ""
		}
	}
}

func bring(root *os.Root, f File, o Origin, skillDirs map[string]string) Brought {
	b := Brought{Path: f.Path}
	text, _, licence, notes, err := simplify(f.Text, f.Path)
	b.Notes = notes
	if err != nil {
		b.Why = err.Error()
		return b
	}
	switch others := countOthers(root, f.Path, skillDirs); {
	case others == 1:
		b.Notes = append(b.Notes, "its folder has 1 more file that it may refer to; it is not brought along")
	case others > 1:
		b.Notes = append(b.Notes, fmt.Sprintf("its folder has %d more files that it may refer to; they are not brought along", others))
	}
	notice := findNotice(root, path.Dir(f.Path))
	up := o.Up
	switch {
	case up.Licence != "" && licence != "" && !strings.EqualFold(licence, up.Licence):
		b.Why = fmt.Sprintf("it says its licence is %s, not %s", licence, up.Licence)
		return b
	case up.Licence == "" && o.Own != "" && licence == "" && notice == "":
		b.Text, err = ConvertOwn(f.Path, text, o.Own)
	case up.Licence == "" && licence == "":
		b.Why = "nobody said under which licence it may be used"
		return b
	case up.Licence == "":
		up.Licence, up.Source = licence, o.About+": "+f.Path
		fallthrough
	default:
		if up.Notice == "" {
			up.Notice = notice
		}
		if strings.TrimSpace(up.Notice) == "" {
			b.Why = "its licence is " + up.Licence + ", but the licence text is not with it: put it in a LICENSE file next to it"
			return b
		}
		b.Text, err = Convert(f.Path, text, up)
	}
	if err != nil {
		b.Text, b.Why = "", err.Error()
		return b
	}
	s, _ := Parse(b.Text)
	b.Name = s.Name
	return b
}

func countOthers(root *os.Root, skillFile string, skillDirs map[string]string) (n int) {
	if !strings.EqualFold(path.Base(skillFile), "SKILL.md") {
		return 0
	}
	fs.WalkDir(root.FS(), path.Dir(skillFile), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && p != skillFile && !slices.Contains(licenceFiles, d.Name()) && within(p, skillDirs) == skillFile {
			n++
		}
		return nil
	})
	return n
}

// findNotice looks for a licence text in a folder and the folders above it.
func findNotice(root *os.Root, dir string) string {
	for {
		for _, name := range licenceFiles {
			if text, err := read(root, path.Join(dir, name)); err == nil && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
			}
		}
		if dir == "." {
			return ""
		}
		dir = path.Dir(dir)
	}
}

var topKeyRE = regexp.MustCompile(`^([A-Za-z0-9_-]+):(?:\s+(.*))?$`)

// simplify keeps of a SKILL.md's frontmatter what means the same here, name and
// description, and says what it leaves out. Zmora decides what a task may use,
// so a field like allowed-tools has nothing to say here.
func simplify(text, p string) (out, name, licence string, notes []string, err error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return text, "", "", nil, nil // a playbook, or nothing Convert will take
	}
	front, body, ok := strings.Cut(text[4:], "\n---\n")
	if !ok {
		if front, ok = strings.CutSuffix(text[4:], "\n---"); !ok {
			return "", "", "", nil, errors.New("the frontmatter is not closed with ---")
		}
		body = ""
	}
	vals, order := map[string][]string{}, []string(nil)
	key := ""
	for i, l := range strings.Split(front, "\n") {
		m := topKeyRE.FindStringSubmatch(l)
		switch {
		case m != nil:
			key = m[1]
			if _, dup := vals[key]; dup {
				return "", "", "", nil, fmt.Errorf("%s is given twice", key)
			}
			vals[key], order = []string{m[2]}, append(order, key)
		case strings.TrimSpace(l) == "" || strings.HasPrefix(l, "#") && key == "":
			if key != "" {
				vals[key] = append(vals[key], "")
			}
		case key != "" && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")):
			vals[key] = append(vals[key], l)
		default:
			return "", "", "", nil, fmt.Errorf("frontmatter line %d cannot be read", i+2)
		}
	}
	var left []string
	for _, k := range order {
		if k != "name" && k != "description" && k != "license" && k != "licence" {
			left = append(left, k)
		}
	}
	if len(left) > 0 {
		notes = append(notes, "left out: "+strings.Join(left, ", "))
	}
	if name, err = yamlText(vals["name"]); err != nil {
		return "", "", "", notes, fmt.Errorf("name: %w", err)
	}
	if name == "" {
		dir := path.Base(path.Dir(p))
		if dir == "." {
			dir = strings.TrimSuffix(path.Base(p), path.Ext(p))
		}
		name = strings.ToLower(dir)
		notes = append(notes, "named after its folder")
	}
	desc, err := yamlText(vals["description"])
	if err != nil {
		return "", "", "", notes, fmt.Errorf("description: %w", err)
	}
	if desc == "" {
		return "", "", "", notes, errors.New("it has no description")
	}
	if r := []rune(desc); len(r) > 300 {
		cut := string(r[:299])
		if i := strings.LastIndex(cut, " "); i > 200 {
			cut = cut[:i]
		}
		desc = cut + "…"
		notes = append(notes, "description shortened to 300 characters")
	}
	for _, k := range []string{"license", "licence"} {
		if l, err := yamlText(vals[k]); err == nil && l != "" {
			licence = l
		}
	}
	q := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	return "---\nname: " + q(name) + "\ndescription: " + q(desc) + "\n---\n" + body, name, licence, notes, nil
}

// yamlText reads the YAML text forms skills use: plain, quoted, and | or > blocks,
// as one line.
func yamlText(lines []string) (string, error) {
	if len(lines) == 0 {
		return "", nil
	}
	first, rest := strings.TrimSpace(lines[0]), lines[1:]
	var parts []string
	for _, l := range rest {
		parts = append(parts, strings.TrimSpace(l))
	}
	joined := strings.TrimSpace(strings.Join(append([]string{first}, parts...), " "))
	switch {
	case first == "" || strings.HasPrefix(first, "|") || strings.HasPrefix(first, ">"):
		if first != "" && strings.Trim(first, "|>+-0123456789") != "" {
			return "", errors.New("cannot read this block")
		}
		joined = strings.Join(parts, " ")
	case strings.HasPrefix(first, `"`):
		var s string
		if json.Unmarshal([]byte(joined), &s) != nil {
			return "", errors.New("cannot read its quoting")
		}
		joined = s
	case strings.HasPrefix(first, "'"):
		s, ok := strings.CutSuffix(joined[1:], "'")
		if !ok {
			return "", errors.New("cannot read its quoting")
		}
		joined = strings.ReplaceAll(s, "''", "'")
	case strings.HasPrefix(first, "[") || strings.HasPrefix(first, "{") || strings.HasPrefix(first, "&") || strings.HasPrefix(first, "*") || strings.HasPrefix(first, "!"):
		return "", errors.New("is not text")
	}
	return strings.Join(strings.Fields(joined), " "), nil
}
