// Renders a saved `watchdeck report` as docs/images/report.png. The text is
// the binary's own output, put in the page as text nodes; only colour is
// added: the prompt, the headings and the spend bars.
//
//   node report.mjs --in report.txt --out report.png
import { readFileSync } from "node:fs";
import { join, dirname } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { chromium } from "../walk/node_modules/playwright/index.mjs";

const arg = (n) => {
  const i = process.argv.indexOf(n);
  if (i < 0 || !process.argv[i + 1]) {
    console.error(`report: missing ${n}`);
    process.exit(2);
  }
  return process.argv[i + 1];
};
const text = readFileSync(arg("--in"), "utf8").trimEnd();
const out = arg("--out");

const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1200, height: 900 }, deviceScaleFactor: 2 });
await page.goto(pathToFileURL(join(dirname(fileURLToPath(import.meta.url)), "report.html")).href);
await page.evaluate((text) => {
  const pre = document.getElementById("out");
  const add = (s, cls) => {
    const e = document.createElement("span");
    e.textContent = s;
    if (cls) e.className = cls;
    pre.append(e);
  };
  add("$ ", "p");
  add("watchdeck report\n\n", "h");
  const lines = text.split("\n");
  for (const [i, line] of lines.entries()) {
    const bars = line.match(/^( +)([▁▂▃▄▅▆▇█·]+)(.*)$/);
    if (bars) {
      add(bars[1]);
      add(bars[2], "b");
      add(bars[3] + "\n");
    } else add(line + "\n", /^\S/.test(line) && (i === 0 || /^ /.test(lines[i + 1] || "")) ? "h" : "");
  }
}, text);
await page.locator("body").screenshot({ path: out });
await browser.close();
