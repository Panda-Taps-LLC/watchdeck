package activity

import (
	"errors"
	"strings"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
)

// The budget record (Plan 11): one line of kind budget each time the spend
// budget warns, stops a session, or cannot count. It holds the base fields
// every hook record has (ids, transcript path, working directory,
// permission mode) and six of its own: event, scope, spent_micro,
// cap_micro, floor and temporary. A record about a tool call also holds
// the tool's name (tool_name), which is how a tool stop is told from a
// prompt block: a prompt has none. It never holds a command, a prompt, a
// tool's input, a reason or a rule: nothing a model wrote. A stop is this
// record alone, not a decision record as well.

// Budget events (Record.Event).
const (
	BudgetWarn    = "warn"    // the spend passed the warning threshold of a cap
	BudgetStop    = "stop"    // the spend reached a cap; the call was refused and the turn ended
	BudgetUnknown = "unknown" // the spend could not be counted, or is only a floor
)

// Budget scopes (Record.Scope): which cap the record concerns.
const (
	ScopeSession = "session"
	ScopeDay     = "day"
)

// Bounds of Record.Floor: at most MaxFloorWords cause words of at most
// MaxFloorWord bytes each.
const (
	MaxFloorWords = 8
	MaxFloorWord  = 32
)

// MaxBudgetTool is the longest Record.ToolName a budget record carries,
// in bytes.
const MaxBudgetTool = 256

// BudgetToolOther is the name BudgetTool gives a tool whose own name a
// budget record cannot carry.
const BudgetToolOther = "other"

// BudgetTool is Record.ToolName for a budget record about a call to the
// tool name: name itself when ValidBudget accepts it, BudgetToolOther when
// it does not (too long, or a character outside the rule), and "" for ""
// (a prompt, which has no tool). The hook passes its input's tool_name
// through this, so an odd name never costs a stop its record.
func BudgetTool(name string) string {
	if name == "" || validBudgetTool(name) {
		return name
	}
	return BudgetToolOther
}

// validBudgetTool reports whether s is a tool's name as a budget record
// carries it: 1 to MaxBudgetTool bytes of ASCII letters, digits, '_', '-'
// and '.' (Bash, Task, mcp__github__create_issue). No '*' or '?': a name,
// not a pattern.
func validBudgetTool(s string) bool {
	if s == "" || len(s) > MaxBudgetTool {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
			return false
		}
	}
	return true
}

// ValidBudget reports whether r is a budget record as this package writes
// one. Append calls it before writing; a reader that shows budget records
// (the inbox, the CLI) calls it on each line it read, because Read returns
// any line with a kind. The rules:
//
//   - Kind is budget; Event is warn, stop or unknown.
//   - A warn or a stop names its Scope (session or day), has a CapMicro
//     above zero and a SpentMicro of zero or more. An unknown may leave
//     the scope and both amounts empty; what it has must still be a scope
//     word and amounts of zero or more.
//   - SessionID, when present, is a session id (manifest.ValidSessionID);
//     scope session needs one.
//   - Floor is empty or cause words: one to MaxFloorWords words of ASCII
//     letters, digits, '_' and '-', each at most MaxFloorWord bytes,
//     separated by one space or one comma. So it cannot be a path, a
//     command or a sentence with punctuation.
//   - Temporary is empty or temporary ids (manifest.ValidTemporaryID),
//     ascending without repeats, joined by commas.
//   - Decision, Shadow and Would are empty, except in shadow mode: Shadow
//     is true on anything recorded there, and a stop that shadow mode only
//     observed has Decision DecisionShadow and Would "deny", both or
//     neither.
//   - ToolName is empty (a prompt) or a tool's name: at most MaxBudgetTool
//     bytes of ASCII letters, digits, '_', '-' and '.', so never a
//     pattern, a path, a command or a tool's input. BudgetTool makes one
//     from any name.
//   - Every other field that is not a base field is empty: Command, Argv0,
//     Reason, Rewritten, Confidence, Skills, Ungranted, Ignored, the run
//     fields, Skill, ToolInput, Subject, Enforcement, Rules, Target,
//     WouldReason and JoinedBy.
//
// The errors name a field and never a value from the record.
func ValidBudget(r Record) error {
	if r.Kind != KindBudget {
		return errors.New("activity: not a budget record")
	}
	switch r.Event {
	case BudgetWarn, BudgetStop:
		if r.Scope != ScopeSession && r.Scope != ScopeDay {
			return errors.New("activity: budget record: scope must be session or day")
		}
		if r.CapMicro <= 0 {
			return errors.New("activity: budget record: cap_micro must be above zero for a warn or a stop")
		}
	case BudgetUnknown:
		if r.Scope != "" && r.Scope != ScopeSession && r.Scope != ScopeDay {
			return errors.New("activity: budget record: scope must be session, day or empty")
		}
		if r.CapMicro < 0 {
			return errors.New("activity: budget record: cap_micro must not be negative")
		}
	default:
		return errors.New("activity: budget record: event must be warn, stop or unknown")
	}
	if r.SpentMicro < 0 {
		return errors.New("activity: budget record: spent_micro must not be negative")
	}
	if r.SessionID == "" {
		if r.Scope == ScopeSession {
			return errors.New("activity: budget record: scope session needs a session_id")
		}
	} else if !manifest.ValidSessionID(r.SessionID) {
		return errors.New("activity: budget record: session_id is not a session id")
	}
	if !validFloor(r.Floor) {
		return errors.New("activity: budget record: floor must be cause words (letters, digits, '_', '-')")
	}
	if !validTemporaryList(r.Temporary) {
		return errors.New("activity: budget record: temporary must be temporary ids, ascending, comma-joined")
	}
	switch {
	case r.Decision == "" && r.Would == "":
		// the usual record; Shadow may be set on a warn or an unknown
		if r.Shadow && r.Event == BudgetStop {
			return errors.New("activity: budget record: a stop observed in shadow mode has decision shadow and would deny")
		}
	case r.Decision == DecisionShadow && r.Would == "deny" && r.Shadow && r.Event == BudgetStop:
		// shadow mode observed a stop and printed nothing
	default:
		return errors.New("activity: budget record: decision and would are only for a stop observed in shadow mode")
	}
	if r.ToolName != "" && !validBudgetTool(r.ToolName) {
		return errors.New("activity: budget record: tool_name must be a tool's name (letters, digits, '_', '-', '.')")
	}
	if field := budgetForeignField(r); field != "" {
		return errors.New("activity: budget record: " + field + " must be empty")
	}
	return nil
}

