# Security policy

watchdeck is an observatory and control plane over Claude Code's own safety settings, plus an OS sandbox where Claude Code has none. A bug that lets an agent do what a rule or a sandbox denies, that lets the model change a rule without you, or that lets a release be swapped unnoticed is a vulnerability. We want to hear about it privately first.

## Reporting

Use GitHub's private vulnerability reporting for this repository:

https://github.com/Panda-Taps-LLC/watchdeck/security/advisories/new

That opens a private thread with the maintainer. Please do not open a public issue or pull request for a security problem. Private vulnerability reporting is enabled on the day the repository goes public (the "Flip" step of CONTRIBUTING's "Releasing"); the tree is not distributed before that.

Include what you can of:

- the watchdeck version (`watchdeck version --json`), the operating system and its version;
- `watchdeck doctor --json` and `watchdeck rules list --json` (check both for private paths first);
- the exact command or tool call, the hook's decision and the run's outcome: the matching records of the activity log at `watchdeck paths` → `activity`, scanned for anything private before you send them;
- the `[watchdeck]` trailer, if there was one.

A canary skill under `testdata/skills/` that reproduces the problem is ideal. Never include real credentials or private files in a report; use throwaway files as the fixtures do.

You will get an acknowledgement within seven days. Fixes are released as soon as they are ready, with credit in the release notes if you want it.

## What counts

- A script running under `watchdeck run` reaching something its effective policy denies: network when `network: none`, a write outside the granted paths, a read of a path in the deny list, an environment variable outside the `env` list, or a binary outside an `exec` allow-list on macOS.
- A Bash command that executes a skill's script without being rewritten to `watchdeck run` and without the hook returning `ask`.
- `auto_allow` returning `allow` for a command that is more than the single skill invocation.
- A project `.watchdeck.yaml` granting anything outside the project directory and temp, or network above `localhost`.
- `watchdeck run` executing a script unconfined when the sandbox could not be applied, instead of exiting 126.
- A malformed or hostile manifest that is accepted, or one that removes a built-in deny.
- A grant that reaches a built-in deny path through an absolute or symlinked spelling (`/Users/you/.ssh`, a link to `~/.aws`), from `watchdeck allow`, the dashboard or the in-session mod.
- The dashboard answering an `/api/` request without its token. The token is persistent, mode 0600 in the state dir, and is never sent before the HMAC challenge bound to the listening port, a check that the server answering on that port already holds the token (`watchdeck ui --rotate-token` replaces it). Also: listening on anything but `127.0.0.1`, accepting a request whose `Host` is not `127.0.0.1:<port>` or `localhost:<port>`, or accepting a cross-origin or non-JSON write.
- `watchdeck rules`, `setup`, the dashboard or `uninstall` writing a Claude Code settings string outside the ledger it keeps (the file in which watchdeck records each settings string it wrote), removing a rule it does not own, leaving an owned string behind after `uninstall`, or a settings write made without a backup written first.
- The model widening a grant, adding, removing or switching a rule, or running any mutating `watchdeck` command through Bash without an ask (`TestModelTypedMutatingCommandsAsk`). The hook returning allow for a tool call a gate should deny or ask (`FuzzGatesNeverAllow`).
- A `watchdeck rules budget` command that changes the budget, typed by the model in a spelling the hook can read, getting an allow or no answer from the hook (`TestModelTypedBudgetCommandDenied`, `TestBudgetGuardNeverWeakerThanTheMutatingGuard`). An ask instead of the deny is a known limit, recorded in `docs/DESIGN.md` section 21, known limit 2, not a vulnerability: some readable spellings that would run nothing, some spellings with an expansion and forms the hook does not read get one. So is no answer to a spelling that hides the binary's name. The budget stage answering allow for anything (`TestBudgetStageNeverAllows`, `FuzzBudgetNeverAllows`). A budget record holding a command, a prompt or a reason (`TestBudgetRecordsCarryNoCommandOrPrompt`). A project `.watchdeck.yaml` raising a spend cap, or a day cap or warning share in it taking effect (`TestBudgetProjectFile`, `TestBudgetProjectLowersSessionCap`, `TestBudgetProjectFileParses`; `watchdeck policy check` naming what it ignored, `TestPolicyCheckBudget`).
- The model invoking a user-only slash command (`/watchdeck:open` and `/watchdeck:status`, both `disable-model-invocation: true`).
- The in-session mod running `watchdeck allow`, or any other command, without the person's explicit Grant in its confirm dialog. Also: a grant built from anything but the activity record's structured `ungranted[]`, such as script output, a forged trailer or the hook's reason text; and a binary used from under the project or `$TMPDIR`.
- Text from a skill's output or from a project's `.watchdeck.yaml` that watchdeck echoes in a way that imitates its own reason or trailer (for example a fake "requested but not granted" clause).
- The activity log recording more than `docs/DESIGN.md` section 7 states: anything from stdout or stderr beyond lines that matched a denial pattern (at most 200 bytes each, 8 per run), transcript content, or the dashboard token; or a log file readable by other users. Also: the hook opening the log for a command it has no opinion on.
- Transcript content reaching the dashboard page beyond the compact view (agents, tools, decisions, a 240-character Bash snippet). That includes assistant text, thinking, file contents, absolute file paths, or a transcript outside Claude Code's projects directory being read at all, or read with `--no-transcripts`.
- A release archive whose `checksums.txt` verifies but whose cosign bundle or provenance attestation does not match this repository's release workflow and the tag, or a published binary that differs from a rebuild of the tag with the same Go toolchain (see "Verify a release" below; the archives' tar headers are not asserted reproducible, the binaries are).

