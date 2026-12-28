package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"zmora/internal/daemon"
	"zmora/internal/hand"
	"zmora/internal/model"
	"zmora/internal/name"
)

// configured reads the settings, which may not exist yet.
func configured(data, file string) (cfg daemon.Config, m model.Models, err error) {
	if file == "" {
		file = filepath.Join(data, "config.json")
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return cfg, nil, err
	}
	r, err := model.Open(file, filepath.Join(filepath.Dir(file), "keys.json"))
	if err != nil {
		// Where the settings say backups go cannot be read now.
		return cfg, nil, backupsIn(err, daemon.BackupsDir(data))
	}
	c := r.Config()
	return daemon.Config{DataDir: data, Settings: r, Notify: c.Notify, Build: build()}, r, nil
}

const skipBackup = "skip-upgrade-backup"

// upgrade makes a backup before this version changes data another one used last.
func upgrade(cfg daemon.Config, skip bool) error {
	dir := cmp.Or(cfg.Settings.Config().BackupDir, daemon.BackupsDir(cfg.DataDir))
	u, err := daemon.Upgrade(cfg.DataDir, dir, cfg.Build, skip)
	if u == nil {
		return backupsIn(err, dir)
	}
	was := "an older version"
	if u.From.Version != "" {
		was = "version " + u.From.Version
	}
	if err != nil {
		return fmt.Errorf("the data in %s was last used by %s, and the backup to make before this version (%s) uses it did not work: %w\n"+
			"Nothing was changed. Fix that and start again, or start with --%s to go on without a backup",
			cfg.DataDir, was, cfg.Build.Version, err, skipBackup)
	}
	if u.File == "" {
		fmt.Printf("%s: the data was last used by %s; no backup was made, as asked\n", name.Command, was)
		return nil
	}
	fmt.Printf("%s: the data was last used by %s. A backup from before this version (%s) is in %s\n", name.Command, was, cfg.Build.Version, u.File)
	return nil
}

// backupsIn names the folder of the backups when a newer version wrote the data.
func backupsIn(err error, dir string) error {
	if n, ok := errors.AsType[*model.Newer](err); ok {
		n.Backups = dir
	}
	return err
}

// whose finds who a command is for. With one person here there is nothing to ask.
func whose(data, name string) (string, error) {
	if name != "" {
		return name, nil
	}
	var names []string
	if err := call(data, "GET", "/people", nil, &names); err != nil {
		return "", err
	}
	if len(names) == 0 {
		return "", fmt.Errorf("nobody is set up here yet: open the web page and finish setup, or say who with --profile NAME")
	}
	if len(names) != 1 {
		return "", fmt.Errorf("say whose it is with --profile: %s", strings.Join(names, ", "))
	}
	return names[0], nil
}

// startUp runs the daemon here and a hand beside it. The hand is a process of its
// own: if the daemon crashes, commands finish and the next start picks them up.
func startUp(data, work string, web webAt, addr, show, creds, tools, browser string, skip bool, limits hand.Limits) error {
	fresh := newData(data)
	cfg, m, err := configured(data, "")
	if err == nil {
		err = upgrade(cfg, skip)
	}
	if err == nil && fresh {
		// Only a data folder made just now gets the guided first run.
		err = daemon.ChangeStart(data, func(st *daemon.Start) error { st.On = true; return nil })
	}
	if err != nil {
		return err
	}
	dir := filepath.Join(data, "hand")
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.MkdirAll(work, 0o755)); err != nil {
		return err
	}
	now := cfg.Settings.Config()
	if err := daemon.Apart(work, data, cmp.Or(now.SkillsDir, filepath.Join(data, "skills")), now); err != nil {
		return err
	}
	token, err := secret(filepath.Join(dir, "token"))
	if err != nil {
		return err
	}
	h := hand.NewClient("http://"+addr, token)
	pid := 0
	hello := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		got, err := h.Hello(ctx)
		if err == nil && filepath.Clean(got.Dir) != filepath.Clean(work) {
			err = fmt.Errorf("the hand that is running already works in %s; stop it first to use %s", got.Dir, work)
		}
		if err == nil {
			err = sameTools(tools, got)
		}
		pid = got.PID
		return err
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		if err := hello(); err != nil {
			return fmt.Errorf("something else is on %s: %w", addr, err)
		}
		// Left over from a daemon that crashed. It is ours now, also to stop. That it
		// no longer answers does not mean it ended, so the process itself is watched.
		if pid <= 1 {
			return fmt.Errorf("the hand on %s does not say which process it is; stop it first", addr)
		}
		fd, err := unix.PidfdOpen(pid, 0)
		if err != nil {
			return fmt.Errorf("the hand on %s cannot be watched: %w", addr, err)
		}
		defer unix.Close(fd)
		defer endHand(func(sig syscall.Signal) { unix.PidfdSendSignal(fd, sig, nil, 0) }, func() bool {
			n, _ := unix.Poll([]unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}, 0)
			return n > 0
		})
		return runDaemon(cfg, web, m, h)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(data)
	if err != nil {
		return err
	}
	// The hand proves at start that no command can see these. A backup folder set
	// later is checked against what the hand says its commands read.
	hidden := []string{abs, filepath.Join(abs, "keys.json"), daemon.BackupsDir(abs)}
	if now.BackupDir != "" {
		hidden = append(hidden, now.BackupDir)
	}
	private := strings.Join(hidden, ",")
	c := exec.Command(self, append([]string{"hand", "--dir", dir, "--work", work, "--addr", addr, "--show", show, "--credentials", creds, "--private", private, "--tools", tools, "--browser", browser},
		limitArgs(limits)...)...)
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // Ctrl-C ends the daemon first
	if err := c.Start(); err != nil {
		return err
	}
	ended := make(chan error, 1)
	go func() { ended <- c.Wait() }()
	defer endHand(func(sig syscall.Signal) { c.Process.Signal(sig) }, func() bool {
		select {
		case <-ended:
			return true
		default:
			return false
		}
	})
	for range 50 {
		select {
		case err := <-ended:
			ended <- err
			return fmt.Errorf("the hand did not start: %w", err)
		case <-time.After(100 * time.Millisecond):
		}
		if err = hello(); err == nil {
			return runDaemon(cfg, web, m, h)
		}
	}
	return err
}

// endHand asks a hand to stop, and insists after a while.
func endHand(send func(syscall.Signal), gone func() bool) {
	send(syscall.SIGTERM)
	for range 100 {
		if gone() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	send(syscall.SIGKILL)
	for range 20 { // so that nothing is left when this returns
		if gone() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// newData says whether a data folder holds nothing of Zmora's yet.
func newData(data string) bool {
	for _, f := range []string{"config.json", "zmora.db", "keys.json", "start.json"} {
		if _, err := os.Lstat(filepath.Join(data, f)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}
