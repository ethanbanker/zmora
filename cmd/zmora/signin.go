package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"time"

	"zmora/internal/model"
)

// terminalSignIn signs in to a subscription with Claude Code, as the setup page
// does: a link to open anywhere, then the code it shows. The sign-in is kept next
// to the usual one, where the setup page and Providers find it.
func terminalSignIn(in io.Reader, out io.Writer) error {
	if os.Geteuid() == 0 {
		if _, err := user.Lookup("zmora"); err == nil {
			return errors.New("run it as the user Zmora runs as: su zmora -c 'zmora providers signin'")
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	b := make([]byte, 6)
	rand.Read(b)
	dir := filepath.Join(home, ".claude-"+hex.EncodeToString(b))
	l, err := model.StartLogin("", dir)
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	defer l.Close()
	fmt.Fprintf(out, "Open this link on any device and sign in:\n\n  %s\n\nThen paste the code it shows here and press Enter:\n> ", l.URL)
	line, _ := bufio.NewReader(in).ReadString('\n')
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	who, err := l.Finish(ctx, "", strings.TrimSpace(line))
	if err != nil {
		os.RemoveAll(dir)
		return err
	}
	fmt.Fprintf(out, "\nSigned in as %s. Open Zmora: the setup page offers it, and so does Providers, under Add a provider.\n", who.Account)
	return nil
}
