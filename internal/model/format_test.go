package model

import (
	"errors"
	"os"
	"strings"
	"testing"
)

// A file a newer version wrote says so, and how to go back. One without a number
// is of the first format and still works.
func TestConfigOfANewerVersion(t *testing.T) {
	dir := t.TempDir()
	file := dir + "/config.json"
	load := func(text string) error {
		t.Helper()
		if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(file)
		return err
	}
	if err := load(`{"people":[{"name":"ada","owner":true}]}`); err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]string{
		`{"format":3,"people":[]}`:                      "is of format 3, and this version reads up to 2. A newer version of Zmora wrote it.",
		`{"format":3,"people":[],"something_new":true}`: "is of format 3",
		`{"people":[],"something_new":true}`:            `does not know: "something_new". Unless that is a typing mistake, a newer version of Zmora wrote it.`,
		`{"people":[{"name":"ada","colour":"red"}]}`:    `does not know: "colour"`,
	} {
		err := load(text)
		var n *Newer
		if !errors.As(err, &n) || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "zmora restore FILE") {
			t.Errorf("%s: %v", text, err)
		}
	}
	if err := load(`{"people": [`); err == nil || errors.As(err, new(*Newer)) {
		t.Errorf("a broken file is not of a newer version: %v", err)
	}

	// What this version writes carries its number.
	os.Remove(file)
	r, err := Open(file, dir+"/keys.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Update(func(c *Config) error { c.People = []Person{{Name: "ada", Owner: true}}; return nil }, nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(file); !strings.Contains(string(b), `"format": 2,`) {
		t.Fatalf("no format in:\n%s", b)
	}
	if _, err := Load(file); err != nil {
		t.Fatal(err)
	}
}
