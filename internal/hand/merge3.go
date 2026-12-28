package hand

import (
	"bytes"
	"slices"
	"strings"
)

const (
	maxMerge = 1 << 20    // bytes; what is larger is not merged line by line
	maxCells = 16_000_000 // work for one comparison; beyond it the middle counts as changed
)

// overlap is a place that both sides changed, differently.
type overlap struct{ was, mine, theirs string }

// undone says that mine still has a line they replaced, and not all of theirs.
func (o overlap) undone() bool {
	count := func(s string) map[string]int {
		n := map[string]int{}
		for _, l := range strings.Split(s, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				n[l]++
			}
		}
		return n
	}
	was, mine, theirs := count(o.was), count(o.mine), count(o.theirs)
	old, missing := false, len(theirs) == 0
	for l, n := range was {
		old = old || n > theirs[l] && mine[l] > theirs[l]
	}
	for l, n := range theirs {
		missing = missing || n > was[l] && mine[l] < n
	}
	return old && missing
}

func isText(b []byte) bool { return len(b) <= maxMerge && bytes.IndexByte(b, 0) < 0 }

// merge3 brings two edited versions of base together by lines. Where only one side
// changed something, that is taken. Where both did, mine stays in the text and the
// place is reported. Edits with no unchanged line between them count as one place.
func merge3(base, mine, theirs []byte) (string, []overlap) {
	o, a, b := lines(base), lines(mine), lines(theirs)
	inA, inB := match(o, a), match(o, b)
	var out strings.Builder
	var both []overlap
	i, x, y := 0, 0, 0 // done so far in o, a and b
	for i <= len(o) {
		j := i // the next line all three have
		for j < len(o) && (inA[j] < 0 || inB[j] < 0) {
			j++
		}
		p, q := len(a), len(b)
		if j < len(o) {
			p, q = inA[j], inB[j]
		}
		was, m, t := o[i:j], a[x:p], b[y:q]
		switch {
		case slices.Equal(m, was):
			out.WriteString(strings.Join(t, ""))
		case slices.Equal(t, was) || slices.Equal(m, t):
			out.WriteString(strings.Join(m, ""))
		default:
			out.WriteString(strings.Join(m, ""))
			both = append(both, overlap{strings.Join(was, ""), strings.Join(m, ""), strings.Join(t, "")})
		}
		if j < len(o) {
			out.WriteString(o[j])
		}
		i, x, y = j+1, p+1, q+1
	}
	return out.String(), both
}

func lines(b []byte) []string {
	out := strings.SplitAfter(string(b), "\n")
	return out[:len(out)-1+min(1, len(out[len(out)-1]))] // nothing after the last newline is not a line
}

// match gives for every line of o the line of v it became, or -1. The matches are in
// order, and as many as possible.
func match(o, v []string) []int {
	out := make([]int, len(o))
	for i := range out {
		out[i] = -1
	}
	lo := 0
	for lo < len(o) && lo < len(v) && o[lo] == v[lo] {
		out[lo] = lo
		lo++
	}
	n, k := len(o), len(v)
	for n > lo && k > lo && o[n-1] == v[k-1] {
		n, k = n-1, k-1
		out[n] = k
	}
	h, w := n-lo, k-lo
	if h == 0 || w == 0 || h*w > maxCells {
		return out
	}
	most := make([]int32, (h+1)*(w+1)) // common lines from here to the end
	for i := h - 1; i >= 0; i-- {
		for j := w - 1; j >= 0; j-- {
			if o[lo+i] == v[lo+j] {
				most[i*(w+1)+j] = most[(i+1)*(w+1)+j+1] + 1
			} else {
				most[i*(w+1)+j] = max(most[(i+1)*(w+1)+j], most[i*(w+1)+j+1])
			}
		}
	}
	for i, j := 0, 0; i < h && j < w; {
		switch {
		case o[lo+i] == v[lo+j]:
			out[lo+i] = lo + j
			i, j = i+1, j+1
		case most[(i+1)*(w+1)+j] >= most[i*(w+1)+j+1]:
			i++
		default:
			j++
		}
	}
	return out
}
