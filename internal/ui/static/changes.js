// Skill changes ("#/rules/changes", "#/rules/changes/<id>" opens on one
// skill): what `watchdeck diff` says, on a page. GET /api/skill-changes is
// the same comparison the command prints. A changed skill's card opens with
// one line on its access, then what a run gets, what it asks for, what your
// grant refuses, the scan and the files. Accept goes through write.js and
// names the fingerprint this page showed, so the server records nothing when
// the skill has changed since.
//
// Every name, path and line of code here comes from a skill, which somebody
// else wrote: it goes into the page as text (h() makes text nodes) and
// never as markup, an address or a class.
import { api, h, icon, replace, toast } from "./app.js";
import { COPY } from "./copy.js";
import { skillHash, tildify } from "./shared.js";
import { writeWithConfirm, cancelled } from "./write.js";

export const CHANGES = "/api/skill-changes";
const CHANGES_GET = CHANGES + "?" + new URLSearchParams({ nonce: 1 });
const SHOWN = 20; // lines of a list before "Show all"
const TONE = { gets_more: " deny", broken: " deny", asks_more: "", unknown: "", finds_more: "", other: " plain" };
const SIGN_TAG = { "+": "ask", "-": "ok" };

/** changesHash(id): the page, opened on one skill when id is given. */
export function changesHash(id) {
  return "#/rules/changes" + (id ? "/" + encodeURIComponent(id) : "");
}

