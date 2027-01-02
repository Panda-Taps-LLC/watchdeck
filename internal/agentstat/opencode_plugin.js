// watchdeck: session status for opencode. Written by `watchdeck opencode install`.
// It writes what each session is doing (working, or waiting for you) to
// watchdeck's state folder on this computer, so the watchdeck dashboard can
// show it. It stores the session's title, folder and model and the name of
// the tool that asks; no prompt, reply, command or file content. It sends
// nothing anywhere, and blocks and changes nothing in opencode.
import { chmodSync, mkdirSync, readdirSync, renameSync, rmSync, statSync, writeFileSync } from "node:fs";
import { join } from "node:path";

const DIR = "__WATCHDECK_STATUS_DIR__";
const KEEP_MS = 14 * 24 * 3600 * 1000;

const sessions = new Map(); // session id -> what is known of it
const written = new Map(); // session id -> the state last written

function known(id) {
  let s = sessions.get(id);
  if (!s) {
    s = { info: {}, busy: false, asks: new Map(), ended: null };
    sessions.set(id, s);
  }
  return s;
}

/** root(id): the session the person started; a subagent's has a parent. */
function root(id) {
  for (let i = 0; i < 20; i++) {
    const parent = sessions.get(id)?.info.parentID;
    if (!parent) break;
    id = parent;
  }
  return id;
}

/** state(id): what the session is doing, its subagents' questions included; null before its first turn. */
function state(id) {
  let first = null;
  for (const [sid, s] of sessions) {
    if (root(sid) !== id) continue;
    for (const a of s.asks.values()) if (!first || a.since < first.since) first = { state: "waiting", ...a, agent: sid !== id };
  }
  if (first) return first;
  const s = known(id);
  if (s.busy) return { state: "working" };
  return s.ended && { state: "waiting", ...s.ended };
}

function save(id) {
  id = root(id);
  const { info, model } = known(id);
  const now = state(id);
  if (!now) return;
  const rec = { v: 1, pid: process.pid, cwd: info.directory, title: info.title, model, created: info.time?.created, ...now };
  const text = JSON.stringify(rec);
  if (written.get(id) === text) return;
  mkdirSync(DIR, { recursive: true, mode: 0o700 });
  const tmp = join(DIR, `.${id}.${process.pid}.tmp`);
  writeFileSync(tmp, JSON.stringify({ ...rec, updated: Date.now() }), { mode: 0o600 });
  renameSync(tmp, join(DIR, `${id}.json`));
  written.set(id, text);
}

function prune() {
  for (const name of readdirSync(DIR)) {
    const p = join(DIR, name);
    if (/^[\w.-]+\.(json|tmp)$/.test(name) && Date.now() - statSync(p).mtimeMs > KEEP_MS) rmSync(p);
  }
}

function on(type, p) {
  const id = p.sessionID ?? p.info?.sessionID ?? p.info?.id;
  if (typeof id !== "string" || !/^[\w-]{1,96}$/.test(id)) return;
  const s = known(id);
  const end = (kind) => {
    s.busy = false;
    s.asks.clear();
    s.ended ??= { kind, since: Date.now() };
  };
  const start = () => {
    s.busy = true;
    s.ended = null;
  };
  switch (type) {
    case "session.created":
    case "session.updated":
      s.info = p.info ?? s.info;
      break;
    case "session.deleted":
      sessions.delete(id);
      written.delete(id);
      rmSync(join(DIR, `${id}.json`), { force: true });
      return;
    case "message.updated":
      if (p.info?.modelID) s.model = p.info.modelID;
      break;
    case "session.status":
      // "retry" is opencode waiting for the model's server: still its turn.
      if (p.status?.type === "idle") end("instruction");
      else if (p.status?.type) start();
      break;
    case "session.idle":
      end("instruction");
      break;
    case "session.error":
      end(p.error?.name === "MessageAbortedError" ? "instruction" : "error");
      break;
    case "permission.asked":
      s.asks.set(p.id, { kind: "permission", since: Date.now(), tool: String(p.permission ?? "").slice(0, 200) });
      break;
    case "question.asked":
      s.asks.set(p.id, { kind: "question", since: Date.now() });
      break;
    case "permission.replied":
    case "question.replied":
    case "question.rejected":
      s.asks.delete(p.requestID);
      break;
    default:
      return;
  }
  save(id);
}

export const Watchdeck = async () => {
  try {
    mkdirSync(DIR, { recursive: true, mode: 0o700 });
    chmodSync(DIR, 0o700);
    prune();
  } catch {}
  return {
    event: async ({ event }) => {
      try {
        on(event.type, event.properties ?? {});
      } catch {}
    },
  };
};
