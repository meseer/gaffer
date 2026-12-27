# Design: gaffer review service

**Status:** proposal, parked. Nothing here is built, and there is no plan to build it now.

## Summary

Replace the self-hosted GitHub Actions runner for reviews with a small service on the Mac. It asks GitHub which PRs need a review, runs `agy`, Claude or Codex on a read-only copy of the code, and posts the result as the gaffer GitHub App.

- **Merge blocking does not depend on GitHub Actions.** The service sets the same `review` commit status as today.
- **Progress is visible in GitHub.** A live check run on the PR shows each stage while the review runs.
- **Approvals are possible but should not be the gate.** Whether an App's approval counts as a required approval needs a test first.

## Why

Reviewer logins are files owned by the `ci` user. Every job on a runner under `ci` can read them, including build scripts and their dependencies.

A separate `ci-review` user with its own runner would keep builds away from the logins, but not workflows: anyone who can push a branch can write a workflow that targets that runner. A check on the Mac that accepts only workflows from `main` would not close this either, because `main` is unprotected on our private repos, so anyone with push access can change it.

The service removes the cause. **A repository can change what is reviewed, but not what runs on the Mac.**

### Goals

1. No code from a repository is ever executed by either service user. Repository configuration is read as data only.
2. Merge blocking at least as strong as today.
3. Progress and failures visible on the PR, without access to the Mac.
4. One setup per Mac, covering private and public repos.
5. Core logic independent of GitHub, so GitLab can be added later.

### Non-goals

- Builds and tests. They stay in GitHub Actions under `ci`.
- Pushing fixes to PRs.
- The weekly steward. It can move later on the same base.

## How it works

```
GitHub  <--- poll / post --->  coordinator (user: gaffer)  --- files --->  reviewer (user: ci-review)
                               holds the GitHub App key                    holds the AI logins
```

Two macOS users, so that neither part holds both kinds of credential:

| | Coordinator | Reviewer |
|---|---|---|
| **Credentials** | Key of the service's own GitHub App | `agy`, Claude and Codex logins |
| **Reads untrusted PR content** | Only to copy it | Yes |
| **Can write to GitHub** | Yes | No |

One round:

1. **Find work.** About once a minute, list open PRs in the repos where the App is installed. A round is due when the head commit has no finished review, or the owner has replied since the last one. This decision is new code. Today it is made by the caller workflow's triggers and the owner-comment condition on the `Prepare` job in `review.yml`, which also ignores comments that carry gaffer's own marker.
2. **Claim it.** Set `review` to `pending` and open a check run.
3. **Prepare.** Fetch the head commit and write the diff, thread and configuration to a new folder. Git hooks, submodules and filters are disabled. Configuration and prompts come from the default branch, never from the PR.
4. **Review.** Run the first available provider as `ci-review`, with today's read-only gates. If it hits a limit or fails, try the next one.
5. **Check the result.** Validate the JSON against the schema, and refuse to post anything that looks like a credential.
6. **Post.** Stop if the PR has moved to a newer commit. Otherwise post the review, set the final status, and complete the check run.

`modules/review/` already does most of steps 3 to 6 and should be reused, **except for custom tier scripts**. Today a repository can supply `.github/review/tier.sh`, which gaffer runs with `bash`. The service must not run it: anyone who can change `main` could then run code next to the App key. The service uses only its installed `default-tier.sh`, with `high_risk` and `light` paths from `.github/gaffer.yml`. The new parts are polling, claiming, the user split and the check run.

If a new commit arrives during a round, the round is cancelled and a new one starts. On restart, any round left `pending` by the service is started again.

### A separate GitHub App

The current gaffer App's private key is stored in every repository's Actions secrets, because the workflows need it. Anyone who can push a branch could write a workflow that reads the key and sets `review` to green. Pinning the check to that App would not stop them.

The service therefore gets **its own App**, whose key exists only on the Mac and is never stored in GitHub. The required check is pinned to this App. The current App stays as it is for the steward and for rollback, and its status is no longer trusted as the gate.

## Merge blocking

