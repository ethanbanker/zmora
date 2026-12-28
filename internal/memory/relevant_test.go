package memory

import "testing"

func TestStemsKeepTellingWords(t *testing.T) {
	a, b := stems("Deploy the billing service"), stems("The billing service deployment uses port 8443")
	n := 0
	for w := range a {
		if b[w] {
			n++
		}
	}
	if n != 3 {
		t.Fatalf("%v and %v share %d", a, b, n)
	}
	if len(stems("Please check this file and write what you find")) != 0 {
		t.Fatal("ordinary words count as a topic")
	}
}