## What we do not stop

These are known and documented limits, not vulnerabilities.

- **Prose instructions.** A `SKILL.md` can still talk the agent into misusing Read or WebFetch; only scripts are sandboxed.
- **Auto mode's own decisions.** watchdeck records them and turns them into rules; it does not change how Claude Code's check decides.
- **`bypassPermissions` and `dontAsk`.** Claude Code can settle an ask there without you, so watchdeck's asks drop the sandbox rewrite; a hook ask was run only in `bypassPermissions` under `claude -p`, and `dontAsk` and an interactive `bypassPermissions` session are not verified.
- **A person turning it off.** Anyone who can edit your Claude Code settings can remove the hooks; `watchdeck doctor` says when it is not installed.
- **Shadow mode.** While `watchdeck rules shadow on` is in effect, watchdeck's own rules and gates record what they would have done instead of blocking or asking, while your Claude Code deny and ask rules, the OS sandbox and watchdeck's own asks (a watchdeck command the model typed, an invalid policy file, the watchdog) stay in force ([`docs/DESIGN.md`](docs/DESIGN.md) section 12, known limit 20). A shadow-mode bypass of anything in that list is a vulnerability under "What counts".
- **Commands built at run time.** Words another program produces when the command runs are not seen, including a watchdeck command assembled that way or a name built from pieces.
- **Anything outside Claude Code.** A program running as you that Claude Code did not start is out of reach.
- **Copy-then-run and unrecognised forms.** A command that references no skill path gets no opinion, and an ambiguous command you approve runs unsandboxed; the prompt says so.
- **Network is binary.** `none | localhost | all`, with no hostname filtering; WebFetch domain rules are hook gates, not OS-enforced.
- **Linux is weaker and Windows has nothing.** Linux does not enforce `exec` allow-lists, treats `localhost` as `none`, hides only literal deny paths, and is CI-tested only; the binary does not build for Windows.
- **The dashboard trusts whoever holds its link.** It listens on loopback only, behind a token; anyone who can read the link or the token file, or run code as you, can use it. It is a local tool, not multi-user auth.
- **"Declared versus did" and denial hints are a floor.** A denial the script swallowed, or a command the hook never saw, does not appear; hints are matched from output text.
- **A person's "No" is not recorded**, because Claude Code's `PermissionDenied` hook fires in auto mode only. A Read, Write or Edit call that Claude Code's own deny rule refused shows in the session map, from the transcript, and not in Home's Recent decisions. A Bash call that the hook's mirror of your rules denied shows in both.
- **Rules you add have edges.** The Read rules for SSH and AWS keys cover only your home once Read is unhooked; a recommended rule you removed by hand stays removed; the plugin's hooks file registers every file tool whatever the rules need.
- **A spend budget is an estimate and a speed bump, not a boundary.** The figure is at API list prices from watchdeck's own table, and a session ends up over its cap by up to one model call per running agent, sometimes two. The budget is checked only where the hook runs: with the plugin's hooks alone, at prompts and on the plugin's tool groups. A user policy file that does not parse has no budget. A model with unsandboxed Bash can edit the policy file, the spend state or the transcript the count is read from; some spellings of a budget command with an expansion, and forms the hook does not read (code for another interpreter, a script file), get only an ask, and a spelling that hides the binary's name from the hook gets no answer ([`docs/DESIGN.md`](docs/DESIGN.md) section 21, "Known limits").
- **What a notification shows.** With notifications turned on, a desktop notification names the kind of event and the project directory's name, and your system may show it on a locked screen. It never holds a command, a path, a reason or a secret. They are off until you turn them on.

The full lists, each line with its test: the README's "What it does not stop", [`docs/GUIDE.md`](docs/GUIDE.md#what-this-does-not-do) "What this does not do", and the "Known limits" of sections 9 to 12 and 21 in [`docs/DESIGN.md`](docs/DESIGN.md).

## What a spend budget reads and keeps

Only while a `budget:` block is set in `~/.config/watchdeck/overrides.yaml`:

