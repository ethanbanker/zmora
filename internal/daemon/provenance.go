package daemon

import (
	"zmora/internal/core"
)

// authoring is who actually wrote the call being answered: the serving
// provider and model of the task's latest reply, and how that provider
// bills. The step records billing when the request was planned; if it is
// missing (an older log), the provider's own billing fills it in. What
// cannot be shown to be paid is treated as not paid, so standing work
// from an unidentifiable author waits for a person instead of adopting
// itself on standing scope.
func (e *Engine) authoring(t core.Task) core.Provenance {
	p := t.Authoring()
	if p.Billing == "" && p.Provider != "" {
		if prov, ok := e.cfg.Settings.Config().Provider(p.Provider); ok {
			p.Billing = prov.Bills()
		}
	}
	return core.CleanProvenance(p)
}
