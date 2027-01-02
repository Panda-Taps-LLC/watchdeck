# watchdeck

watchdeck shows every Claude Code session on your machine as a live map, every tool call with who decided it, and turns a denial into a rule in one click. Local, private, one binary.

## Try it in a minute

See what Claude Code did on your machine in the last 30 days. This changes no settings, reads your transcripts on this machine only, and sends and saves nothing:

```sh
brew install Panda-Taps-LLC/tap/watchdeck
watchdeck report
```

![watchdeck report in a terminal, on synthetic sessions: at least $195.46 over 403 sessions with a bar per day, spend by project and by model, calls that match built-in rules such as a download piped into a shell, refused calls, and one session holding a Slack-shaped token](docs/images/report.png)

<sub>A rendering of the command's real output on a fixture home with synthetic sessions, without its closing lines. Amounts are estimates at API list prices; a subscription is billed differently.</sub>

`watchdeck report --share` prints a version to post, without project names, paths or prompts; add `--copy` to put it on the clipboard. Without Homebrew, use the installer below with `| sh -s -- --no-setup`. If the report is all you ran, `brew uninstall watchdeck` leaves nothing behind.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/Panda-Taps-LLC/watchdeck/main/scripts/install.sh | sh
```
Add `--verify` (`curl … | sh -s -- --verify`) to check the release's provenance with the GitHub CLI or cosign before anything is installed. The script comes from the `main` branch and installs the latest release; `--version vX.Y.Z`, with the script fetched from that tag's URL instead of `main`, pins both. Or from the Homebrew tap, whose formula is updated with each release:
```sh
brew install Panda-Taps-LLC/tap/watchdeck
```
Or, typed inside Claude Code, the plugin, which gives the band above the prompt, `/watchdeck:open` and `/watchdeck:status`; it needs the binary too, so it comes after one of the two installs above:
```sh
/plugin install watchdeck --marketplace Panda-Taps-LLC/watchdeck
```
Or build from source (Go 1.27+):
```sh
git clone https://github.com/Panda-Taps-LLC/watchdeck && cd watchdeck
go build -o ~/.local/bin/watchdeck ./cmd/watchdeck && watchdeck setup
```

`setup` tests the sandbox, offers the recommended rules and adds the Claude Code settings watchdeck needs, asking before each write. `watchdeck uninstall` removes all of it in one confirmed step.

**Status:** v0.6.1, 2026-12-31. macOS enforcement is verified end to end. Linux (bubblewrap) passes CI but has not run on a developer machine. License: Apache-2.0.

## What it does

Besides the map and the one-click rule:

- **Waiting on you.** Sessions stopped on a permission prompt, a question, a plan or a finished turn come first on Home, the longest wait on top. It is its own list, apart from Needs you. [Guide](docs/GUIDE.md#sessions-waiting-on-you).
- **Leak watch.** A secret-shaped string in any session's tool results, replies or tool inputs becomes a "Secret seen" row in Needs you, saying where it was seen and never holding the secret.
- **Rules that cover every route.** One rule for a path, a domain or a command is written as every rule that reaches it (Claude Code's own rule, a search rule, a shell rule) and removed as one; skill scripts are not covered.
- **Allow for a while.** Pause one of watchdeck's own rules for an hour or a session, or widen a skill's sandbox for up to eight hours; it ends by itself and never allows what Claude Code refused.
- **Rule counts and a try box.** Each rule shows how often it fired and when, and you can try a command, a path or a URL against your saved rules before a session does.
- **Skill changes.** After an update, see what changed in a skill since you accepted it: what it can reach now, what more it asks for, new scan findings and files. On the dashboard, or `watchdeck diff`. [Guide](docs/GUIDE.md#when-a-skill-changes).
- **Tokens and cost.** Each session shows its tokens and an estimated cost at Anthropic's API list prices as read on 2026-12-27, subagents included; a model the price table does not list shows tokens only. [Guide](docs/GUIDE.md#tokens-and-cost).
- **Notifications.** A desktop notification when Needs you gains an item, off until you say yes in `setup` or Settings; one fixed sentence and the project's name, never a command, a path or a secret, and at most one a minute. macOS is checked by hand; Linux is untested. [Guide](docs/GUIDE.md#notifications).
- **Spend budgets.** A cap per session and per day, in dollars at API list prices; a subscription is billed differently, and the caps are in those list-price dollars. A session that reaches one is warned on the way and then stopped: its tool call is refused, its turn ends, and its next prompts are refused until you raise the cap from Home or `watchdeck rules budget`. The hook refuses a budget change the model types in a form it can read; other spellings get an ask or no answer, and a model with unsandboxed shell access can edit the policy file. An estimate that stops runaway spend, not a lock. [Guide](docs/GUIDE.md#budgets).

## What you see

![Demo: on the left, a rendering of a terminal opens watchdeck and shows a Claude Code excerpt where auto mode blocks curl piped into sh; on the right, the real dashboard Home on a fixture home, where that denial's suggested rule is added in one step and the Needs you count drops](docs/images/demo.gif)

<sub>The left half of the GIF is a rendering of a terminal, labelled demo. The right half is the dashboard on a fixture home with synthetic sessions. How the images were made: [docs/images/README.md](docs/images/README.md).</sub>

![Sessions: a live strip of each running session's recent calls, a row per live session with its denial count and Open map, and the list of every session behind them](docs/images/sessions-live.png)

<sub>Every session, live ones first, with the last calls of each as a lane.</sub>

![Sessions, further down the page: the list of every session with the columns State, Session, Title, Last active, Tools, Cost and Denials; each Cost cell is an estimate such as ≈ $0.44](docs/images/sessions-cost.png)

<sub>The list behind them, with each session's estimated cost at API list prices.</sub>

![Rules: the Try a call box, the caption saying what the rule counts cover, and a Temporary notice with one paused rule and End now, above the OS sandbox group](docs/images/rules.png)

<sub>Everything that limits an agent on this machine, strongest first; try a call against it, or add a rule in one step.</sub>

![Home: the Needs you list, one sentence and one button per item, with the first item's decision sheet open: the For and Rule popups, the file it writes and its backup, and one filled button, Keep stopping it](docs/images/needs-resolve.png)

<sub>A denial becomes a rule, or is acknowledged, and the list empties.</sub>

## Why not just auto mode

Auto mode decides one call at a time, inside one session, and its Recently denied tab shows only that session. watchdeck keeps every decision from every session on the machine, and writes the Claude Code deny and ask rules that auto mode applies before its own check. Where Claude Code has no sandbox, such as a skill's scripts or an MCP server, watchdeck runs each one in its own OS sandbox.

## What it does not stop

- **Prose instructions.** A `SKILL.md` can still talk the agent into misusing Read or WebFetch; only scripts are sandboxed.
- **Auto mode's own decisions.** watchdeck records them and turns them into rules, but it does not change how Claude Code's check decides.
- **`bypassPermissions` mode.** Claude Code can settle an ask there without you, so watchdeck's asks drop the sandbox rewrite; an interactive bypass session is not verified.
- **A person turning it off.** Anyone who can edit your Claude Code settings can remove watchdeck's hooks; `watchdeck doctor` says when it is not installed.
- **Commands built at run time.** Words another program produces when the command runs, such as `tr`, `sed` or `base64` output piped into a shell, are not seen.
- **Anything outside Claude Code.** Codex CLI sessions are listed and searched; [watchdeck's own rules work there once you turn them on, the sandbox and budgets do not](docs/GUIDE.md#codex-cli). Copilot CLI and opencode sessions are only shown as [working, waiting or done](docs/GUIDE.md#copilot-cli-and-opencode). A program running as you that Claude Code did not start is out of reach.
- **A model set on spending past its budget.** The budget is an estimate that stops runaway sessions. A session ends up over its cap by about one model call per running agent, and a model with shell access can edit the policy file or type a budget command in a form the hook does not read.

The full list, with the tests behind each line: [docs/GUIDE.md](docs/GUIDE.md#what-this-does-not-do).

What the models actually did when told no, in 18 headless sessions on 2026-10-20 and 2026-10-21, and four more on 2026-10-25 with a rule for every route and leak watch: [docs/DENIED.md](docs/DENIED.md).

## Privacy

Everything stays on this machine. The dashboard listens on 127.0.0.1 only, behind a token, and there is no telemetry. Transcripts are read read-only: when the dashboard builds its session index over `~/.claude/projects` and Codex CLI's `~/.codex/sessions`, when you open a session, and when you run `watchdeck report`, which keeps nothing. Of them, watchdeck keeps only a local search index, and `watchdeck ui --no-transcripts` turns both off. Once you set a spend budget, the hook reads the token counts in transcripts too and keeps model names, message and tool call ids, and token counts, never text; removing the budget stops that. The index, the spend counts and watchdeck's own activity log are files in your state directory, mode 0600.

## Verify a release

Every release ships `checksums.txt`, a keyless cosign bundle `checksums.txt.sigstore.json` and a GitHub build-provenance attestation, all made by this repository's release workflow for the tag. With cosign 3.x (`brew install cosign`):
```sh
tag=v0.1.0          # the release you downloaded; the archive, checksums.txt and checksums.txt.sigstore.json sit beside each other
cosign verify-blob \
  --certificate-identity "https://github.com/Panda-Taps-LLC/watchdeck/.github/workflows/release.yml@refs/tags/$tag" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --bundle checksums.txt.sigstore.json checksums.txt
