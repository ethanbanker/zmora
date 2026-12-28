package hand

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"zmora/internal/core"
)

func small(o *Options) { o.Limits = Limits{Processes: 40, MemoryMB: 64, FileMB: 8, TmpMB: 8} }

// A fork bomb stops at the limit, while another command and the hand go on. The
// bomb here is a tree of depth 6 whose processes sleep for 3 s, so without a limit it
// is about 250 processes that end by themselves.
func TestAForkBombEndsAtItsLimit(t *testing.T) {
	b := newBench(t, small)
	mark := fmt.Sprintf("3.%d", 100000+os.Getpid())
	in, _ := json.Marshal(ShellInput{Command: "f() { if [ $1 -gt 0 ]; then f $(($1-1)) & f $(($1-1)) & fi; sleep " + mark + "; wait; }; f 6 2>/dev/null; echo end", TimeoutS: 15})
	bomb := NewRequest("shell", core.ClassWork, nil, in)
	id := strings.Repeat("b", 32)
	if _, err := b.c.Start(context.Background(), id, bomb); err != nil {
		t.Fatal(err)
	}
	most := 0
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		most = max(most, sleepers(mark))
	}
	// The others of this user are many more than 40, and do not count.
	if st := b.shell("echo second"); st.Output != "second\n" || st.State != Done {
		t.Fatalf("a second command did not run beside the bomb: %+v", st)
	}
	if _, err := b.c.Hello(context.Background()); err != nil {
		t.Fatal(err)
	}
	var st Status
	for end := time.Now().Add(20 * time.Second); st.State != Done && st.State != FailedS; time.Sleep(50 * time.Millisecond) {
		if st, _ = b.c.Get(context.Background(), id); time.Now().After(end) {
			t.Fatalf("the bomb did not end: %+v", st)
		}
	}
	t.Logf("at most %d of its processes at once", most)
	if most == 0 || most >= 40 || sleepers(mark) != 0 {
		t.Fatalf("at most %d of its processes at once, %d left", most, sleepers(mark))
	}
}

func TestAMemoryHogEndsAtItsLimit(t *testing.T) {
	b := newBench(t, small)
	st := b.shell(`python3 -c 'b = bytearray(300 << 20); print(len(b))'; echo after`)
	if strings.Contains(st.Output, "314572800") || !strings.Contains(st.Output, "MemoryError") || !strings.HasSuffix(st.Output, "after\n") {
		t.Fatalf("%+v", st)
	}
	if st := b.shell(`python3 -c 'b = bytearray(16 << 20); print("small is fine")'`); st.Output != "small is fine\n" {
		t.Fatalf("%+v", st)
	}
}

func TestAFileCannotOutgrowItsLimit(t *testing.T) {
	b := newBench(t, small)
	st := b.shell("head -c 20M /dev/zero > big; echo $?", ".")
	fi, err := os.Stat(b.work + "/big")
	if err != nil || fi.Size() > 8<<20 || strings.TrimSpace(st.Output) == "0" {
		t.Fatalf("%v %v %+v", fi.Size(), err, st)
	}
}

// Writing more and more to /tmp ends the command. At most 200 MB, should it not.
func TestATasksTmpHasALimit(t *testing.T) {
	b := newBench(t, small)
	st := b.shell("i=0; while [ $i -lt 200 ]; do head -c 1M /dev/zero > /tmp/f$i; i=$((i+1)); sleep 0.02; done; echo all")
	if strings.Contains(st.Output, "all") || !strings.Contains(st.Error, "/tmp grew past its limit of 8 MB") {
		t.Fatalf("%+v", st)
	}
	files, _ := filepath.Glob(b.state + "/tmp/t_1/f*")
	if len(files) > 100 {
		t.Fatalf("%d files", len(files))
	}
	// It can clear up, and go on.
	if st := b.shell("rm /tmp/f*; head -c 1M /dev/zero > /tmp/one; echo ok"); st.Output != "ok\n" || st.State != Done {
		t.Fatalf("%+v", st)
	}
}
