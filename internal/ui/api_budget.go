package ui

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Panda-Taps-LLC/watchdeck/internal/manifest"
	"github.com/Panda-Taps-LLC/watchdeck/internal/money"
	"github.com/Panda-Taps-LLC/watchdeck/internal/policy"
	"github.com/Panda-Taps-LLC/watchdeck/internal/projectscope"
	"github.com/Panda-Taps-LLC/watchdeck/internal/rulebook"
)

// The spend budget's routes (Plan 11, R18; DESIGN section 21):
//
//	GET  /api/budget          the caps, the temporaries in force, today's
//	                          figure and whether every tool is watched
//	POST /api/budget          set a cap or the warning threshold, or remove
//	                          the budget
//	POST /api/budget/extend   raise the budget for one session
//	POST /api/budget/pause    pause the budget for every session, or resume
//
// They sit behind the guard like every /api/ route, and each write takes a
// one-use nonce of its own purpose, minted by GET /api/budget?nonce=1 (a
// GET without that flag mints none: Home polls this route for today's
// figure, and a poll must not use up the cap of live nonces and so evict
// the one the Rules page holds). A write goes through rulebook's Budget*
// functions, so it also resolves the inbox items it answers (R14), under
// the settings lock and then the policy file's lock (R26). The budget is
// the user file's: no route reads or writes a project's file, and nothing
// here writes a budget record. A project (?project=, else the dashboard's
// own) is read only for where the budget is checked, the same one on GET
// and on each write (budgetWatchOf).

// budgetJSON is GET /api/budget. The embedded BudgetStatus is the user
// file's budget (caps as micro-dollars and as decimal dollars, the warning
// percent, paused_until, the temporaries in force with their ids and
// sessions, and error when the file does not parse).
type budgetJSON struct {
	rulebook.BudgetStatus
	// Today is today's figure, null when there is none; TodayReason then
	// says why with one word: no_budget (nothing is counted until a budget
	// is set), no_transcripts (the dashboard was started with
	// --no-transcripts) or unavailable (the spend state could not be
	// used, or the policy file does not parse). "" when Today is set.
	Today       *todayJSON `json:"today"`
	TodayReason string     `json:"today_reason"`
	// AnyToolHook: a settings file Claude Code reads here registers the
	// hook for every tool, so the budget is checked on each call (R17).
	AnyToolHook bool `json:"any_tool_hook"`
	// Checked is where the budget is checked, one of rulebook's
	// BudgetChecked words (every_call, plugin, project_only, partial,
	// none), and PromptChecked whether a prompt is: the facts doctor's
	// budget line and the write warning read (R37).
	Checked       string `json:"checked"`
	PromptChecked bool   `json:"prompt_checked"`
	// File is the policy file a write changes, in display form (~/…).
	File string `json:"file"`
	// Nonce is a nonce for the budget writes and NonceTTLSeconds how long
	// it is good for, when the request asked for one with ?nonce=1; ""
	// and 0 otherwise.
	Nonce           string `json:"nonce"`
	NonceTTLSeconds int    `json:"nonce_ttl_seconds"`
}

// todayJSON is the day figure: what every session has cost on the local
// day Date at API list prices, each message once. Floor says why it is a
// floor, as cause words (never null); Incomplete that it may not cover
// every session yet. AsOf is when it was computed (RFC 3339, UTC).
type todayJSON struct {
	Date       string   `json:"date"`
	SpentMicro int64    `json:"spent_micro"`
	SpentUSD   string   `json:"spent_usd"`
	Floor      []string `json:"floor"`
	Incomplete bool     `json:"incomplete"`
	AsOf       string   `json:"as_of"`
}

// budgetSetBody is the POST /api/budget body. Session and Day are decimal
// dollar strings ("5", "2.50"); null or "off" removes that cap; absent
// keeps it. Warn is a whole percent from 1 to 99; null puts the default
// back; absent keeps it. Off true removes the budget and takes no other
// field. The three are raw so that absent, null and a value of the wrong
// type can be told apart: an amount is never read from a JSON number.
type budgetSetBody struct {
	Nonce   string          `json:"nonce"`
	Session json.RawMessage `json:"session,omitempty"`
	Day     json.RawMessage `json:"day,omitempty"`
	Warn    json.RawMessage `json:"warn,omitempty"`
	Off     *bool           `json:"off,omitempty"`
}

// budgetExtendBody is the POST /api/budget/extend body: the session and a
// decimal dollar string.
type budgetExtendBody struct {
	Nonce   string `json:"nonce"`
	Session string `json:"session"`
	Amount  string `json:"amount"`
}