GitHub blocks a merge because of a **required status check**, not because of Actions. A required check can be a commit status or a check run, and [can be pinned to one App](https://docs.github.com/en/repositories/configuring-branches-and-merges-in-your-repository/managing-protected-branches/about-protected-branches), so no other integration can set it green.

| Repository | Today | With the service |
|---|---|---|
| **Private, GitHub Free** (`pitchside`, `fistful-*`) | **Nothing enforces it.** GitHub refuses branch protection there ("Upgrade to GitHub Pro or make this repository public"). `review` blocks only because agents and the Dependabot merge script respect it. | Same |
| **Public** (`gaffer`) | Protection is on, but only `Test` is required | Make `review` required and pin it to the service's App |

Moving away from Actions therefore loses nothing. To get real enforcement on private repos, the plan has to change; the service cannot replace that.

**When the Mac is off,** no status is posted. A required check that has not reported blocks the merge, which is the safe result. Where nothing is enforced, a PR with no `review` status must be treated as not reviewed. The Dependabot merge script already does this.

## Approvals

The App can submit PR reviews, and the reviews API accepts `APPROVE` and `REQUEST_CHANGES`. Today gaffer only comments and sets the status.

**What is not certain:** GitHub's documentation says required approvals come from reviewers "with write permissions". The service's App would have read-only access to repository contents, so its approval might not count. Giving it write access would let a stolen App key push code, which is a bad trade for an approval.

**Proposal:**
- The `review` status stays the gate.
- Add an opt-in setting, `review.approve`, off by default. When on, gaffer approves a clean round and requests changes when a finding is open. A new commit needs a new round, so an old approval must be dismissed.
- Before building it, test on a throwaway public repo whether the App's approval satisfies a one-approval rule with read-only contents.

## Progress and feedback in GitHub

GitHub Apps can create [check runs](https://docs.github.com/en/rest/checks/runs), which appear on the PR next to CI jobs and can be updated while in progress. The App needs the **Checks: read and write** permission. For rollout step 1, that means adding it to the current App and accepting it on each installation.

What a PR would show during a round:

> **gaffer** · in progress · *Claude is reviewing (3 min)*
>
> | Stage | Result |
> |---|---|
> | Prepare | done, 14 files, high tier, round 2 |
> | Antigravity | skipped, usage limit until 18:40 |
> | Claude | running, 3 min |
> | Post | waiting |

- **Updates:** on every stage change, and about once a minute while a model runs.
- **When finished:** the verdict, open findings, model and usage. The detailed review stays a PR review with inline comments, as today.
- **On failure:** the reason, the next step, and the end of the log with credentials removed. The full log stays on the Mac and is read with `gaffer review logs`.
- **Run again:** GitHub's re-run button resets the check suite to `queued`, which polling should be able to detect. A `/gaffer review` comment from the owner does the same and is the fallback.
- **Cancel:** custom buttons are delivered only by webhook, so they are left out. A new commit cancels a round.

The check run is for progress and `review` remains the gate, so existing tools keep working. Both must always end with the same result.

**Delay:** polling adds up to a minute before the first sign of life. If that is annoying, a tiny GitHub-hosted workflow could set `review` to `pending` as soon as a PR opens. It would also make an offline Mac visible. Webhooks would be instant but need a public endpoint, so they are not proposed.

**API use:** the App may make at least 5,000 requests an hour. Listing PRs once a minute costs 60 an hour per repo, plus requests for active PRs.

## GitLab

Finding work, reading a change and posting a result go behind one interface, with GitHub as the first implementation. Everything between those steps stays the same.

| Need | GitHub | GitLab |
|---|---|---|
| **Gate** | Required status `review` | External commit status, with "Pipelines must succeed" (all tiers) |
| **Progress** | Check run | The same status set to `running`, plus one comment that is edited |
| **Required approvals** | Branch rules | Premium and Ultimate only |

GitLab's separate "external status checks" are a poor fit: they need Ultimate and fail after two minutes in `pending`. Still to confirm: that a pipeline created only from an external status satisfies "Pipelines must succeed". GitLab should not be built until there is a repo that needs it.

## Security

| Threat | Protection | What remains |
|---|---|---|
| A PR or workflow runs code as the reviewer | The service never executes repository content, and `ci-review` has no runner | A bug in git or an AI CLI |
| PR text tricks the model into leaking a login | Read-only gate limited to the checkout; output scan before posting; the reviewer has no GitHub access | An encoded secret could pass the scan |
| Stolen key of the service's App | Only on the Mac, under a separate user; never in GitHub secrets; no write access to contents or Actions | Fake reviews and a forged `review` status until the key is revoked |
| Stolen key of the current App | The gate does not trust it | It can still post comments and re-run workflows, as today |
| A build reads the logins | Builds run as `ci`, which cannot read `ci-review`'s files | Someone with admin rights on the Mac |
| Strangers use up AI quota on public repos | Automatic reviews only for collaborators; others wait for an owner's comment | |

The service would be installed as a root-owned binary and updated only by hand, so a push to `gaffer` cannot change what runs.

## Costs and alternatives

**Costs:** a long-running service to maintain, logs outside GitHub, up to a minute of delay, and no reviews while the Mac is off. Self-hosted reviews already have that last limit.

| Alternative | Why not |
|---|---|
| Keep today's runner under `ci` | Builds and logins share one user |
| A `ci-review` user with its own runner | Anyone with push access can still target it |
| The same, accepting only workflows from `main` | `main` is unprotected on private repos |
| A throwaway virtual machine per review | Strong isolation, but heavier, and the logins still have to be passed in |
| GitHub-hosted runners for everything | `agy` and Codex logins would have to live in GitHub; `agy`'s file appears to refresh itself, so a stored copy could go stale |

## Rollout

Each step is useful alone and can be stopped there.

1. **Check run on today's workflow.** Add live progress to the existing Actions reviews. This tests the GitHub experience before any service exists.
2. **Service in shadow mode** on `fistful-api`, posting under a different status name next to the current reviews. Compare results for a week.
3. **Switch `fistful-*`** to the service and remove their review runners.
4. **Public repos,** starting with `gaffer`, with `review` required and pinned to the App.
5. **`pitchside`,** once its Claude Cloud fallback is either ported or dropped, and its `.github/review/tier.sh` is converted to paths in `.github/gaffer.yml`.

To roll back, re-enable the review workflow. It stays in place, disabled, until step 5 is done, and signs in with the current App. On repos where `review` is pinned to the service's App, the pin has to be removed too.

## Open questions

To settle if this is picked up again.

1. **Is polling with up to a minute of delay acceptable?** Recommended: yes.
2. **Should gaffer approve PRs, or only set the status?** Recommended: status only, with approvals opt-in after the test.
3. **Is enforcement on private repos worth a paid GitHub plan?** Recommended: not for now. `review` stays a convention there.
4. **Start with step 1 alone?** Recommended: yes. It gives the progress view early, and most of it is reused by the service.
