# `gaffer` CLI

A zero-dependency Go CLI for onboarding repositories to `meseer/gaffer`, managing headless macOS self-hosted runners under the `ci` user, and verifying runner & repository health.

## Install

### Homebrew (recommended)

```bash
brew install meseer/tap/gaffer
```

Upgrade later with `brew upgrade gaffer`. The formula lives in [`meseer/homebrew-tap`](https://github.com/meseer/homebrew-tap) (`Formula/gaffer.rb`) and points at the prebuilt release tarballs (`darwin/arm64`, `darwin/amd64`, `linux/amd64`) using the checksums published in each release's `SHA256SUMS.txt` (updated in the tap repo when cutting a new release).

### Prebuilt release tarballs

Cross-platform release archives (`darwin/arm64`, `darwin/amd64`, `linux/amd64`) plus `SHA256SUMS.txt` are published automatically on GitHub Releases whenever a semver tag (`v0.1.0`, `v0.1.0-rc1`, ...) is pushed via `.github/workflows/release-cli.yml`.

### From source

```bash
git clone https://github.com/meseer/gaffer.git
cd gaffer
go build -o /opt/homebrew/bin/gaffer ./cmd/gaffer
```

## Commands

### `gaffer onboard [owner/repo]`

Guided single-command onboarding:
1. Scaffolds thin `.github/workflows/review.yml`, `.github/workflows/review-retry.yml`, and `AGENTS.md` (optional `--with-config` for `.github/gaffer.yml`).
2. Registers and bootstraps a headless macOS LaunchDaemon runner under `ci` (`gaffer runner add`).
3. Checks `CLAUDE_CODE_OAUTH_TOKEN` presence on the repository and prints a `gaffer doctor` summary.

Flags: `--dir`, `--ref v0` (or `v0.1.0-rc1`), `--with-config`, `--skip-runner`, `--skip-workflows`, `--no-prune-schedule`, `--no-plugins`, `--yes`, `--dry-run`.

### `gaffer enable [flags] <module>[,<module>...]`

Scaffolds thin caller workflow files (`review`, `steward`, `dependabot`) without overwriting customized files unless `--force` is passed (`AGENTS.md`, `CLAUDE.md`, `.github/gaffer.yml`, and `.github/dependabot.yml` are never overwritten).

When run inside a git repository with a GitHub `origin` remote and authenticated `gh`, `gaffer enable` works inside a temporary git worktree off `origin/<default-branch>`, commits the generated files on `gaffer/enable-<modules>`, opens a Pull Request automatically, and leaves your working tree completely clean (pass `--local` to write files directly into `--dir` instead). For `dependabot`, it also creates any missing labels referenced by `.github/dependabot.yml` (such as `dependencies`) on GitHub automatically:

```bash
gaffer enable review
gaffer enable review,steward,dependabot
gaffer enable dependabot              # opens PR with .github/dependabot.yml + dependabot-merge.yml and ensures GitHub labels exist
gaffer enable --local dependabot      # write files locally into --dir without opening a PR
gaffer enable --merge-only dependabot # only write dependabot-merge.yml without generating .github/dependabot.yml
gaffer enable --ref v0.1.0-rc1 --with-config review
```

### `gaffer runner <add|list|status|remove|prune>`

Manages headless macOS LaunchDaemon runners under `/Users/ci/runners/<repo>` and `/Library/LaunchDaemons/gaffer.runner.<repo>.plist`:

```bash
gaffer runner add meseer/fistful-api        # register, copy .path + runsvc.sh, bootstrap LaunchDaemon, set REVIEW_RUNNER
gaffer runner add --dry-run meseer/gaffer   # preview steps and plist without modifying the Mac
gaffer runner list                          # show all gaffer LaunchDaemons + GitHub online/busy status (no sudo needed)
gaffer runner status [--json|--short|--watch] # live multi-runner health with 25s shared cache (see docs/status.md)
gaffer runner remove meseer/fistful-api     # unload daemon, unregister in GitHub, remove local dir
gaffer runner prune [--dry-run]             # prune spent runner versions, _diag logs, and oversized caches now
gaffer runner prune --install               # install daily 04:30 LaunchDaemon (auto-installed by runner add)
gaffer runner prune --uninstall             # remove daily 04:30 LaunchDaemon
```

Key macOS details handled automatically by `gaffer runner add`:
- Downloads and SHA-256-verifies `actions-runner-osx-arm64` once into `/Users/ci/.cache/actions-runner/` (reused across all repos).
- Refuses to attach a self-hosted runner to a **public** repository (use `gaffer auth claude <owner/repo>` for GitHub-hosted `ubuntu-latest` reviews instead).
- Runs `./config.sh` first, **then** copies `.path` (and `.env`) from `/Users/ci/actions-runner/` and installs `bin/runsvc.sh` as `runsvc.sh` so `gh`, Homebrew Python, `agy`, and `codex` are always on `PATH` under `launchd`.
- Installs `/Library/LaunchDaemons/gaffer.runner.<repo>.plist` with `UserName=ci`, `HOME=/Users/ci`, and `ACTIONS_RUNNER_SVC=1`, and sets `REVIEW_RUNNER` so `Prepare`, `Verdict`, and model jobs all run on your Mac.
- Auto-installs (or updates) the daily 04:30 disk prune LaunchDaemon (`gaffer.prune`, root-owned `/usr/local/libexec/gaffer-ci-prune.sh`) unless `--no-prune-schedule` is passed, and installs embedded Claude Code / Antigravity status plugins unless `--no-plugins` is passed. If your Mac already has a separate 04:30 clean-up daemon for `~ci/actions-runner`, both target the same caches harmlessly and you can remove the older one.

### `gaffer plugins <install|status|uninstall>`

Installs and manages the embedded zero-token runner status plugins (no git clone of `meseer/gaffer` required — works out of the box with `brew install meseer/tap/gaffer`):

```bash
gaffer plugins install              # auto-detect Claude Code & Antigravity, install embedded plugins
gaffer plugins install --claude     # Claude Code only (updates ~/.claude/settings.json atomically)
gaffer plugins install --agy        # Antigravity only (links ~/.gemini/config/plugins/gaffer-runner)
gaffer plugins status               # show installed status plugins
gaffer plugins uninstall            # remove gaffer plugin registrations cleanly
```

### `gaffer auth <app|claude|dependabot> [owner/repo]`

Guided setup for optional GitHub Apps and repository secrets:

```bash
gaffer auth app meseer/gaffer                 # 1-click per-account gaffer[bot] review App (saved in Keychain, reused on new repos)
gaffer auth claude meseer/gaffer              # launches 'claude setup-token' and stores CLAUDE_CODE_OAUTH_TOKEN
                                              # (auto-mirrors to Dependabot secrets when .github/dependabot.yml exists)
gaffer auth claude --dependabot meseer/repo   # force mirroring to Dependabot secrets too (--no-dependabot to skip)
gaffer auth dependabot meseer/repo            # 1-click per-repo Dependabot merge App (single-repo blast radius, never expires)
gaffer auth dependabot --pat meseer/repo      # fallback: opens pre-filled fine-grained PAT URL & stores DEPENDABOT_MERGE_TOKEN
```

On private repos with a self-hosted Mac runner where `claude` is already logged in under `ci`, `gaffer` runs the local `claude` CLI natively with zero repository secrets.

### `gaffer doctor [owner/repo]`

Verifies `gh` auth, `ci` user, free disk space, LaunchDaemon runner status, and (for the target repo) visibility, registered runners, `REVIEW_RUNNER`, and `CLAUDE_CODE_OAUTH_TOKEN`.
