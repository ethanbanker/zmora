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
