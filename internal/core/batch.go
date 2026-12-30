package core

import (
	"fmt"
	"strings"
)

// A step may ask for several tool calls at once (Action.Also). The rules that
// keep that safe live here, in the state machine, not in the host:
//
//   - Only calls that read run together. Anything that changes, sends,
//     spends or deletes is a barrier: it runs alone, in ask order, and calls
//     after it wait for it. So a batch can never race a write against a read
//     of the same thing, and two writes keep the order the model asked in.
//   - Approval is per call, exactly as for a single call: a card (or an
//     always-allow, or approve-all) says yes to one call, never to a batch.
//   - One call failing, being denied or being lost does not lose the others:
//     every call of the step gets its own result, in ask order, and the
//     model sees all of them before it decides anything else.
//   - delegate is never batched: it already runs its helpers together, and
//     mixing it with calls would leave unclear what the helpers saw.

// Asks is every tool call of an action, first first. Nil for other kinds.
func (a Action) Asks() []ToolAsk {
	if a.Kind != ActTool {
		return nil
	}
	return append([]ToolAsk{{Tool: a.Tool, Input: a.Input}}, a.Also...)
}

// Calls is every call slot of a step, in ask order. A slot is nil until its
// call has been requested. The first slot is the step's Call (or, on a
// completing step, the verification).
func (s Step) Calls() []*Call {
	return append([]*Call{s.Call}, s.Also...)
}

func (s *Step) setCall(i int, c *Call) {
	if i == 0 {
		s.Call = c
		return
	}
	for len(s.Also) < i {
		s.Also = append(s.Also, nil)
	}
	s.Also[i-1] = c
}

// findCall locates a call of the step by id, in the state it must be in.
func findCall(s *Step, id, state string) (int, Call, error) {
	for i, c := range s.Calls() {
		if c == nil || c.CallID != id {
			continue
		}
		if state != "" && c.State != state {
			return i, Call{}, fmt.Errorf("call %s is %s, want %s", id, c.State, state)
		}
		return i, *c, nil
	}
	return 0, Call{}, fmt.Errorf("unknown call %s", id)
}

// ParallelSafe says whether a call may run at the same time as its neighbours
// in a batch: it only reads. The class is the contract, with three read-class
// tools taken out because they are not plain reads: passkey_new and
// connect_account put a card in front of the person, and browse holds the
// one browser session, so two of them would fight over the page.
func ParallelSafe(c Call) bool {
	if c.Verify || c.Class != ClassRead && c.Class != ClassExternalRead {
		return false
	}
	switch c.Tool {
	case PasskeyNew, ConnectAccount, Browse:
		return false
	}
	return true
}

// batchProblem says why a step's calls may not run as asked, one reason per
// bad call, or nil. It is checked before the first call of the step is
// requested, so a bad batch runs nothing at all: the model is told and asks
// again, instead of half a batch having happened on a misunderstanding.
func batchProblem(t Task, a Action) []string {
	asks := a.Asks()
	if len(asks) > MaxBatch {
		return []string{fmt.Sprintf("%d tool calls in one step, at most %d; split them over steps", len(asks), MaxBatch)}
	}
	var bad []string
	seen := map[string]int{}
	for i, ask := range asks {
		where := ""
		if len(asks) > 1 {
			where = fmt.Sprintf("call %d of %d: ", i+1, len(asks))
		}
		switch {
		case ask.Tool == "delegate" && len(asks) > 1:
			bad = append(bad, where+"delegate runs alone, never in a batch with other calls; ask for it by itself")
			continue
		case ask.Tool == ActComplete || ask.Tool == ActBlocked:
			bad = append(bad, where+ask.Tool+" ends the step and cannot be batched with tool calls")
			continue
		}
		if msg := ToolProblem(t, ask.Tool); msg != "" {
			bad = append(bad, where+msg)
			continue
		}
		x, _ := findTool(t, ask.Tool)
		if msg := inputProblem(x, ask.Input); msg != "" {
			bad = append(bad, where+msg)
			continue
		}
		key := ask.Tool + "\x00" + string(ask.Input)
		if j, dup := seen[key]; dup {
			bad = append(bad, fmt.Sprintf("%sthe same call as call %d of this step; ask for it once and use its result", where, j+1))
			continue
		}
		seen[key] = i
	}
	// The stuck-loop guard, for the batch as a whole: the same calls in the
	// same order as the steps before, with the same results, run no more.
	if len(bad) == 0 && len(asks) > 1 && repeatsBatch(t, asks) >= MaxRepeats {
		bad = append(bad, fmt.Sprintf("these exact calls already ran %d times in a row with the same results, so they were not run again. Go on with what they told you, or do something else", MaxRepeats))
	}
	return bad
}

