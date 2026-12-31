package core

import (
	"encoding/json"
	"testing"
)

// file_write/file_edit are work-class: a helper needs the work grant
// (the default), a read-only helper does not hold them, and neither
// cards in the jail or trusted — scope/copy bound them like shell.
func TestFileWriteToolsGrantAndCards(t *testing.T) {
	helper := Task{Tier: TierHelpers, Spec: Spec{ParentID: "p", Capabilities: []string{ClassRead, ClassWork}}}
	for _, tool := range []string{"file_write", "file_edit"} {
		if why := ToolProblem(helper, tool); why != "" {
			t.Errorf("helper with work grant: %s refused: %s", tool, why)
		}
	}
	ro := helper
	ro.Spec.Capabilities = []string{ClassRead}
	for _, tool := range []string{"file_write", "file_edit"} {
		if why := ToolProblem(ro, tool); why == "" {
			t.Errorf("read-only helper holds %s", tool)
		}
	}
	// Own-copy helpers keep them: the copy machinery bounds the write.
	own := helper
	own.Spec.OwnCopy = true
	if why := ToolProblem(own, "file_write"); why != "" {
		t.Errorf("own-copy helper refused file_write: %s", why)
	}
	for _, sp := range []Spec{{Trusted: true}, {Sandboxed: true}, {}} {
		task := Task{Spec: sp, Ask: []string{ClassWork, AskMadeUp}}
		for _, tool := range []string{"file_write", "file_edit"} {
			if CallNeedsApproval(task, ToolRequested{Tool: tool, Class: ClassWork, Input: json.RawMessage(`{"path":"a.txt"}`)}) {
				t.Errorf("%+v: %s carded", sp, tool)
			}
		}
		// The name alone does not exempt: a spend-class claim still cards.
		if !CallNeedsApproval(task, ToolRequested{Tool: "file_write", Class: ClassSpend, Input: json.RawMessage(`{"path":"a.txt"}`)}) {
			t.Errorf("%+v: spend-class file_write did not card", sp)
		}
	}
}
