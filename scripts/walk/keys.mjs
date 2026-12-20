// Keyboard pass for the dashboard walkthrough (walk.mjs --keys).
//
// The script is data: per route, a list of steps run in order. A step does
// one thing, then waits (polling, up to its timeout) until every assertion
// it carries holds:
//
//   focus: "<selector>"       focus that element from script (the start point),
//                             again on every poll until `expect` holds
//   press: "<key>"            page.keyboard.press(key) once
//   type: "<text>"            page.keyboard.type(text) into the focused element
//   press + until: N          press the key up to N times, stopping at the
//                             first press after which `expect` holds
//   expect                    document.activeElement must match: a selector
//                             string, {label: "text"} (aria-label, text or id
//                             contains it), {labelRe: "regexp source"}, or
//                             {same: "<name>"} (the element remembered under
//                             that name: same tag and aria-label, and the same
//                             position among the remembered step's matches)
//   remember: "<name>"        after the step passes, remember the active
//                             element's aria-label and aria-checked (or aria-pressed)
//   keep: {name, sel}         after the step passes, remember the text of the
//                             first element matching sel
//   hold: "<path>"            from this step on, every GET of that path is held
//                             unanswered, so nothing the page shows can come from it
//   release: true             answer the held GETs (at least one must have been
//                             held), wait for their answers and 300 ms, then check
//   visible / hidden          a selector that must (not) match a visible element
//   shows: {sel, text}        a visible element matching sel whose text holds text
//   delta: {name, sel, by}    the number sel reads is the one kept under name, plus by
//   hash                      location.hash must start with this
//   pressed: {name, changed}  the active element's aria-checked (a switch) or aria-pressed differs from
//                             (changed: true) or equals (false) the remembered one
//
// The first failing step ends its route; the next route still runs. Each
// failure names the route, the step, what was expected and the element that
// had focus.
//
// The pass changes the fixture (a Needs item is dismissed), so walk.mjs runs
// it after the read-only modes. The Rules switch is checked through its
// confirm and Escape, then toggled (Space, Tab to the confirm button, Enter)
// and toggled back, focus staying on the re-rendered switch each time (Plan
// 05 Task 6); the pack rule ends in the state it started in. Before that the
// Rules route tries one call in the try box (Plan 08 Task 6): Tab to its
// field, type a command, Enter shows the answer with focus on it, Escape
// puts focus back in the field. The try writes nothing.
//
// Home (2026-10-28): a row's one button opens its decision sheet with focus
// on the For popup; Escape gives focus back; the For popup set to "This
// session" turns the filled button into "Let it through" and back; "Don't
// show this again" is the one write (an Undo toast follows); a leak row's
// sheet carries its timeline link. A row of several like items (DESIGN
// section 23) names how many in its button's name; its sheet opens on the
// For popup with the note in its description, "Acknowledge all 3" is
// reached by Tab and closes the three, and the toast's Undo brings them
// back as one row; the three sandbox refusals' sheet opens on its filled
// button (the newest alone), never on "Acknowledge all". With every fetch of
// the list held, Enter on that button lets the newest through and the other
// two stay at once as one row of two, the count one less; the held fetches
// then answer with the same row, and Undo brings back three. Session L's three
// refusals of a write in HOME have nothing to add or allow: their sheet opens
// on "Acknowledge this one", "Acknowledge all 3" is a control of its own
// (Shift+Tab), and Enter on the filled button, the list held again, closes
// the newest alone the same way. On Rules, the Remove of a row that is
// part of an intent opens a confirm with the lesser "Only this rule" button
// showing, and Escape gives focus back. No rule is written.
//
// The spend budget (Plan 11): on Home the stopped session's sheet opens on
// "This session" (the filled button allows $5.00 more), "An hour" turns it
// into the pause, there is no "Don't show this again"; the allow is written
// and undone from its toast, so the item is back as it was; the row whose
// spend could not be counted offers only Not now; today's spend is reached by
// Tab before Needs you, and last on Home its link opens Rules with focus on
// the budget's heading. On Rules the session cap's Change… opens the confirm
// with focus in the amount (Remove this cap shown), Escape gives focus back,
// then 6 and back to 5 are written, focus staying on the row's button; the
// day cap is removed with Remove this cap (focus on its Set…) and set to 50
// again; the warning point's Change…, the extra's End now and Turn off… each
// open their confirm and Escape gives focus back to them; Tab reaches the
// extra's session link; the budget is paused and resumed. The fixture's
// budget ends as it started.
//
// An empty script, or a route with no steps, is a failure: the pass must not
// report PASS for nothing.

