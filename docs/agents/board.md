# Board mapping

Translates the states in [FLOW.md](../../FLOW.md) to this project's tracker.
Swap this file for a different board; FLOW.md stays the same.

- **Tracker**: GitHub Issues in `andboson/mock-server`
- **Board**: [@andboson's kanban](https://github.com/users/andboson/projects/1/views/2) (user-level, may hold other repos' cards)
- **Column field**: `Status`

## States → board

| FLOW state | Status column | Extra signal | Set by |
|---|---|---|---|
| `new` | To Refine | no triage label yet | built-in "Item added" / auto-add |
| `shaping` | To Refine | `needs-design` | `/andboson:triage` |
| `blocked` | To Refine | `needs-info` | `/andboson:triage`, `/grill-with-docs` |
| `ready` | **Todo** | none | `/grill-with-docs` after you approve AC |
| `building` | In Progress | branch, no PR | agent at Build start (CLAUDE.md) |
| `verifying` | To Review | PR is **draft** | built-in "Pull request linked to issue" |
| `awaiting-merge` | To Review | PR is **ready for review** | agent marks PR ready (CLAUDE.md) |
| `done` | Done | merged / closed | built-in workflow |
| `rejected` | Done | closed as not planned + `wontfix` | `/andboson:triage` |

To Review holds two states. PR draft status tells them apart, so no extra column:
draft = agent still working, ready = your merge queue.
Your queue: `gh pr list --repo andboson/mock-server --search "draft:false"`.

**Todo is the agent's pull queue.** Only cards meeting FLOW's definition of ready go there.

Lanes: spec-lane parents use the board's `Parent issue` / `Sub-issues progress` fields;
group the view by `Parent issue` to see a spec as a swimlane.

## Labels

| Purpose | Labels |
|---|---|
| Category | `bug`, `enhancement`, `documentation` |
| Sub-state inside To Refine | `needs-design`, `needs-info` |
| Rejection | `wontfix` |

Triage role mapping (matt-pocock vocabulary → this board), for `/triage` without FLOW.md:

| Role | Here |
|---|---|
| `needs-triage` | card in To Refine with no `needs-*` label |
| `needs-info` | label `needs-info` |
| `ready-for-agent` | move card to **Todo** (no label) |
| `ready-for-human` | move card to **Todo** and assign `andboson` |
| `wontfix` | label `wontfix`, close as not planned |

## Moving a card

```bash
P=PVT_kwHOAB_hb84BswcD                 # project
F=PVTSSF_lAHOAB_hb84BswcDzhq9CfE       # Status field
N=23                                   # issue number
ITEM=$(gh project item-list 1 --owner andboson --format json -L 200 \
  -q ".items[] | select(.content.repository==\"andboson/mock-server\" and .content.number==$N) | .id")
gh project item-edit --project-id $P --id "$ITEM" --field-id $F --single-select-option-id <option>
```

| Column | Option id |
|---|---|
| To Refine | `c034c7a2` |
| Todo | `f75ad846` |
| In Progress | `47fc9ee4` |
| To Review | `433abf49` |
| Done | `98236657` |

Needs a token with `project` scope (`gh auth refresh -s project`).

## One-time setup

In the project's **Workflows** settings (built-in, no scripts; UI only, `gh` and the API can't set these):
- [ ] *Item added to project* → **To Refine** (currently sets Todo, which skips triage).
- [ ] *Auto-add to project*: `repo:andboson/mock-server is:issue`.
- [ ] *Pull request linked to issue* → **To Review** (currently sets In Progress).
- [x] *Item closed* → **Done** (on; moved #23).

Labels:
- [x] `gh label create needs-info --repo andboson/mock-server`

