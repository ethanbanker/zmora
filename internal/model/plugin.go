package model

import (
	"errors"
	"fmt"
	"slices"

	"zmora/internal/core"
)

// Plugins a person has: code their agent built, sandbox-tested, and installed
// (card-free only for pure local compute from a trusted owner; otherwise on a
// card). Kept with the person, like accounts. Ships empty.

func (r *Router) Plugins(person string) []core.Plugin {
	p, _ := r.Config().Person(person)
	return slices.Clone(p.Plugins)
}

// PluginOf is the enabled version of a plugin, if there is one.
func (r *Router) PluginOf(person, name string) (core.Plugin, bool) {
	for _, x := range r.Plugins(person) {
		if x.Name == name && x.Enabled {
			return x, true
		}
	}
	return core.Plugin{}, false
}

// InstallPlugin adds a version and switches it on; other versions of the same
// name switch off, so rollback is switching an older one back on. Old
// disabled versions beyond the cap are pruned, oldest first.
func (r *Router) InstallPlugin(person string, p core.Plugin) error {
	if why := core.PluginProblem(p); why != "" {
		return errors.New(why)
	}
	p.Enabled = true
	return r.Update(func(cfg *Config) error {
		i := slices.IndexFunc(cfg.People, func(x Person) bool { return x.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		all := slices.Clone(cfg.People[i].Plugins)
		enabled := 0
		for j := range all {
			if all[j].Name == p.Name {
				all[j].Enabled = false
			} else if all[j].Enabled {
				enabled++
			}
		}
		if enabled >= core.PluginMaxEnabled {
			return fmt.Errorf("%d plugins switched on are the most one person can have; switch one off under Accounts", core.PluginMaxEnabled)
		}
		if at := slices.IndexFunc(all, func(x core.Plugin) bool {
			return x.Name == p.Name && x.Version == p.Version
		}); at >= 0 {
			all[at] = p
		} else {
			all = append(all, p)
		}
		for {
			versions := 0
			oldest := -1
			for j, x := range all {
				if x.Name == p.Name {
					versions++
					if !x.Enabled && oldest < 0 {
						oldest = j
					}
				}
			}
			if versions <= core.PluginMaxVersions || oldest < 0 {
				break
			}
			all = slices.Delete(all, oldest, oldest+1)
		}
		cfg.People = slices.Clone(cfg.People)
		cfg.People[i].Plugins = all
		return nil
	}, nil)
}

// SetPluginEnabled switches a version on (others of the name off) or off.
// Off is revocation: calls re-check at call time and refuse.
func (r *Router) SetPluginEnabled(person, name, version string, on bool) error {
	return r.Update(func(cfg *Config) error {
		i := slices.IndexFunc(cfg.People, func(x Person) bool { return x.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		all := slices.Clone(cfg.People[i].Plugins)
		at := slices.IndexFunc(all, func(x core.Plugin) bool { return x.Name == name && x.Version == version })
		if at < 0 {
			return errors.New("there is no plugin " + name + " " + version)
		}
		if on {
			enabled := 0
			for j := range all {
				if all[j].Name != name && all[j].Enabled {
					enabled++
				}
			}
			if enabled >= core.PluginMaxEnabled {
				return fmt.Errorf("%d plugins switched on are the most one person can have", core.PluginMaxEnabled)
			}
			for j := range all {
				if all[j].Name == name {
					all[j].Enabled = false
				}
			}
		}
		all[at].Enabled = on
		cfg.People = slices.Clone(cfg.People)
		cfg.People[i].Plugins = all
		return nil
	}, nil)
}

// RemovePlugin deletes every version of a plugin.
func (r *Router) RemovePlugin(person, name string) error {
	return r.Update(func(cfg *Config) error {
		i := slices.IndexFunc(cfg.People, func(x Person) bool { return x.Name == person })
		if i < 0 {
			return errors.New("there is nobody by that name")
		}
		if !slices.ContainsFunc(cfg.People[i].Plugins, func(x core.Plugin) bool { return x.Name == name }) {
			return errors.New("there is no plugin " + name)
		}
		cfg.People = slices.Clone(cfg.People)
		cfg.People[i].Plugins = slices.DeleteFunc(slices.Clone(cfg.People[i].Plugins),
			func(x core.Plugin) bool { return x.Name == name })
		return nil
	}, nil)
}
