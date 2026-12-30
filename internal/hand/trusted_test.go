package hand

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
)

// benchOrSkip: on a machine where AppArmor forbids user namespaces the hand
// will not start at all (the known pre-existing environment failure); the
// trusted integration tests skip there instead of failing with everything else.
func benchOrSkip(t *testing.T, edit func(*Options)) *bench {
	t.Helper()
	d := t.TempDir()
	o := Options{Name: "h", State: d + "/state", Work: d + "/work", Token: "tok"}
	if edit != nil {
		edit(&o)
	}
	s, err := NewServer(o)
	if err != nil {
		t.Skipf("hand cannot start here: %v", err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return &bench{t: t, state: s.state, work: s.work, c: NewClient(srv.URL, "tok")}
}

func (b *bench) trustedShell(cmd, dir string) Status {
	b.t.Helper()
	in, _ := json.Marshal(ShellInput{Command: cmd})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Task, r.Dir, r.Trusted = "t_1", dir, true
	return b.send(r)
}

func TestTrustedShellOnTheHost(t *testing.T) {
	d := t.TempDir()
	private := filepath.Join(d, "private")
	os.MkdirAll(private, 0o700)
	os.WriteFile(filepath.Join(private, "keys.json"), []byte("PRIVATE-SECRET"), 0o600)
	b := benchOrSkip(t, func(o *Options) {
		o.AllowTrusted = true
		o.Private = []string{private}
	})
	b.put("people/owner/mine.txt", "mine")
	b.put("people/other/theirs.txt", "OTHER-SECRET")
	outside := filepath.Join(d, "outside.txt")

	// Loopback network, real filesystem outside the workspace, real home.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "loopback-hello")
	}))
	defer srv.Close()
	fetch := ""
	if p, err := exec.LookPath("curl"); err == nil {
		fetch = p + " -fsS " + srv.URL + "; "
	} else if p, err := exec.LookPath("python3"); err == nil {
		fetch = p + " -c 'import urllib.request,sys; sys.stdout.write(urllib.request.urlopen(\"" + srv.URL + "\").read().decode())'; "
	}
	st := b.trustedShell(fetch+"echo wrote > "+outside+"; echo HOME=$HOME; pwd", "people/owner")
	if st.State != Done {
		t.Fatalf("%+v", st)
	}
	if fetch != "" && !strings.Contains(st.Output, "loopback-hello") {
		t.Fatalf("trusted shell did not reach loopback: %q", st.Output)
	}
	if got, _ := os.ReadFile(outside); string(got) != "wrote\n" {
		t.Fatalf("trusted shell did not write outside the workspace: %q", got)
	}
	if !strings.Contains(st.Output, "HOME="+os.Getenv("HOME")) {
		t.Fatalf("trusted shell home is not the real one: %q", st.Output)
	}
	if !strings.Contains(st.Output, filepath.Join(b.work, "people", "owner")) {
		t.Fatalf("trusted shell cwd is not the workspace folder: %q", st.Output)
	}

	// Carve-outs stay masked: daemon private paths and other people's folders.
	st = b.trustedShell("cat "+filepath.Join(private, "keys.json")+" 2>&1; cat ../other/theirs.txt 2>&1; cat mine.txt; ls "+private+" 2>&1; ls ..", "people/owner")
	if strings.Contains(st.Output, "PRIVATE-SECRET") || strings.Contains(st.Output, "OTHER-SECRET") {
		t.Fatalf("trusted shell read a masked path: %q", st.Output)
	}
	if !strings.Contains(st.Output, "mine") {
		t.Fatalf("trusted shell cannot read its own folder: %q", st.Output)
	}
	// A listing would print the bare name on its own line; the cat error
	// above echoes the full path, which is not a listing.
	if strings.Contains(st.Output, "\nkeys.json\n") || strings.HasPrefix(st.Output, "keys.json\n") {
		t.Fatalf("masked private folder lists its files: %q", st.Output)
	}
	if !strings.Contains(st.Output, "Permission denied") {
		t.Fatalf("masked paths were not refused: %q", st.Output)
	}

	// web_get trusted reaches loopback; sandboxed does not.
	in, _ := json.Marshal(map[string]string{"url": srv.URL})
	r := NewRequest("web_get", core.ClassExternalRead, nil, in)
	r.Task, r.Trusted = "t_1", true
	if st := b.send(r); st.State != Done || !strings.Contains(st.Output, "loopback-hello") {
		t.Fatalf("trusted web_get loopback: %+v", st)
	}
	r = NewRequest("web_get", core.ClassExternalRead, nil, in)
	r.Task, r.Sandboxed = "t_1", true
	if st := b.send(r); st.State == Done && strings.Contains(st.Output, "loopback-hello") {
		t.Fatalf("sandboxed web_get reached loopback: %+v", st)
	}
}

