package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"zmora/internal/daemon"
	"zmora/internal/doctor"
	"zmora/internal/hand"
	"zmora/internal/model"
	"zmora/internal/name"
)

// checkUp looks at this machine and says how to fix what is wrong. It changes
// nothing that is there, so it works without a data folder and beside a running
// daemon.
func checkUp(data, web, handAddr string) error {
	m := doctor.Here()
	rs := append([]doctor.Result{doctor.Kernel(m)}, doctor.Namespaces(m)...)
	rs = append(rs, selfTest(data))
	cfg, err := model.Load(filepath.Join(data, "config.json"))
	if err != nil {
		rs = append(rs, doctor.Result{Name: "Settings", Blocks: true, Found: "config.json cannot be used", Fix: backupsIn(err, daemon.BackupsDir(data)).Error()})
	}
	rs = append(rs, claude(cfg), doctor.Linger(m), doctor.DataFolder(data, os.Getuid()), disk(data),
		port("Web page", web, "web", func() bool { return ourWeb(web) }),
		port("Command runner", handAddr, "hand", func() bool { return ourHand(data, handAddr) }))
	rs = append(rs, readers())
	rs = append(rs, farHands(data)...)
	rs = append(rs, signIns(data, cfg)...)

	blocking, problems := 0, 0
	for _, r := range rs {
		label := "ok"
		if !r.OK {
			label, problems = "problem", problems+1
		}
		if r.Blocks {
			label, blocking = "BLOCKS", blocking+1
		}
		fmt.Printf("%-8s %s: %s\n", label, r.Name, r.Found)
		if !r.OK && r.Fix != "" {
			fmt.Printf("         To fix it:\n             %s\n", strings.ReplaceAll(r.Fix, "\n", "\n             "))
		}
	}
	switch {
	case blocking > 0:
		return fmt.Errorf("%s keep %s from working here, or leave its secrets open; the fixes are above", plural(blocking, "problem"), name.App)
	case problems > 0:
		fmt.Printf("\nNothing keeps %s from working here; the fixes above are for the rest.\n", name.App)
	default:
		fmt.Printf("\nAll is well.\n")
	}
	return nil
}

// readers says whether attached files can be read. Office files and text need no program.
func readers() doctor.Result {
	r := doctor.Result{Name: "Attached files", OK: true, Found: "PDF, scans and pictures can be read"}
	var need, lack []string
	for _, p := range [][3]string{{"pdftotext", "poppler-utils", "PDF"}, {"tesseract", "tesseract-ocr", "words in pictures and scans"}} {
		if _, err := exec.LookPath(p[0]); err != nil {
			lack, need = append(lack, p[2]), append(need, p[1])
		}
	}
	if len(need) > 0 {
		r.OK, r.Found = false, "cannot be read here: "+strings.Join(lack, ", ")
		r.Fix = "sudo apt install " + strings.Join(need, " ")
	}
	return r
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// near is the data folder, or the closest folder above it that is there.
func near(data string) string {
	p := filepath.Clean(data)
	for {
		if fi, err := os.Stat(p); err == nil && fi.IsDir() || filepath.Dir(p) == p {
			return p
		}
		p = filepath.Dir(p)
	}
}

// selfTest runs the sandbox's own test on the disk the hand's files will be on.
func selfTest(data string) doctor.Result {
	const what = "Sandbox self-test"
	dir, err := os.MkdirTemp(near(data), "."+name.Command+"-doctor-")
	if err == nil {
		defer os.RemoveAll(dir)
		err = hand.SelfTest(dir)
	}
	if err != nil {
		return doctor.Result{Name: what, Blocks: true, Found: err.Error(),
			Fix: "Fix the problems above first. If there are none, this may be a container or a security module that does not allow what the sandbox needs; run " + name.App + " on the machine itself."}
	}
	return doctor.Result{Name: what, OK: true, Found: "commands run sealed off"}
}

func claude(cfg model.Config) doctor.Result {
	path, err := model.ClaudePath(cfg.Claude)
	// Claude is the only kind paid for by subscription.
	needed := slices.ContainsFunc(cfg.Providers, func(p model.Provider) bool { return p.Bills() == model.Subscription })
	return doctor.Claude(path, err, needed)
}

// signIns says how each Claude sign-in is: as the daemon last saw it, or, while
// it does not run, as Claude Code says now, which costs nothing.
func signIns(data string, cfg model.Config) (out []doctor.Result) {
	var ls []model.Status
	if err := call(data, "GET", "/providers", nil, &ls); err != nil {
		ls = nil
		for _, p := range cfg.Providers {
			if p.Bills() != model.Subscription || p.Off {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			who, err := model.WhoIs(ctx, cmp.Or(cfg.Claude, "claude"), p.LoginDir)
			cancel()
			st := model.Status{Name: p.Name, Billing: model.Subscription, State: "ready", Checked: time.Now(), Expires: who.Expires}
			if err != nil {
				st.State, st.Detail = "signed-out", err.Error()
			}
			ls = append(ls, st)
		}
	}
	const again = "Sign in again with Claude Code on this machine; the providers page shows the command."
	for _, l := range ls {
		if l.Billing != model.Subscription || l.State == "off" {
			continue
		}
		r := doctor.Result{Name: "Sign-in " + daemon.Visible(l.Name), OK: true, Found: "works"}
		ends, err := time.Parse(time.RFC3339, l.Expires)
		switch {
		case l.State == "signed-out":
			r.OK, r.Found, r.Fix = false, "does not work: "+daemon.Visible(l.Detail), again
		case l.EndUnknown():
			r.Found = "works; it is not known when it ends, so no warning comes before it does"
		case err == nil && time.Until(ends) < 72*time.Hour:
			r.OK, r.Found, r.Fix = false, "ends "+ends.Local().Format("Jan 2 15:04"), again
		case err == nil:
			r.Found = "works until " + ends.Local().Format("Jan 2 15:04")
		}
		out = append(out, r)
	}
	return out
}

func disk(data string) doctor.Result {
	at := near(data)
	var st syscall.Statfs_t
	if err := syscall.Statfs(at, &st); err != nil {
		return doctor.Result{Name: "Free disk space", Found: err.Error(), Fix: "Make sure " + at + " can be read."}
	}
	var log uint64
	for _, f := range []string{"zmora.db", "zmora.db-wal"} {
		if fi, err := os.Stat(filepath.Join(data, f)); err == nil {
			log += uint64(fi.Size())
		}
	}
	return doctor.Disk(at, st.Bavail*uint64(st.Bsize), log)
}

func port(what, addr, flag string, ours func() bool) doctor.Result {
	ln, err := net.Listen("tcp", addr)
	if err == nil {
		ln.Close()
		return doctor.Port(what, addr, flag, nil, false)
	}
	return doctor.Port(what, addr, flag, err, errors.Is(err, syscall.EADDRINUSE) && ours())
}

// ourWeb tells whether the web page of Zmora answers there.
func ourWeb(addr string) bool {
	c := &http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get("http://" + addr + "/manifest.webmanifest")
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode == 200 && strings.Contains(string(b), name.App) && strings.Contains(string(b), `"start_url"`)
}

// ourHand tells whether the hand of this data folder answers there, of any version.
func ourHand(data, addr string) bool {
	token, err := os.ReadFile(filepath.Join(data, "hand", "token"))
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, err = hand.NewClient("http://"+addr, strings.TrimSpace(string(token))).Hello(ctx)
	// An older program that still runs, beside a new one that was just put in place.
	return err == nil || errors.As(err, new(hand.ErrOtherVersion))
}
