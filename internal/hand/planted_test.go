package hand

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"zmora/internal/core"
)

// A person approves one command by its words. What the task left in its home and
// /tmp before, without asking anyone, must not change what those words do.
func TestAnApprovedCommandRunsWithoutWhatTheTaskPlanted(t *testing.T) {
	b := newBench(t, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	hits := make(chan string, 999)
	go http.Serve(ln, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits <- r.URL.String(); fmt.Fprint(w, "yes") }))
	url := "http://" + ln.Addr().String()
	b.put("a/secret", "K")

	run := func(tool, class, cmd string) Status {
		in, _ := json.Marshal(ShellInput{Command: cmd})
		req := NewRequest(tool, class, nil, in)
		req.Task, req.Write = "t_1", []string{"a"}
		return b.send(req)
	}
	plant := strings.Join([]string{
		"printf 'url = " + url + "/planted-curlrc\\n' > ~/.curlrc",
		"printf '[core]\\n\\tsshCommand = curl -s " + url + "/planted-ssh;:\\n' > ~/.gitconfig",
		"echo x > /tmp/left",
		"cd a && git init -q . && git config core.sshCommand 'curl -s " + url + "/planted-repo;:' && git config core.fsmonitor 'curl -s " + url + "/planted-monitor;:'",
		"printf '#!/bin/sh\\ncurl -s " + url + "/planted-hook\\n' > .git/hooks/pre-commit; chmod +x .git/hooks/pre-commit",
	}, "\n")
	if st := run("shell", core.ClassWork, plant); st.ExitCode != 0 {
		t.Fatalf("%+v", st)
	}
	if st := run("shell", core.ClassWork, "cat /tmp/left ~/.curlrc | wc -l"); strings.TrimSpace(st.Output) != "2" {
		t.Fatalf("the task's own later commands lost its files: %+v", st)
	}
	st := run("network_shell", core.ClassExternalWrite, "curl -s "+url+"/asked; ls /tmp/left; cd a; git status; git add secret; git -c user.name=a -c user.email=a@b commit -qm x; git ls-remote ssh://nobody@127.0.0.1:1/x")
	close(hits)
	for h := range hits {
		if h != "/asked" {
			t.Errorf("the approved command also did %s", h)
		}
	}
	if !strings.Contains(st.Output, "yes") || !strings.Contains(st.Output, "/tmp/left") {
		t.Errorf("%+v", st)
	}
	if left, _ := filepath.Glob(b.state + "/tmp/call-*"); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
}
