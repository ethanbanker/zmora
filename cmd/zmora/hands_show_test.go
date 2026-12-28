package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Health, Rules, the board, doctor and the metrics name every hand and say how
// it is.
func TestEveryHandIsShownByName(t *testing.T) {
	r := newRig(t)
	r.twoPeopleConfig()
	r.daemonArgs = []string{"--web", webAddr}
	r.startDaemon()
	r.waitUp()
	f := r.farHand("garage")
	r.joined(f)
	odd := newHostile(t, r.version())
	if out, err := r.cliIn(odd.line()+"\n", "hands", "join", "--as", "ada", "--name", "Odd one{x}"); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	ada := r.signInWith("ada")
	key := ada.newKey("prometheus")
	up := func(hand string) float64 {
		t.Helper()
		code, b := key.send("GET", "/metrics", nil)
		ss, err := parseMetrics(b)
		if code != 200 || err != nil {
			t.Fatalf("%d %v\n%s", code, err, b)
		}
		return sum(ss, "zmora_hand_up", "hand", hand)
	}
	pages := func(want ...string) {
		t.Helper()
		for _, page := range []string{"/health", "/board", "/rules"} {
			text := words(ada.get(page))
			for _, w := range want {
				if !strings.Contains(text, w) {
					t.Errorf("%s does not say %q: %s", page, w, text)
				}
			}
		}
	}
	doctor := func() string {
		out, _ := exec.Command(bin, "doctor", "--data", r.data, "--web", freeAddr(t), "--hand", freeAddr(t)).CombinedOutput()
		return string(out)
	}
	pages("garage", "Odd one{x}")
	if up("first") != 1 || up("garage") != 1 || up("odd-one-x") != 1 {
		t.Fatalf("hand_up: %v %v %v", up("first"), up("garage"), up("odd-one-x"))
	}

	kill9(f.p)
	r.until(20*time.Second, "noticed", func() bool { return r.handOf("ada", "garage").State == "away" })
	pages("garage", "Cannot be reached", "since")
	if out := doctor(); !strings.Contains(out, "problem  Hand garage: Cannot be reached, since") {
		t.Errorf("doctor: %s", out)
	}
	if up("garage") != 0 {
		t.Error("a hand that is away is up")
	}

	os.Remove(f.dir + "/tls-key.pem")
	f.start(r, "garage")
	r.until(20*time.Second, "noticed", func() bool { return r.handOf("ada", "garage").State == "certificate" })
	pages("Certificate changed")
	if out := doctor(); !strings.Contains(out, "Hand garage: Its certificate changed") {
		t.Errorf("doctor: %s", out)
	}

	odd.version.Store("0")
	r.until(20*time.Second, "noticed", func() bool { return r.handOf("ada", "Odd one{x}").State == "version" })
	pages("Other version")

	// Somebody who may not use them does not see them.
	ben := r.signInWith("ben")
	if text := words(ben.get("/health")); strings.Contains(text, "garage") || strings.Contains(text, "Odd one") {
		t.Errorf("ben sees hands he may not use: %s", text)
	}
}
