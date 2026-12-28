package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"zmora/internal/core"
	"zmora/internal/hand"
)

// readTools reads a tools file into the options of a hand: a list of tools, or
// an object with "tools" and "mcp". Unknown fields are refused, so that a typo
// cannot quietly drop a limit.
func readTools(file string, o *hand.Options) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	b = bytes.TrimSpace(b)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if bytes.HasPrefix(b, []byte("[")) {
		err = dec.Decode(&o.Tools)
	} else {
		var f struct {
			Tools []core.Tool      `json:"tools"`
			MCP   []hand.MCPServer `json:"mcp"`
		}
		err = dec.Decode(&f)
		o.Tools, o.MCP = f.Tools, f.MCP
	}
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	return nil
}

// toolsFlag makes the tools file of up or service install an absolute path, so
// that the hand finds it from wherever it is started, and checks it now.
func toolsFlag(file string) (string, error) {
	if file == "" {
		return "", nil
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return "", err
	}
	var o hand.Options
	if err := readTools(abs, &o); err != nil {
		return "", err
	}
	if err := errors.Join(hand.CheckTools(o.Tools), hand.CheckMCP(o.MCP)); err != nil {
		return "", fmt.Errorf("%s: %w", abs, err)
	}
	return abs, nil
}

// sameTools compares what a running hand offers with what the file says, so that
// a hand left over from before is not used with other tools than asked for.
func sameTools(file string, h hand.Hello) error {
	var o hand.Options
	if file != "" {
		if err := readTools(file, &o); err != nil {
			return err
		}
	}
	key := func(t core.Tool) string { return t.Name + "\x00" + t.Class + "\x00" + strings.Join(t.Command, "\x00") }
	var want, have []string
	for _, t := range o.Tools {
		want = append(want, key(t))
	}
	servers := map[string]string{}
	for _, m := range o.MCP {
		servers[m.Name] = strings.Join(append([]string{m.Command}, m.Args...), "\x00")
	}
	seen := map[string]bool{}
	differs := false
	for _, t := range h.Tools {
		if name, ok := strings.CutPrefix(t.From, hand.FromMCP); ok {
			seen[name] = true
			differs = differs || servers[name] != strings.Join(t.Command, "\x00")
			continue
		}
		if t.From == hand.FromBrowser {
			continue // it comes with the machine, not with the file
		}
		have = append(have, key(t))
	}
	for name := range servers {
		differs = differs || !seen[name] && !slices.ContainsFunc(h.Problems, func(p string) bool { return strings.HasPrefix(p, hand.FromMCP+name+":") })
	}
	slices.Sort(want)
	slices.Sort(have)
	if differs || !slices.Equal(want, have) {
		if file == "" {
			file = "no tools file"
		}
		return fmt.Errorf("the hand that is running has other tools than %s says; stop it first", file)
	}
	return nil
}

// absTools rewrites --tools in the arguments of up to an absolute path, and
// checks the file, before a service is made that would fail at every start.
func absTools(args []string) ([]string, error) {
	out := slices.Clone(args)
	for i := 0; i < len(out); i++ {
		name, val, eq := strings.Cut(strings.TrimLeft(out[i], "-"), "=")
		if !strings.HasPrefix(out[i], "-") || name != "tools" {
			continue
		}
		at := i
		if !eq {
			if i+1 >= len(out) {
				return nil, errors.New("--tools needs a file")
			}
			i++
			at, val = i, out[i]
		}
		abs, err := toolsFlag(val)
		if err != nil {
			return nil, err
		}
		out[at] = abs
		if eq {
			out[at] = "--tools=" + abs
		}
	}
	return out, nil
}

// browserFlag is the program --browser means, "" for none.
func browserFlag(v string) (string, error) {
	switch v {
	case "", "none":
		return "", nil
	case "auto":
		return hand.FindBrowser(), nil
	}
	p, err := filepath.Abs(v)
	if err == nil {
		p, err = filepath.EvalSymlinks(p) // it is shown to the sandbox where it really is
	}
	if err != nil {
		return "", fmt.Errorf("--browser: %w", err)
	}
	return p, nil
}