grep watchdeck_0.1.0_darwin_arm64.tar.gz checksums.txt | shasum -a 256 -c    # your archive; sha256sum -c on Linux
```
A second channel, Rekor plus the workflow identity rather than a second download: `gh attestation verify watchdeck_0.1.0_darwin_arm64.tar.gz --repo Panda-Taps-LLC/watchdeck --signer-workflow Panda-Taps-LLC/watchdeck/.github/workflows/release.yml`. What a failure means and what to send us: [SECURITY.md](SECURITY.md#verify-a-release). For maintainers, `scripts/verify-release.sh <tag>` runs the cosign block on `checksums.txt`, the `gh` block on every archive and every sha256 of a release. The installer runs the `gh` line for you with `--verify` (the cosign line when `gh` is not signed in) and installs nothing when it fails. Against the real v0.1.0 release on 2026-11-05 the installer's cosign route ran and passed; its `gh` route has run against stubs only.

## Commands

| Command | What it does |
|---|---|
| `watchdeck` | Opens the dashboard in your browser, starting it in the background if needed |
| `watchdeck report` | Your last 30 days: estimated spend, calls the built-in rules match, refusals, possible secrets; needs no setup |
| `watchdeck setup` | First run: sandbox self-test, recommended rules, the Claude Code settings watchdeck needs; asks before each write |
| `watchdeck status` | One screen: protection, live sessions, what needs you, the dashboard and the install checks |
| `watchdeck rules` | Every rule on this machine, strongest first, and one place to add one |
| `watchdeck doctor` | Checks the install, one line per check with the fix for each problem |
| `watchdeck uninstall` | Removes watchdeck in one confirmed step, with what it wrote to your Claude Code settings |

More commands: `watchdeck help advanced`.

## More

- [docs/GUIDE.md](docs/GUIDE.md): every command, the dashboard, rules and policies, MCP sandboxing, limits and troubleshooting
- [docs/DESIGN.md](docs/DESIGN.md): the design, and what is verified and how
- [docs/MANIFEST.md](docs/MANIFEST.md): reference for `PERMISSIONS.yaml` and grants
- [CONTRIBUTING.md](CONTRIBUTING.md) · [SECURITY.md](SECURITY.md) · [LICENSE](LICENSE) (Apache-2.0)
