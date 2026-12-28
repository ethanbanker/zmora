package daemon

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// What running costs the machine, once an hour, in a small file of its own: the log
// is for what happened. It answers whether the log and memory stay in bounds.

const (
	usageFile = "usage.txt"
	usageKeep = 24 * 92 // lines, a quarter of a year
)

// Usage is one look at the machine, in bytes.
type Usage struct {
	At                             time.Time
	Memory, Log, Archive           int64
	SwapUsed, MemoryFree, DiskFree int64
}

// kb reads fields like "VmRSS:  1234 kB".
func kb(file string, names ...string) []int64 {
	b, _ := os.ReadFile(file)
	out := make([]int64, len(names))
	for l := range bytes.Lines(b) {
		f := strings.Fields(string(l))
		for i, n := range names {
			if len(f) > 1 && f[0] == n+":" {
				v, _ := strconv.ParseInt(f[1], 10, 64)
				out[i] = v << 10
			}
		}
	}
	return out
}

func (e *Engine) usage() Usage {
	m := kb("/proc/meminfo", "SwapTotal", "SwapFree", "MemAvailable")
	u := Usage{At: time.Now().UTC(), Memory: kb("/proc/self/status", "VmRSS")[0], Log: e.logBytes(), Archive: e.archiveBytes(),
		SwapUsed: m[0] - m[1], MemoryFree: m[2]}
	var fs syscall.Statfs_t
	if syscall.Statfs(e.cfg.DataDir, &fs) == nil {
		u.DiskFree = int64(fs.Bavail) * fs.Bsize
	}
	return u
}

func (e *Engine) sampleHourly(ctx context.Context) error {
	e.sample() // a start is worth a line too
	return every(ctx, time.Hour, func(context.Context) error { e.sample(); return nil })
}

// sample adds a line. If that fails there is a line less, nothing depends on it.
func (e *Engine) sample() {
	path := filepath.Join(e.cfg.DataDir, usageFile)
	u := e.usage()
	line := fmt.Sprintf("%s %d %d %d %d %d %d\n", u.At.Format(time.RFC3339), u.Memory, u.Log, u.Archive, u.SwapUsed, u.MemoryFree, u.DiskFree)
	old, _ := os.ReadFile(path)
	lines := bytes.SplitAfter(old, []byte("\n"))
	if len(lines) > usageKeep+24*7 { // seldom, so that it is nearly always one short write
		if os.WriteFile(path+".part", bytes.Join(lines[len(lines)-usageKeep:], nil), 0o600) == nil {
			os.Rename(path+".part", path)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	f.WriteString(line)
}

// Used is what the samples say.
type Used struct {
	Days     float64 // that they cover
	Samples  int
	Memory   int64 // now
	MostEver int64 // memory, in these days
	PerYear  int64 // log and archive, at the rate of these days; 0 when it is too soon to say
	LogYear  int64 // of that, the log
	SwapUsed int64 // now, by the whole machine
	DiskFree int64
}

// Used sums up the last days, a week at most.
func (e *Engine) Used() Used {
	now := e.usage()
	x := Used{Memory: now.Memory, MostEver: now.Memory, SwapUsed: now.SwapUsed, DiskFree: now.DiskFree}
	f, err := os.Open(filepath.Join(e.cfg.DataDir, usageFile))
	if err != nil {
		return x
	}
	defer f.Close()
	var first Usage
	for sc := bufio.NewScanner(f); sc.Scan(); {
		var u Usage
		var when string
		if n, _ := fmt.Sscan(sc.Text(), &when, &u.Memory, &u.Log, &u.Archive, &u.SwapUsed, &u.MemoryFree, &u.DiskFree); n != 7 {
			continue
		}
		u.At, err = time.Parse(time.RFC3339, when)
		ago := now.At.Sub(u.At)
		if err != nil || ago < 0 || ago > 7*24*time.Hour {
			continue
		}
		if x.Samples++; x.Samples == 1 {
			first = u
		}
		x.MostEver = max(x.MostEver, u.Memory)
	}
	if x.Samples == 0 {
		return x
	}
	x.Days = now.At.Sub(first.At).Hours() / 24
	if x.Days >= 1 {
		year := func(grown int64) int64 { return max(0, int64(float64(grown)*365/x.Days)) }
		x.LogYear, x.PerYear = year(now.Log-first.Log), year(now.Log+now.Archive-first.Log-first.Archive)
	}
	return x
}
