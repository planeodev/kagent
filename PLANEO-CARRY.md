# PLANEO-CARRY — the carry log of `planeo/v1.0.2`

> PLANEO FORK ONLY — never part of an upstream PR (fix branches for upstream are cut from upstream `main`, not from a `planeo/*` line).

A **carry line** `planeo/v<upstream>` is the upstream release tag `v<upstream>` plus our carry patches. This file is the
register of those patches, so that every fix on the line is identifiable and a running image can be traced to the
exact carry state it contains.

## Internal version: `planeo-v<upstream>.<N>`

* `<upstream>` is the upstream tag the line is based on (here `1.0.2`).
* **`N` counts carry changes on the line, starting at 1.** Every PR that changes *behaviour* of the fork (a feature, a
  fix, a carried upstream PR) adds one row below and increments `N`. A change that only touches CI, build metadata or
  this file does **not** increment `N` (it has no row with its own N; list it under "Non-versioned commits").
* A new upstream base (e.g. `v1.0.3`) is a **new line**: cut `planeo/v1.0.3` from the tag, re-apply the carry rows in
  order and renumber from 1 on that line (the row ids F1/F2/F3/… stay stable across lines; N does not).
* The internal version is the annotated git tag **`planeo-v<upstream>.<N>`** on the commit that introduced the
  change (the merge commit of its PR).
* **Image tags are unchanged**: CI publishes `ghcr.io/planeodev/kagent/<service>:planeo-v<upstream>-<sha7>` (branch
  slug + commit, planeo-infra CLAUDE.md §9). The internal N is carried by *this file*: the `sha7` of an image is
  looked up in the table's `Commit` column (a commit between two rows carries the N of the last row at or before it).

## Carry changes on `planeo/v1.0.2`

Upstream base: tag `v1.0.2` (`f718be28`).

| N | Version | Id | Summary | Planeo PR | Commit (merge on the line) | Upstream status |
|---|---|---|---|---|---|---|
| 1 | `planeo-v1.0.2.1` | F2 | Remote-A2A tool: send the propagated caller token on the agent-card request; never forward the caller's tenant (`f95eae06`, `793fe059`) | https://github.com/planeodev/kagent/pull/40 (first carried by https://github.com/planeodev/kagent/pull/9, alpha17) | `1de6fa89` | Upstream PR https://github.com/kagent-dev/kagent/pull/3276 **closed** (not merged); still needed, kept as a carry |
| 2 | `planeo-v1.0.2.2` | F1 | Declared, same-namespace Agent-to-Agent A2A delegation (`kagent.planeo.dev/agent-refs` annotation; the controller serves an actor's call to a declared peer) (`40449f72`) | https://github.com/planeodev/kagent/pull/40 (first carried by https://github.com/planeodev/kagent/pull/12, alpha17) | `1de6fa89` | Upstream issue https://github.com/kagent-dev/kagent/issues/3642 **open** (no PR); upstream deferred `subAgent.agentRef` in https://github.com/kagent-dev/kagent/pull/3007 |
| 3 | `planeo-v1.0.2.3` | F3 | Private Git skill sources via egress-gateway credentials, carried from upstream PR 3099, tests adapted to the v1.0.x API (`b13ab0a7`, `fc17729e`) | https://github.com/planeodev/kagent/pull/40 (first carried by https://github.com/planeodev/kagent/pull/15, alpha17) | `1de6fa89` | Upstream PR https://github.com/kagent-dev/kagent/pull/3099 **closed** (draft, not merged); kept as a carry |
| 4 | `planeo-v1.0.2.4` | D1 | Claude harness `delegate` tool: `list_peers` / `ask_agent` over A2A to declared peers (`df5a5ee0`) | https://github.com/planeodev/kagent/pull/42 | `3f6eb149` | Planeo-only (builds on F1); not proposed upstream |
| 5 | `planeo-v1.0.2.5` | D2 | `delegate` sends the `Authorization` placeholder so Substrate stamps the Actor JWT (fixes the peer-call 401) (`e66cbac7`) | https://github.com/planeodev/kagent/pull/43 | `acd42f1c` (head) | Planeo-only (fix of D1) |

**Retroactive numbering (2026-12-18).** The line was cut before this scheme existed. N 1 to 5 were assigned by walking
`git log v1.0.2..planeo/v1.0.2` and ordering the carry changes by when they first landed on a carry line (F2, F1, F3
on alpha17/v1.0.0, then D1, D2 on v1.0.2). F1, F2 and F3 reached `planeo/v1.0.2` together through one merge
(`1de6fa89`), so `planeo-v1.0.2.1` to `.3` all point at that merge: only `.3` is a state that existed as a commit.
The first tag that matters operationally is therefore `planeo-v1.0.2.3` (`1de6fa89`), then `.4`, `.5`.

### Earlier line `planeo/v1.0.1` (what planeo-infra pins today)

Upstream base `v1.0.1`. F2, F1, F3 landed together through https://github.com/planeodev/kagent/pull/22 (merge `af68fecd`),
so that line's head is **`planeo-v1.0.1.3`** (retro-assigned 2026-12-18, same F2, F1, F3 order). Image `planeo-v1.0.1-af68fec`.
The older lines (`planeo/v1.0.0`, merge `8ce899f4`, https://github.com/planeodev/kagent/pull/21) are `planeo-v1.0.0.3` likewise.

### Non-versioned commits (CI / build metadata, no N)

`91f21263`, `b5929621` (golang-adk image CI), `7c370d66` (claude-harness image CI), `8dd1ab0d` (publish on push only),
`33c1e7d7`, `465a2f95` (build with upstream release v1.0.1 / v1.0.2). The Vionix reusable workflow tags images
`planeo-v1.0.2-<sha7>`.

## Releasing a new carry change

1. Branch from `origin/planeo/v1.0.2`, make the change, open a PR to `planeo/v1.0.2` that **adds a row** to the table (next N, id, PR URL, summary, upstream status). The row's commit column is filled in a follow-up docs commit, or by the owner when tagging, because a merge commit sha does not exist before the merge.
2. The owner merges (merge commit only), then tags the merge commit (annotated, not pushed by agents):
   `git tag -a planeo-v1.0.2.<N> <merge-sha> -m "planeo-v1.0.2.<N>: <summary>" && git push origin planeo-v1.0.2.<N>`.
3. CI builds `<service>:planeo-v1.0.2-<sha7>`; pin it in planeo-infra with the `# carry: planeo-v1.0.2.<N>` marker
   next to the tag (checked by `tests/scripts/check-kagent-version-pins.sh`).

No tag or script is created automatically: a tag is an outward-facing act and stays with the owner.
