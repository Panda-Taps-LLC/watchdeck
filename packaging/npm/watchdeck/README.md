# watchdeck

See every Claude Code session on your machine, every tool call with who decided it, and what it cost. Local, private, one binary.

```sh
npx watchdeck
```

The first time, this prints a report of what Claude Code did here in the last 30 days: estimated spend, calls that match built-in rules, refused calls and possible secrets. It changes no settings, reads your transcripts on this machine only, and sends and saves nothing. npx itself keeps the package in npm's cache.

To set watchdeck up:

```sh
npx watchdeck setup
```

This puts the binary in `~/.local/share/watchdeck/bin`, so it does not depend on npm's cache, and asks before each change to your Claude Code settings. After that, `npx watchdeck` opens the dashboard. `npx watchdeck uninstall` removes watchdeck in one confirmed step.

To update, run `npx watchdeck@latest setup`.

## What is in this package

A launcher of one short file. The binary comes from a second package for your platform (macOS or Linux, arm64 or x64) and is the one in the [GitHub release](https://github.com/Panda-Taps-LLC/watchdeck/releases) of the same version, unchanged. There are no install scripts and no other dependencies, the launcher downloads nothing, and there is no telemetry.

[Documentation](https://github.com/Panda-Taps-LLC/watchdeck#readme) · [What it does not stop](https://github.com/Panda-Taps-LLC/watchdeck#what-it-does-not-stop) · [Security](https://github.com/Panda-Taps-LLC/watchdeck/blob/main/SECURITY.md) · Apache-2.0
