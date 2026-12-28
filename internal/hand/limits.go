package hand

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Limits hold for every command. A zero is the default.
//
// The kernel counts processes per user and user namespace (Linux 5.14 and later), and
// each command has a namespace of its own: so a command cannot start more than
// Processes, and others of the same user, the hand among them, are not counted.
// Memory is per process: what it can write to, not what it only reserves.
type Limits struct {
	Processes int   `json:"processes"` // at once, the sandbox's own few threads included
	MemoryMB  int64 `json:"memory_mb"` // of one process
	FileMB    int64 `json:"file_mb"`   // the largest file it can write
	TmpMB     int64 `json:"tmp_mb"`    // the task's /tmp, all of it
}

var DefaultLimits = Limits{Processes: 1024, MemoryMB: 4096, FileMB: 4096, TmpMB: 4096}

func (l Limits) orDefault() Limits {
	d := DefaultLimits
	if l.Processes > 0 {
		d.Processes = l.Processes
	}
	if l.MemoryMB > 0 {
		d.MemoryMB = l.MemoryMB
	}
	if l.FileMB > 0 {
		d.FileMB = l.FileMB
	}
	if l.TmpMB > 0 {
		d.TmpMB = l.TmpMB
	}
	return d
}

const limitArg = "zmora-limits" // argv[0] of what sets the limits, then becomes the shell

// args start the command through this program again, which sets the limits and then
// becomes /bin/sh. The sandbox itself stays unlimited, so it can still report when
// the command used up what it was given.
func (l Limits) args(command string) []string {
	return []string{limitArg, strconv.Itoa(l.Processes), strconv.FormatInt(l.MemoryMB<<20, 10), strconv.FormatInt(l.FileMB<<20, 10), command}
}

// limited never returns. Without its limits nothing runs.
//
// Once memory is limited, this program could not get more of it, so everything is
// made ready first, and what follows are plain system calls that allocate nothing.
func limited() {
	debug.SetGCPercent(-1)
	err := setLimits()
	fmt.Fprintln(os.Stderr, "zmora: the limits of this command could not be set, so it did not run:", err)
	os.Exit(126)
}

func setLimits() error {
	a := os.Args
	if len(a) != 5 {
		return errors.New("bad arguments")
	}
	res := [3]uintptr{unix.RLIMIT_NPROC, unix.RLIMIT_DATA, unix.RLIMIT_FSIZE}
	var lim [3]unix.Rlimit
	for i := range res {
		n, err := strconv.ParseUint(a[1+i], 10, 64)
		if err != nil || n == 0 {
			return fmt.Errorf("bad limit %q", a[1+i])
		}
		lim[i] = unix.Rlimit{Cur: n, Max: n}
	}
	path, err := syscall.BytePtrFromString("/bin/sh")
	if err != nil {
		return err
	}
	argv, err := syscall.SlicePtrFromStrings([]string{"/bin/sh", "-c", a[4]})
	if err != nil {
		return err
	}
	envv, err := syscall.SlicePtrFromStrings(os.Environ())
	if err != nil {
		return err
	}
	for i := range res {
		if _, _, e := syscall.RawSyscall6(unix.SYS_PRLIMIT64, 0, res[i], uintptr(unsafe.Pointer(&lim[i])), 0, 0, 0); e != 0 {
			return e
		}
	}
	_, _, e := syscall.RawSyscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(&argv[0])), uintptr(unsafe.Pointer(&envv[0])))
	return e
}

// watchTmp ends a command once the task's /tmp is larger than limit, and larger than
// when it began, so a command can still clear up. It looks once a second: a fast
// writer gets past the limit by what it writes in that time, each file at most FileMB.
func watchTmp(ctx context.Context, dir string, limit int64, over func()) {
	start := usage(dir)
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if n := usage(dir); n > limit && n > start {
			over()
			return
		}
	}
}

// usage is the disk space under dir, in bytes. Past a million entries it is said to
// be more than anything.
func usage(dir string) (n int64) {
	count := 0
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if count++; count > 1_000_000 {
			n = 1 << 62
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if fi, err := d.Info(); err == nil {
			if st, ok := fi.Sys().(*syscall.Stat_t); ok {
				n += st.Blocks * 512
			}
		}
		return nil
	})
	return n
}