// repeatsBatch counts how many steps in a row, ending with the one before
// this, asked for exactly these calls and got exactly the same results.
func repeatsBatch(t Task, asks []ToolAsk) (n int) {
	var first []string
	for i := len(t.Steps) - 2; i >= t.AttemptStart; i-- {
		s := t.Steps[i]
		if s.Refused != nil {
			continue
		}
		calls := s.Calls()
		if len(calls) != len(asks) {
			break
		}
		var got []string
		same := true
		for j, c := range calls {
			if c == nil || c.Result == nil || c.Verify || c.Tool != asks[j].Tool || string(c.Input) != string(asks[j].Input) {
				same = false
				break
			}
			got = append(got, fmt.Sprintf("%s/%d/%s/%d", c.Result.State, c.Result.ExitCode,
				strings.ReplaceAll(c.Result.Output, c.Result.CallID, ""), c.Result.OutputSize))
		}
		if !same {
			break
		}
		if first == nil {
			first = got
		} else if strings.Join(got, "\x00") != strings.Join(first, "\x00") {
			break
		}
		n++
	}
	return n
}

// frontier is the group of calls of a step that may move now: the first
// unfinished call, plus the unfinished read-only calls after it up to the
// next barrier. Finished calls in between (a denial, say) do not break the
// group. Indices are into Step.Calls.
func frontier(s Step) []int {
	calls := s.Calls()
	start := -1
	for i, c := range calls {
		if c != nil && c.State != CallFinished {
			start = i
			break
		}
	}
	if start < 0 {
		return nil
	}
	if !ParallelSafe(*calls[start]) {
		return []int{start}
	}
	group := []int{start}
	for i := start + 1; i < len(calls); i++ {
		c := calls[i]
		if c == nil {
			break // not requested yet; Next requests in order first
		}
		if c.State == CallFinished {
			continue
		}
		if !ParallelSafe(*c) {
			break
		}
		group = append(group, i)
	}
	return group
}

// StartedBatch is the calls of the current step that have started and not
// finished, when more than one may run at once: what the host should wait
// for together instead of one at a time. A barrier call is always alone in
// it, and a killed task's started calls are all in it, so stopping them
// does not leave one running while another is waited on.
func StartedBatch(t Task) []Call {
	s := last(&t)
	if s == nil {
		return nil
	}
	var out []Call
	for _, c := range s.Calls() {
		if c != nil && c.State == CallStarted {
			out = append(out, *c)
		}
	}
	if len(out) < 2 {
		return nil
	}
	if t.State == StateKilled {
		return out
	}
	// Only the frontier group may be running together; anything else started
	// is waited on by itself, in order.
	group := map[int]bool{}
	for _, i := range frontier(*s) {
		group[i] = true
	}
	var together []Call
	for i, c := range s.Calls() {
		if group[i] && c != nil && c.State == CallStarted {
			together = append(together, *c)
		}
	}
	if len(together) < 2 {
		return nil
	}
	return together
}

// CallIDAt is CallID for the index-th call of a step. Index 0 keeps the
// original form, so a call requested before batches existed — or a single
// call now — has the id it always had. The index is in the hash from 1 on,
// so the same tool with the same input twice in one step is two calls.
func CallIDAt(taskID string, step, attempt, index int, tool string, input []byte) string {
	if index == 0 {
		return CallID(taskID, step, attempt, tool, input)
	}
	return CallID(taskID, step, attempt, fmt.Sprintf("%s#%d", tool, index), input)
}
