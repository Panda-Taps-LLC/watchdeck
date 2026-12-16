# Fixture b1-fork-compact: a forked session and a manual compaction

A reduced, scrubbed copy of a real capture taken 2026-12-13 UTC with Claude Code 2.1.346 (`claude-haiku-5-5`, headless, a temp project).
Two sessions in one project dir: a parent, and a fork of it (`--resume <id> --fork-session`) that was then compacted by hand (`/compact`) and used once more.

It exists for the token counting (`internal/tally`, `internal/sessionindex`): the usage blocks and the `cost-state` rows are the capture's own numbers, so the counting can be checked against Claude Code's figure.

## What was changed

- Session ids, message ids, tool-use ids and request ids are fake (`11111111-…`, `22222222-…`, `msg_b1_NN`, `toolu_b1_NN`, `req_b1_NN`).
- Every text is replaced by `(reduced)`; the four Bash commands are `echo one`, `echo two`, `echo fork`, `echo after`.
- The project is `/Users/you/proj`.
- Rows the counting does not read were dropped, so some `parentUuid` values name rows that are not in the file. The row uuids that remain are random values that name nothing outside these files.
- Kept as captured: every `usage` block, every `cost-state` row, the row order, the timestamps, and the three rows of the model-calls record with their `uuid` and `parentUuid` links.

## Files (under `projects/-Users-you-proj/`)

| file | what |
|---|---|
| `11111111-1111-4111-8111-111111111111.jsonl` | the parent: two messages (`msg_b1_01`, `msg_b1_02`), then its `cost-state` |
| `22222222-2222-4222-8222-222222222222.jsonl` | the fork: the parent's two messages copied with the same message ids, usage and timestamps; two of its own (`msg_b1_03` written as two rows, `msg_b1_04`); a `cost-state`; the compaction (`compact_boundary`, an `isCompactSummary` row); a `cost-state`; two more messages (`msg_b1_05`, `msg_b1_06`); the last `cost-state` |
| `22222222-2222-4222-8222-222222222222/subagents/model-calls/calls.jsonl.record` | the compaction's own model call, which is not an assistant row anywhere |

## The model-calls record

Three rows, chained by `parentUuid`:

1. an `attachment` row of type `model_call`, `source: "compact"`, with `sent.model`;
2. a `user` row whose parent is row 1;
3. an `attachment` row of type `model_call` whose parent is row 2, with `came.requestId`, `came.isAborted`, `came.usage`. It carries no model: the model is row 1's.

Only `source: "compact"` from a manual `/compact` was captured. An automatic compaction and other `source` values were not.

The record holds one call, so it does not show whether a request id can appear a second time after another request's row. The counting takes one count per request id only while that request's `came` rows follow each other; a request id that came back later would be counted again in full (an over-count that nothing marks). This is a known limit, pinned by `TestCallsRequestRepeatedAfterAnother`.

## Expected numbers (input / output / cache read / cache creation)

- Parent, each message id once: 4 / 144 / 32,961 / 11,875 (all one-hour writes). Its `cost-state`: the same four numbers, 0.00277701 USD.
- Fork, assistant rows, each message id once: 12 / 514 / 120,912 / 27,892 (all one-hour writes).
- The compaction call: 5,002 / 1,519 / 25,606 / 294 (five-minute writes).
- Fork with the call: 5,014 / 2,033 / 146,518 / 28,186 (294 five-minute, 27,892 one-hour). The fork's last `cost-state`: the same numbers, 0.00859823 USD.
- Counting every assistant row of the fork instead of each message id once gives 806 output tokens, not 514.
- Across both sessions with each message id once, the total equals the fork's figure: the parent's two ids are in the fork.

Tests: `TestCallsFixture`, `TestCallsRequestRepeatedAfterAnother`, `TestCostMatchesFixtureCostState` and the seeds of `FuzzLines` (`internal/tally`); `TestIndexForkEqualsCostState` and `TestMetaVersionSixRebuilds` (`internal/sessionindex`); `TestDiscoverAllFindsModelCalls` (`internal/transcript`).
