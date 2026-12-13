package tally

import "encoding/json"

// A model-calls record is the file
// <session id>/subagents/model-calls/calls.jsonl.record, where Claude Code
// writes the model calls that are not assistant rows of the session: a
// compaction's own call is there and nowhere else (capture of 2026-12-13,
// Claude Code 2.1.346; fixture b1-fork-compact). One call is three rows
// chained by parentUuid:
//
//	{"type":"attachment","uuid":A,"attachment":{"type":"model_call","sent":{"model":M}}}
//	{"type":"user","uuid":B,"parentUuid":A,...}
//	{"type":"attachment","uuid":C,"parentUuid":B,"attachment":{"type":"model_call","came":{"requestId":R,"isAborted":false,"usage":{...}}}}
//
// The "came" row has the tokens and no model; the model is on the "sent"
// row its parent chain leads to.
//
// Only a manual compaction (source "compact") has been captured. A call of
// any other source is counted the same way: it is a model call with its own
// tokens. Whether Claude Code writes other sources there, and whether any of
// them is also an assistant row of the session, is not verified.

// MaxOpenCalls bounds the rows a Calls remembers, MaxCallChain the parent
// links followed from a "came" row to its "sent" row (two in the capture).
const (
	MaxOpenCalls = 64
	MaxCallChain = 8

	maxCallID    = 64  // a uuid is 36 bytes; a longer one is not remembered
	maxCallModel = 256 // a longer model id is not remembered
)

// Calls is the pairing state of one model-calls record: the rows already
// read that a later "came" row may reach. It is small and plain data, so a
// reader that resumes the file at an offset stores it beside that offset
// (as it stores the file's MsgUsage). The zero value is ready to use.
type Calls struct {
	Open []CallRow `json:"open,omitempty"` // oldest first, at most MaxOpenCalls
}

// Clone returns a copy that shares no memory with c: Line appends to Open
// in place, so a reader that works on a copy and commits on success clones
// first.
func (c Calls) Clone() Calls {
	return Calls{Open: append([]CallRow(nil), c.Open...)}
}

// CallRow is one remembered row: its uuid, its parent's, and the model when
// it is a "sent" row.
type CallRow struct {
	UUID   string `json:"uuid"`
	Parent string `json:"parent,omitempty"`
	Model  string `json:"model,omitempty"`
}

type callLine struct {
	UUID       json.RawMessage `json:"uuid"`
	ParentUUID json.RawMessage `json:"parentUuid"`
	Attachment json.RawMessage `json:"attachment"`
}

type callAttachment struct {
	Type string          `json:"type"`
	Sent json.RawMessage `json:"sent"`
	Came json.RawMessage `json:"came"`
}

type callSent struct {
	Model json.RawMessage `json:"model"`
}

type callCame struct {
	RequestID json.RawMessage `json:"requestId"`
	IsAborted json.RawMessage `json:"isAborted"`
	Usage     json.RawMessage `json:"usage"`
}

// Line reads one line of a model-calls record. Every line must be given,
// in file order: a row without tokens may be the link from a later "came"
// row to its model. A "came" row with a usage block yields Count and a
// MsgUsage whose ID is the call's request id, to be passed to Add with the
// record's own last (so a call is counted once per request id, by the rule
// that counts a message once per message id).
//
// Known limit: like that rule, this one compares a row only with the row
// before it. The "came" rows of one request are counted once while they
// follow each other; a request id that comes back after another request's
// "came" row is counted again, in full, and nothing marks the total (the
// error is an over-count). The one capture has a single call, so whether
// Claude Code ever writes a request twice is not known either way.
// TestCallsRequestRepeatedAfterAnother pins the behaviour.
//
// A "came" row is a Skip, which makes the totals a floor, when it has no
// usage block, is aborted, has no request id, has a usage block that cannot
// be read, or when no "sent" row with a model is found within MaxCallChain
// parent links among the MaxOpenCalls rows remembered. A line that is not a
// JSON object is a BadLine.
func (c *Calls) Line(line []byte) (MsgUsage, Result) {
	var l callLine
	if json.Unmarshal(line, &l) != nil {
		return MsgUsage{}, BadLine
	}
	uuid, parent := str(l.UUID), str(l.ParentUUID)
	var a callAttachment
	if hasJSON(l.Attachment) && (json.Unmarshal(l.Attachment, &a) != nil || a.Type != "model_call") {
		a = callAttachment{}
	}
	model := ""
	if hasJSON(a.Sent) {
		var s callSent
		if json.Unmarshal(a.Sent, &s) == nil {
			model = str(s.Model)
		}
	}
	c.remember(uuid, parent, model)
	if !hasJSON(a.Came) {
		return MsgUsage{}, None
	}
	var came callCame
	if json.Unmarshal(a.Came, &came) != nil || !hasJSON(came.Usage) {
		return MsgUsage{}, Skip
	}
	if hasJSON(came.IsAborted) {
		var aborted bool
		if json.Unmarshal(came.IsAborted, &aborted) != nil || aborted {
			return MsgUsage{}, Skip
		}
	}
	if model == "" {
		model = c.model(parent)
	}
	if model == "" {
		return MsgUsage{}, Skip
	}
	if model == "<synthetic>" {
		return MsgUsage{}, None
	}
	cur, ok := decode(str(came.RequestID), model, came.Usage)
	if !ok {
		return MsgUsage{}, Skip
	}
	return cur, Count
}

// remember keeps a row for later lookups, dropping the oldest at the bound.
func (c *Calls) remember(uuid, parent, model string) {
	if uuid == "" || len(uuid) > maxCallID {
		return
	}
	if len(parent) > maxCallID {
		parent = ""
	}
	if len(model) > maxCallModel {
		model = ""
	}
	if len(c.Open) >= MaxOpenCalls {
		c.Open = append(c.Open[:0], c.Open[len(c.Open)-MaxOpenCalls+1:]...)
	}
	c.Open = append(c.Open, CallRow{UUID: uuid, Parent: parent, Model: model})
}

// model follows parent links from uuid and returns the first model found.
func (c *Calls) model(uuid string) string {
	for hop := 0; hop < MaxCallChain && uuid != ""; hop++ {
		next := ""
		found := false
		for i := len(c.Open) - 1; i >= 0; i-- { // the newest row of that uuid
			if r := &c.Open[i]; r.UUID == uuid {
				if r.Model != "" {
					return r.Model
				}
				next, found = r.Parent, true
				break
			}
		}
		if !found {
			return ""
		}
		uuid = next
	}
	return ""
}
