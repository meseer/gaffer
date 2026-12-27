# Onboarding Guide

How to install `gaffer`, prepare a Mac runner (one-time per machine), and onboard any
private or public repository.

---

## 1. Install the `gaffer` CLI

```bash
# Recommended (macOS & Linux):
brew install meseer/tap/gaffer

# Or build from source (Go stdlib-only, zero dependencies):
git clone https://github.com/meseer/gaffer.git && cd gaffer
go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer
```

Make sure `gh` is installed and authenticated (`gh auth status`).

---

## 2. One-time setup per Mac & GitHub account (private repos)

Skip this section if you are only onboarding **public** repositories (jump to
[§4 Public repositories](#4-onboarding-a-public-repository)).

1. **Create a dedicated headless runner user (`ci`):** Create a standard macOS account
   named `ci` (no admin rights needed for day-to-day runs) and install the provider CLIs
   you want to run locally (`agy`, `claude`, and/or `codex`) plus `gh` and `jq` via
   Homebrew (`/opt/homebrew/bin`).
2. **Log each reviewer CLI in once per Mac:**
   ```bash
   gaffer auth agy       # ~ci/.gemini/antigravity-cli/
   gaffer auth claude    # ~ci/.config/gaffer/claude-oauth-token (1-year token)
   gaffer auth codex     # optional: ~ci/.codex/auth.json
   ```
   Every private repo runner on this Mac shares these `0600` login files—no per-repo
   provider secrets needed. (`gaffer onboard` also detects missing logins and offers to
   set them up interactively.)
3. **Create your optional `gaffer[bot]` review identity App (one-time per GitHub account):**
   ```bash
   gaffer auth app <owner/first-repo>
   ```
   This runs GitHub's 1-click App Manifest flow (`Contents: read` only—cannot push,
   merge, or edit workflows), saves the credentials in macOS Keychain, and opens the
   installation page. Choose **All repositories** so every future `gaffer onboard` reuses
   `gaffer[bot]` with zero browser clicks. (See [`docs/github-app.md`](github-app.md) to
   upload one of the 8 mascots in `assets/avatars/`.)

---

## 3. Onboarding a private repository (1 command)

From inside the repository checkout:

```bash
cd /path/to/your-repo
gaffer onboard
```

`gaffer onboard` walks through four steps with sensible defaults and zero duplicate
prompts:

1. **Modules & single PR:** Asks which modules to enable (`review`, `steward`,
   `dependabot` — all default Yes), scaffolds them inside a clean temporary
   `git worktree` off `origin/<default-branch>`, creates any missing GitHub labels
   (such as `dependencies`), opens **one single PR**, and leaves your checkout untouched.
   *(Pass `--local` to write files locally instead of opening a PR, or `--modules review`
   to pick a subset.)*
2. **Headless Mac LaunchDaemon runner:** Registers `<repo>-ci` under `ci`, copies
   `.path` and `runsvc.sh`, installs `/Library/LaunchDaemons/gaffer.runner.<repo>.plist`,
   sets repo variable `REVIEW_RUNNER`, and installs the daily 04:30 disk prune daemon
   (`gaffer.prune`). Automatically skipped if a matching review runner is already online.
3. **Zero-token TUI status plugins:** Installs Claude Code and Antigravity runner status
   plugins if not already installed. *(If Claude Code still uses pitchside's legacy
   `tools/ci-runner/mod`, switch explicitly with
   `gaffer plugins install --claude --replace-legacy`.)*
4. **Credentials & health check:**
   - Applies your saved `gaffer[bot]` review App (and mirrors `GAFFER_APP_*` to
     Dependabot secrets automatically when Dependabot is selected).
   - Launches the 1-click **per-repo** Dependabot merge App (`Contents: write`,
     `Workflows: write`), pre-selecting only this single repository on GitHub's install
     page after a 6-second instruction countdown.
   - Verifies per-Mac reviewer logins (`agy`, `claude`, `codex`) and finishes with
     `gaffer doctor`.

Merge the opened PR once its checks turn green, and your repository is live!

---

## 4. Onboarding a public repository

> **Security rule:** **Never** register a self-hosted runner on a public repository
> (`gaffer runner add` refuses public repositories unconditionally). Even with GitHub's
> "Require approval for all outside collaborators" enabled, a single approved fork PR
> can edit its own `pull_request` workflow to execute arbitrary commands under `ci`
> (exposing private runners and local CLI logins on that Mac).

For public repositories, `gaffer` runs Claude reviews on GitHub-hosted `ubuntu-latest`:

```bash
# 1. Force Claude before opening the onboarding PR (otherwise Prepare reads main,
#    finds no .github/gaffer.yml yet, and queues Antigravity on a nonexistent runner):
gh variable set REVIEW_BACKEND --body claude --repo <owner>/<repo>

# 2. Run guided onboarding (auto-detects public repo, skips self-hosted runner,
#    opens the PR, and offers to store CLAUDE_CODE_OAUTH_TOKEN):
cd /path/to/public-repo
gaffer onboard
```

Optionally commit a 2-line `.github/gaffer.yml` restricting review backends to Claude
(note: `.github/gaffer.yml` is always read from `main`, so it takes effect only after it
is merged onto your default branch):

```yaml
review:
  backends: [claude]
```

And if you enable `review-retry.yml` on a public repo (which has no self-hosted runner),
set `REVIEW_RETRY_RUNNER` to `"ubuntu-latest"` (or pass `with: runner: '"ubuntu-latest"'`
in `review-retry.yml`).

---

## 5. Verify your setup

Run at any time to check local Mac health, runner status, `.github/gaffer.yml` syntax,
logins, secrets, and Dependabot labels:

```bash
gaffer doctor
gaffer runner status
```

Next: read the [**User Guide**](user-guide.md) for day-to-day PR reviews, configuration,
avatars, and upgrades.

---

## 6. Advanced / Manual setup

Everything below is automated by `gaffer onboard` / `gaffer enable` / `gaffer runner add`,
documented here for manual inspection or custom setups.

### Manual caller workflow (`.github/workflows/review.yml`)

Pass only the optional secrets `gaffer` uses—never `secrets: inherit`:

```yaml
name: Review

on:
  pull_request:
    types: [opened, synchronize, reopened, ready_for_review]
  issue_comment:
    types: [created]

concurrency:
  group: >-
    review-${{ github.event.pull_request.number || github.event.issue.number }}-${{
    (github.event_name == 'pull_request' ||
     (github.event.action == 'created' &&
      github.event.comment.user.login == github.repository_owner &&
      !contains(github.event.comment.body, '<!-- gaffer-review'))) && 'round' || github.run_id }}
  cancel-in-progress: true

permissions:
  contents: read
  pull-requests: write
  issues: write
  statuses: write
  id-token: write

jobs:
  review:
    uses: meseer/gaffer/.github/workflows/review.yml@v0
    secrets:
      CLAUDE_CODE_OAUTH_TOKEN: ${{ secrets.CLAUDE_CODE_OAUTH_TOKEN }}
      GAFFER_APP_ID: ${{ secrets.GAFFER_APP_ID }}
      GAFFER_APP_PRIVATE_KEY: ${{ secrets.GAFFER_APP_PRIVATE_KEY }}
```

Optional quota-retry cron (`.github/workflows/review-retry.yml`):

```yaml
name: Review retry

on:
  schedule:
    - cron: '8,23,38,53 * * * *'
  workflow_dispatch:

concurrency:
  group: review-retry
  cancel-in-progress: false

permissions:
  contents: read
  actions: write
  statuses: write
  pull-requests: read

jobs:
  retry:
    uses: meseer/gaffer/.github/workflows/review-retry.yml@v0
    secrets:
      GAFFER_APP_ID: ${{ secrets.GAFFER_APP_ID }}
      GAFFER_APP_PRIVATE_KEY: ${{ secrets.GAFFER_APP_PRIVATE_KEY }}
```

### Manual headless macOS LaunchDaemon runner

Because the `ci` user on macOS has no GUI login session, run each runner as a
**LaunchDaemon** in `/Library/LaunchDaemons` with `UserName` set to `ci` (do **not**
use `./svc.sh`, which installs a `LaunchAgent` under `~/Library/LaunchAgents` and won't
start headlessly or survive reboots):

1. Mint a registration token:
   ```bash
   TOKEN=$(gh api --method POST repos/<owner>/<repo>/actions/runners/registration-token --jq .token)
   ```
2. Unpack `actions-runner` into `/Users/ci/runners/<repo>`, register as `ci`, **then**
   write `.path` (copying from an existing `/Users/ci/actions-runner/.path` if one exists
   on this Mac, or writing the default Homebrew/user `PATH` below) and copy `bin/runsvc.sh`.
   Setting `.path` **after** `config.sh` is required because `config.sh` overwrites `.path`
   with the invoking shell's `PATH`; `runsvc.sh` loads `.path` so `/opt/homebrew/bin` is on
   `PATH` under `launchd`:
   ```bash
   sudo -u ci mkdir -p /Users/ci/runners/<repo>
   # Extract actions-runner-osx-arm64 tarball into /Users/ci/runners/<repo>
   sudo -u ci bash -c "cd /Users/ci/runners/<repo> && ./config.sh \
     --url https://github.com/<owner>/<repo> --token '$TOKEN' \
     --name <repo>-ci --labels self-hosted,macOS,ARM64,<repo>-ci --unattended"
   if [ -f /Users/ci/actions-runner/.path ]; then
     sudo -u ci cp /Users/ci/actions-runner/.path /Users/ci/runners/<repo>/.path
   else
     printf '/opt/homebrew/bin:/Users/ci/.local/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin\n' | \
       sudo -u ci tee /Users/ci/runners/<repo>/.path >/dev/null
   fi
   [ -f /Users/ci/actions-runner/.env ] && sudo -u ci cp /Users/ci/actions-runner/.env /Users/ci/runners/<repo>/.env
   sudo -u ci cp /Users/ci/runners/<repo>/bin/runsvc.sh /Users/ci/runners/<repo>/runsvc.sh
   ```
3. Install `/Library/LaunchDaemons/gaffer.runner.<repo>.plist` owned by `root:wheel`
   (`chmod 644`):
   ```xml
   <?xml version="1.0" encoding="UTF-8"?>
   <!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
   <plist version="1.0">
   <dict>
     <key>Label</key><string>gaffer.runner.<repo></string>
     <key>UserName</key><string>ci</string>
     <key>WorkingDirectory</key><string>/Users/ci/runners/<repo></string>
     <key>ProgramArguments</key>
     <array><string>/Users/ci/runners/<repo>/runsvc.sh</string></array>
     <key>EnvironmentVariables</key>
     <dict>
       <key>HOME</key><string>/Users/ci</string>
       <key>ACTIONS_RUNNER_SVC</key><string>1</string>
     </dict>
     <key>RunAtLoad</key><true/>
     <key>KeepAlive</key><true/>
     <key>StandardOutPath</key><string>/Users/ci/runners/<repo>/stdout.log</string>
     <key>StandardErrorPath</key><string>/Users/ci/runners/<repo>/stderr.log</string>
   </dict>
   </plist>
   ```
   Bootstrap it and optionally point `REVIEW_RUNNER` at it:
   ```bash
   sudo launchctl bootstrap system /Library/LaunchDaemons/gaffer.runner.<repo>.plist
   gh variable set REVIEW_RUNNER --body '["self-hosted","macOS","ARM64","<repo>-ci"]' --repo <owner>/<repo>
   ```
