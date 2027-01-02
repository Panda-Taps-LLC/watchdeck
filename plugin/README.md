# watchdeck for Claude Code

This plugin connects Claude Code to watchdeck. watchdeck shows every Claude Code session on your machine as a live map, records what each tool call was stopped from doing, turns a denial into a rule in one click, runs the scripts that skills ship in an OS sandbox, and can cap what a session or a day spends. Everything stays on your machine.

## You need the watchdeck program first

The plugin does not contain watchdeck itself. It runs the `watchdeck` program you install separately. Install it with one of these, then run `watchdeck setup`:

```sh
brew install Panda-Taps-LLC/tap/watchdeck
```

```sh
curl -fsSL https://raw.githubusercontent.com/Panda-Taps-LLC/watchdeck/main/scripts/install.sh | sh
```

Releases are signed and attested; the installer can check both before it installs anything (`--verify`). Source, docs and release notes: https://github.com/Panda-Taps-LLC/watchdeck.

Then install the plugin, inside Claude Code, and start a new session:

```
/plugin install watchdeck --marketplace Panda-Taps-LLC/watchdeck
```

macOS and Linux only. Without the program the plugin does nothing: its hook exits at once with no answer, so no tool call is blocked by an incomplete install, and the status line says what to install.

## Try it

1. Type `/watchdeck:status`. You see whether this machine is protected, how many items need you, and the fix for anything that is wrong.
2. Type `/watchdeck:open`. The dashboard opens in your browser with your live sessions and what each one was allowed or refused.
3. Ask Claude "What are my installed skills allowed to do?" It runs `watchdeck audit` and explains each skill's scripts and permissions.

To see a refusal without touching your own setup, run `watchdeck demo` in a terminal. It runs a test skill in a throwaway directory, where the sandbox refuses its network request.

## What the plugin runs

- **A hook, `hooks/hook.sh`,** on these Claude Code events: before Bash, Skill, Read, Write, Edit, MultiEdit, NotebookEdit, Grep, Glob, WebFetch, WebSearch and MCP tool calls; after WebFetch and WebSearch; on a permission denial; on session start and end; and when you send a prompt. It finds the installed `watchdeck` program (on your `PATH`, skipping any directory under the project or the temp folder, or in `~/.local/share/watchdeck/bin`, `/opt/homebrew/bin` or `/usr/local/bin`) and hands it the event on standard input. The program decides: it may let the call go on, ask you, refuse it, or rewrite a command that runs a skill's script so that it runs as `watchdeck run --skill <name> -c '<command>'` inside the sandbox. It records what it decided, and when sessions start and end, under your state directory (`~/.local/state/watchdeck` by default).
- **A band above the prompt, `hooks/register.tsx`,** shown when something was just denied. It reads watchdeck's activity log. Its keys:
  - `1` grant: shows the exact `watchdeck allow …` command and runs it only after you press Grant. This widens what that skill may do, in watchdeck's own policy file.
  - `2` open: opens the dashboard.
  - `3` fix, shown only when Claude Code's own sandbox is on and watchdeck's commands are not excluded from it: after you press Fix, it adds `watchdeck run *` to `sandbox.excludedCommands` in your user Claude Code settings, after a backup.

  Nothing in the band runs because the model asked; every change needs your key press and confirm.
- **Plan limits, in the same file:** after a turn, and at most every 30 seconds during one, it reads how much of your plan's limits Claude Code says is used and when they reset. When that changed, it hands the figures to `watchdeck limits record`. Reading them sends no request.
- **Two commands you type,** `/watchdeck:open` (starts the dashboard if needed and opens it in your browser) and `/watchdeck:status` (one screen of status and the fix for each problem). The model cannot run either.
- **One explanation skill, `watchdeck`,** that tells the model how to read a sandbox denial. It runs nothing.

## Data

watchdeck reads Claude Code's session files and its own logs on your machine. It sends nothing to any service, and the dashboard listens on your machine's loopback address only. What it keeps of a session is a local search index, token counts when you set a spend budget, and the last plan limits Claude Code reported; `watchdeck ui --no-transcripts` turns transcript reading off in the dashboard. Its logs and index stay until you remove them with `watchdeck uninstall --purge`.

## Help

- [Troubleshooting](https://github.com/Panda-Taps-LLC/watchdeck/blob/main/docs/GUIDE.md#troubleshooting), or run `watchdeck doctor` in a terminal.
- Questions and bugs: https://github.com/Panda-Taps-LLC/watchdeck/issues
- Security reports: https://github.com/Panda-Taps-LLC/watchdeck/blob/main/SECURITY.md

## License

Apache-2.0.
