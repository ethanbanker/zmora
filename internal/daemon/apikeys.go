package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Keys let programs use the API as one person. Only a hash of each is kept, in a
// file of its own: not in the settings, the log or a backup. Somebody who restores
// a backup makes new keys.

const keysFile = "api-keys.json"

// APIKey is what is kept of a key.
type APIKey struct {
	ID     string `json:"id"` // names it in the web pages; says nothing about the key
	Person string `json:"person"`
	Name   string `json:"name"`
	Hash   string `json:"hash"` // SHA-256 of the key, in hex
	Made   string `json:"made"`
	Used   string `json:"used,omitempty"`
	// Agent is set for the account of an agent: what it may do. Without it the key acts
	// as its person.
	Agent *Rights `json:"agent,omitempty"`
	// Link is the hash of a code that can be exchanged for this account's key, once.
	Link     string `json:"link,omitempty"`
	LinkEnds string `json:"link_ends,omitempty"`
	// SignIns are the apps a person let in to this account; see oauth.go.
	SignIns []SignIn `json:"sign_ins,omitempty"`

	token bool // it came with the token of a sign-in, not with the key
}

type keyStore struct {
	file string
	mu   sync.Mutex
	keys []APIKey
	err  error // the file could not be read; then no key works
}

func openKeys(dir string) *keyStore {
	k := &keyStore{file: filepath.Join(dir, keysFile)}
	f, err := os.Open(k.file)
	if errors.Is(err, fs.ErrNotExist) {
		return k
	}
	if err == nil {
		defer f.Close()
		var fi os.FileInfo
		if fi, err = f.Stat(); err == nil && fi.Mode().Perm()&0o077 != 0 {
			err = fmt.Errorf("%s can be read by others; make it readable only by this user (chmod 600)", keysFile)
		} else if err == nil {
			var in struct{ Keys []APIKey }
			if json.NewDecoder(f).Decode(&in) != nil {
				err = fmt.Errorf("%s cannot be read", keysFile)
			}
			k.keys = in.Keys
		}
	}
	k.err = err
	return k
}

// save writes the file whole, under another name first. Needs mu.
func (k *keyStore) save(keys []APIKey) error {
	b, err := json.MarshalIndent(struct {
		Keys []APIKey `json:"keys"`
	}{keys}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(k.file), ".api-keys-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err = errors.Join(err, tmp.Chmod(0o600), tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), k.file); err != nil {
		return err
	}
	k.keys = keys
	return nil
}

func keyHash(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func keyName(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	switch {
	case name == "":
		return "", errors.New("give the key a name, such as the program that will use it")
	case utf8.RuneCountInString(name) > 60:
		return "", errors.New("a key's name can be at most 60 characters")
	case Visible(name) != name:
		return "", errors.New("a key's name cannot have hidden characters")
	}
	return name, nil
}

// add returns a new key for a person. It is not kept, and cannot be shown again.
func (k *keyStore) add(person, name string) (string, APIKey, error) {
	name, err := keyName(name)
	if err != nil {
		return "", APIKey{}, err
	}
	raw, id := make([]byte, 32), make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		return "", APIKey{}, err
	}
	rand.Read(id)
	key := "zk_" + base64.RawURLEncoding.EncodeToString(raw)
	x := APIKey{ID: hex.EncodeToString(id), Person: person, Name: name, Hash: keyHash(key), Made: stamp(time.Now())}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return "", APIKey{}, k.err
	}
	if slices.ContainsFunc(k.keys, func(o APIKey) bool { return o.Person == person && strings.EqualFold(o.Name, name) }) {
		return "", APIKey{}, fmt.Errorf("you have a key called %s already", name)
	}
	return key, x, k.save(append(slices.Clone(k.keys), x))
}

// remove takes away the keys for which drop is true, and says which went.
func (k *keyStore) remove(drop func(APIKey) bool) ([]APIKey, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return nil, k.err
	}
	var gone, kept []APIKey
	for _, x := range k.keys {
		if drop(x) {
			gone = append(gone, x)
		} else {
			kept = append(kept, x)
		}
	}
	if len(gone) == 0 {
		return nil, nil
	}
	return gone, k.save(kept)
}

// list returns the keys for which show is true, newest first.
func (k *keyStore) list(show func(APIKey) bool) []APIKey {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []APIKey
	for _, x := range slices.Backward(k.keys) {
		if show(x) {
			out = append(out, x)
		}
	}
	return out
}

// has returns the entry with this id, if it is still there and has not run out.
func (k *keyStore) has(id string) (APIKey, bool) {
	for _, x := range k.list(func(x APIKey) bool { return x.ID == id && !x.Agent.over(time.Now()) }) {
		return x, true
	}
	return APIKey{}, false
}

// find returns the key's entry and notes that it was used. Last use is written
// down at most once a minute.
func (k *keyStore) find(key string) (APIKey, bool) {
	h := keyHash(key)
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.err != nil {
		return APIKey{}, false
	}
	for i, x := range k.keys {
		yes, _ := x.opens(h, time.Now())
		if !yes && !same(h, x.Hash) || x.Agent.over(time.Now()) {
			continue
		}
		x.token = yes
		if now := time.Now(); now.Sub(at(x.Used)) >= time.Minute {
			keys := slices.Clone(k.keys)
			keys[i].Used = stamp(now)
			k.save(keys) // a key that works is not refused for a full disk
		}
		return x, true
	}
	return APIKey{}, false
}