// A Needs you row's one button opens its decision sheet (2026-10-28).
const DECIDE = 'li.home-need button.need-decide';
// Rows of several like items (DESIGN section 23): the fixture's three psql
// asks in one project; its three sandbox refusals of a network call in three
// projects, which can be let through for an hour; and session L's three
// refusals of a write in HOME, with nothing to add or allow.
const ASK_GROUP = 'li.home-need[data-kind="ask"]:not([data-count="1"])';
const refusals = (verb, n) =>
  `li.home-need[data-kind="sandbox_refusal"]${n ? `[data-count="${n}"]` : ':not([data-count="1"])'}:has(button.need-decide[aria-label$=": ${verb}"])`;
const REFUSAL_GROUP = refusals("Let it through");
const ACK_GROUP = refusals("Acknowledge");
const PILL = "span.home-count .count-pill";
const UNDO = ".toast.home-undo .home-undo-btn";
const MANY_NOTE = 'dialog.need-sheet[open][aria-describedby~="need-sheet-many"] #need-sheet-many';
const SHEET = "dialog.need-sheet[open]";
const NEVER = SHEET + " button.need-sheet-never";
const LEAK_DECIDE = 'li.home-need[data-kind="leak"] button.need-decide';
const NODE = "button.node";
// The try box's answer: a verdict tag, or the line saying no watchdeck rule applies.
const TRY_ANSWER = "#rules-try-result .rules-try-verdict, #rules-try-result .rules-try-none";
const AUTOSTART = 'button.sw[aria-label="Start the dashboard with each Claude Code session"]';
const INTENT_REMOVE = 'li.rule-row:has(.rule-intent) button[aria-label^="Remove: "]';
// The fixture's budget sessions (scripts/fixture-sessions.py): S was stopped
// at its cap, U's spend could not be counted in full.
const BUDGET_S = 'li.home-need[data-id="budget:session:b5000000-0000-4000-8000-000000000001"]';
const BUDGET_U = 'li.home-need[data-id="budget:unknown:b5000000-0000-4000-8000-000000000003"]';
const BUDGET_SHEET = 'dialog.need-sheet[open][data-kind="budget"]';
const CAP = 'li.budget-row[data-budget="session"] button';
const DAY = 'li.budget-row[data-budget="day"] button';
const WARN = 'li.budget-row[data-budget="warn"] button';
const EXTRA_END = 'li.budget-row[data-budget^="extra:"] button';
const OFF = 'li.budget-row[data-budget="off"] button';
const PAUSE = 'li.budget-row[data-budget="state"] button';
const TODAY = "a.home-today-link";

