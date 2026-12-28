package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"zmora/internal/core"
	"zmora/internal/hand"
)

// Files that were attached. What they hold is not trusted; internal/hand/given.go says
// how they are kept apart from everything that runs. Here they are kept by their hash,
// for each person and each agent by themselves, so that knowing a hash opens nothing.

const (
	givenDir  = "given"
	mostGiven = 20        // files of one conversation
	roomGiven = 200 << 20 // bytes of one person or agent
	loneGiven = 24 * time.Hour
)

var givenID = regexp.MustCompile(`^[a-f0-9]{64}$`)

// givenTo is whose files they are: a person's, or those of one of their agents.
func givenTo(person, key string) string {
	h := sha256.Sum256([]byte(person + "\x00" + key))
	return hex.EncodeToString(h[:8])
}

func (e *Engine) givenPath(of, sum string) string {
	return filepath.Join(e.cfg.DataDir, givenDir, of, sum)
}

// TakeIn keeps a file and has a hand read it. The answer is what a message names it by.
func (e *Engine) TakeIn(ctx context.Context, person, key, name string, b []byte) (a core.Attached, err error) {
	if len(b) == 0 {
		return a, errors.New("the file is empty")
	}
	if len(b) > hand.MaxGiven {
		return a, fmt.Errorf("a file can be at most %d MB", hand.MaxGiven>>20)
	}
	h := sha256.Sum256(b)
	a = core.Attached{Name: safeName(name), Sum: hex.EncodeToString(h[:]), Size: int64(len(b)), Of: givenTo(person, key)}
	var at *handRef
	for _, x := range e.allHands() {
		if !x.Off && e.mayUse(person, x) == nil {
			at = &x
			break
		}
	}
	if at == nil {
		return a, errors.New("there is no machine that could read it")
	}
	e.giving.Lock()
	defer e.giving.Unlock()
	p := e.givenPath(a.Of, a.Sum)
	if used := sizeOf(filepath.Dir(p)); used+a.Size > roomGiven {
		return a, fmt.Errorf("the files you attached fill the %d MB there are for them; they go when old chats are tidied away", roomGiven>>20)
	}
	got, err := at.Client.Give(ctx, a.Sum, b)
	if err != nil {
		return a, errors.New(e.onHand(*at, err))
	}
	a.Plain, a.Text, a.Note = got.Plain, int64(len(got.Text)), got.Note
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return a, err
	}
	about, err := json.Marshal(a)
	if err != nil {
		return a, err
	}
	// What is known of it first: a file that is there can be used.
	if err := writeWhole(p+".json", about); err != nil {
		return a, err
	}
	return a, writeWhole(p, b)
}

func writeWhole(p string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), "part-")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

func sizeOf(dir string) (n int64) {
	filepath.WalkDir(dir, func(_ string, x fs.DirEntry, err error) error {
		if err == nil && x.Type().IsRegular() {
			if fi, err := x.Info(); err == nil {
				n += fi.Size()
			}
		}
		return nil
	})
	return n
}

// attach finds what a message names, "HASH NAME" each, and puts it after what the
// conversation has. Whatever it says about a file comes from the store, not from the
// message.
func (e *Engine) attach(person, key string, had []core.Attached, refs []string) ([]core.Attached, error) {
	out := slices.Clone(had)
	for _, r := range refs {
		sum, name, _ := strings.Cut(strings.TrimSpace(r), " ")
		if sum == "" {
			continue
		}
		var a core.Attached
		of := givenTo(person, key)
		if !givenID.MatchString(sum) {
			return nil, errors.New("there is no such attached file")
		}
		b, err := os.ReadFile(e.givenPath(of, sum) + ".json")
		if err != nil || json.Unmarshal(b, &a) != nil || a.Sum != sum || a.Of != of {
			return nil, errors.New("an attached file is not here any more; attach it again")
		}
		if name != "" {
			a.Name = safeName(name)
		}
		if slices.ContainsFunc(out, func(o core.Attached) bool { return o.Sum == a.Sum && o.Name == a.Name }) {
			continue
		}
		a.Name = freeName(out, a.Name)
		out = append(out, a)
	}
	if len(out) > mostGiven {
		return nil, fmt.Errorf("a conversation can have at most %d attached files; start a new one", mostGiven)
	}
	return out, nil
}

// safeName makes a file name that a command can use as it is: letters, digits and a few
// signs, nothing a shell or a reader would take for something else.
func safeName(s string) string {
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-", r) {
			b.WriteRune(r)
		} else if t := b.String(); t != "" && !strings.HasSuffix(t, "-") {
			b.WriteByte('-')
		}
	}
	s = strings.Trim(strings.ReplaceAll(b.String(), "-.", "."), ".-_")
	if ext := path.Ext(s); len(s) > 100 {
		if len(ext) > 12 {
			ext = ""
		}
		s = strings.TrimRight(strings.ToValidUTF8(s[:100-len(ext)], ""), ".-_") + ext
	}
	if s == "" {
		return "file"
	}
	return s
}

