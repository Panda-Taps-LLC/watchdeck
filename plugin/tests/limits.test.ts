// Plan limits: what Claude Code reports goes to `watchdeck limits record` on
// standard input, once per change, and a failure never reaches the person.

import { expect, mock, test, type Engine } from 'claude-code/testing'

import { limitsInput } from '../hooks/limits'
import { BIN, ENV, SESSION, startSession, world, type World } from './harness'

const RESETS = '2026-01-02T15:00:00.000Z'
const five = (percentUsed: number) => [{ kind: 'five_hour', percentUsed, resetsAt: RESETS }]

async function turnComplete($: Engine): Promise<void> {
  await $.turn.complete({ answer: '', durationMs: 1, isAborted: false, turnId: 't1', reason: 'answer' })
}

const sent = (w: World): unknown[] => w.stdins.filter(s => s.argv[1] === 'limits').map(s => JSON.parse(s.stdin))
const reading = (used: number): unknown => ({ session_id: SESSION, rate_limits: { five_hour: { used_percentage: used, resets_at: Date.parse(RESETS) / 1000 } } })

test('a turn records the limits, and again only when they change', async ($, on) => {
  mock.env(on, ENV)
  mock.store(on)
  const w = world(on, { limits: five(23.5), answers: { limits: { exitCode: 0 } } })
  await startSession($)
  await turnComplete($)
  await turnComplete($)
  expect(sent(w)).toEqual([reading(23.5)])
  expect(w.runs.filter(argv => argv[1] === 'limits')).toEqual([[BIN, 'limits', 'record']])
  w.options.limits = five(24)
  await turnComplete($)
  expect(sent(w)).toEqual([reading(23.5), reading(24)])
})

test('a long turn records them between tool calls, at most every 30 seconds', async ($, on) => {
  mock.env(on, ENV)
  mock.store(on)
  const w = world(on, { limits: five(10), answers: { limits: { exitCode: 0 } } })
  await startSession($)
  await $.tool.call({ tool: 'Bash', command: 'true' })
  await w.clock.settle()
  w.options.limits = five(11)
  await $.tool.call({ tool: 'Bash', command: 'true' })
  await w.clock.settle()
  expect(sent(w)).toEqual([reading(10)])
  await w.clock.advance(31_000)
  await $.tool.call({ tool: 'Bash', command: 'true' })
  await w.clock.settle()
  expect(sent(w)).toEqual([reading(10), reading(11)])
})

test('without limits, or without the program, nothing runs', async ($, on) => {
  mock.env(on, ENV)
  mock.store(on)
  const w = world(on, { limits: [] })
  await startSession($)
  await turnComplete($)
  expect(sent(w)).toEqual([])
})

test('an older program is asked once, and nothing is shown', async ($, on) => {
  mock.env(on, ENV)
  mock.store(on)
  const w = world(on, { limits: five(10) }) // `limits` is unknown: exit 3
  await startSession($)
  await turnComplete($)
  w.options.limits = five(11)
  await turnComplete($)
  expect(sent(w)).toHaveLength(1)
  expect(w.toasts).toEqual([])
})

test('limitsInput leaves out a limit without a reset time', () => {
  expect(limitsInput('s', [{ kind: 'five_hour', percentUsed: 5 }])).toBe(null)
  expect(limitsInput('s', [{ kind: 'five_hour', percentUsed: 5, resetsAt: 'soon' }])).toBe(null)
})
