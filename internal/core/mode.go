package core

// How a person wants to be asked. By default every call that needs a yes is asked for,
// unless an always-allow covers it. A person can turn on, for their own tasks and those
// of agents working for them:
//
//   - approve all: Zmora says yes itself to what an always-allow could cover (files in
//     the workspace, reading the web, Zmora's own upkeep), to a root command, and to
//     a broad shell shape that got a card (rm * and its kin, docs/SHELL-CARDS.md).
//     Sending out, deleting and spending through a dedicated tool are still asked
//     every time.
//   - YOLO: Zmora says yes to everything, sending, deleting and spending too. Only an
//     owner can turn it on; it ends by itself, and every page says that it is on.
//
// One scope limit on both (Dec 30, 2026, local-model guardrails): neither
// lifts the root or broad-shell card for a small helper — a child task on
// the local or light tier, which is where the refusal-removed local model
// works. The owner turning approve-all/YOLO on is a conscious choice for
// their own chat and orchestrator work; it is not a standing yes to
// whatever shape a small helper, possibly talked into it by a page it
// read, asks for. Those two cards ask a person every time in that scope.
// Everything else a mode covered there, it still covers.
//
// Each change, and each yes either gave, is an event in the log.

const (
	ModeAsk        = ""            // ask for what needs a yes
	ModeApproveAll = "approve_all" // say yes to what an always-allow could
	ModeYolo       = "yolo"        // say yes to everything
)

// ModeSet is a person's choice, with who made it and until when it holds ("" for
// until changed).
type ModeSet struct {
	Person string `json:"person"`
	Mode   string `json:"mode"`
	By     string `json:"by"`
	Until  string `json:"until,omitempty"`
	At     string `json:"at,omitempty"` // folded from the event
}

// IsMode says whether m is one of the modes.
func IsMode(m string) bool { return m == ModeAsk || m == ModeApproveAll || m == ModeYolo }

// InForce is the mode as it holds at now, both UTC RFC 3339 times as Zmora writes
// them: an ended one is ModeAsk.
func (m ModeSet) InForce(now string) string {
	if m.Until != "" && !(now < m.Until) {
		return ModeAsk
	}
	return m.Mode
}

// ModeSays reports whether mode may say yes to a: approve all to what an
// always-allow could, a root command and a broad shell shape; YOLO to
// anything, but never to an edited call.
func ModeSays(mode string, a Approval) bool {
	switch mode {
	case ModeApproveAll:
		if a.Tool == RootCommand && a.Class == ClassHost {
			return true // approve all lifts the root card; an always-allow cannot (grant.go)
		}
		if ApprovalCardReason(a) != "" {
			return true // approve all lifts the broad-shell card; an always-allow cannot
		}
		_, ok := ScopeOf(a)
		return ok
	case ModeYolo:
		return true
	}
	return false
}

// SmallHelper reports whether t is a child task running on a small tier
// (helpers or small, roles included): the scope approve-all and YOLO do
// not lift root and broad-shell cards for. A task not dispatched yet
// (no tier of its own) counts by where its brief routes. The owner's
// own chat is never a child, so it keeps the lifting it had; a helper
// that escalated to orchestrator is judged by the tier now serving it.
func SmallHelper(t Task) bool {
	if t.Spec.ParentID == "" {
		return false
	}
	if t.Tier != "" {
		return Small(NormalizeTier(t.Tier))
	}
	// Not dispatched yet: where the brief routes, or the small tier
	// it explicitly asked for if routing would move it up for shape
	// reasons alone — either way it was briefed as small work.
	tier, _ := TierFor(t)
	return Small(tier) || Small(NormalizeTier(t.Spec.Tier))
}

// ModeSaysForTask is ModeSays in a task's scope: for a small helper,
// neither approve-all nor YOLO lifts a root command or a broad shell
// shape — a person says yes to those, every time, however the mode
// stands for the task's person. An always-allow cannot cover either
// shape in any scope (grant.go), so no standing yes waves rm * through
// for a helper. Historical decisions are replayed, never re-judged
// against this (applyDecided), so tightening it cannot crash-loop a
// log written before it.
func ModeSaysForTask(mode string, t Task, a Approval) bool {
	if SmallHelper(t) && (a.Tool == RootCommand && a.Class == ClassHost || ApprovalCardReason(a) != "") {
		return false
	}
	return ModeSays(mode, a)
}
