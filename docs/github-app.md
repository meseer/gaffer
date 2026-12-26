# Posting as `gaffer[bot]` (optional GitHub App identity)

By default, `gaffer` works with zero extra setup using `GITHUB_TOKEN`, so PR comments, commit statuses, and steward issues appear under **`github-actions[bot]`**.

If you want reviews and steward reports to appear under Gaffer's own GitHub identity (**`gaffer[bot]`** with its own name, avatar, and `[bot]` badge), run the 1-click CLI setup once per GitHub account:

```bash
gaffer auth app <owner/repo>
```

That launches GitHub's App Manifest flow with all 5 least-privilege permissions pre-filled, saves the credentials in your macOS Keychain (`~/.config/gaffer/apps/` on Linux), opens the install page once, and pushes `GAFFER_APP_ID`, `GAFFER_APP_PRIVATE_KEY`, and `GAFFER_BOT_LOGIN` automatically. When you install the App on **All repositories**, every future `gaffer onboard` or `gaffer auth app <other-repo>` reuses it with zero browser clicks (if you chose **Only select repositories**, add the new repo on the App's install page).

## Manual setup (equivalent to `gaffer auth app`)

### 1. Create the GitHub App

Go to **GitHub → Settings → Developer settings → GitHub Apps → New GitHub App**:

- **GitHub App name:** `gaffer` (or `<your-handle>-gaffer` if `gaffer` is taken — its slug becomes `<slug>[bot]`)
- **Homepage URL:** `https://github.com/meseer/gaffer`
- **Webhook:** uncheck **Active** (not needed)
- **Repository permissions:**
  - **Contents:** Read-only
  - **Pull requests:** Read and write
  - **Issues:** Read and write
  - **Commit statuses:** Read and write
  - **Actions:** Read and write *(needed for `review-retry` to re-run rate-limited rounds)*

> **Keep `Contents` read-only and omit `Workflows`:** Do not grant `Contents: write` or `Workflows: write` to the shared review App. For Dependabot auto-merge, use a per-repo `DEPENDABOT_MERGE_TOKEN` PAT or a separate merge-only App (`DEPENDABOT_APP_*`; see [docs/dependabot.md](dependabot.md)).
- **Where can this GitHub App be installed?** Only on this account
- Optional: upload an avatar image, then click **Create GitHub App**.

## 2. Generate a private key and install the App

1. On the App's settings page, copy the **Client ID** (`Iv...`) or numeric **App ID**.
2. Click **Generate a private key** (downloads a `.pem` file).
3. Click **Install App** and install it on your repositories (or "All repositories").

## 3. Add the two secrets to caller repositories

```bash
gh secret set GAFFER_APP_ID --body "<Client ID or App ID>" --repo <owner/repo>
gh secret set GAFFER_APP_PRIVATE_KEY --repo <owner/repo> < /path/to/gaffer.private-key.pem

# Optional (recommended): also set a plain repo variable with the App's bot login
# so prior App comments remain recognized on fallback or Dependabot runs (which receive no secrets):
gh variable set GAFFER_BOT_LOGIN --body "<app-slug>[bot]" --repo <owner/repo>
```

> **Release requirement:** Passing `GAFFER_APP_ID` and `GAFFER_APP_PRIVATE_KEY` in a caller workflow requires a `gaffer` release that declares those secrets (`v0.2.0+` / updated `@v0`). GitHub rejects undeclared secrets on older pinned refs with `startup_failure`.

## How `gaffer` uses it

- Trusted write/API jobs (`Prepare`, `Verdict`, `Retry`, `Due`, `Gather`, `Publish`) call `actions/github-token`, which mints a short-lived installation token via `actions/create-github-app-token` downscoped to only the permissions that job needs (`permission-*`), and automatically revokes it when the job finishes.
- **Graceful fallback:** If minting the App token fails (revoked key, missing installation, pending permission change), `actions/github-token` emits a warning and falls back to `GITHUB_TOKEN` (`github-actions[bot]`) rather than blocking reviews.
- **AI model jobs (`Antigravity`, `Codex`, `Claude`) never receive the App key or installation token.**
- Both `review` (`context.sh`, `review-prepare`) and `steward` (`sources/github.py`, `trackers/github.py`) trust comments from both `github-actions[bot]` and `<app-slug>[bot]` (`GAFFER_BOT_LOGIN`) so migrating an existing repository preserves full review and steward history.
- When `GAFFER_APP_ID` or `GAFFER_APP_PRIVATE_KEY` is unset, every workflow falls back automatically to `GITHUB_TOKEN`.

## Avatars

Eight ready-made 512×512 avatars live in [`assets/avatars/`](../assets/avatars/) (4 film-gaffer mascots: `film-owl`, `film-bot`, `film-cat`, `film-lantern`; 4 football-gaffer mascots: `soccer-bulldog`, `soccer-owl`, `soccer-bot`, `soccer-fox`).

- **GitHub App profile avatar:** Upload any of those images on your App's GitHub settings page (**Settings → Developer settings → GitHub Apps → your app → Display information**).
- **Optional per-review mascot badge:** Set `review.avatar` in `.github/gaffer.yml` to `off` (default — single predictable App avatar), `by-model` (`claude` → `soccer-owl`, `antigravity` → `soccer-bot`, `codex` → `soccer-fox`), `random` (rotates across all 8 per review round), or any of the 8 named slugs.