// budgetForeignField names the first field set on r that a budget record
// never carries, or "".
func budgetForeignField(r Record) string {
	switch {
	case r.Command != "":
		return "command"
	case r.Argv0 != "":
		return "argv0"
	case r.Reason != "":
		return "reason"
	case r.Rewritten != "":
		return "rewritten"
	case r.Confidence != "":
		return "confidence"
	case len(r.Skills) != 0:
		return "skills"
	case len(r.Ungranted) != 0:
		return "ungranted"
	case len(r.Ignored) != 0:
		return "ignored"
	case r.Exit != nil:
		return "exit"
	case r.Outcome != "":
		return "outcome"
	case r.DurationMS != 0:
		return "duration_ms"
	case r.ProfileHash != "":
		return "profile_hash"
	case r.Backend != "":
		return "backend"
	case r.Effective != nil:
		return "effective"
	case len(r.Warnings) != 0:
		return "warnings"
	case len(r.Hints) != 0:
		return "hints"
	case r.Error != "":
		return "error"
	case r.Skill != "":
		return "skill"
	case len(r.ToolInput) != 0:
		return "tool_input"
	case r.Subject != nil:
		return "subject"
	case r.Enforcement != "":
		return "enforcement"
	case len(r.Rules) != 0:
		return "rules"
	case r.Target != "":
		return "target"
	case r.WouldReason != "":
		return "would_reason"
	case r.JoinedBy != "":
		return "joined_by"
	}
	return ""
}

// validFloor reports whether s is empty or cause words (ValidBudget).
func validFloor(s string) bool {
	if s == "" {
		return true
	}
	words, n := 1, 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
			if n++; n > MaxFloorWord {
				return false
			}
		case c == ' ' || c == ',':
			// one separator, between two words
			if n == 0 || i == len(s)-1 {
				return false
			}
			if words++; words > MaxFloorWords {
				return false
			}
			n = 0
		default:
			return false
		}
	}
	return n > 0
}

// validTemporaryList reports whether s is empty or temporary ids in
// ascending order without repeats, joined by commas.
func validTemporaryList(s string) bool {
	if s == "" {
		return true
	}
	prev := ""
	for _, id := range strings.Split(s, ",") {
		if !manifest.ValidTemporaryID(id) || id <= prev {
			return false
		}
		prev = id
	}
	return true
}

// JoinTemporary is Record.Temporary for ids already sorted (as
// policy.BudgetView.Temporary is): the ids joined by commas.
func JoinTemporary(ids []string) string { return strings.Join(ids, ",") }
