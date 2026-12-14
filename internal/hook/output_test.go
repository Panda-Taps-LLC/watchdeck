package hook

import (
	"encoding/json"
	"testing"
)

// TestOutputShapes pins the bytes of the hook's answers. The fields the
// spend budget added (Plan 11) are left out when unset, so every answer
// that existed before them is unchanged; the budget's own answers are the
// shapes captured from Claude Code 2.1.346.
func TestOutputShapes(t *testing.T) {
	no := false
	for _, c := range []struct {
		name string
		out  *Output
		want string
	}{
		{"ask", ask("r", nil, ""),
			`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"r"}}`},
		{"rewrite", ask("r", map[string]any{"command": "c"}, "ctx"),
			`{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"r","updatedInput":{"command":"c"},"additionalContext":"ctx"}}`},
		{"post", &Output{HookSpecificOutput: Specific{HookEventName: EventPostToolUse, AdditionalContext: "ctx"}},
			`{"hookSpecificOutput":{"hookEventName":"PostToolUse","additionalContext":"ctx"}}`},
		{"stop", &Output{Continue: &no, StopReason: "s", HookSpecificOutput: Specific{HookEventName: "PreToolUse", PermissionDecision: Deny, PermissionDecisionReason: "r"}},
			`{"continue":false,"stopReason":"s","hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":"r"}}`},
		{"warning alone", &Output{SystemMessage: "m"}, `{"systemMessage":"m"}`},
		{"warning beside an ask", func() *Output { o := *ask("r", nil, ""); o.SystemMessage = "m"; return &o }(),
			`{"systemMessage":"m","hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask","permissionDecisionReason":"r"}}`},
		{"blocked prompt", &Output{Decision: "block", Reason: "r"}, `{"decision":"block","reason":"r"}`},
	} {
		b, err := json.Marshal(c.out)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if string(b) != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, b, c.want)
		}
	}
}
