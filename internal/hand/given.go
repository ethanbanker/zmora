package hand

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"zmora/internal/core"
)

// Files a person attached come from outside and are never trusted. They stay out of the
// workspace: a hand keeps them by their hash, a call sees those of its own task at
// core.GivenDir, and can neither change nor run them. What makes text of one runs in a
// sandbox of its own, without network, files or a second chance to be believed.

const (
	MaxGiven     = 25 << 20         // bytes of one file
	MaxGivenText = 4 << 20          // bytes of the text made of one
	readTime     = 80 * time.Second // a page may wait 100 s behind a tunnel
	keepGiven    = keepTmp          // after its last use; it is sent again when it is needed
)

// GivenText is what a hand could read of a file.
type GivenText struct {
	Plain bool   `json:"plain,omitempty"` // it is text itself; Text is empty
	Text  string `json:"text,omitempty"`
	Note  string `json:"note,omitempty"` // why there is none, or not all
}

var sumRE = regexp.MustCompile(`^[a-f0-9]{64}$`)

type shown struct {
	From string `json:"from"`
	Name string `json:"name"`
}

func (s *Server) givenPath(sum string) string { return filepath.Join(s.state, "given", sum) }

func (s *Server) givenRoutes(mux *http.ServeMux) {
	at := func(do func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			sum := r.PathValue("sum")
			if !sumRE.MatchString(sum) {
				reply(w, 400, map[string]string{"error": "bad file id"})
				return
			}
			s.givenMu.Lock() // one is read at a time
			defer s.givenMu.Unlock()
			do(w, r, sum)
		}
	}
	mux.HandleFunc("GET /given/{sum}", at(func(w http.ResponseWriter, r *http.Request, sum string) {
		if _, err := os.Stat(s.givenPath(sum)); err != nil {
			reply(w, 404, map[string]string{"error": "never seen"})
			return
		}
		reply(w, 200, map[string]bool{"here": true})
	}))
	mux.HandleFunc("PUT /given/{sum}", at(func(w http.ResponseWriter, r *http.Request, sum string) {
		b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxGiven))
		if err != nil {
			reply(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != sum {
			reply(w, 400, map[string]string{"error": "the file is not the one that was announced"})
			return
		}
		out, err := s.keepGiven(r.Context(), sum, b)
		if err != nil {
			reply(w, 500, map[string]string{"error": err.Error()})
			return
		}
		reply(w, 200, out)
	}))
}

// keepGiven keeps a file and what can be read of it. The file itself comes last, so one
// that is there is complete.
func (s *Server) keepGiven(ctx context.Context, sum string, b []byte) (out GivenText, err error) {
	dir := filepath.Join(s.state, "given")
	if err = os.MkdirAll(dir, 0o700); err != nil {
		return out, err
	}
	work, err := os.MkdirTemp(dir, "read-")
	if err != nil {
		return out, err
	}
	defer removeAll(work)
	src := filepath.Join(work, "file")
	if err = os.WriteFile(src, b, 0o600); err != nil {
		return out, err
	}
	if out, err = s.readGiven(ctx, work, src); err != nil {
		return out, err
	}
	if err = writeDurable(s.givenPath(sum)+".txt", []byte(out.Text)); err != nil {
		return out, err
	}
	return out, writeDurable(s.givenPath(sum), b)
}

// readGiven makes text of a file, shut in. Whatever goes wrong in there is only a file
// that could not be read.
func (s *Server) readGiven(ctx context.Context, work, src string) (GivenText, error) {
	j := jail{Root: filepath.Join(s.state, "root"), Work: filepath.Join(work, "work"), Write: []string{"."}, Tmp: filepath.Join(work, "tmp"),
		Home: "/home/worker", Read: true, Given: []shown{{src, "file"}}}
	for _, d := range []string{j.Work, j.Tmp} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return GivenText{}, err
		}
	}
	ctx, end := context.WithTimeout(ctx, readTime)
	defer end()
	go watchTmp(ctx, work, 256<<20, end)
	var out upTo
	_, code, err := j.run(ctx, &out)
	if err != nil {
		return GivenText{}, err
	}
	switch code {
	case readPlain:
		return GivenText{Plain: true}, nil
	case 0, readSeen, readSeenPart:
		text := strings.ToValidUTF8(strings.ReplaceAll(out.b.String(), "\x00", ""), "\uFFFD")
		if strings.TrimSpace(text) == "" {
			return GivenText{Note: "no text was found in it"}, nil
		}
		if why := readWhy[code]; why != "" {
			return GivenText{Text: text, Note: why}, nil
		}
		if out.more {
			return GivenText{Text: text, Note: fmt.Sprintf("only the first %d MB of its text", MaxGivenText>>20)}, nil
		}
		return GivenText{Text: text}, nil
	}
	if why := readWhy[code]; why != "" {
		return GivenText{Note: why}, nil
	}
	return GivenText{Note: "it could not be read; it may be damaged"}, nil
}