// budgetPauseBody is the POST /api/budget/pause body: action pause with an
// optional for (rulebook.BudgetForSpecs; 1h when absent), or action resume.
type budgetPauseBody struct {
	Nonce  string `json:"nonce"`
	Action string `json:"action"`
	For    string `json:"for,omitempty"`
}

// budgetResult answers a budget write. Written and Backups are in display
// form; TemporaryIDs are the temporaries the write added and Resolved the
// inbox items it answered (none of the lists is ever null). Budget is the
// budget after the write. Warning is set when a budget is set and is not
// checked on every tool call and at each prompt: doctor's budget line in
// the dashboard's words (rulebook.BudgetWatchWarning, R37).
type budgetResult struct {
	Changed      bool                  `json:"changed"`
	Written      []string              `json:"written"`
	Backups      []string              `json:"backups"`
	TemporaryIDs []string              `json:"temporary_ids"`
	Resolved     []string              `json:"resolved"`
	Budget       rulebook.BudgetStatus `json:"budget"`
	AnyToolHook  bool                  `json:"any_tool_hook"`
	Warning      string                `json:"warning,omitempty"`
	Nonce        string                `json:"nonce"`
}

type budgetRouter interface{ budgetRoutes() []route }

func (s *Server) budgetRoutes() []route {
	return []route{
		{"GET /api/budget", http.HandlerFunc(s.handleBudgetGet)},
		{"POST /api/budget", http.HandlerFunc(s.handleBudgetSet)},
		{"POST /api/budget/extend", http.HandlerFunc(s.handleBudgetExtend)},
		{"POST /api/budget/pause", http.HandlerFunc(s.handleBudgetPause)},
	}
}

// budgetInput is the rulebook Input of the budget routes and of Home's
// actions on a budget item: user scope, with the server's clock and zone,
// the ones today's figure is computed by (budget_today.go) and the inbox
// is listed by (inboxItems). So a day item and the figure never disagree
// about the date, and an answer is stamped by the clock that listed the
// item it answers.
func (s *Server) budgetInput() rulebook.Input {
	return rulebook.Input{Paths: s.opts.Paths, Now: s.opts.Now(), Loc: s.opts.Local}
}

// budgetWatch is where the budget is checked for a session in one project:
// GET /api/budget's any_tool_hook, checked and prompt_checked, and the
// warning a budget write answers with.
type budgetWatch struct {
	AnyToolHook   bool
	Checked       string
	PromptChecked bool
	Warning       string
}

// budgetWatchOf works out budgetWatch for in.ProjectRoot. The GET and every
// budget write call it with the request's own project (s.rulebookInput: the
// ?project= it names, else the dashboard's), so the Rules page's state line
// and the toast after a change never say different things (R37).
func budgetWatchOf(in rulebook.Input) budgetWatch {
	cover := rulebook.BudgetCoverageAt(in.Paths, in.ProjectRoot)
	return budgetWatch{
		AnyToolHook:   rulebook.BudgetAnyToolHook(in),
		Checked:       cover.Checked(),
		PromptChecked: cover.PromptChecked(),
		Warning:       rulebook.BudgetWatchWarning(in),
	}
}

// budgetNonceParam is the query flag that asks GET /api/budget for a nonce.
const budgetNonceParam = "nonce"