export function keyRoutes(A) {
  return [
    {
      route: "#/",
      steps: [
        { name: "start on the skip link", focus: "a.skip", expect: "a.skip" },
        { name: "Tab: brand", press: "Tab", expect: "a.brand" },
        { name: "Tab: Home tab", press: "Tab", expect: 'a.tab[data-page="home"]' },
        { name: "Tab: Sessions tab", press: "Tab", expect: 'a.tab[data-page="sessions"]' },
        { name: "Tab: Rules tab", press: "Tab", expect: 'a.tab[data-page="rules"]' },
        { name: "Tab: settings gear", press: "Tab", expect: 'a.tab.gear[data-page="settings"]' },
        { name: "Tab to today's spend, before Needs you", press: "Tab", until: 20, expect: TODAY },
        { name: "Tab to the first Needs row's button", press: "Tab", until: 40, expect: DECIDE, remember: "decide" },
        { name: "Enter opens the sheet, focus on the For popup", press: "Enter", expect: "#need-for", visible: SHEET },
        { name: "Escape closes, focus back on the row's button", press: "Escape", expect: { same: "decide" }, hidden: SHEET },
        { name: "Enter opens it again", press: "Enter", expect: "#need-for", visible: SHEET },
        { name: "For: This session makes the filled button Let it through", select: "#need-for", value: "session", expect: "#need-for", visible: SHEET + ' button.need-sheet-primary[data-choice="allow"]' },
        { name: "For: Always brings the Rule popup back", select: "#need-for", value: "always", expect: "#need-for", visible: SHEET + ' button.need-sheet-primary[data-choice="rule"], ' + SHEET + " #need-rule" },
        { name: "Tab to Don't show this again", press: "Tab", until: 8, expect: NEVER },
        { name: "Enter dismisses, the Undo toast holds focus", press: "Enter", expect: ".toast.home-undo .home-undo-btn", hidden: SHEET, timeout: 4000 },
        { name: "Escape closes the toast, focus on the Needs heading", press: "Escape", expect: "#home-needs-h", hidden: ".toast.home-undo" },
        { name: "start on a leak row's button", focus: LEAK_DECIDE, expect: LEAK_DECIDE, remember: "leak" },
        { name: "Enter opens its sheet with the timeline link", press: "Enter", visible: SHEET + ' a[href*="/timeline"]' },
        { name: "Escape closes, focus back on that button", press: "Escape", expect: { same: "leak" }, hidden: SHEET },
        { name: "start on a row of several asks: its button's name says how many", focus: ASK_GROUP + " button.need-decide", expect: { labelRe: ", 3 times: " }, remember: "group" },
        { name: "Enter opens its sheet on the For popup; the note names how many and describes the sheet", press: "Enter", expect: "#need-for", visible: MANY_NOTE },
        { name: "Tab to Acknowledge all 3, a lesser button and not the default", press: "Tab", until: 6, expect: { label: "Acknowledge all 3" } },
        { name: "Enter closes the three, the Undo toast holds focus", press: "Enter", expect: ".toast.home-undo .home-undo-btn", hidden: SHEET + ", " + ASK_GROUP, timeout: 4000 },
        { name: "Enter on Undo brings the three back as one row, focus on the Needs heading", press: "Enter", expect: "#home-needs-h", visible: ASK_GROUP, timeout: 6000 },
        { name: "start on the three sandbox refusals' button", focus: REFUSAL_GROUP + " button.need-decide", expect: REFUSAL_GROUP + " button.need-decide", remember: "refusals", keep: { name: "pill", sel: PILL } },
        {
          name: "Enter opens its sheet with focus on the filled button, which answers the newest alone; Acknowledge all 3 is shown",
          press: "Enter",
          expect: SHEET + " button.need-sheet-primary",
          visible: SHEET + " button.need-sheet-ack",
        },
        { name: "Escape closes, focus back on that button", press: "Escape", expect: { same: "refusals" }, hidden: SHEET },
        { name: "Enter opens it again on Let it through", press: "Enter", expect: SHEET + ' button.need-sheet-primary[data-choice="allow"]' },
        { name: "hold every fetch of the list", hold: "/api/needs" },
        {
          name: "Enter lets the newest through: the other two stay at once as one row, the count one less",
          press: "Enter",
          expect: UNDO,
          visible: refusals("Let it through", 2),
          hidden: SHEET + ", " + refusals("Let it through", 3),
          delta: { name: "pill", sel: PILL, by: -1 },
          timeout: 4000,
        },
        { name: "the held fetches answer: the server lists the same row of two", release: true, visible: refusals("Let it through", 2), hidden: refusals("Let it through", 3) },
        { name: "Enter on Undo brings the three back as one row", press: "Enter", expect: "#home-needs-h", visible: refusals("Let it through", 3), timeout: 6000 },
        {
          name: "start on the three write refusals: nothing to add or allow, the button acknowledges",
          focus: ACK_GROUP + " button.need-decide",
          expect: { labelRe: ", 3 times: Acknowledge$" },
          remember: "acks",
          keep: { name: "pill", sel: PILL },
        },
        {
          name: "Enter opens its sheet on Acknowledge this one, the note in its description, Acknowledge all 3 beside it",
          press: "Enter",
          expect: { label: "Acknowledge this one" },
          visible: MANY_NOTE,
          shows: { sel: SHEET + " button.need-sheet-ack", text: "Acknowledge all 3" },
        },
        { name: "Shift+Tab reaches Acknowledge all 3, a control of its own", press: "Shift+Tab", until: 4, expect: { label: "Acknowledge all 3" } },
        { name: "Tab back to Acknowledge this one", press: "Tab", until: 4, expect: SHEET + ' button.need-sheet-primary[data-choice="ack"]' },
        { name: "hold every fetch of the list again", hold: "/api/needs" },
        {
          name: "Enter acknowledges the newest alone: the other two stay at once as one row, the count one less",
          press: "Enter",
          expect: UNDO,
          visible: refusals("Acknowledge", 2),
          hidden: SHEET + ", " + refusals("Acknowledge", 3),
          delta: { name: "pill", sel: PILL, by: -1 },
          timeout: 4000,
        },
        { name: "the held fetches answer: the server lists the same row of two", release: true, visible: refusals("Acknowledge", 2), hidden: refusals("Acknowledge", 3) },
        { name: "Enter on Undo brings the three back as one row", press: "Enter", expect: "#home-needs-h", visible: refusals("Acknowledge", 3), timeout: 6000 },
        { name: "start on the stopped session's button", focus: BUDGET_S + " button.need-decide", expect: BUDGET_S + " button.need-decide", remember: "budget" },
        { name: "Enter opens its sheet on This session, no Don't show this again", press: "Enter", expect: "#need-for", visible: BUDGET_SHEET + ' button.need-sheet-primary[data-choice="allow"]', hidden: BUDGET_SHEET + " button.need-sheet-never" },
        { name: "For: An hour", select: "#need-for", value: "1h", expect: "#need-for", visible: BUDGET_SHEET },
        { name: "Tab to the filled button: it pauses the budget for an hour", press: "Tab", until: 6, expect: { label: "Pause the budget for an hour" } },
        { name: "Escape closes, focus back on the row's button", press: "Escape", expect: { same: "budget" }, hidden: SHEET },
        { name: "Enter opens it again, For back on This session", press: "Enter", expect: "#need-for", visible: BUDGET_SHEET },
        { name: "Tab to the filled button: it allows $5.00 more", press: "Tab", until: 6, expect: { label: "Allow $5.00 more for this session" } },
        { name: "Enter allows it, the Undo toast holds focus", press: "Enter", expect: ".toast.home-undo .home-undo-btn", hidden: SHEET, timeout: 4000 },
        { name: "Enter on Undo puts the item back, focus on the Needs heading", press: "Enter", expect: "#home-needs-h", visible: BUDGET_S, timeout: 6000 },
        { name: "start on the uncounted spend's button", focus: BUDGET_U + " button.need-decide", expect: BUDGET_U + " button.need-decide", remember: "unknown" },
        {
          name: "Enter opens its sheet: Not now is the one answer",
          press: "Enter",
          expect: BUDGET_SHEET + ' button.need-sheet-primary[data-choice="ack"]',
          hidden: BUDGET_SHEET + " button.need-sheet-ack, " + BUDGET_SHEET + " button.need-sheet-never, " + BUDGET_SHEET + " #need-for",
        },
        { name: "Escape closes, focus back on that button", press: "Escape", expect: { same: "unknown" }, hidden: SHEET },
        // last on Home: the link leaves the page
        { name: "start on today's spend", focus: TODAY, expect: TODAY },
        { name: "Enter opens the budget on Rules, focus on its heading", press: "Enter", hash: "#/rules/budget", expect: "#rules-g-budget", timeout: 8000 },
      ],
    },
    {
      route: "#/rules",
      steps: [
        { name: "start on the skip link", focus: "a.skip", expect: "a.skip" },
        { name: "Tab to the try field", press: "Tab", until: 20, expect: "#rules-try-value" },
        { name: "type a command", type: "curl https://example.com", expect: "#rules-try-value" },
        { name: "Enter tries it, the answer holds focus", press: "Enter", expect: "#rules-try-result", visible: TRY_ANSWER, timeout: 5000 },
        { name: "Escape returns focus to the field", press: "Escape", expect: "#rules-try-value", visible: TRY_ANSWER },
        { name: "Tab to Add rule (past the Try button)", press: "Tab", until: 4, expect: "#rules-add" },
        { name: "Enter opens the sheet, focus in the kind control", press: "Enter", expect: 'input[name="rule-sheet-kind"]', visible: "dialog.rule-sheet[open]" },
        { name: "Escape closes, focus back on Add rule", press: "Escape", expect: "#rules-add", hidden: "dialog.rule-sheet[open]" },
        { name: "Tab to the first switch", press: "Tab", until: 80, expect: "button.sw", remember: "sw" },
        { name: "Space asks first, focus on Cancel", press: "Space", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Escape cancels, focus back on the switch, unchanged", press: "Escape", expect: { same: "sw" }, hidden: "dialog#confirm[open]", pressed: { name: "sw", changed: false } },
        { name: "Space asks again, focus on Cancel", press: "Space", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Tab to the confirm button", press: "Tab", expect: "#confirm-ok" },
        { name: "Enter toggles, focus stays on the switch", press: "Enter", expect: { same: "sw" }, hidden: "dialog#confirm[open]", pressed: { name: "sw", changed: true }, timeout: 4000 },
        { name: "Space asks to switch back", press: "Space", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Tab to the confirm button", press: "Tab", expect: "#confirm-ok" },
        { name: "Enter toggles back, focus stays on the switch", press: "Enter", expect: { same: "sw" }, hidden: "dialog#confirm[open]", pressed: { name: "sw", changed: false }, timeout: 4000 },
        { name: "start on the Remove of a rule that is part of an intent", focus: INTENT_REMOVE, expect: INTENT_REMOVE, remember: "intent" },
        { name: "Enter asks first: Cancel focused, Only this rule shown", press: "Enter", expect: "#confirm-cancel", visible: "dialog#confirm[open] #confirm-alt" },
        { name: "Escape closes, focus back on that Remove", press: "Escape", expect: { same: "intent" }, hidden: "dialog#confirm[open]" },
        { name: "start on the session cap's Change…", focus: CAP, expect: CAP, remember: "cap" },
        { name: "Enter asks for the amount: focus in the field, Remove this cap shown", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open] #confirm-alt" },
        { name: "Escape cancels, focus back on Change…", press: "Escape", expect: { same: "cap" }, hidden: "dialog#confirm[open]" },
        { name: "Enter asks again, the amount selected", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open]" },
        { name: "type 6", type: "6", expect: "#budget-amount" },
        { name: "Enter saves it, focus on the row's button at $6.00", press: "Enter", expect: { label: "$6.00" }, hidden: "dialog#confirm[open]", timeout: 4000 },
        { name: "Enter asks again", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open]" },
        { name: "type 5", type: "5", expect: "#budget-amount" },
        { name: "Enter saves it, focus on the row's button at $5.00", press: "Enter", expect: { label: "$5.00" }, hidden: "dialog#confirm[open]", timeout: 4000 },
        { name: "Tab to the day cap's Change…", press: "Tab", expect: DAY, remember: "day" },
        { name: "Enter asks for the amount, Remove this cap shown", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open] #confirm-alt" },
        { name: "Escape cancels, focus back on the day cap's Change…", press: "Escape", expect: { same: "day" }, hidden: "dialog#confirm[open]" },
        { name: "Enter asks again", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open]" },
        { name: "Tab to Remove this cap", press: "Tab", until: 3, expect: "#confirm-alt" },
        { name: "Enter removes the day cap, focus on its Set…", press: "Enter", expect: { label: "Set: Cap for all sessions a day" }, hidden: "dialog#confirm[open]", timeout: 4000 },
        { name: "Enter asks for an amount, no Remove this cap", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open]", hidden: "dialog#confirm[open] #confirm-alt" },
        { name: "type 50", type: "50", expect: "#budget-amount" },
        { name: "Enter saves it, focus on the day cap's Change… at $50.00", press: "Enter", expect: { label: "$50.00 a day" }, hidden: "dialog#confirm[open]", timeout: 4000 },
        { name: "Tab to the warning point's Change…", press: "Tab", expect: WARN, remember: "warn" },
        { name: "Enter asks for the percent, no Remove this cap", press: "Enter", expect: "#budget-amount", visible: "dialog#confirm[open]", hidden: "dialog#confirm[open] #confirm-alt" },
        { name: "Escape cancels, focus back on the warning point's Change…", press: "Escape", expect: { same: "warn" }, hidden: "dialog#confirm[open]" },
        { name: "Tab to the extra's session link", press: "Tab", expect: "a.budget-session" },
        { name: "Tab to the extra's End now", press: "Tab", expect: EXTRA_END, remember: "end" },
        { name: "Enter asks first, focus on Cancel", press: "Enter", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Escape cancels, focus back on End now", press: "Escape", expect: { same: "end" }, hidden: "dialog#confirm[open]" },
        { name: "Tab to Turn off…", press: "Tab", expect: OFF, remember: "off" },
        { name: "Enter asks first, focus on Cancel", press: "Enter", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Escape cancels, focus back on Turn off…", press: "Escape", expect: { same: "off" }, hidden: "dialog#confirm[open]" },
        { name: "start on Pause for an hour", focus: PAUSE, expect: { label: "Pause for an hour" } },
        { name: "Enter asks first, focus on Cancel", press: "Enter", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Tab to the confirm button", press: "Tab", expect: "#confirm-ok" },
        { name: "Enter pauses, focus on Resume", press: "Enter", expect: { label: "Resume" }, hidden: "dialog#confirm[open]", timeout: 4000 },
        { name: "Enter asks to resume, focus on Cancel", press: "Enter", expect: "#confirm-cancel", visible: "dialog#confirm[open]" },
        { name: "Tab to the confirm button", press: "Tab", expect: "#confirm-ok" },
        { name: "Enter resumes, focus on Pause for an hour", press: "Enter", expect: { label: "Pause for an hour" }, hidden: "dialog#confirm[open]", timeout: 4000 },
      ],
    },
    {
      route: "#/sessions",
      steps: [
        { name: "start on the skip link", focus: "a.skip", expect: "a.skip" },
        { name: "Tab to a live lane", press: "Tab", until: 40, expect: "a.lm-lane" },
        { name: "Enter opens the session", press: "Enter", hash: "#/sessions/", visible: "div.nodes " + NODE, timeout: 6000 },
        { name: "Tab to a map node", press: "Tab", until: 120, expect: NODE },
        { name: "Enter selects it, the card shows it", press: "Enter", expect: NODE + '[aria-pressed="true"]', visible: "section.map-card button" },
        { name: "Escape clears the selection", press: "Escape", hidden: NODE + '[aria-pressed="true"]' },
      ],
    },
    {
      route: "#/settings",
      steps: [
        { name: "start on the skip link", focus: "a.skip", expect: "a.skip" },
        { name: "Tab to Install or Uninstall (whichever is enabled)", press: "Tab", until: 30, expect: { labelRe: "^(Install|Uninstall)$" } },
        { name: "Tab to the autostart switch", press: "Tab", until: 30, expect: AUTOSTART },
      ],
    },
  ];
}

// probe runs in the page: describes the active element and checks one step's
// assertions against it. Pure function of its argument (it is serialized).
function probe({ step, memory }) {
  const a = document.activeElement;
  const desc = (el) => {
    if (!el || el === document.body) return "(body)";
    let s = el.tagName.toLowerCase();
    if (el.id) s += "#" + el.id;
    if (el.classList && el.classList.length) s += "." + [...el.classList].join(".");
    const label = el.getAttribute("aria-label");
    const text = (el.textContent || "").trim().replace(/\s+/g, " ").slice(0, 40);
    if (label) s += ` [aria-label="${label}"]`;
    else if (text) s += ` "${text}"`;
    return s;
  };
  const labelOf = (el) => (el && (el.getAttribute("aria-label") || (el.textContent || "").trim().replace(/\s+/g, " ") || el.id)) || "";
  const visibleMatch = (sel) => [...document.querySelectorAll(sel)].some((el) => el.checkVisibility ? el.checkVisibility() : el.offsetParent !== null);
  const fails = [];
  const e = step.expect;
  if (e !== undefined) {
    let ok = false;
    if (typeof e === "string") ok = !!a && a !== document.body && a.matches(e);
    else if (e.label !== undefined) ok = labelOf(a).includes(e.label);
    else if (e.labelRe !== undefined) ok = new RegExp(e.labelRe).test(labelOf(a));
    else if (e.same !== undefined) {
      const m = memory[e.same];
      ok = !!m && !!a && a !== document.body && labelOf(a) === m.label && a.tagName === m.tag;
      if (ok && m.sel) ok = [...document.querySelectorAll(m.sel)].indexOf(a) === m.idx;
    }
    if (!ok) fails.push(`focus on ${JSON.stringify(e)}`);
  }
  if (step.visible && !visibleMatch(step.visible)) fails.push(`visible ${step.visible}`);
  if (step.hidden && visibleMatch(step.hidden)) fails.push(`hidden ${step.hidden}`);
  const textOf = (sel) => ((document.querySelector(sel) || {}).textContent || "").trim();
  if (step.shows) {
    const { sel, text } = step.shows;
    const ok = [...document.querySelectorAll(sel)].some((el) => (el.checkVisibility ? el.checkVisibility() : el.offsetParent !== null) && (el.textContent || "").includes(text));
    if (!ok) fails.push(`visible ${sel} with "${text}"`);
  }
  if (step.delta) {
    const { name, sel, by } = step.delta;
    const was = memory[name] ? Number(memory[name].text) : NaN;
    const now = Number(textOf(sel));
    if (!(now === was + by)) fails.push(`${sel} reads ${now}, want ${was} ${by < 0 ? "-" : "+"} ${Math.abs(by)}`);
  }
  if (step.hash && !location.hash.startsWith(step.hash)) fails.push(`hash starting ${step.hash} (got ${location.hash})`);
  if (step.pressed) {
    const m = memory[step.pressed.name];
    const now = a ? a.getAttribute("aria-checked") ?? a.getAttribute("aria-pressed") : null;
    const changed = !!m && now !== null && now !== m.pressed;
    if (!m || now === null || changed !== step.pressed.changed) {
      fails.push(`aria-checked ${step.pressed.changed ? "changed from" : "still"} ${m ? m.pressed : "?"} (now ${now})`);
    }
  }
  return {
    fails,
    actual: desc(a),
    snap: {
      label: labelOf(a),
      tag: a ? a.tagName : "",
      pressed: a ? a.getAttribute("aria-checked") ?? a.getAttribute("aria-pressed") : null,
      sel: typeof e === "string" ? e : null,
      idx: typeof e === "string" ? [...document.querySelectorAll(e)].indexOf(a) : -1,
    },
    kept: step.keep ? textOf(step.keep.sel) : null,
  };
}

async function check(page, step, memory, timeout) {
  const end = Date.now() + timeout;
  let r;
  for (;;) {
    r = await page.evaluate(probe, { step, memory });
    if (!r.fails.length || Date.now() >= end) return r;
    await page.waitForTimeout(50);
  }
}

// holdGets(page, path) → {release}: every GET of path is held unanswered
// until release(), which answers them (and any held meanwhile), waits for
// their answers and returns how many there were. Requests other than GET
// pass.
async function holdGets(page, path) {
  let open;
  const gate = new Promise((r) => (open = r));
  const answers = [];
  const match = (url) => url.pathname === path;
  const handler = (route) => {
    if (route.request().method() !== "GET") return route.continue();
    const p = gate.then(() => route.continue()).then(() => route.request().response());
    answers.push(p.catch(() => null));
    return p;
  };
  await page.route(match, handler);
  return {
    async release() {
      open();
      await Promise.all(answers);
      await page.unroute(match, handler);
      return answers.length;
    },
  };
}

// runKeys(page, settle, A, onRoute) → rows of {route, step, ok, expected,
// actual}. onRoute(route) runs before each route, so the caller can file the
// page's errors under it.
export async function runKeys(page, settle, A, onRoute = () => {}) {
  const rows = [];
  const script = keyRoutes(A);
  if (!script.length) rows.push({ route: "(none)", step: "no key routes", ok: false, expected: "at least one route with steps", actual: "" });
  for (const { route, steps } of script) {
    onRoute(route);
    if (!steps || !steps.length) {
      rows.push({ route, step: "route has no steps", ok: false, expected: "at least one step", actual: "" });
      continue;
    }
    if ((await page.evaluate(() => location.hash)) !== route) {
      await page.evaluate((h) => {
        location.hash = h;
      }, route);
    }
    await settle();
    const memory = {};
    let passed = 0;
    let held = null; // holdGets' handle while a hold is on
    for (const step of steps) {
      let r;
      if (step.hold) {
        if (held) await held.release();
        held = await holdGets(page, step.hold);
        r = await check(page, step, memory, 0);
      } else if (step.release) {
        const n = held ? await held.release() : 0;
        held = null;
        await page.waitForTimeout(300); // the page draws what the answers carry
        r = await check(page, step, memory, step.timeout ?? 2000);
        if (n < 1) r.fails.push("a held fetch of the list (none was made while it was held)");
      } else if (step.focus) {
        // Focus again on every poll: a list that re-renders (Home reloads
        // Needs you after a dismiss) replaces the element focused first.
        const end = Date.now() + (step.timeout ?? 2000);
        for (;;) {
          await page.evaluate((sel) => document.querySelector(sel)?.focus(), step.focus);
          r = await check(page, step, memory, 0);
          if (!r.fails.length || Date.now() >= end) break;
          await page.waitForTimeout(100);
        }
      } else if (step.type !== undefined) {
        await page.keyboard.type(step.type);
        r = await check(page, step, memory, step.timeout ?? 2000);
      } else if (step.select) {
        // A popup's value, as a keyboard would set it (the change event
        // fires; the page re-renders and puts focus back on the popup).
        await page.selectOption(step.select, step.value);
        r = await check(page, step, memory, step.timeout ?? 2000);
      } else if (step.until) {
        // Assert after each press with no wait: an element passed on the way
        // must not count, only the first press that lands on the target.
        for (let i = 0; i < step.until; i++) {
          await page.keyboard.press(step.press);
          r = await check(page, step, memory, 0);
          if (!r.fails.length) break;
        }
      } else {
        await page.keyboard.press(step.press);
        r = await check(page, step, memory, step.timeout ?? 2000);
      }
      if (r.fails.length) {
        rows.push({ route, step: step.name, ok: false, expected: r.fails.join("; ") + (step.until ? ` within ${step.until} presses` : ""), actual: r.actual });
        break;
      }
      if (step.remember) memory[step.remember] = r.snap;
      if (step.keep) memory[step.keep.name] = { text: r.kept };
      rows.push({ route, step: step.name, ok: true, expected: "", actual: r.actual });
      passed++;
    }
    if (held) await held.release(); // a route that failed while holding
    if (passed < steps.length) {
      for (const s of steps.slice(passed + 1)) rows.push({ route, step: s.name, ok: false, expected: "not run (an earlier step failed)", actual: "" });
    }
  }
  return rows;
}
