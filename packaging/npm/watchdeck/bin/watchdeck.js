#!/usr/bin/env node
// Runs the watchdeck binary that npm installed beside this file.
//
// npx keeps packages in a cache that npm may clear, and setup writes the
// binary's path into Claude Code's settings. So only commands that leave no
// reference to the binary run from here. Every other command, including any
// this file does not know, first gets a copy in ~/.local/share/watchdeck/bin,
// the place scripts/install.sh uses and `watchdeck uninstall` cleans up.
//
// This file makes no network request and reads no Claude Code data.
"use strict";

const { spawn, spawnSync } = require("node:child_process");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");

const pkg = require("../package.json");
const INSTALLER = "https://github.com/Panda-Taps-LLC/watchdeck#install";

// Run from the package, whatever is installed.
const ONCE = new Set(["report", "version", "--version", "-v", "help", "--help", "-h", "advanced"]);
// Run from the installed copy when there is one, else from the package.
const LOOK = new Set(["status", "doctor", "sessions", "activity", "audit", "validate", "paths", "uninstall"]);

const home = os.homedir();
const stableDir = path.join(home, ".local", "share", "watchdeck", "bin");
const stable = path.join(stableDir, "watchdeck");

const say = (msg) => process.stderr.write(msg + "\n");
function die(msg) {
  say(`watchdeck: ${msg}`);
  process.exit(1);
}

// The PATH without the directories npm and npx add for this run, so the
// binary sees the PATH the person has.
const userPath = (process.env.PATH || "")
  .split(path.delimiter)
  .filter((d) => d && !d.split(path.sep).includes("node_modules"));

function packagedBinary() {
  const names = Object.keys(pkg.optionalDependencies);
  const suffix = `/watchdeck-${process.platform}-${process.arch}`;
  const name = names.find((n) => n.endsWith(suffix));
  if (!name) {
    const have = names.map((n) => n.split("/watchdeck-")[1]).join(", ");
    die(`there is no build for ${process.platform}-${process.arch} (only ${have})`);
  }
  let dir;
  try {
    dir = path.dirname(require.resolve(`${name}/package.json`));
  } catch {
    die(`npm did not install ${name}, which holds the binary. Optional dependencies may be turned off (--omit=optional). Other ways to install: ${INSTALLER}`);
  }
  return path.join(dir, process.platform === "win32" ? "watchdeck.exe" : "watchdeck");
}

function realpath(p) {
  try {
    return fs.realpathSync(p);
  } catch {
    return "";
  }
}

// An installed watchdeck, in the fixed places the plugin's hook looks in.
// PATH is not searched: it can name a project's own directories. A path that
// resolves into node_modules is this launcher (npm install -g), not a binary.
function installedBinary() {
  const places = [
    stable,
    path.join(home, ".local", "bin", "watchdeck"),
    "/opt/homebrew/bin/watchdeck",
    "/usr/local/bin/watchdeck",
    "/home/linuxbrew/.linuxbrew/bin/watchdeck",
  ];
  return places.find((p) => {
    const real = realpath(p);
    if (!real || real.split(path.sep).includes("node_modules")) return false;
    try {
      fs.accessSync(real, fs.constants.X_OK);
      return fs.statSync(real).isFile();
    } catch {
      return false;
    }
  });
}

// olderThanPackage: whether the binary at p is an earlier release than this
// package. A build that names no release (a developer's own) is left alone.
function olderThanPackage(p) {
  const r = spawnSync(p, ["version"], { encoding: "utf8", timeout: 10000 });
  if (r.error || r.status !== 0) return true; // it does not run: replace it
  const parse = (s) => /(\d+)\.(\d+)\.(\d+)(-\S+)?/.exec(s);
  const a = parse(r.stdout);
  const b = parse(pkg.version);
  if (!a) return false;
  for (let i = 1; i <= 3; i++) {
    if (a[i] !== b[i]) return Number(a[i]) < Number(b[i]);
  }
  return Boolean(a[4]) && !b[4]; // a pre-release comes before its release
}

const tilde = (p) => (p.startsWith(home + path.sep) ? "~" + p.slice(home.length) : p);

function install(from) {
  fs.mkdirSync(stableDir, { recursive: true });
  const next = path.join(stableDir, `watchdeck.new-${process.pid}`);
  try {
    fs.copyFileSync(from, next);
    fs.chmodSync(next, 0o755);
    fs.renameSync(next, stable); // a new file, so a running copy is not changed
  } finally {
    fs.rmSync(next, { force: true });
  }
  say(`Installed watchdeck ${pkg.version} in ${tilde(stableDir)} (remove it with: npx watchdeck uninstall)`);
  if (userPath.includes(stableDir)) return;
  // A link in ~/.local/bin when that is on PATH; never over anything else.
  const bindir = path.join(home, ".local", "bin");
  const link = path.join(bindir, "watchdeck");
  if (userPath.includes(bindir)) {
    try {
      fs.mkdirSync(bindir, { recursive: true });
      fs.symlinkSync(stable, link);
      say(`Linked ${tilde(link)}, so you can type: watchdeck`);
    } catch {
      // something is there already, which the next line covers
    }
    if (realpath(link) === realpath(stable)) return;
  }
  say(`To type watchdeck without npx, add it to your PATH:  export PATH="${stableDir}:$PATH"`);
}

// choose returns the binary and the arguments for this command line.
function choose(args) {
  const installed = installedBinary();
  if (args.length === 0) {
    // Nothing installed yet: the report, which needs no setup and writes
    // nothing. Afterwards the same command opens the dashboard.
    if (!installed) return { bin: packagedBinary(), args: ["report"] };
  } else if (ONCE.has(args[0]) || ["-h", "--help"].includes(args[1])) {
    return { bin: packagedBinary(), args };
  } else if (LOOK.has(args[0])) {
    return { bin: installed || packagedBinary(), args };
  }
  if (!installed || (installed === stable && olderThanPackage(stable))) {
    try {
      install(packagedBinary());
    } catch (e) {
      die(`could not install the binary in ${stableDir}: ${e.message}`);
    }
    return { bin: stable, args };
  }
  return { bin: installed, args };
}

const run = choose(process.argv.slice(2));
const child = spawn(run.bin, run.args, {
  stdio: "inherit",
  env: { ...process.env, PATH: userPath.join(path.delimiter) },
});
// Ctrl-C reaches the child from the terminal; wait for it to finish.
process.on("SIGINT", () => {});
for (const sig of ["SIGTERM", "SIGHUP"]) process.on(sig, () => child.kill(sig));
child.on("error", (e) => die(`could not run ${run.bin}: ${e.message}`));
child.on("exit", (code, signal) => {
  if (signal) {
    process.removeAllListeners(signal);
    process.kill(process.pid, signal);
    return;
  }
  // The report ends by naming `watchdeck setup`, which is not on PATH yet.
  const plain = run.args[0] === "report" && !run.args.some((a) => /^--?(json|share|h|help)\b/.test(a));
  if (code === 0 && plain && process.stdout.isTTY && !installedBinary()) {
    say("\nwatchdeck is not installed; npx only ran it. To set it up, type:  npx watchdeck setup");
  }
  process.exitCode = code;
});
