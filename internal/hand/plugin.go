package hand

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"zmora/internal/core"
)

// A plugin call: agent-written Python, always jailed. The code travels with
// the request (and is taken out before the record is written, like a key);
// its hash must match the manifest the person approved. The network is on
// only when the approved permission says so, and credential paths are never
// shown — unlike network_shell, whose command a person approved word for
// word, nobody approved these words.

type PluginCall struct {
	Code     string `json:"code"`
	CodeHash string `json:"code_hash"`
	Network  bool   `json:"network,omitempty"`
}

const pluginTimeout = 60 * time.Second

// pluginCommand is the whole protocol. Input goes in base64 so it is never
// shell-parsed: hostile input stays data.
func pluginCommand(codeHash, tool string, input []byte) string {
	return fmt.Sprintf("printf %%s '%s' | base64 -d | python3 '/tmp/.zmora-plugin-%s.py' '%s'",
		base64.StdEncoding.EncodeToString(input), codeHash, tool)
}

func (s *Server) plugin(id string, req Request) (runner, time.Duration, error) {
	_, _, tool, _, ok := core.PluginOf(req.Command)
	test := len(req.Command) == 2 && req.Command[0] == "plugin-test"
	if test {
		tool, ok = req.Command[1], true
	}
	if !ok {
		return nil, 0, errors.New("not a plugin call")
	}
	if req.Plugin == nil || req.Plugin.Code == "" {
		return nil, 0, errors.New("the plugin is switched off or gone, so nothing was run")
	}
	if !pluginToolName(tool) {
		return nil, 0, errors.New("bad plugin tool name")
	}
	if len(req.Plugin.Code) > core.PluginMaxCode {
		return nil, 0, errors.New("plugin code is too big")
	}
	if len(req.Input) > core.PluginMaxInput {
		return nil, 0, errors.New("plugin input is too big")
	}
	var obj map[string]any
	if len(req.Input) > 0 && (json.Unmarshal(req.Input, &obj) != nil || obj == nil) {
		return nil, 0, errors.New("plugin input is a JSON object")
	}
	if req.Plugin.Network && (req.Class == core.ClassRead || req.Class == core.ClassWork) {
		return nil, 0, errors.New("a read or work plugin tool does not get the network")
	}
	p := core.Plugin{Code: req.Plugin.Code}
	if p.CodeHash() != req.Plugin.CodeHash {
		return nil, 0, errors.New("the plugin code is not the code that was approved, so nothing was run")
	}
	work, err := s.folder(req.Dir)
	if err != nil {
		return nil, 0, err
	}
	if req.Class != core.ClassWork {
		req.Write = nil
		req.Copy, req.Land = false, false // its writes are thrown away, not kept in a copy
	}
	code, hash := req.Plugin.Code, req.Plugin.CodeHash
	prepare := func(tmp string) error {
		return os.WriteFile(filepath.Join(tmp, ".zmora-plugin-"+hash+".py"), []byte(code), 0o600)
	}
	return s.sandboxedWith(id, work, req, nil, pluginCommand(hash, tool, req.Input), req.Plugin.Network, false, prepare), pluginTimeout, nil
}

func pluginToolName(s string) bool {
	if s == "" || len(s) > 41 {
		return false
	}
	for i, c := range s {
		if c >= 'a' && c <= 'z' || i > 0 && (c >= '0' && c <= '9' || c == '_') {
			continue
		}
		return false
	}
	return true
}