// handleBudgetGet answers GET /api/budget[?project=][&nonce=1]. The
// project only widens where the hook for every tool is looked for (that
// project's settings files too). A nonce for the budget writes is minted
// only for nonce=1, which the Rules page's budget group sends (and again
// after a 403); any other value, and Home's poll for today's figure, which
// sends none, gets nonce "" and nonce_ttl_seconds 0 and leaves the live
// nonces alone.
func (s *Server) handleBudgetGet(w http.ResponseWriter, r *http.Request) {
	in, err := s.rulebookInput(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	watch := budgetWatchOf(in)
	out := budgetJSON{
		BudgetStatus:  rulebook.BudgetNow(in, s.opts.Now()),
		AnyToolHook:   watch.AnyToolHook,
		Checked:       watch.Checked,
		PromptChecked: watch.PromptChecked,
		File:          projectscope.Display(s.opts.Paths.OverridesFile(), s.opts.Paths.Home),
	}
	out.Today, out.TodayReason = s.todayFigure(out.Set)
	if out.Error != "" && out.TodayReason == todayNoBudget { // the file does not parse: whether there is a budget is not known
		out.TodayReason = todayUnavailable
	}
	if r.URL.Query().Get(budgetNonceParam) == "1" {
		if out.Nonce, err = s.issueNonce(purposeBudget); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out.NonceTTLSeconds = int(nonceTTL / time.Second)
	}
	writeJSON(w, http.StatusOK, out)
}

const (
	budgetAmountRule = `must be a dollar amount as a string, such as "5" or "2.50", or "off"`
	budgetWarnRule   = "warn must be a whole percent from 1 to 99, or null for the default"
	budgetOffWord    = "off"
)

// budgetAmount reads one cap of a set body: nil for absent (keep), a
// pointer to 0 for null or "off" (remove), else the amount in
// micro-dollars from money.ParseUSD. Anything that is not a JSON string
// or null (a number above all) is refused; the error names the field and
// the rule, never the value.
func budgetAmount(field string, raw json.RawMessage) (*int64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	var zero int64
	if string(raw) == "null" {
		return &zero, nil
	}
	if raw[0] != '"' {
		return nil, errors.New(field + " " + budgetAmountRule)
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil, errors.New(field + " " + budgetAmountRule)
	}
	if text == budgetOffWord {
		return &zero, nil
	}
	micro, err := money.ParseUSD(text)
	if err != nil {
		return nil, errors.New(field + ": " + err.Error())
	}
	return &micro, nil
}

// budgetWarn reads the warn field: nil for absent, a pointer to 0 for null
// (the default), else a whole percent from 1 to 99 written as plain digits.
func budgetWarn(raw json.RawMessage) (*int, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, nil
	}
	var zero int
	if string(raw) == "null" {
		return &zero, nil
	}
	if len(raw) > 2 {
		return nil, errors.New(budgetWarnRule)
	}
	n, err := strconv.Atoi(string(raw))
	if err != nil || n < 1 || n > 99 || raw[0] == '+' || raw[0] == '-' {
		return nil, errors.New(budgetWarnRule)
	}
	return &n, nil
}

// handleBudgetSet answers POST /api/budget: set any of session, day and
// warn (rulebook.BudgetSet), or remove the budget with off (BudgetOff).
// The body's shape and every amount are checked before the nonce is spent
// (400 leaves it usable); a stale nonce is 403; every answer after the
// spend carries a fresh one. A set that would leave no cap is a 400.
func (s *Server) handleBudgetSet(w http.ResponseWriter, r *http.Request) {
	var body budgetSetBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.Nonce == "" {
		writeError(w, http.StatusBadRequest, "nonce is required: GET /api/budget?nonce=1 first")
		return
	}
	var patch policy.BudgetPatch
	var err error
	if patch.Session, err = budgetAmount("session", body.Session); err == nil {
		if patch.Day, err = budgetAmount("day", body.Day); err == nil {
			patch.Warn, err = budgetWarn(body.Warn)
		}
	}
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	named := patch.Session != nil || patch.Day != nil || patch.Warn != nil
	off := body.Off != nil && *body.Off
	switch {
	case off && named:
		writeError(w, http.StatusBadRequest, "off removes the budget and takes no session, day or warn")
		return
	case !off && !named:
		writeError(w, http.StatusBadRequest, "one of session, day, warn, or off true")
		return
	}
	s.budgetWrite(w, r, body.Nonce, func(in rulebook.Input) (rulebook.BudgetResult, error) {
		if off {
			return rulebook.BudgetOff(in)
		}
		return rulebook.BudgetSet(in, patch)
	})
}

// handleBudgetExtend answers POST /api/budget/extend: one extra for one
// session (rulebook.BudgetExtend). The session id and the amount are
// checked before the nonce is spent. No budget to extend is a 409.
func (s *Server) handleBudgetExtend(w http.ResponseWriter, r *http.Request) {
	var body budgetExtendBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.Nonce == "" {
		writeError(w, http.StatusBadRequest, "nonce is required: GET /api/budget?nonce=1 first")
		return
	}
	if !manifest.ValidSessionID(body.Session) {
		writeError(w, http.StatusBadRequest, "session must be a session id")
		return
	}
	micro, err := money.ParseUSD(body.Amount)
	if err != nil {
		writeError(w, http.StatusBadRequest, "amount: "+err.Error())
		return
	}
	s.budgetWrite(w, r, body.Nonce, func(in rulebook.Input) (rulebook.BudgetResult, error) {
		return rulebook.BudgetExtend(in, body.Session, micro)
	})
}

