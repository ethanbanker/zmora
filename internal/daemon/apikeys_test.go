package daemon

import (
	"os"
	"strings"
	"testing"
)

func TestKeysAreKeptAsHashesOnly(t *testing.T) {
	dir := t.TempDir()
	k := openKeys(dir)
	key, x, err := k.add("ada", "  nightly   report ")
	if err != nil || x.Name != "nightly report" || !strings.HasPrefix(key, "zk_") || len(key) != 46 {
		t.Fatalf("%q %+v %v", key, x, err)
	}
	for _, bad := range []string{"", "   ", strings.Repeat("x", 61), "a‮b", "Nightly Report"} {
		if _, _, err := k.add("ada", bad); err == nil {
			t.Errorf("%q was taken", bad)
		}
	}
	if _, _, err := k.add("ben", "nightly report"); err != nil {
		t.Error("two people cannot both have a name", err)
	}
	b, _ := os.ReadFile(dir + "/" + keysFile)
	fi, _ := os.Stat(dir + "/" + keysFile)
	if strings.Contains(string(b), key) || !strings.Contains(string(b), keyHash(key)) || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v: %s", fi.Mode(), b)
	}

	// It is read again as it was, and a key works until it is removed.
	k = openKeys(dir)
	if got, ok := k.find(key); !ok || got.ID != x.ID || got.Person != "ada" {
		t.Fatalf("%+v %v", got, ok)
	}
	if _, ok := k.find(key + "x"); ok {
		t.Fatal("a longer key works")
	}
	if openKeys(dir).list(func(APIKey) bool { return true })[1].Used == "" {
		t.Error("its use was not written down")
	}
	if gone, err := k.remove(func(o APIKey) bool { return o.ID == x.ID }); err != nil || len(gone) != 1 {
		t.Fatal(gone, err)
	}
	if _, ok := openKeys(dir).find(key); ok {
		t.Fatal("a removed key works")
	}

	// A file others can read, or one that cannot be read, opens nothing.
	key, _, _ = k.add("ada", "again")
	os.Chmod(dir+"/"+keysFile, 0o644)
	if k := openKeys(dir); k.err == nil || strings.Contains(k.err.Error(), key) {
		t.Fatal(k.err)
	} else if _, ok := k.find(key); ok {
		t.Fatal("a key from a file others can read works")
	} else if _, _, err := k.add("ada", "more"); err == nil {
		t.Fatal("a key was added to it")
	}
	os.WriteFile(dir+"/"+keysFile, []byte("{"), 0o600)
	if k := openKeys(dir); k.err == nil {
		t.Fatal("a broken file was taken for none")
	}
}
