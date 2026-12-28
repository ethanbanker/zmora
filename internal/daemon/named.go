package daemon

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/hand"
)

// A person says yes to the words of a command. If those are "sh deploy.sh", what
// counts is in the file, and another task could change it before the yes. So the
// files a command names are read first, shown with it and covered by its hash, and
// the hand looks again right before it runs. A file that only such a file names is
// not found this way.

const (
	namedWords = 400  // of a command that are tried as a path
	namedDirs  = 20   // of those that are folders, tried as where the others are
	namedText  = 4000 // bytes of a file that are shown
	namedShown = 8    // files that are shown, not only listed
)

var (
	quotedRE = regexp.MustCompile(`"([^"\n]+)"|'([^'\n]+)'`)
	shellRE  = regexp.MustCompile("[\\s'\"`;|&()<>=,:@{}$]+")
)

// pathWords are the parts of a command that could be paths.
func pathWords(command string) (out []string) {
	add := func(w string) {
		if w != "" && w != "." && w != ".." && len(w) < 1000 && !strings.ContainsRune(w, 0) && !slices.Contains(out, w) && len(out) < namedWords {
			out = append(out, w)
		}
	}
	for _, w := range shellRE.Split(command, -1) {
		add(w)
	}
	for _, m := range quotedRE.FindAllStringSubmatch(command, -1) {
		add(m[1] + m[2])
	}
	for _, w := range strings.Fields(command) {
		add(w)
	}
	return out
}

func (e *Engine) named(ctx context.Context, t core.Task, c core.Call) ([]core.File, error) {
	var in hand.ShellInput
	if err := json.Unmarshal(c.Input, &in); err != nil {
		return nil, err
	}
	words := pathWords(in.Command)
	if len(words) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = quote(w)
	}
	out, err := e.look(ctx, t, c.Step, fmt.Sprintf(`root=$(pwd -P) dirs=0
set -- %s
for d in . "$@"; do
	[ -d "$d" ] && [ "$dirs" -le %d ] || continue
	dirs=$((dirs+1))
	for f in "$@"; do
		case $f in /*) p=$f ;; *) p=$d/$f ;; esac
		[ -f "$p" ] || continue
		p=$(realpath -- "$p")
		case $p in "$root"/*) ;; *) continue ;; esac
		printf 'F %%s %%s %%s %%s\n' "$(printf %%s "${p#"$root"/}" | base64 -w0)" "$(sha256sum < "$p" | cut -c1-64)" "$(wc -c < "$p")" "$(head -c %d "$p" | base64 -w0)"
	done
done
echo end`, strings.Join(quoted, " "), namedDirs, namedText))
	if err != nil {
		return nil, err
	}
	return readNamed(out)
}

func readNamed(out string) (files []core.File, err error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if lines[len(lines)-1] != "end" {
		return nil, errors.New("it names too many files to show")
	}
	for _, l := range lines[:len(lines)-1] {
		f := strings.Split(l, " ")
		if len(f) != 5 || f[0] != "F" || len(f[2]) != 64 {
			return nil, errors.New("one of them cannot be read")
		}
		name, err1 := base64.StdEncoding.DecodeString(f[1])
		size, err2 := strconv.ParseInt(f[3], 10, 64)
		text, err3 := base64.StdEncoding.DecodeString(f[4])
		if err := errors.Join(err1, err2, err3); err != nil {
			return nil, err
		}
		x := core.File{Path: string(name), Sum: f[2], Size: size}
		if slices.ContainsFunc(files, func(y core.File) bool { return y.Path == x.Path }) {
			continue
		}
		if len(files) < namedShown && !slices.Contains(text, 0) {
			for i := 0; i < utf8.UTFMax && len(text) > 0 && !utf8.Valid(text); i++ {
				text = text[:len(text)-1] // cut inside a letter
			}
			if utf8.Valid(text) {
				x.Text = string(text)
			}
		}
		files = append(files, x)
	}
	return files, nil
}
