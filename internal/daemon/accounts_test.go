package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"zmora/internal/sso"
	"zmora/internal/webauthn"
)

var noon = time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)

func TestAnInviteWorksOnce(t *testing.T) {
	s := openAccounts(t.TempDir())
	var secret string
	if err := s.update(func(a *accounts) (err error) {
		secret, _, err = a.newInvite(Invite{By: "ada"}, time.Hour, noon)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	var in atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if s.update(func(a *accounts) error { _, err := a.use(secret, "bo", nil, noon); return err }) == nil {
				in.Add(1)
			}
		})
	}
	wg.Wait()
	if in.Load() != 1 {
		t.Errorf("%d got in with one invite", in.Load())
	}
	again, _ := openAccounts(filepath.Dir(s.file)).read()
	if _, err := again.invite(secret, noon); err == nil {
		t.Error("it works again after a restart")
	}
	b, _ := os.ReadFile(s.file)
	if strings.Contains(string(b), secret) {
		t.Error("the file holds the link's secret")
	}
	if fi, _ := os.Stat(s.file); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %o", fi.Mode().Perm())
	}
}

const relay = "x@" + "privaterelay.appleid.com"

func TestInvitesThatDoNotWork(t *testing.T) {
	who := &sso.Who{Kind: sso.Apple, ID: "1", Email: "Bo@example.com", Verified: true}
	for name, x := range map[string]struct {
		i    Invite
		w    *sso.Who
		late time.Duration
		ok   bool
	}{
		"plain":               {ok: true},
		"too late":            {late: time.Hour},
		"just in time":        {late: time.Hour - time.Second, ok: true},
		"right address":       {i: Invite{Email: "bo@example.com"}, w: who, ok: true},
		"nobody vouched":      {i: Invite{Email: "bo@example.com"}},
		"other address":       {i: Invite{Email: "eve@example.com"}, w: who},
		"address not checked": {i: Invite{Email: "bo@example.com"}, w: &sso.Who{Kind: sso.Discord, ID: "1", Email: "bo@example.com"}},
		"hidden address":      {i: Invite{Email: "bo@example.com"}, w: &sso.Who{Kind: sso.Apple, ID: "1", Email: relay, Verified: true, Private: true}},
		"right service":       {i: Invite{Kind: sso.Apple}, w: who, ok: true},
		"other service":       {i: Invite{Kind: sso.Google}, w: who},
		"for somebody else":   {i: Invite{For: "cy"}},
	} {
		var a accounts
		secret, _, err := a.newInvite(x.i, time.Hour, noon)
		if err != nil {
			t.Fatal(name, err)
		}
		if _, err := a.use(secret, "bo", x.w, noon.Add(x.late)); (err == nil) != x.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	var a accounts
	secret, i, _ := a.newInvite(Invite{}, time.Hour, noon)
	if _, err := a.revoke(i.ID, noon); err != nil {
		t.Fatal(err)
	}
	if _, err := a.use(secret, "bo", nil, noon); err == nil {
		t.Error("one that was taken back works")
	}
	if _, _, err := a.newInvite(Invite{Email: relay}, time.Hour, noon); err == nil {
		t.Error("an invite for an address that never proves anything")
	}
	if _, _, err := a.newInvite(Invite{Email: "no address"}, time.Hour, noon); err == nil {
		t.Error("bad address taken")
	}
	if _, _, err := a.newInvite(Invite{}, inviteMost+time.Hour, noon); err == nil {
		t.Error("lasts too long")
	}
}

func TestRecoveryCodes(t *testing.T) {
	var a accounts
	codes := a.newCodes("ada")
	if len(codes) != recoveryMade {
		t.Fatal(codes)
	}
	if who, err := a.useCode(" " + strings.ToLower(codes[3])); err != nil || who != "ada" {
		t.Fatal(who, err)
	}
	if _, err := a.useCode(codes[3]); err == nil {
		t.Error("a code works twice")
	}
	a.newCodes("ada")
	if _, err := a.useCode(codes[4]); err == nil {
		t.Error("an old code works after new ones were made")
	}
	if _, err := a.useCode(""); err == nil {
		t.Error("an empty code works")
	}
}

func TestPasskeysAndLinks(t *testing.T) {
	var a accounts
	k := func(id string) webauthn.Key { return webauthn.Key{ID: []byte(id)} }
	if err := a.addPasskey("ada", "x.test", "", k("1"), noon); err != nil {
		t.Fatal(err)
	}
	if a.addPasskey("bo", "x.test", "", k("1"), noon) == nil {
		t.Error("one passkey for two people")
	}
	if a.dropPasskey("ada", []byte("1")) == nil {
		t.Error("the last passkey went")
	}
	a.addPasskey("ada", "x.test", "", k("2"), noon)
	if a.dropPasskey("bo", []byte("1")) == nil {
		t.Error("somebody else's passkey went")
	}
	if err := a.dropPasskey("ada", []byte("1")); err != nil {
		t.Error(err)
	}
	w := sso.Who{Kind: sso.Apple, ID: "x"}
	if err := a.link("ada", w, noon); err != nil {
		t.Fatal(err)
	}
	if a.link("bo", w, noon) == nil {
		t.Error("one identity for two people")
	}
	secret, _, _ := a.newInvite(Invite{By: "ada"}, time.Hour, noon)
	a.forget("ada", noon)
	if x, _ := a.passkey([]byte("2")); x != nil || a.linked(sso.Apple, "x") != nil {
		t.Error("something is left of somebody who was removed")
	}
	if _, err := a.invite(secret, noon); err == nil {
		t.Error("an invite of somebody who was removed works")
	}
}

func TestARestoredBackupRevivesNothing(t *testing.T) {
	var a accounts
	secret, _, _ := a.newInvite(Invite{}, time.Hour, noon)
	codes := a.newCodes("ada")
	a.addPasskey("ada", "x.test", "", webauthn.Key{ID: []byte("1")}, noon)
	a.of("ada").Reset = &Reset{At: stamp(noon)}
	a.void(noon)
	if _, err := a.invite(secret, noon); err == nil {
		t.Error("an invite works")
	}
	if _, err := a.useCode(codes[0]); err == nil {
		t.Error("a recovery code works")
	}
	if a.of("ada").Reset != nil || len(a.of("ada").Passkeys) != 1 {
		t.Error("the reset stayed, or the passkey went")
	}
}

func TestAResetWaits(t *testing.T) {
	r := &Reset{At: stamp(noon)}
	for after, want := range map[time.Duration]string{0: "waiting", resetWait - time.Second: "waiting", resetWait: "ready", resetWait + resetLasts + time.Second: "gone"} {
		if got := r.state(noon.Add(after)); got != want {
			t.Errorf("after %v: %s", after, got)
		}
	}
	if (&Reset{}).state(noon) != "gone" {
		t.Error("one without a time")
	}
}

func TestAccountsOthersCanRead(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, accountsFile), []byte("{}"), 0o644)
	s := openAccounts(dir)
	if _, err := s.read(); err == nil {
		t.Error("used though others can read it")
	}
	if s.update(func(*accounts) error { return nil }) == nil {
		t.Error("written over")
	}
}
