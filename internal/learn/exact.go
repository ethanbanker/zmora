package learn

import "math"

// TestExplained is the one line that goes with every p.
const TestExplained = "(Fisher's exact test, case by case: p is how often dealing the same passes to the two versions at random gives a difference at least this unlikely.)"

// table is one case: runs and passes of the old version and of the new one.
type table struct{ n1, k1, n2, k2 int }

// exact is Fisher's exact test, two-sided, stratified by case. Runs of one case
// resemble each other, so pooling all runs into one table would claim more than they
// show. With a single table it is the plain test.
func exact(ts []table) float64 {
	dist, base, got := []float64{1}, 0, 0 // dist[i] is the chance of base+i passes in all
	for _, t := range ts {
		k := t.k1 + t.k2
		lo, hi := max(0, k-t.n1), min(k, t.n2)
		next := make([]float64, len(dist)+hi-lo)
		for x := lo; x <= hi; x++ {
			p := math.Exp(choose(t.n2, x) + choose(t.n1, k-x) - choose(t.n1+t.n2, k))
			for i, q := range dist {
				next[i+x-lo] += p * q
			}
		}
		dist, base, got = next, base+lo, got+t.k2
	}
	sum := 0.0
	for _, p := range dist {
		if p <= dist[got-base]*(1+1e-7) {
			sum += p
		}
	}
	return min(sum, 1)
}

func choose(n, k int) float64 {
	f := func(x int) float64 { v, _ := math.Lgamma(float64(x) + 1); return v }
	return f(n) - f(k) - f(n-k)
}
