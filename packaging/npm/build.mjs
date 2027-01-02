// Builds the npm packages for one release from its archives: one package per
// platform holding the release's own binary, and `watchdeck`, a small launcher
// that lists them as optional dependencies, so npm installs only the one that
// fits. No package has an install script and nothing is downloaded here or at
// run time; npm checks each package's integrity as it does for any other.
//
// Usage: node build.mjs <version> <release-dir> <out-dir>
//
// <release-dir> holds checksums.txt and the archives. Run it through
// scripts/npm-release.sh, which verifies the release's signature and
// attestations on those same files first. Each archive's sha256 is checked
// here once more, before its binary is taken out.
//
// A new platform is one line in targets.json (os and cpu in Node's spelling).
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

// The npm organization that owns the platform packages (CONTRIBUTING,
// "Releasing"). The launcher reads the names from its own package.json.
const SCOPE = "@panda-taps-llc";

const here = path.dirname(fileURLToPath(import.meta.url));
const targets = JSON.parse(fs.readFileSync(path.join(here, "targets.json"), "utf8"));

function die(msg) {
  console.error(`build.mjs: ${msg}`);
  process.exit(1);
}

const [version, rel, out] = process.argv.slice(2);
if (!version || !rel || !out) die("usage: node build.mjs <version> <release-dir> <out-dir>");
if (!/^\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?$/.test(version)) die(`version must look like 0.1.0, got: ${version}`);
if (fs.existsSync(out) && fs.readdirSync(out).length > 0) die(`${out} is not empty`);

const sums = new Map();
for (const line of fs.readFileSync(path.join(rel, "checksums.txt"), "utf8").split("\n")) {
  const m = /^([0-9a-f]{64}) [ *](\S+)$/.exec(line);
  if (m) sums.set(m[2], m[1]);
}

const common = {
  version,
  license: "Apache-2.0",
  homepage: "https://github.com/Panda-Taps-LLC/watchdeck#readme",
  bugs: "https://github.com/Panda-Taps-LLC/watchdeck/issues",
  // npm's trusted publishing compares this with the repository that publishes.
  repository: { type: "git", url: "git+https://github.com/Panda-Taps-LLC/watchdeck.git" },
  publishConfig: { access: "public" },
};

const write = (dir, name, text) => fs.writeFileSync(path.join(dir, name), text);
const member = (archive, name) =>
  execFileSync("tar", ["-xzOf", archive, name], { maxBuffer: 256 * 1024 * 1024 });

const optionalDependencies = {};
let legal;
for (const t of targets) {
  const file = `watchdeck_${version}_${t.archive}`;
  const archive = path.join(rel, file);
  const want = sums.get(file) ?? die(`checksums.txt has no line for ${file}`);
  const got = createHash("sha256").update(fs.readFileSync(archive)).digest("hex");
  if (got !== want) die(`checksum mismatch for ${file} (expected ${want}, got ${got})`);

  const name = `${SCOPE}/watchdeck-${t.os}-${t.cpu}`;
  const dir = path.join(out, `watchdeck-${t.os}-${t.cpu}`);
  fs.mkdirSync(dir, { recursive: true });
  const binary = member(archive, t.binary);
  if (binary.length === 0) die(`${file} holds an empty ${t.binary}`);
  legal = { LICENSE: member(archive, "LICENSE"), NOTICE: member(archive, "NOTICE") };
  fs.writeFileSync(path.join(dir, t.binary), binary, { mode: 0o755 });
  for (const [f, text] of Object.entries(legal)) write(dir, f, text);
  write(dir, "README.md", `# ${name}\n\nThe ${t.os} ${t.cpu} binary of [watchdeck](https://www.npmjs.com/package/watchdeck) ${version}, taken unchanged from \`${file}\` in the GitHub release v${version}. Use the \`watchdeck\` package; it installs this one where it fits.\n\nsha256 of \`${t.binary}\`: \`${createHash("sha256").update(binary).digest("hex")}\`\n`);
  write(dir, "package.json", JSON.stringify({
    name,
    description: `The watchdeck binary for ${t.os} ${t.cpu}`,
    ...common,
    os: [t.os],
    cpu: [t.cpu],
    files: [t.binary, "NOTICE"],
    preferUnplugged: true,
  }, null, 2) + "\n");
  optionalDependencies[name] = version;
  console.log(`built ${name}@${version} from ${file} (sha256 ok)`);
}

const dir = path.join(out, "watchdeck");
fs.cpSync(path.join(here, "watchdeck"), dir, { recursive: true });
for (const [f, text] of Object.entries(legal)) write(dir, f, text);
write(dir, "package.json", JSON.stringify({
  name: "watchdeck",
  description: "See what Claude Code did on your machine: every session, every tool call, what it cost. Local, private, one binary.",
  ...common,
  keywords: ["claude-code", "claude", "ai-agents", "dashboard", "security", "sandbox"],
  bin: { watchdeck: "bin/watchdeck.js" },
  files: ["bin", "NOTICE"],
  engines: { node: ">=18" },
  optionalDependencies,
}, null, 2) + "\n");
console.log(`built watchdeck@${version} (the launcher)`);
