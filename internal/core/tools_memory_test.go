package core

import "testing"

// A brief's capability list must not lock an owner (or their full-access seat)
// out of their own memory, and retract is only for such a task.
func TestMemoryToolsForTrustedTask(t *testing.T) {
	trusted := Task{Profile: "ada", Tier: TierOrchestrator,
		Spec: Spec{Trusted: true, Capabilities: []string{"read", "work"}}}
	for _, tool := range []string{"recall", "remember", "retract", "restore"} {
		if why := ToolProblem(trusted, tool); why != "" {
			t.Errorf("trusted %s: %s", tool, why)
		}
	}
	plain := Task{Profile: "ada", Tier: TierOrchestrator,
		Spec: Spec{Capabilities: []string{"read", "work"}}}
	if why := ToolProblem(plain, "retract"); why == "" {
		t.Error("plain task may retract")
	}
	if why := ToolProblem(plain, "restore"); why == "" {
		t.Error("plain task may restore")
	}
	if why := ToolProblem(plain, "remember"); why == "" {
		t.Error("plain task without the memory capability may remember")
	}
	sandboxed := trusted
	sandboxed.Spec.Sandboxed = true
	if why := ToolProblem(sandboxed, "retract"); why == "" {
		t.Error("sandboxed task may retract")
	}
	if why := ToolProblem(sandboxed, "restore"); why == "" {
		t.Error("sandboxed task may restore")
	}
}
