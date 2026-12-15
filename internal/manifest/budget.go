package manifest

import (
	"errors"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"

	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
)

// Spend budget (Plan 11). The budget: block of a version 2 policy file caps
// what a session, and a day, may spend at API list prices:
//
//	budget:
//	  session: 5.00   # optional
//	  day: 20         # optional; at least one of the two
//	  warn: 80        # optional, percent 1..99, default 80
//
// An amount is a plain decimal number of dollars with at most four
// decimals, from 0.0001 to 100000 (money.ParseUSD). It is read as the text
// in the file, never through a float: an exponent, a sign, a hexadecimal or
// octal spelling, a digit separator, a quoted string and a tagged value are
// all refused. In the user file a block with neither cap is invalid; no
// block means no budget (there is no "off" key).
//
// The parser accepts the same block in a project file, and there a block
// without a cap (only warn, or nothing) parses too: which keys apply in a
// project is internal/policy's decision (a project may only lower the
// session cap of a person who has a budget; its day and warn are ignored
// and reported), so a block of ignored keys never makes the rest of the
// project file invalid.

// Budget is a parsed budget: block. A zero cap means that cap is not set.
type Budget struct {
	SessionMicro int64 // micro-dollars one session may spend; 0 = no session cap
	DayMicro     int64 // micro-dollars one local day may spend; 0 = no day cap
	WarnPercent  int   // 1..99; 0 = not written (DefaultBudgetWarn applies)
}

// DefaultBudgetWarn is the warning threshold, in percent of a cap, when the
// file gives none.
const DefaultBudgetWarn = 80

const (
	budgetNeedsCap = "budget: needs session or day (a dollar amount each; remove the block for no budget)"
	budgetWarnRule = "must be a whole percent from 1 to 99"
	budgetUSDRule  = "must be " + money.USDRule
)

// WarnPerMille is the warning threshold in thousandths of a cap: the
// written percent, or the default.
func (b Budget) WarnPerMille() int {
	if b.WarnPercent == 0 {
		return DefaultBudgetWarn * 10
	}
	return b.WarnPercent * 10
}

// Validate reports whether b is a block the parser would accept in the
// user file: at least one cap, each set cap an amount money.ParseUSD can
// return, the warning percent absent or 1..99. Errors name the field and
// the rule only.
func (b Budget) Validate() error { return b.validate(false) }

// ValidateProject is Validate for a project's .watchdeck.yaml, where the
// parser accepts a block without a cap (convertBudget): every value is
// checked the same way.
func (b Budget) ValidateProject() error { return b.validate(true) }

func (b Budget) validate(project bool) error {
	if b.SessionMicro != 0 && !money.ValidUSD(b.SessionMicro) {
		return errors.New("budget.session: " + budgetUSDRule)
	}
	if b.DayMicro != 0 && !money.ValidUSD(b.DayMicro) {
		return errors.New("budget.day: " + budgetUSDRule)
	}
	if b.WarnPercent != 0 && (b.WarnPercent < 1 || b.WarnPercent > 99) {
		return errors.New("budget.warn: " + budgetWarnRule)
	}
	if !project && b.SessionMicro == 0 && b.DayMicro == 0 {
		return errors.New(budgetNeedsCap)
	}
	return nil
}

func (b *Budget) clone() *Budget {
	if b == nil {
		return nil
	}
	c := *b
	return &c
}

// rawNumber is a YAML value kept as the text in the file. The decoder hands
// UnmarshalYAML the node itself, so "5.00", "5.0e0" and "0x5" stay apart
// (decoded through `any` or a string they would all be the float or
// integer 5). set is false for an absent key and for null; plain is true
// only for an untagged, unquoted decimal integer or float token (the
// decoder resolves an alias first, so an alias to such a token is one too).
type rawNumber struct {
	set   bool
	plain bool
	float bool
	text  string
}

// UnmarshalYAML records the node. It never fails: the converters report a
// bad value with the field's own value-free error.
func (n *rawNumber) UnmarshalYAML(node ast.Node) error {
	n.set = true
	if node == nil {
		return nil
	}
	tk := node.GetToken()
	if tk == nil {
		return nil
	}
	switch {
	case node.Type() == ast.IntegerType && tk.Type == token.IntegerType:
		n.plain, n.text = true, tk.Value
	case node.Type() == ast.FloatType && tk.Type == token.FloatType:
		n.plain, n.float, n.text = true, true, tk.Value
	}
	return nil
}

// usd is the amount n holds; ok is false for anything money.ParseUSD
// refuses and for a value that is not a plain number.
func (n rawNumber) usd() (micro int64, ok bool) {
	if !n.plain {
		return 0, false
	}
	micro, err := money.ParseUSD(n.text)
	return micro, err == nil
}

type rawBudget struct {
	Session rawNumber `yaml:"session"`
	Day     rawNumber `yaml:"day"`
	Warn    rawNumber `yaml:"warn"`
}

// convertBudget validates the budget: block; nil for no block. project
// drops the needs-a-cap rule (see the file comment); every value is still
// checked.
func convertBudget(r *rawBudget, project bool) (*Budget, error) {
	if r == nil {
		return nil, nil
	}
	var b Budget
	var ok bool
	if r.Session.set {
		if b.SessionMicro, ok = r.Session.usd(); !ok {
			return nil, errors.New("budget.session: " + budgetUSDRule)
		}
	}
	if r.Day.set {
		if b.DayMicro, ok = r.Day.usd(); !ok {
			return nil, errors.New("budget.day: " + budgetUSDRule)
		}
	}
	if r.Warn.set {
		// one or two digits, no leading zero: 1..99
		t := r.Warn.text
		if !r.Warn.plain || r.Warn.float || len(t) < 1 || len(t) > 2 || t[0] < '1' || t[0] > '9' || (len(t) == 2 && (t[1] < '0' || t[1] > '9')) {
			return nil, errors.New("budget.warn: " + budgetWarnRule)
		}
		b.WarnPercent = int(t[0] - '0')
		if len(t) == 2 {
			b.WarnPercent = b.WarnPercent*10 + int(t[1]-'0')
		}
	}
	if !project && b.SessionMicro == 0 && b.DayMicro == 0 {
		return nil, errors.New(budgetNeedsCap)
	}
	return &b, nil
}
