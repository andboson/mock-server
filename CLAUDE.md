# mock-server

Work follows [FLOW.md](FLOW.md); board mapping in [docs/agents/board.md](docs/agents/board.md).

## Standing authorization

These are part of the flow. Do them without asking:

- When Build (`/andboson:implement`) starts: move the card to In Progress.
- After Build commits on a feature branch: push the branch and open a **draft** PR
  against `main` with `Closes #N` (the board moves the card to To Review).
- Right after opening that PR: bind it to the session and turn **Auto-fix** on
  (CI failures, conflicts, review comments). Don't offer it; it is the default here.
- During Verify and Ship: push fixes to that PR branch, and mark the PR ready for
  review once review is clean and CI is green.
- Move board cards when a stage ends.

Still ask first: merging, pushing to `main`, force-pushing, closing issues by hand,
and anything outside the issue's branch.

Never commit `FLOW.md`, `CLAUDE.md`, `docs/agents/` or `plans/` in a feature PR.
