# How we work

Choose an outcome from [product priorities](PRODUCT.md). A milestone
describes a capability or a decision. A target release identifies a
planned delivery. A milestone can span versions, and a release can advance
several milestones toward one user outcome. Change the version without
changing the task ID or resetting its progress.

## Local checks

Use Go 1.26, Node.js 24+ for the probe tests, Git and Bash. From the
repository root, enable the tracked hooks once per clone and run the checks.

```sh
git config --local core.hooksPath .githooks
.githooks/pre-commit "$(git hash-object -t tree /dev/null)"
bash tests/hooks.sh
go vet ./...
go build -o bin/omform ./cmd/omform
go test ./...
node --test research/probes/*.test.mjs
```

The pre-commit hook checks staged whitespace and Go formatting without
editing files. Run `gofmt -w path/to/file.go` and stage the intended hunks.
The command above checks the entire index. Go tests check the protocol
example, workspace binding and stdio host.
Run `go test -race -count=1 ./...` for a fresh run with race detection.
For changes to the host, writer or worker, rebuild Roslyn with the
.NET 10 SDK and install the pinned TypeScript compilers. For Go worktree tests on macOS arm64, put gopls 0.24.0 on
PATH. Run uncached
integration checks because Go cannot track changes to the external DLL.

```sh
dotnet build engines/roslyn -c Release
npm ci --prefix engines/typescript --ignore-scripts --no-audit --no-fund
go test -count=1 -tags integration ./internal/roslyn ./internal/typescript ./cmd/omform
```

## Using Omform on Omform

Use a separate Git worktree with one root module. Keep build artifacts,
nested repositories and tool installations outside that worktree.
Use the [installed CLI or MCP server](docs/install.md) with Go, gopls
and cached dependencies. Check the current declaration before editing.

For example, try this reversible exercise on a disposable checkout
without any pending Undo you need to keep.

```sh
omform rename --root "$PWD" --trust-solution go.mod --allow-writes \
  --file internal/language/policy.go --symbol 'Kind.SkipDir(string)' \
  --new-name ShouldSkipDir
```

Save the successful receipt's operation ID. Inspect the diff, run
`go build ./...` and check formatting with `gofmt -l`. To discard the
exercise, substitute that ID below and check the original tree is back.

```sh
omform undo --root "$PWD" --trust-solution go.mod --allow-writes \
  --operation-id "$id"
```

Omform keeps gofmt alignment in previously formatted files. Inspect
unformatted files before running `gofmt -w`. Decide whether to keep each
change before applying another. Only the latest operation is undoable. Even whitespace changes
in a touched file can block Undo. On refusal, inspect the receipt and
current diff. Record any manual repairs and unsupported scopes at handoff.

## Pull request checks

CI runs on pull requests. A newer run cancels the previous run for the
same PR. Every PR checks commit subjects and whitespace. Outside main,
changes limited to top-level Markdown, the installation and Go guides
or LICENSE skip toolchain setup. Other PRs also check formatting, hooks,
Go vet, unit tests and Node probes.

A ready PR into main must pass the GitFlow and fast checks before the
Linux integration and macOS arm64 package jobs start in parallel. Require
all three jobs to succeed before merging. Pushes do not repeat these jobs.
CI builds the package for testing only.

## GitFlow and Conventional Commits

Start a short topic branch from `dev` and target `dev` for review.
Use a descriptive branch name, for example `docs/first-rename`.
Keep each release focused on one small outcome. A milestone can stay open
across several releases.

| Branch | Start from | Integration |
| --- | --- | --- |
| Topic | `dev` | `dev` |
| `release/vX.Y.Z` | Tested revision on `dev` | Stabilize here, then merge into `main`. |
| `hotfix/vX.Y.Z` | `main` | Merge into `main`. |

Only release and hotfix branches in this repository target `main`.
Preserve ancestry with merge commits for promotion and sync `main` back
to `dev` and any active release branch. Tag the promoted revision on
`main` only when authorized to release. CI does not publish artifacts.

Use `type(scope)!: description` with optional scope and optional `!` for
breaking changes. Examples include `feat(host): bind the disposable copy`
and `fix: reject stale inputs`. The [commit-msg hook](.githooks/commit-msg)
lists accepted types. Supply a conventional subject for local merges with
`git merge -m`. CI checks non-merge commits on pull requests.

## Milestone execution

Once a milestone starts, work through its agreed cards sequentially in
dependency order. Verify each card at its stated finish, update its
checkpoint and continue to the next without waiting for another prompt.
If blocked, record the blocker and continue with any independent card
in scope. Keep discovery budgets and publication permissions unchanged.