// upTo keeps the first MaxGivenText bytes. The buffer is not embedded: io.Copy would find
// its ReadFrom, and no limit would hold.
type upTo struct {
	b    bytes.Buffer
	more bool
}

func (w *upTo) Write(p []byte) (int, error) {
	n := min(len(p), MaxGivenText-w.b.Len())
	w.more = w.more || n < len(p)
	w.b.Write(p[:n])
	return len(p), nil
}

// given finds the files of a request, before anything runs.
func (s *Server) given(files []core.Attached) (out []shown, err error) {
	seen := map[string]bool{}
	add := func(from, name string) error {
		if name == "" || name[0] == '.' || name != filepath.Base(name) || len(name) > 200 || strings.ContainsAny(name, "\x00\n") || seen[name] {
			return fmt.Errorf("an attached file cannot be called %q", name)
		}
		seen[name], out = true, append(out, shown{from, name})
		return nil
	}
	for _, f := range files {
		if !sumRE.MatchString(f.Sum) {
			return nil, errors.New("bad file id")
		}
		p := s.givenPath(f.Sum)
		if _, err := os.Stat(p); err != nil {
			return nil, fmt.Errorf("the attached file %s is not kept any more; it has to be attached again", f.Name)
		}
		now := time.Now()
		os.Chtimes(p, now, now) // see sweepGiven
		if err := add(p, f.Name); err != nil {
			return nil, err
		}
		if f.Text > 0 && !f.Plain {
			if err := add(p+".txt", f.Name+".txt"); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (s *Server) sweepGiven() {
	all, _ := os.ReadDir(filepath.Join(s.state, "given"))
	for _, x := range all {
		p := filepath.Join(s.state, "given", x.Name())
		if !sumRE.MatchString(x.Name()) {
			if sum, ok := strings.CutSuffix(x.Name(), ".txt"); !ok || !sumRE.MatchString(sum) {
				removeAll(p) // a crash left it
			}
			continue
		}
		if fi, err := x.Info(); err == nil && time.Since(fi.ModTime()) > keepGiven {
			os.Remove(p)
			os.Remove(p + ".txt")
		}
	}
}

// showGiven puts the files where a command finds them: to read, and for nothing else.
func (j *jail) showGiven(at func(string) string) error {
	for _, f := range j.Given {
		dst := at(filepath.Join(core.GivenDir, f.Name))
		if err := bind(f.From, dst, false); err != nil {
			return err
		}
		if err := unix.MountSetattr(unix.AT_FDCWD, dst, 0, &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_NOEXEC}); err != nil {
			return fmt.Errorf("make %s not run: %w", f.Name, err)
		}
	}
	return nil
}

// Give brings a file to the hand and answers what can be read of it.
func (c *Client) Give(ctx context.Context, sum string, b []byte) (out GivenText, err error) {
	slow, h := *c, *c.HTTP
	h.Timeout = 3 * time.Minute
	slow.HTTP = &h
	return out, slow.do(ctx, "PUT", "/given/"+sum, raw(b), &out)
}

// HasGiven reports whether the hand still has a file.
func (c *Client) HasGiven(ctx context.Context, sum string) (bool, error) {
	var out map[string]bool
	err := c.do(ctx, "GET", "/given/"+sum, nil, &out)
	if errors.As(err, new(ErrNeverSeen)) {
		return false, nil
	}
	return err == nil, err
}

// raw is a body that is sent as it is.
type raw []byte

func bodyOf(in any) (io.Reader, error) {
	if b, ok := in.(raw); ok {
		return bytes.NewReader(b), nil
	}
	if in == nil {
		return nil, nil
	}
	b, err := json.Marshal(in)
	return bytes.NewReader(b), err
}
