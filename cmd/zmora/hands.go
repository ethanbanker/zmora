package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"zmora/internal/daemon"
	"zmora/internal/doctor"
	"zmora/internal/hand"
	"zmora/internal/name"
)

// handListener is where a hand listens. One that other machines reach serves TLS
// only, with its own certificate, and makes a code to join it.
func handListener(s *hand.Server, dir, addr string, network bool) (net.Listener, error) {
	if !network {
		return net.Listen("tcp", addr)
	}
	cert, fp, err := hand.Certificate(dir)
	if err != nil {
		return nil, fmt.Errorf("this hand serves only TLS, and its certificate cannot be used, so it does not start: %w", err)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	line, file, err := s.JoinLine(ln.Addr().String(), fp)
	if err != nil {
		ln.Close()
		return nil, err
	}
	fmt.Printf("%s hand: listening on https://%s, certificate sha256 %s\n", name.Command, ln.Addr(), fp)
	// A code goes to a person, never into a log.
	if terminal(os.Stdout) {
		fmt.Printf("\nTo join this hand, copy this line to the Machines page of the daemon, or give it to: %s hands join\n\n    %s\n\n"+
			"It works once, for ten minutes. For a new one, start the hand again.\n\n", name.Command, line)
	} else {
		fmt.Printf("%s hand: the line to join it is in %s; it works once, for ten minutes\n", name.Command, file)
	}
	return tls.NewListener(ln, hand.ServerTLS(cert)), nil
}

// hands lists and changes the hands of the daemon. The line to join one is read
// from standard input, so that its code is in no list of processes.
func hands(cmd string, pos, args []string, fs *flag.FlagSet, data *string) error {
	as := fs.String("as", os.Getenv("ZMORA_PROFILE"), "who makes the change (default $ZMORA_PROFILE, or the only person here)")
	asJSON := fs.Bool("json", false, "show it as JSON")
	called := fs.String("name", "", "a name for the hand, if not the one it gives")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pos = append(pos, fs.Args()...)
	who, err := whose(*data, *as)
	if err != nil {
		return err
	}
	in := daemon.HandChange{As: who}
	need := func(n int, what string) error {
		if len(pos) != n {
			return fmt.Errorf("%s needs %s; %s hands lists them", cmd, what, name.Command)
		}
		return nil
	}
	path := ""
	switch cmd {
	case "hands":
		var vs []daemon.HandView
		if err := call(*data, "GET", "/hands?as="+url.QueryEscape(who), nil, &vs); err != nil {
			return err
		}
		if *asJSON {
			return printJSON(vs)
		}
		for _, v := range vs {
			id := v.ID
			if v.First {
				id = "(first)"
			}
			fmt.Printf("%-16s %-24s %s\n", id, daemon.Visible(v.Name), daemon.Visible(v.Words))
		}
		return nil
	case "hands join":
		if terminal(os.Stdin) {
			fmt.Fprint(os.Stderr, "Paste the line the hand printed on the other machine, then press Enter:\n")
		}
		line, err := bufio.NewReader(io.LimitReader(os.Stdin, 4<<10)).ReadString('\n')
		if err != nil && line == "" {
			return errors.New("no line was given; paste the line the hand printed")
		}
		var out struct{ ID, Name string }
		if err := call(*data, "POST", "/hands/join", daemon.HandChange{As: who, Line: line, Name: *called}, &out); err != nil {
			return err
		}
		fmt.Printf("joined %s as %s; owners may use it. To let others: %s hands allow %s PERSON\n", out.ID, daemon.Visible(out.Name), name.Command, out.ID)
		return nil
	case "hands rename":
		err, path, in.Name = need(2, "a hand and its new name"), "rename", strings.Join(pos[min(1, len(pos)):], " ")
	case "hands off", "hands on":
		err, path, in.Off = need(1, "a hand"), "off", cmd == "hands off"
	case "hands allow", "hands deny":
		err, path, in.Yes = need(2, "a hand and a person"), "allow", cmd == "hands allow"
		if err == nil {
			in.Person = pos[1]
		}
	case "hands remove":
		err, path = need(1, "a hand"), "remove"
	}
	if err != nil {
		return err
	}
	return call(*data, "POST", "/hands/"+url.PathEscape(pos[0])+"/"+path, in, nil)
}

// farHands is how each hand on another machine is: as the daemon saw it, or,
// while none runs, as each answers now.
func farHands(data string) (out []doctor.Result) {
	var vs []daemon.HandView
	if err := call(data, "GET", "/hands", nil, &vs); err != nil {
		recs, err := daemon.ReadHands(data)
		if err != nil {
			return []doctor.Result{{Name: "Hands", Found: err.Error(), Fix: "Make sure " + data + " can be read."}}
		}
		for _, r := range recs {
			v := daemon.HandView{Name: r.Name, Address: r.URL, State: "works", Words: "Works"}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_, err := hand.NewPinned(r.URL, r.Token, r.Fingerprint).Hello(ctx)
			cancel()
			switch {
			case r.Off:
				v.State, v.Words = "off", "Turned off"
			case errors.As(err, new(*hand.ErrCertificate)):
				v.State, v.Words = "certificate", "Its certificate changed, so nothing is sent to it"
			case errors.As(err, new(hand.ErrOtherVersion)):
				v.State, v.Words = "version", "Runs another version of the program"
			case err != nil:
				v.State, v.Words = "away", "Cannot be reached now: "+err.Error()
			}
			vs = append(vs, v)
		}
	}
	for _, v := range vs {
		if v.First {
			continue
		}
		r := doctor.Result{Name: "Hand " + daemon.Visible(v.Name), OK: v.State == "works" || v.State == "off", Found: daemon.Visible(v.Words)}
		if t, err := time.Parse(time.RFC3339, v.Since); err == nil && !r.OK {
			r.Found += ", since " + t.Local().Format("Jan 2 15:04")
		}
		switch v.State {
		case "away", "unknown":
			r.Fix = "Start the hand on that machine, and make sure its firewall lets this machine reach " + v.Address + ". See the guide: Hands on other machines."
		case "certificate":
			r.Fix = "If that machine was set up again, remove the hand (" + name.Command + " hands remove) and join it again. If it was not, find out what is between the two machines."
		case "version":
			r.Fix = "Put the same version of " + name.App + " on both machines."
		case "ledger":
			r.Fix = "Decide about the tasks that ask you, then remove the hand and join it again."
		}
		out = append(out, r)
	}
	return out
}

func terminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}
