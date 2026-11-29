# FLOW

How work moves from idea to merged in this repo. Skills do the work; this file
says which skill runs when, what it must leave behind, and when it is done.

Rule zero: **a stage reads the previous stage's artifact, never the chat.**
Every stage can start in a fresh session from what is on disk or in the tracker.

This file is tracker-agnostic: it speaks in **states**. How states show up on a
board, which labels exist and the commands to move a card live in
[docs/agents/board.md](docs/agents/board.md). New project, new board → swap that file, keep this one.

## States

One issue per unit of work. Its state is the single source of truth.
`plans/README.md` is history, not a status board.

| State | True when | Leaves via | Moved by |
|---|---|---|---|
| `new` | issue exists | triage picks lane, or rejects | `/andboson:triage` |
| `shaping` | open questions remain | AC written and approved | `/grill-with-docs` + **you** |
| `blocked` | waiting on a person's answer | answer arrives → back to `shaping` | — |
| `ready` | has acceptance criteria you approved | an agent picks it up | `/andboson:implement` |
| `building` | branch exists, no PR yet | draft PR opened | `/andboson:implement` |
| `verifying` | draft PR open; agent reviewing and fixing | review clean, CI green, PR marked ready | `/code-review`, Auto-fix |
| `awaiting-merge` | PR ready for review | **you** merge | you |
| `done` | merged | — | tracker automation |
| `rejected` | won't do; one-line reason in the issue | — | `/andboson:triage` |

**Definition of ready**: an **agent brief** comment on the issue (current/desired
behavior, AC, out of scope), glossary terms used, a CHANGELOG or ADR plan if behavior
changes, lane chosen. Nothing enters `ready` without all four.

The brief is the contract; the issue body is context. AC cover **this issue only**:
work that belongs to another issue goes in that issue's AC, ordering goes in blocking
links, release timing goes in a milestone.

## Lanes

**Small lane**: one issue → one PR. Most work (#23, #27, #32).

**Spec lane**: a feature that needs several PRs (#33 record/proxy mode). The spec is
the parent issue; tickets are sub-issues with blocking edges. Each ticket moves
through the states on its own; the parent is `done` when its last child is.

Pick the lane in triage. When unsure, small lane; promote if the PR passes ~400 changed lines.

## Stages

| # | Stage | Skill | Reads | Leaves behind | Exit state |
|---|---|---|---|---|---|
| 0 | Intake | `/improve`, you, users | code, `plans/findings.md` | issue | `new` |
| 1 | Triage | `/andboson:triage` | issue | lane, category, brief in the issue | `shaping` / `ready` / `rejected` |
| 2 | Shape | `/grill-with-docs` | issue, `GLOSSARY.md`, `docs/adr/` | AC in the issue; glossary/ADR committed | `ready` (after **you approve**) |
| 3 | Spec *(spec lane)* | `/to-spec` → `/to-tickets` | shaped issue | parent spec + sub-issues with blocking edges | children `ready` |
| 4 | Build | `/andboson:implement` · `/implement-spec` | issue AC | branch, commits, tests asserting the AC, draft PR | `verifying` |
| 5 | Verify | `/code-review` + `go-review` | diff, issue AC, `GLOSSARY.md` | findings fixed and pushed | `awaiting-merge` |
| 6 | Ship | `/pr` + app Auto-fix (on by default) | PR | PR body quoting the AC; CI green, comments addressed | `done` (after **you merge**) |
| 7 | Learn | `/retro` | sessions, review findings | CLAUDE.md / lint / skill changes | — |

## Gates

Human gates, and only these:
1. **Approve the AC**: `shaping → ready`. Cheapest place to be wrong.
2. **Merge**: `awaiting-merge → done`.

Everything else is automated: `make fmt lint test audit`, CI, `/code-review`.
Add a human checkpoint only after an automated one has let something bad through.

## WIP limits

Agent WIP is cheap; yours isn't. Limit the states that wait on you:
- `awaiting-merge` ≤ 3. Full → agents don't open new PRs.
- `shaping` ≤ 2 in active grilling.

## Hard rules

- **Acceptance criteria are the thread.** Shape writes them, Build tests them,
  Verify checks against them, the PR body quotes them.
- **Done means pushed.** Work staged in a worktree is not done. Build ends with a draft PR.
- **One PR per issue, based on `main`.** Stack only when a dependency is real, say so
  in the PR body, and retarget to `main` before the base merges.
- **The stage that finishes moves the card.** Moving the card is part of the exit
  criterion, not an afterthought.
- **Glossary words in code, issues and PRs.** New term → add it in Shape, not in review.
- **Behavior changes are written down.** A breaking fix gets a CHANGELOG **Breaking**
  entry (#23 new 400s). A design choice someone could reasonably argue the other way
  gets an ADR (#25 match precedence).

## Running it

The driver is `/andboson:flow`:

```
/andboson:flow             # what waits on you, and the next step
/andboson:flow #N          # where #N really is, and its next step
```

It fixes the card, checks the stage's exit criterion, names the next step and runs it
when you confirm, then routes again. It stops at the gates (approving a brief, merging)
and at steps only you can start.

| Step | Runs from `/flow` |
|---|---|
| `/andboson:triage`, `/andboson:implement` | yes (forks, model-invocable, board-aware) |
| card moves, push, draft PR, Auto-fix | yes (CLAUDE.md) |
| `/code-review`, `andboson:go-review` | yes |
| `/grill-with-docs`, `/to-spec`, `/to-tickets`, `/implement-spec`, `/retro` | no: user-invoked only, `/flow` gives you the line to type |
| merge | never: yours |

Weekly: `/retro` on the week's sessions; turn each repeated review finding into
a lint rule, a test, or a CLAUDE.md line.

## One-time setup

- [ ] `/setup-matt-pocock-skills`: GitHub tracker, triage labels, `docs/adr/`. Point it at `docs/agents/board.md`.
- [ ] Board setup in [docs/agents/board.md](docs/agents/board.md#one-time-setup).
- [ ] Triage the 13 issues in To Refine.
- [ ] Clean up leftovers: worktrees under `.claude/worktrees/`, local `advisor/*` branches (their PRs are merged).
- [ ] Re-land plan 006: PR #21 merged into `andboson/update-module-path`, not `main`, so `make generate`
      is still in the Makefile and CI on `main`.
