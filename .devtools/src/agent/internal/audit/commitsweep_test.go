package audit

import (
	"testing"

	"github.com/acme/prompt-audit-template/internal/model"
)

// The commit is the only guaranteed delivery point for a prompt no hook
// delivered, and which adapters wait for it is a measured decision, not an
// incidental one.
//
// Codex belongs here because its hook is not trusted by default: measured on a
// real clone, all three Codex prompts of a session were ignored by the hook and
// only the first was ever recorded, rescued by a background pass that happened
// to still be running. Copilot does not belong here: its hook fires and its
// scanner is the expensive one, about 300 ms against 105 ms for Codex, 95 ms
// for Claude and 71 ms for Antigravity.
func TestCommitSweepsTheCheapAdaptersAndLeavesCopilotDetached(t *testing.T) {
	swept := map[string]bool{}
	for _, sweep := range commitTimeHistorySweeps() {
		if sweep.scan == nil {
			t.Fatalf("%s is listed for the commit with no scanner", sweep.tool)
		}
		if swept[sweep.tool] {
			t.Fatalf("%s is swept twice per commit", sweep.tool)
		}
		swept[sweep.tool] = true
	}
	for _, tool := range []string{
		model.ToolAntigravity,
		model.ToolCodex,
		model.ToolClaudeCode,
	} {
		if !swept[tool] {
			t.Errorf("%s prompts would miss the commit that produced them", tool)
		}
	}
	if swept[model.ToolCopilotCLI] {
		t.Error("Copilot is the expensive scanner and its hook works; it must stay detached")
	}
}