/** mountChanges(root, id) → {update(id), unmount()}. The Rules page owns the back link above it. */
export function mountChanges(root, id) {
  const C = COPY.rules.changes;
  let alive = true;
  let data = null;
  let error = null;
  let busy = false;
  let wanted = id; // the card to go to once it shows
  let seq = 0;
  const open = new Set(); // the lists shown whole, as "<skill id>:<list>"

  async function load() {
    const my = ++seq;
    try {
      const d = await api.get(CHANGES_GET);
      if (!alive || my !== seq) return "";
      data = d;
      error = null;
    } catch (e) {
      if (!alive || my !== seq) return "";
      error = e.message || String(e);
    }
    render();
    return data ? data.nonce || "" : "";
  }

  async function checkAgain() {
    busy = true;
    render();
    await load();
    busy = false;
    render();
    focusHead();
  }

  function focusHead() {
    const head = root.querySelector("h1");
    if (head) head.focus();
  }

  async function accept(items, title) {
    const inEffect = items.some((x) => x.verdict === "gets_more");
    const r = await writeWithConfirm({
      title,
      file: data.records_dir,
      body: [C.acceptBody, inEffect ? C.acceptInEffect : null, C.acceptTrust],
      confirmLabel: C.acceptNew,
      path: CHANGES + "/accept",
      payload: { skills: items.map((x) => ({ id: x.id, hash: x.newHash })) },
      nonce: data.nonce,
      refetchNonce: async () => (await api.get(CHANGES_GET)).nonce,
    });
    if (r === cancelled() || !alive) return;
    if (r.ok) toast(C.done(r.data.accepted.length), "ok");
    await load(); // after a refusal too: it says the skill changed, and this shows how
    if (alive) focusHead();
  }

  const day = (ts) => new Date(ts).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
  const short = (x) => (x || "").slice(0, 8);

  /** list(key, rows, more): the rows, the first SHOWN of them until asked for all; more counts what the server left out. */
  function list(key, rows, more = 0) {
    const all = open.has(key) || rows.length <= SHOWN;
    return [
      h("ul", { class: "change-list", tabindex: "-1", dataset: { key } }, all ? rows : rows.slice(0, SHOWN)),
      all
        ? null
        : h(
            "button",
            {
              type: "button",
              class: "btn link small",
              on: {
                click: () => {
                  open.add(key);
                  render(); // the button is gone: focus goes to the list it opened
                  const ul = [...root.querySelectorAll(".change-list")].find((n) => n.dataset.key === key);
                  if (ul) ul.focus({ preventScroll: true });
                },
              },
            },
            C.showAll(rows.length),
          ),
      all && more ? h("p", { class: "src" }, C.cut(more)) : null,
    ];
  }

  function part(title, ...body) {
    return h("div", { class: "change-part" }, h("h4", null, title), body);
  }

  function row(tone, word, ...text) {
    return h("li", null, h("span", { class: `tag ${tone}` }, word), h("span", { class: "change-text mono" }, text));
  }

  function changeRow(x) {
    const word = x.sign === "+" ? C.more : x.sign === "-" ? C.less : C.note;
    return row(SIGN_TAG[x.sign] || "none", word, x.field === "manifest" ? x.text : `${x.field}: ${x.text}`);
  }

  function scanRow(x) {
    const n = x.n > 1 ? C.lines(x.n) : "";
    if (x.sign !== "+") return row("none", C.scanGone, `${capWord(x.category)} ${x.file}`, h("span", { class: "src" }, ` ${x.pattern}${n}`));
    return row("ask", C.scanNew, h("span", { title: COPY.rules.detail.caps[x.category] || "" }, capWord(x.category)), ` ${x.file}:${x.line}${n}`, h("code", { class: "change-snippet" }, x.snippet));
  }

  function fileRow(x) {
    const notes = [];
    if (x.note) notes.push(x.note);
    if (x.kind === "link") notes.push(x.op === "D" ? C.wasLinkTo(x.link) : C.linkTo(x.link));
    else if (x.kind === "other") notes.push(C.notAFile);
    return row("none", C.ops[x.op] || x.op, x.path, notes.length ? h("span", { class: "src" }, ` (${notes.join(", ")})`) : null);
  }

  /** links(x): what the comparison does not see: links out of the skill, and the two files read through one. */
  function links(x) {
    const lines = [];
    if (x.manifestLink) lines.push(C.readThrough("PERMISSIONS.yaml", x.manifestLink));
    if (x.skillMdLink) lines.push(C.readThrough("SKILL.md", x.skillMdLink));
    for (const l of (x.outsideLinks || []).slice(0, SHOWN)) lines.push(C.outside(l.path, l.link));
    const rest = Math.max(0, (x.outsideLinks || []).length - SHOWN) + (x.linksMore || 0);
    if (rest) lines.push(C.cut(rest));
    return lines.map((t) => h("p", { class: "src wrap" }, t));
  }

  /** capWord(c): "network" for the scan's "net": the first word of its explanation. */
  const capWord = (c) => (COPY.rules.detail.caps[c] || c).split(":")[0];

  function heading(x, ...meta) {
    return h("div", null, h("h3", { tabindex: "-1" }, x.name), h("p", { class: "src wrap" }, [x.source, tildify(x.root), ...meta].join(" · ")));
  }

  function openPage(x) {
    return x.page ? h("a", { class: "btn ghost", href: skillHash(x.name) }, C.openSkill) : null;
  }

  function changedCard(x) {
    const caps = (l) => (l && l.length ? l.map(capWord).join(", ") : C.none);
    const scan = x.scan || [];
    const hasCaps = !!(x.oldCaps || x.newCaps);
    return h(
      "article",
      { class: "card change-card", dataset: { id: x.id } },
      heading(x, C.accepted(day(x.accepted)), `${short(x.oldHash)} → ${short(x.newHash)}`),
      h("div", { class: "banner" + (TONE[x.verdict] || "") }, C.verdict[x.verdict] || ""),
      (x.effective || []).length || x.effectiveNote ? part(C.effective, list(x.id + ":effective", (x.effective || []).map(changeRow)), x.effectiveNote ? h("p", { class: "src" }, x.effectiveNote) : null) : null,
      (x.declared || []).length ? part(C.declared, list(x.id + ":declared", x.declared.map(changeRow))) : null,
      (x.ungranted || []).length ? part(C.refused, h("p", { class: "change-text mono" }, x.ungranted.join("; "))) : null,
      scan.length || hasCaps
        ? part(
            C.scan,
            hasCaps ? h("p", { class: "src" }, C.caps(caps(x.oldCaps), caps(x.newCaps))) : null,
            list(x.id + ":scan", scan.map(scanRow), x.scanMore),
            h("p", { class: "src" }, x.scanNote ? x.scanNote + ". " : "", C.scanLead),
          )
        : null,
      (x.files || []).length ? part(C.files, list(x.id + ":files", x.files.map(fileRow), x.filesMore)) : null,
      links(x),
      h(
        "div",
        { class: "change-actions" },
        h("button", { type: "button", class: "btn", "aria-label": C.acceptLabel(x.name), on: { click: () => accept([x], C.acceptTitle(x.name)) } }, C.accept),
        openPage(x),
      ),
    );
  }

  function problemCard(x) {
    return h(
      "article",
      { class: "card change-card", dataset: { id: x.id } },
      heading(x),
      h("div", { class: "banner" }, x.problem),
      links(x),
      h(
        "div",
        { class: "change-actions" },
        x.status === "damaged" ? h("button", { type: "button", class: "btn", on: { click: () => accept([x], C.acceptTitle(x.name)) } }, C.replaceRecord) : null,
        openPage(x),
      ),
    );
  }

  function plainRow(x, button) {
    return h(
      "li",
      { class: "rule-row" },
      h("div", { class: "rule-main" }, x.page ? h("a", { class: "rule-sentence", href: skillHash(x.name) }, x.name) : h("span", { class: "rule-sentence" }, x.name)),
      h("div", { class: "rule-meta wrap" }, h("span", null, x.source), h("span", { class: "rule-file" }, tildify(x.root))),
      button ? h("div", { class: "rule-ctl" }, h("button", { type: "button", class: "btn ghost small", "aria-label": C.acceptTitle(x.name), on: { click: () => accept([x], C.acceptTitle(x.name)) } }, C.acceptNew)) : null,
      links(x).length ? h("div", { class: "rule-hint" }, links(x)) : null,
    );
  }

  function group(title, ...body) {
    return h("section", { class: "changes-group", "aria-label": title }, h("h2", { class: "lbl" }, title), body);
  }

  function render() {
    if (!alive) return;
    const all = (data && data.skills) || [];
    const of = (...st) => all.filter((x) => st.includes(x.status));
    const changed = of("changed");
    const problems = of("damaged", "unreadable", "too-large");
    const fresh = of("new");
    const same = of("unchanged");
    replace(
      root,
      h(
        "div",
        { class: "changes" },
        h(
          "div",
          { class: "changes-head" },
          h("div", null, h("h1", { class: "h1", tabindex: "-1" }, C.title), h("p", { class: "lead" }, C.lead)),
          h("button", { type: "button", class: "btn ghost small", disabled: busy || (!data && !error), on: { click: checkAgain } }, C.again),
        ),
        error ? h("div", { class: "banner deny", role: "alert" }, C.loadFailed(error)) : null,
        !data && !error ? h("p", { class: "muted" }, C.checking) : null,
        data && !all.length ? h("p", { class: "muted" }, C.noSkills) : null,
        changed.length ? group(C.changedTitle(changed.length), changed.map(changedCard)) : null,
        data && all.length && !changed.length && fresh.length < all.length ? h("p", { class: "muted row" }, icon("check", 14), C.noneChanged) : null,
        problems.length ? group(C.problemTitle(problems.length), problems.map(problemCard)) : null,
        fresh.length
          ? group(
              C.newTitle(fresh.length),
              h("p", { class: "src" }, C.newLead),
              h("ul", { class: "rule-list card change-rows" }, fresh.map((x) => plainRow(x, true))),
              fresh.length > 1 ? h("div", { class: "change-actions" }, h("button", { type: "button", class: "btn", on: { click: () => accept(fresh, C.acceptAllTitle(fresh.length)) } }, C.acceptAll(fresh.length))) : null,
            )
          : null,
        same.length ? group(C.sameTitle(same.length), h("ul", { class: "rule-list card change-rows" }, same.map((x) => plainRow(x, false)))) : null,
      ),
    );
    if (data && wanted) {
      const card = [...root.querySelectorAll(".change-card")].find((n) => n.dataset.id === wanted);
      wanted = null;
      if (card) {
        card.querySelector("h3").focus({ preventScroll: true });
        card.scrollIntoView({ block: "start" });
      }
    }
  }

  render();
  load();
  return {
    update(next) {
      wanted = next;
      render();
    },
    unmount() {
      alive = false;
    },
  };
}
