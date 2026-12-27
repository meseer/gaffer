# Adopting `gaffer` in a repository

> **Fastest path:** Use the [`gaffer` CLI](cli.md) to scaffold workflows, register the headless Mac runner, and check repo secrets in one command:
> ```bash
> gaffer onboard meseer/<repo>
> ```
> The manual steps below document everything `gaffer onboard` automates.

## 1. Zero-config workflow

Add `.github/workflows/review.yml` (passing only the optional secret `gaffer` uses—never `secrets: inherit`):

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
```

Optional: add `.github/workflows/review-retry.yml` to automatically re-run rounds that hit provider quota limits (runs on your self-hosted runner at 0 billed GitHub minutes):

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
```

## 2. Register a self-hosted Mac runner (headless `ci` user)

Under a personal GitHub account, self-hosted runners are registered per repository. Because the `ci` user on macOS has no GUI login session, run each runner as a **LaunchDaemon** in `/Library/LaunchDaemons` with `UserName` set to `ci` (do **not** use `./svc.sh`, which installs a `LaunchAgent` under `~/Library/LaunchAgents` and won't start headlessly or survive reboots).

1. Mint a registration token from your own shell:

   ```bash
   TOKEN=$(gh api --method POST repos/meseer/<repo>/actions/runners/registration-token --jq .token)
   ```

2. Unpack `actions-runner` into `/Users/ci/runners/<repo>`, register as `ci`, **then** copy `.path` (and `.env` if present) from the existing runner and copy `bin/runsvc.sh` into place. Copying `.path` **after** `config.sh` is required because `config.sh` sources `env.sh` and overwrites `.path` with the invoking shell's `PATH`; `runsvc.sh` (not `run.sh`) is what loads `.path` so `/opt/homebrew/bin` (`gh`, Homebrew `python3`, `codex`) is available under `launchd`:

   ```bash
   sudo -u ci mkdir -p /Users/ci/runners/<repo>
   # Extract the actions-runner-osx-arm64 tarball into /Users/ci/runners/<repo>
   sudo -u ci bash -c "cd /Users/ci/runners/<repo> && ./config.sh \
     --url https://github.com/meseer/<repo> --token '$TOKEN' \
     --name <repo>-ci --labels self-hosted,macOS,ARM64,<repo>-ci --unattended"
   sudo -u ci cp /Users/ci/actions-runner/.path /Users/ci/runners/<repo>/.path
   [ -f /Users/ci/actions-runner/.env ] && sudo -u ci cp /Users/ci/actions-runner/.env /Users/ci/runners/<repo>/.env
   sudo -u ci cp /Users/ci/runners/<repo>/bin/runsvc.sh /Users/ci/runners/<repo>/runsvc.sh
   ```

3. Install a LaunchDaemon at `/Library/LaunchDaemons/gaffer.runner.<repo>.plist` owned by `root:wheel` (`chmod 644`), running `runsvc.sh` with `HOME` and `ACTIONS_RUNNER_SVC` set explicitly (so `agy` finds its login under `/Users/ci` and the runner operates in service mode):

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

   Then bootstrap it:

   ```bash
   sudo launchctl bootstrap system /Library/LaunchDaemons/gaffer.runner.<repo>.plist
   ```

4. Optional (saves billed Actions minutes on private repos): set repository variable `REVIEW_RUNNER` to `["self-hosted","macOS","ARM64","<repo>-ci"]` so `Prepare` and `Verdict` also run on the Mac runner.

## 3. Optional repository customization

All customization is optional and read from `main`:

- **`.github/gaffer.yml`** — Single declarative config file for all `gaffer` modules (omit if defaults are enough):
  ```yaml
  review:
    # backends: [antigravity, claude, codex]  # opt in to Codex
    # avatar: off                             # off (default) | by-model | random | film-owl | film-bot | film-cat | film-lantern | soccer-bulldog | soccer-owl | soccer-bot | soccer-fox
    high_risk:
      - src/queries.ts
      - src/people.ts
    light:
      - generated/*
  ```
- **`.github/review/instructions.md`** — Extra repo-specific guidance appended to `gaffer`'s base review prompt.
- **`.github/review/prompt.md`** — Full prompt replacement (e.g. for repos like `pitchside` with their own numbered standards doc).
- **`.github/review/tier.sh`** — Custom path → `high`/`normal`/`light` script (or pass `high_risk_globs` / `light_globs` inputs in `review.yml`).
- **Opting in to Codex:** pass `backends: '["antigravity","claude","codex"]'` in `with:` (default is `["antigravity","claude"]`).
- **Repository variables (no commit needed):**
  - `REVIEW_BACKEND`: `auto` (default), `antigravity`, `claude`, or `codex`.
  - `REVIEW_RUNNER` / `ANTIGRAVITY_RUNNER` / `CODEX_RUNNER` / `CLAUDE_RUNNER` / `REVIEW_RETRY_RUNNER`: JSON runner label arrays.
  - `CODEX_REVIEW_MODEL`: override Codex model across all tiers.
- **Repository secrets (all optional):**
  - `CLAUDE_CODE_OAUTH_TOKEN`: signs in Claude reviews and steward runs on GitHub-hosted runners (`gaffer auth claude <owner/repo>`). Self-hosted runners use the logins on the Mac instead (`gaffer auth agy`, `gaffer auth claude`, `gaffer auth codex`).
  - `GAFFER_APP_ID` & `GAFFER_APP_PRIVATE_KEY`: post reviews, statuses, and steward reports as **`gaffer[bot]`** instead of `github-actions[bot]` (see [docs/github-app.md](github-app.md)).

## Private vs public caller repositories

Because `meseer/gaffer` is public, both **private** and **public** repositories can call its reusable workflows with zero PATs.

> **Important for public repositories:** **Never** register a self-hosted runner on a public repository (`gaffer runner add` refuses public repositories unconditionally). Even with GitHub's "Require approval for all outside collaborators" enabled, a single approved fork PR can edit its own `pull_request` workflow to execute arbitrary commands under the `ci` user (which also hosts your private repo runners and local CLI logins). For public repositories, run Claude reviews on GitHub-hosted `ubuntu-latest` instead (`gaffer auth claude <owner/repo>`). Private repositories are unaffected.