// freeName: neither a file nor the text beside one may take the place of another.
func freeName(all []core.Attached, name string) string {
	taken := func(n string) bool {
		return slices.ContainsFunc(all, func(o core.Attached) bool {
			return o.Name == n || o.Name == n+".txt" || o.Name+".txt" == n
		})
	}
	ext := path.Ext(name)
	for n, i := name, 2; ; i++ {
		if !taken(n) {
			return n
		}
		n = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(name, ext), i, ext)
	}
}

// bring sees to it that the hand has the files of a task, and answers which it can show.
// One that is lost, as after a restore, is only not there: the rest of the conversation
// goes on. If the hand cannot be reached, that is dealt with where every call is.
func (e *Engine) bring(ctx context.Context, at handRef, t core.Task) (out []core.Attached) {
	for _, a := range t.Spec.Attached {
		if ok, err := at.Client.HasGiven(ctx, a.Sum); !ok && err == nil {
			b, err := e.Attachment(a)
			if err != nil {
				continue
			}
			at.Client.Give(ctx, a.Sum, b)
		}
		out = append(out, a)
	}
	return out
}

// Attachment is the file itself.
func (e *Engine) Attachment(a core.Attached) ([]byte, error) {
	if !givenID.MatchString(a.Sum) || len(a.Of) != 16 || strings.Trim(a.Of, "0123456789abcdef") != "" {
		return nil, errors.New("there is no such file")
	}
	b, err := os.ReadFile(e.givenPath(a.Of, a.Sum))
	if err != nil {
		return nil, errors.New("it is not kept any more")
	}
	return b, nil
}

// sweepGiven removes the files no task has. One that was just attached and not sent yet
// has a day.
func (e *Engine) sweepGiven() {
	e.giving.Lock()
	defer e.giving.Unlock()
	used := map[string]bool{}
	for _, t := range e.Tasks() {
		for _, a := range t.Spec.Attached {
			used[a.Of+"/"+a.Sum] = true
		}
	}
	root := filepath.Join(e.cfg.DataDir, givenDir)
	filepath.WalkDir(root, func(p string, x fs.DirEntry, err error) error {
		if err != nil || !x.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if fi, err := x.Info(); err == nil && !used[strings.TrimSuffix(rel, ".json")] && time.Since(fi.ModTime()) > loneGiven {
			os.Remove(p)
		}
		return nil
	})
}

// newIn are the files that came with this part of a conversation.
func newIn(t core.Task, before []core.Attached) (out []uiLink) {
	for i, a := range t.Spec.Attached {
		if !slices.Contains(before, a) {
			out = append(out, uiLink{Href: fmt.Sprintf("/tasks/%s/given/%d", t.ID, i), Text: Visible(a.Name)})
		}
	}
	return out
}

// bytesOf reads an uploaded file, or answers why it cannot.
func bytesOf(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, hand.MaxGiven))
	switch {
	case errors.As(err, new(*http.MaxBytesError)):
		refuse(w, 413, fmt.Sprintf("a file can be at most %d MB", hand.MaxGiven>>20))
	case err != nil:
		refuse(w, 400, "the file did not arrive whole")
	default:
		return b, true
	}
	return nil, false
}

// taken is what whoever sent a file is told.
func taken(a core.Attached) map[string]any {
	return map[string]any{"file": a.Sum + " " + a.Name, "name": a.Name, "size": a.Size, "readable": a.Plain || a.Text > 0, "note": a.Note}
}

func (s *web) givenRoutes() {
	s.mux.HandleFunc("POST /given", func(w http.ResponseWriter, r *http.Request) {
		b, ok := bytesOf(w, r)
		if !ok {
			return
		}
		a, err := s.e.TakeIn(r.Context(), viewer(r).Name, "", r.URL.Query().Get("name"), b)
		if err != nil {
			refuse(w, 409, err.Error())
			return
		}
		reply(w, 200, taken(a))
	})
	// Only to download: it came from outside, so this page never shows it.
	s.mux.HandleFunc("GET /tasks/{id}/given/{n}", func(w http.ResponseWriter, r *http.Request) {
		t, err := s.theirs(r)
		n, bad := strconv.Atoi(r.PathValue("n"))
		if err != nil || bad != nil || n < 0 || n >= len(t.Spec.Attached) {
			s.message(w, r, 404, "Not found", "There is no such file.")
			return
		}
		b, err := s.e.Attachment(t.Spec.Attached[n])
		if err != nil {
			s.message(w, r, 404, "Cannot open this file", uiUpper(err.Error())+".")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(t.Spec.Attached[n].Name))
		w.Write(b)
	})
}

// apiGiven takes a file from a program or an agent.
func (s *web) apiGiven(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" || !utf8.ValidString(name) {
		refuse(w, 400, "say what it is called: ?name=letter.pdf")
		return
	}
	b, ok := bytesOf(w, r)
	if !ok {
		return
	}
	k := usedKey(r)
	a, err := s.e.TakeIn(r.Context(), k.Person, k.Name, name, b)
	if err != nil {
		refuse(w, 409, err.Error())
		return
	}
	reply(w, 200, taken(a))
}
