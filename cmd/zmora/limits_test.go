package main

import (
	"context"
	"os"
	"strings"
	"testing"

	"zmora/internal/fake"
	"zmora/internal/hand"
)

// The limits set on the hand hold for a task's commands.
func TestATasksCommandsHaveLimits(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	r.handArgs = []string{"--max-memory-mb", "64", "--max-file-mb", "1"}
	r.startHand()
	r.startDaemon()
	r.waitUp()
	x := r.settled(r.create(fake.Script{Turns: []fake.Turn{
		{Action: shell(`python3 -c 'b = bytearray(300 << 20); print(len(b))'`)},
		{Action: shell(`head -c 3M /dev/zero > big; wc -c < big`)},
		finish("ran"),
	}}))
	out := strings.Join(outputs(x), "\n")
	if strings.Contains(out, "314572800") || !strings.Contains(out, "MemoryError") || !strings.Contains(out, "1048576") {
		t.Fatalf("%s %s: %q", x.State, x.Detail, out)
	}
}

// What up is told, its hand is told.
func TestUpGivesItsLimitsToTheHand(t *testing.T) {
	r := newRig(t)
	kill9(r.hand)
	r.hand, r.hdir = nil, r.data+"/hand"
	r.daemon = r.spawn(nil, "up", "--data", r.data, "--work", r.work, "--web", "127.0.0.1:0", "--hand", r.ad, "--max-tmp-mb", "77", "--max-processes", "99")
	r.waitUp()
	b, _ := os.ReadFile(r.hdir + "/token")
	h, err := hand.NewClient("http://"+r.ad, strings.TrimSpace(string(b))).Hello(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.daemon.cmd.Process.Signal(os.Interrupt); <-r.daemon.died })
	cmdline, _ := os.ReadFile("/proc/" + itoa(h.PID) + "/cmdline")
	args := strings.Join(strings.Split(string(cmdline), "\x00"), " ")
	if !strings.Contains(args, "--max-tmp-mb 77") || !strings.Contains(args, "--max-processes 99") || !strings.Contains(args, "--private "+r.data) {
		t.Fatal(args)
	}
}
