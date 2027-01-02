// Plan limits, pure side: the input `watchdeck limits record` takes, made
// from what `$.session.usage()` answers. register.tsx does the `$` calls.

/** How often a running turn looks at the figures again. */
export const LIMITS_EVERY_MS = 30_000

type Window = { kind: string; percentUsed: number; resetsAt?: string }

/**
 * The status line's shape, which is what the program reads, or null when no
 * limit has both a figure and a reset time (an API key, or no answer yet).
 */
export function limitsInput(sessionId: string, windows: readonly Window[]): string | null {
  const limits: Record<string, { used_percentage: number; resets_at: number }> = {}
  for (const w of windows) {
    const at = w.resetsAt === undefined ? NaN : Date.parse(w.resetsAt)
    if (!Number.isFinite(at) || !Number.isFinite(w.percentUsed)) continue
    limits[w.kind] = { used_percentage: w.percentUsed, resets_at: Math.floor(at / 1000) }
  }
  if (Object.keys(limits).length === 0) return null
  return JSON.stringify({ session_id: sessionId, rate_limits: limits })
}