Close the milestone when the evidence meets its outcome and every
committed card is complete. Then review the cumulative change from the
starting revision through the closing revision. Check the user workflow,
interactions between cards, failure paths and regressions. Use disposable
copies for mutation checks. Record findings with a reproducer and impact.
Track defects separately and resolve any that invalidate the milestone
outcome before expanding scope. Revisit priorities before starting the
next milestone.

## One working record

Use one card or task plan per goal. For a small fix, an existing issue
and a regression test can carry the same information. Keep the record
across worktrees and sessions.

```markdown
## Goal
- Mode — Delivery or Discovery
- Outcome — Who gains which capability, or which decision will this inform?
- Scope — Supported inputs and exclusions
- Finish — Artifact and last authorized step
- Research budget — Experiments or time allowed, including zero

## Acceptance
- [ ] A realistic case produces the expected result.
- [ ] A relevant failure has the expected outcome and side effects.

## Checkpoint
- Verified — Revision, checks passed out of total and evidence
- Remaining — Unmet checks, blockers and next action
- Research spent — Used / allowed
- Decision — Next step and reason
```

## Delivery

1. Choose the smallest useful result. Distinguish a local prototype,
   verified commit, release candidate, merged PR and published release.
   A version or card assignment alone grants no permission to publish.
2. Implement against the acceptance cases. Investigate only blockers to
   those checks. Put unrelated architecture, optimization and research
   ideas in the backlog. Agree on any change to the goal with the user.
3. Verify success and failure at the changed boundary. Reuse earlier
   evidence while its inputs and assumptions hold. Keep skipped checks,
   unsupported environments and actual side effects visible.
4. Verify the artifact at the agreed finish. A local candidate can have
   passing tests while publication remains a separate open task.

## Discovery

State the hypothesis, decision it affects, method, budget and stop rule
before running an experiment. For optimization include baseline, workload,
target and correctness checks. Charge the budget to the question across
sessions, branches and releases. A zero budget still allows implementation,
regression tests and debugging a concrete failure.

Stop at the decision point or budget limit. Record **Adopt**, **Narrow**,
**Defer** with a reopening condition, **Reject** with evidence, or **Extend**
with the unanswered question and an agreed additional budget. A negative
result can complete a card. Track any resulting implementation separately.

## Board and checkpoints

Use the [roadmap](ROADMAP.md) for milestone outcomes. Keep the goal,
acceptance criteria and latest checkpoint together in a record everyone
working on the task can read. An issue, pull request or shared task plan
works without project board access. Use the [template](#one-working-record)
above. Link a public ticket from the pull request when one exists.

At handoff, include the branch and commit, commands run and their results,
the first unmet criterion and any blocker. For Discovery, include the
budget already spent. Give the next person a reproducible example using
shareable inputs. Keep private paths, data and internal links out of
public records.

Develop directly in the [public repository](https://github.com/Locker-Room-Tools/omform).
Use GitHub Issues for public tickets such as reproducible bugs, support
requests and external suggestions. Include the affected version, a minimal
example and the expected and actual results when relevant. Remove secrets
and private project details from examples.

Maintainers plan features and research in draft items on one private
GitHub Project. Search by task ID and scope before creating a card.
Keep the hypothesis, method, observations, budget spent and decision
with the checkpoint. On Adopt, link the research to a private Delivery
card. A public issue is optional. Convert a draft only if the entire
record is intended for publication.

A PR should explain the change, limitations and verification on its own.
Link the public PR from the private card. Keep internal links, private
inputs and research notes off the PR. A public ticket can be added to
the same board without copying internal notes into the ticket.

Use the project's product milestone for the user outcome. Assign a GitHub
repository milestone only when a release version is scheduled. Several
releases can advance one product milestone. Use these statuses on the board.

| Status | Meaning |
| --- | --- |
| Backlog | Candidate work outside the current commitment. |
| Ready | Scope, acceptance and finish are clear. Dependencies are met. |
| In Progress | Work has started. |
| Review | The result is ready for independent checks or integration. |
| Blocked | Record the unmet condition and what will unblock it. |
| Done | Evidence covers every criterion at the agreed finish. |

The coordinator updates and rereads the working record at launch, handoff,
integration, a blocking decision and completion. If a required board update fails,
record pending changes in a local handoff and reconcile before reporting
them as synced. On resume compare the checkpoint with the actual branch
and artifact. Continue at the first unmet check.

## Parallel work and review

Group independent tasks into a wave only when they advance the goal.
Start parallel worktrees from a known revision. Assign each a card, owned
files and focused checks. Return the revision or patch, evidence and gaps.
The coordinator owns shared contracts, integration, the board and final
verification. Integrate ready work without waiting for unrelated experiments.

Revisit priorities at milestone completion, after three to five releases,
when the backlog runs out or when new evidence changes feasibility or value.
Record what users can now do, which assumptions failed and the next useful
outcome. Keep future releases provisional.
