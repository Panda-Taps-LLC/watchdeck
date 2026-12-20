// Needs you's rows (DESIGN section 23), as plain functions over the items of
// GET /api/needs: no DOM and no imports, so a Go test runs them in node
// (internal/ui needrows_test.go). home.js draws with them.
//
// The server groups like items (rulebook.GroupLike): the newest of a row
// carries group (every id of the row, newest first, and the projects they
// happened in) and the others name it in under. withoutNeeds keeps that
// shape when items leave the list before the next fetch.

/** projName(p): the last part of a project's path ("~/work/api" → "api"), or "" without one. */
export function projName(p) {
  const s = String(p || "").replace(/\/+$/, "");
  if (!s) return "";
  const i = s.lastIndexOf("/");
  return i >= 0 ? s.slice(i + 1) || s : s;
}

/**
 * needRows(items): the rows of Needs you, in the list's order. An item
 * with under is not drawn; a row is its newest item (it), how many it
 * stands for (n), their ids and their projects.
 */
export function needRows(items) {
  return (items || [])
    .filter((it) => !it.under)
    .map((it) => {
      const g = it.group;
      if (g && (g.ids || []).length > 1) return { it, n: g.ids.length, ids: g.ids, projects: g.projects || [] };
      return { it, n: 1, ids: [it.id], projects: it.project ? [it.project] : [] };
    });
}

/** rowIDs(items, id): the ids of the row the item is in, as the list groups it (its group's, or its head's when it is under one), or [id]. */
export function rowIDs(items, id) {
  const list = items || [];
  const it = list.find((x) => x.id === id);
  if (!it) return [id];
  const head = it.under ? list.find((x) => x.id === it.under) : it;
  const ids = head && head.group && head.group.ids;
  return ids && ids.includes(id) ? ids : [id];
}

/**
 * withoutNeeds(items, gone): the list once the items whose ids are in gone
 * (a Set) have left it, with every row the server grouped shown one smaller
 * at once: its ids still listed, in the server's order, are the row; the
 * first of them leads it (group: those ids and their projects, each once,
 * in that order) and the others name it in under; a row left with one item
 * is a plain item. Where the row's newest left, the row moves to where its
 * new newest is, as the server places it. The next fetch of the list is the
 * truth (a new rule can hide more); this is what shows until it answers, or
 * when it fails. items is not changed.
 */
export function withoutNeeds(items, gone) {
  const out = (items || []).filter((x) => !gone.has(x.id)).map((x) => ({ ...x }));
  const at = new Map(out.map((x, i) => [x.id, i]));
  for (const x of items || []) {
    const ids = (x.group && x.group.ids) || [];
    if (ids.length < 2) continue;
    const left = ids.filter((id, i) => at.has(id) && ids.indexOf(id) === i);
    for (const id of left) {
      delete out[at.get(id)].group;
      delete out[at.get(id)].under;
    }
    if (left.length < 2) continue;
    const projects = [];
    for (const id of left) {
      const p = out[at.get(id)].project;
      if (p && !projects.includes(p)) projects.push(p);
    }
    const head = out[at.get(left[0])];
    head.group = { ids: left, projects };
    for (const id of left.slice(1)) out[at.get(id)].under = head.id;
  }
  return out;
}

/**
 * projectNames(projects): what the sheet's note calls a row's projects:
 * each once (a trailing slash does not make another), by the last part of
 * its path; projects that share that last part are named by as many of
 * their parent folders as tell them apart ("work/api", "oss/api").
 */
export function projectNames(projects) {
  const paths = [];
  for (const p of projects || []) {
    const s = String(p || "").replace(/\/+$/, "");
    if (s && !paths.includes(s)) paths.push(s);
  }
  const parts = paths.map((s) => s.split("/"));
  const depth = paths.map(() => 1);
  const name = (i) => parts[i].slice(-depth[i]).join("/");
  for (let grew = true; grew; ) {
    grew = false;
    const same = new Map();
    paths.forEach((_, i) => same.set(name(i), (same.get(name(i)) || []).concat(i)));
    for (const idx of same.values()) {
      if (idx.length < 2) continue;
      for (const i of idx) {
        if (depth[i] < parts[i].length) {
          depth[i]++;
          grew = true;
        }
      }
    }
  }
  return paths.map((_, i) => name(i));
}