// handleBudgetPause answers POST /api/budget/pause: action pause for 1h
// or 8h (rulebook.BudgetPause; a budget pause is for every session), or
// action resume (BudgetResume). No budget to pause is a 409.
func (s *Server) handleBudgetPause(w http.ResponseWriter, r *http.Request) {
	var body budgetPauseBody
	if !readJSON(w, r, &body) {
		return
	}
	if body.Nonce == "" {
		writeError(w, http.StatusBadRequest, "nonce is required: GET /api/budget?nonce=1 first")
		return
	}
	var d time.Duration
	switch body.Action {
	case "pause":
		var err error
		if d, err = rulebook.BudgetFor(body.For); err != nil {
			writeError(w, http.StatusBadRequest, "for must be "+rulebook.BudgetForSpecs)
			return
		}
	case "resume":
		if body.For != "" {
			writeError(w, http.StatusBadRequest, "for is for pause only")
			return
		}
	default:
		writeError(w, http.StatusBadRequest, "action must be pause or resume")
		return
	}
	s.budgetWrite(w, r, body.Nonce, func(in rulebook.Input) (rulebook.BudgetResult, error) {
		if body.Action == "resume" {
			return rulebook.BudgetResume(in)
		}
		return rulebook.BudgetPause(in, d)
	})
}

// budgetWrite spends the nonce, runs act under the server's edit mutex and
// answers with a budgetResult or the error's status (budgetFail). A
// ?project= the dashboard does not know is a 400 before the nonce is spent.
// The project is read only for where the budget is checked (budgetWatchOf,
// as GET /api/budget reads it): act always gets budgetInput, the user
// file's scope.
func (s *Server) budgetWrite(w http.ResponseWriter, r *http.Request, nonce string, act func(rulebook.Input) (rulebook.BudgetResult, error)) {
	at, err := s.rulebookInput(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	fresh, ok := s.spendAndRenew(w, nonce, purposeBudget)
	if !ok {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	in := s.budgetInput()
	res, err := act(in)
	if err != nil {
		budgetFail(w, err, fresh)
		return
	}
	out := s.budgetResultOf(in, res)
	watch := budgetWatchOf(at)
	out.AnyToolHook, out.Warning = watch.AnyToolHook, watch.Warning
	out.Nonce = fresh
	writeJSON(w, http.StatusOK, out)
}

// budgetResultOf is res for the page: the policy file and its backup in
// display form, never-null lists and the budget as it is now. Where the
// budget is checked (AnyToolHook, Warning) is the caller's to fill, for the
// request's project (budgetWatchOf).
func (s *Server) budgetResultOf(in rulebook.Input, res rulebook.BudgetResult) budgetResult {
	home := s.opts.Paths.Home
	out := budgetResult{
		Changed: res.Write.Changed, Written: []string{}, Backups: []string{},
		TemporaryIDs: res.TemporaryIDs, Resolved: res.Resolved,
		Budget: rulebook.BudgetNow(in, s.opts.Now()),
	}
	if res.Write.Changed {
		out.Written = append(out.Written, projectscope.Display(in.Paths.OverridesFile(), home))
	}
	if res.Write.Backup != "" {
		out.Backups = append(out.Backups, projectscope.Display(res.Write.Backup, home))
	}
	if out.TemporaryIDs == nil {
		out.TemporaryIDs = []string{}
	}
	if out.Resolved == nil {
		out.Resolved = []string{}
	}
	return out
}

// budgetStatusOf maps a budget write's error to its status: no budget to
// extend or pause is a 409 (the page's view is stale), an amount, a
// session, a pause length or a set that leaves no cap is a 400, and the
// rest is writeStatus (either lock held elsewhere is a 409 with its fixed
// message). The policy errors' texts are fixed and hold no value.
func budgetStatusOf(err error) (int, string) {
	switch {
	case lockBusy(err):
		return writeStatus(err)
	case errors.Is(err, policy.ErrNoBudget):
		return http.StatusConflict, err.Error()
	case errors.Is(err, policy.ErrBudgetNoCap), errors.Is(err, policy.ErrBudgetSession),
		errors.Is(err, policy.ErrBudgetAmount), errors.Is(err, policy.ErrBudgetPauseFor):
		return http.StatusBadRequest, err.Error()
	}
	return writeStatus(err)
}

// budgetFail writes err with budgetStatusOf's status and the fresh nonce.
func budgetFail(w http.ResponseWriter, err error, fresh string) {
	code, msg := budgetStatusOf(err)
	writeJSON(w, code, writeErrBody{Error: msg, Nonce: fresh})
}