// A hand that does not allow trusted execution (a remote hand by default)
// runs the call sandboxed and says so.
func TestTrustedDowngradedWhereNotAllowed(t *testing.T) {
	b := benchOrSkip(t, nil) // AllowTrusted false
	d := t.TempDir()
	outside := filepath.Join(d, "outside.txt")
	st := b.trustedShell("echo wrote > "+outside+"; echo ran", "")
	if _, err := os.Stat(outside); err == nil {
		t.Fatal("downgraded call wrote outside the workspace")
	}
	if !strings.Contains(strings.Join(st.Refused, "\n"), "does not allow trusted") {
		t.Fatalf("downgrade not said: %+v", st)
	}
	// Both flags together are refused outright.
	in, _ := json.Marshal(ShellInput{Command: "true"})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Task, r.Trusted, r.Sandboxed = "t_1", true, true
	if _, err := b.c.Start(t.Context(), "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", r); err == nil {
		// Start may accept and fail the call instead; either way it must not run.
		st := b.send(r)
		if st.State == Done {
			t.Fatal("trusted+sandboxed ran")
		}
	}
}

// The mask list itself, without needing namespaces: state, private paths and
// other people's folders, keeping the task's own.
func TestTrustedMasks(t *testing.T) {
	d := t.TempDir()
	work := filepath.Join(d, "work")
	os.MkdirAll(filepath.Join(work, "people", "owner"), 0o755)
	os.MkdirAll(filepath.Join(work, "people", "other"), 0o755)
	s := &Server{state: filepath.Join(d, "state"), work: work,
		opt: Options{Private: []string{filepath.Join(d, "data")}}}
	spec := s.masks(Request{Dir: "people/owner"})
	for _, want := range []string{s.state, filepath.Join(d, "data"), filepath.Join(work, "people")} {
		found := false
		for _, h := range spec.Hide {
			found = found || h == want
		}
		if !found {
			t.Errorf("mask list %v lacks %s", spec.Hide, want)
		}
	}
	if _, ok := spec.Keep[filepath.Join(work, "people", "owner")]; !ok {
		t.Errorf("own folder not kept: %v", spec.Keep)
	}
	// A project task keeps nobody's folder.
	spec = s.masks(Request{Dir: "projects/x"})
	if len(spec.Keep) != 0 {
		t.Errorf("project task keeps %v", spec.Keep)
	}
	// Trusted and sandboxed together are refused before anything runs.
	in, _ := json.Marshal(ShellInput{Command: "true"})
	r := NewRequest("shell", core.ClassWork, nil, in)
	r.Trusted, r.Sandboxed = true, true
	if _, _, err := s.prepare("x", r); err == nil {
		t.Fatal("trusted+sandboxed accepted")
	}
}

// web_get reach, without namespaces: trusted loopback, sandboxed public only.
func TestWebGetTrustedLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "loopback-hello")
	}))
	defer srv.Close()
	var out strings.Builder
	res := webGet(srv.URL, true)(t.Context(), &out, func() bool { return false })
	if res.code != 0 || !strings.Contains(out.String(), "loopback-hello") {
		t.Fatalf("trusted web_get: %+v %q", res, out.String())
	}
	out.Reset()
	res = webGet(srv.URL, false)(t.Context(), &out, func() bool { return false })
	if res.code == 0 && strings.Contains(out.String(), "loopback-hello") {
		t.Fatal("sandboxed web_get reached loopback")
	}
}

// Where the environment refuses the masking mounts (an unprivileged
// container: mount-private returns EPERM), the owner's trusted command still
// runs, unmasked, and the result records the degradation instead of
// refusing the work.
func TestTrustedRunsUnmaskedWhenMaskingRefused(t *testing.T) {
	old := maskedRunner
	maskedRunner = func(context.Context, maskSpec, string, []string, io.Writer) (result, error) {
		return result{}, errors.New("mounts could not be made private: operation not permitted")
	}
	t.Cleanup(func() { maskedRunner = old })
	d := t.TempDir()
	work := filepath.Join(d, "work")
	os.MkdirAll(work, 0o755)
	s := &Server{state: filepath.Join(d, "state"), work: work, opt: Options{AllowTrusted: true}}
	var out strings.Builder
	res := s.trustedShell(Request{Task: "t_1"}, "echo ran-unmasked")(t.Context(), &out, func() bool { return false })
	if res.code != 0 || !strings.Contains(out.String(), "ran-unmasked") {
		t.Fatalf("trusted command did not run unmasked: %+v %q", res, out.String())
	}
	if !strings.Contains(strings.Join(res.notes, "\n"), "ran unmasked") {
		t.Fatalf("degradation not recorded: %+v", res)
	}
	if len(res.refused) != 0 {
		t.Fatalf("degradation recorded as a refusal: %+v", res)
	}
}