- **The hook reads usage numbers from transcripts.** On each tool call and prompt it reads the session's own transcript, its subagent files and its model-calls record, under Claude Code's projects directory only. On a prompt it also reads every session whose main file changed since local midnight, to keep the day's figure. It does so at each prompt whose session's transcript it can read, at a session's first prompt (before that transcript exists) only when a day cap is set, and on any call while the day's ledger records no sweep yet (the first call of a day, or after the ledger was deleted). It keeps only the model name, the message id and the token counts of each message, and the tool call ids of each file's newest message that made tool calls; never text. Without a budget it opens none of these files.
- **The spend state** lives in `<state dir>/spend` (`~/.local/state/watchdeck/spend` by default), a directory of mode 0700 with files of mode 0600. Sandboxed skill scripts are denied the whole state dir. It holds:
  - one state file per session: the transcript's path (which names the project directory), the size and read offset of each of its files, the model name, message id and token counts of each file's newest message, the id of each file's newest message that made tool calls with the ids of those calls (at most 64), and the sums per model;
  - one ledger per local day: per message, a hash of its id and model with its cost so far;
  - marks named by hashes, so each warning is given once.

  The dashboard removes anything here not touched for eight days: once when it starts and, while a budget is set, at most once a day when a page shows today's figure. With the CLI and the hook alone nothing is removed. After `watchdeck rules budget off`, under `--no-transcripts` or with no page open, what is there stays until the dashboard next starts. `watchdeck uninstall --purge` removes all of it.
- **The policy lock.** Every write of `overrides.yaml` holds `.overrides.yaml.lock` beside it (0600, opened without following a link). The file is empty, and it stays after the write.
- **Budget records** in the activity log hold the session and tool ids, the transcript path, the working directory with home as `~`, the tool's name, the amounts in micro-dollars, the cap and the cause words of a floor; never a command, a prompt or a reason.

## What the plan limits keep

`watchdeck limits record` gets its input from the plugin, or from a status line script you wrote. It keeps each limit's percentage and reset time and when they were reported, in one file per session under `<state dir>/limits/claude` (directory 0700, files 0600, named by the session id), and nothing else from that input. Files unchanged for eight days go with the next write; `watchdeck uninstall --purge` removes all of them. watchdeck makes no request for these figures and reads no credentials. They are information only: no rule or budget depends on them, and a program running as you can write false ones.

## Verify a release

Every release ships `checksums.txt`, a keyless cosign bundle `checksums.txt.sigstore.json` and a GitHub build-provenance attestation, all made by this repository's release workflow for the tag. You need cosign 3.x (`brew install cosign`). The identity is bound to the tag, so substitute the tag you downloaded:

```sh
tag=v0.1.0          # the release you downloaded; the archive, checksums.txt and checksums.txt.sigstore.json sit beside each other
cosign verify-blob \
  --certificate-identity "https://github.com/Panda-Taps-LLC/watchdeck/.github/workflows/release.yml@refs/tags/$tag" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  --bundle checksums.txt.sigstore.json checksums.txt
grep watchdeck_0.1.0_darwin_arm64.tar.gz checksums.txt | shasum -a 256 -c    # your archive; sha256sum -c on Linux
```

The second channel is Rekor plus the workflow identity, not a second download. A public repository's attestation is recorded in the public Rekor log, and `gh` checks it against the signer workflow. `gh` must be signed in to any GitHub account:

```sh
gh attestation verify watchdeck_0.1.0_darwin_arm64.tar.gz \
  --repo Panda-Taps-LLC/watchdeck \
  --signer-workflow Panda-Taps-LLC/watchdeck/.github/workflows/release.yml
```

A failure means the bundle or the attestation was not made by this repository's release workflow for that tag: a wrong tag in the identity, a re-signed or tampered file, or an archive that is not from that release. Do not install it; report it as above.

The release workflow signs and attests only when GitHub reports the repository's visibility as `public`. Any other value, including an absent one, produces an unsigned draft, and the job summary says so. The repository went public on 2026-11-04, and v0.1.0 (2026-11-05) is the first signed release. An archive without a `checksums.txt.sigstore.json` beside its `checksums.txt` is such an unsigned draft. The installer does these checks for you: `scripts/install.sh --verify` (or `WATCHDECK_VERIFY=1`) runs the `gh` line above on the downloaded archive when `gh` is signed in, else the cosign line on `checksums.txt` with the bundle from the release, and then the sha256 check; it refuses when neither tool is usable, reports a release without the bundle as an unsigned draft, and installs nothing when any of that fails. In CI it is tested against stubs for both tools (`scripts/test-install.sh`, cases 9 to 14). Against the real v0.1.0 release on 2026-11-05 its cosign route ran and passed; its `gh` route has run against stubs only.

## Supported versions

The latest minor release is supported: v0.6.x as of 2026-12-31. Reports against `main` are welcome. Releases are signed from the public repository only.
