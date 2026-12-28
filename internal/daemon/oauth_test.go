package daemon

import (
	"testing"
	"time"
)

func TestARefreshTokenThatTurnsUpLateEndsTheSignIn(t *testing.T) {
	k := openKeys(t.TempDir())
	_, a, err := k.addAgent("ada", "Duet", Rights{TaskUSD: 1, DayUSD: 1})
	if err != nil {
		t.Fatal(err)
	}
	ask := allowAsk{id: "zc_x", back: "https://a.example/x"}
	access, first, _, err := k.signIn("ada", a.ID, ask)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := k.signIn("ben", a.ID, ask); err == nil {
		t.Fatal("ben signed in to ada's agent")
	}
	second, _, err := k.renew(first, "zc_x")
	if err != nil {
		t.Fatal(err)
	}
	age := func(d time.Duration) {
		for i := range k.keys[0].SignIns[0].Tokens {
			x := &k.keys[0].SignIns[0].Tokens[i]
			x.Ends = stamp(at(x.Ends).Add(-d))
		}
	}
	age(3 * time.Minute)
	if _, ok := k.find(second); !ok {
		t.Fatal("it is out too early")
	}
	if _, _, err := k.renew(first, "zc_x"); err == nil {
		t.Fatal("a spent token worked")
	}
	if _, ok := k.find(second); ok || len(k.keys[0].SignIns) != 0 {
		t.Fatal("two have it, and it goes on")
	}
	// A token that ran out opens nothing, and is known as one that did.
	access, _, _, _ = k.signIn("ada", a.ID, ask)
	age(2 * time.Hour)
	if _, ok := k.find(access); ok {
		t.Fatal("it never ends")
	}
	if yes, old := k.keys[0].opens(keyHash(access), time.Now()); yes || !old {
		t.Fatal(yes, old)
	}
	// Many renewals do not fill the file.
	_, r, _, _ := k.signIn("ada", a.ID, ask)
	for range 100 {
		if _, r, err = k.renew(r, "zc_x"); err != nil {
			t.Fatal(err)
		}
	}
	for _, x := range k.keys[0].SignIns {
		if len(x.Tokens) > tokensMost {
			t.Fatal(len(x.Tokens))
		}
	}
}

func TestAnAppIsSentBackOnlyWhereItSaid(t *testing.T) {
	c := client{Name: "x", Back: []string{"https://a.example/cb", "http://localhost/callback"}}
	for to, want := range map[string]bool{"https://a.example/cb": true, "https://a.example/cb/": false, "https://a.example/cb?x=1": false, "https://a.example:444/cb": false,
		"http://localhost:51234/callback": true, "http://localhost:51234/other": false, "http://127.0.0.1:5/callback": false, "http://localhost.evil.example/callback": false, "": false} {
		if c.goesTo(to) != want {
			t.Errorf("%s: %v", to, !want)
		}
	}
	if d, err := readClient(c.id()); err != nil || d.Name != "x" || len(d.Back) != 2 {
		t.Fatal(d, err)
	}
}
