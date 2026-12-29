# PLANEO-CARRY — the carry log of `planeo/v1.1.1`

> PLANEO FORK ONLY — never part of an upstream PR (fix branches for upstream are cut from upstream `main`, not from a `planeo/*` line).

A **carry line** `planeo/v<upstream>` is the upstream release tag `v<upstream>` plus our carry patches. This file is the
register of those patches, so that every fix on the line is identifiable and a running image can be traced to the
exact carry state it contains.

## Internal version: `planeo-v<upstream>.<N>`

* `<upstream>` is the upstream tag the line is based on (here `1.1.1`).
* **`N` counts carry changes on the line, starting at 1.** Every PR that changes *behaviour* of the fork (a feature, a
  fix, a carried upstream PR) adds one row below and increments `N`. A change that only touches CI, build metadata or
  this file does **not** increment `N` (it has no row with its own N; list it under "Non-versioned commits").
* A new upstream base (e.g. `v1.1.2`) is a **new line**: cut `planeo/v1.1.2` from the tag, re-apply the carry rows in
  order and renumber from 1 on that line (the row ids F1/F2/F3/… stay stable across lines; N does not).
* The internal version is the annotated git tag **`planeo-v<upstream>.<N>`** on the commit that introduced the
  change (the merge commit of its PR).
* **Image tags are unchanged**: CI publishes `ghcr.io/planeodev/kagent/<service>:planeo-v<upstream>-<sha7>` (branch
  slug + commit, planeo-infra CLAUDE.md §9). The internal N is carried by *this file*: the `sha7` of an image is
  looked up in the table's `Commit` column (a commit between two rows carries the N of the last row at or before it).

## Carry changes on `planeo/v1.1.1`

Upstream base: tag `v1.1.1` (`1728858c`). Re-evaluated against v1.1.1 on 2026-12-28: every row below is still absent or only
partly present upstream (the evidence is in the PR that created this line).

| N | Version | Id | Summary | Planeo PR | Commit (merge on the line) | Upstream status at v1.1.1 |
|---|---|---|---|---|---|---|
| 1 | `planeo-v1.1.1.1` | F2 | Remote-A2A tool: send the propagated caller token on the agent-card request; never forward the caller's tenant | the v1.1.1 carry PR (see the line's merge) | (filled by the owner when tagging) | Upstream PR https://github.com/kagent-dev/kagent/pull/3276 **closed** by the stale bot (not merged, no replacement); `go/adk/pkg/tools/remote_a2a_tool.go` `ensureClient` still resolves the card with static headers only. Kept |
| 2 | `planeo-v1.1.1.2` | F1 | Declared, same-namespace Agent-to-Agent A2A delegation (`kagent.planeo.dev/agent-refs`) | same | same | Upstream issue https://github.com/kagent-dev/kagent/issues/3642 **open**; `docs/architecture/a2a-gateway.md` at v1.1.1: "Cross-agent delegation and configurable actor grants are not implemented". `templateRef` / `mode: AsTool` share the parent's runtime; `invoke_agent` is denied to actors. Kept |
| 3 | `planeo-v1.1.1.3` | F3 | Private Git skill sources via egress-gateway credentials (upstream PR 3099) | same | same | Upstream PR https://github.com/kagent-dev/kagent/pull/3099 **closed** by the stale bot; v1.1.x adds `credentialRef` / `credentialProvider` only for `spec.workspace.repositories` (https://github.com/kagent-dev/kagent/pull/3345, https://github.com/kagent-dev/kagent/pull/3967), not for skill `git` sources. Partly present; kept |
| 4 | `planeo-v1.1.1.4` | D1 | Claude harness `delegate` tool: `list_peers` / `ask_agent` over A2A to declared peers | same | same | Planeo-only (builds on F1) |
| 5 | `planeo-v1.1.1.5` | D2 | `delegate` sends the `Authorization` placeholder so Substrate stamps the Actor JWT | same | same | Planeo-only (fix of D1) |
| 6 | `planeo-v1.1.1.6` | F4 | Multi-repository workspaces: `spec.workspace.repositories` takes up to 8 entries, each with a `dir` below `/data/workspace` (one repository without `dir` is unchanged); overlap-safe validation, per-repository checkout budget, receipt v2 listing every repository | this PR (feat/workspace-multi-repo) | (filled by the owner when tagging) | Absent upstream: v1.1.1 has `MaxItems=1` on `Repositories` and a `len>1` check in `translator/workspace.go`; no upstream issue or PR found. Design: https://github.com/planeodev/planeo-infra/pull/928. Draft upstream issue kept in the PR description, not posted. Kept |
| 7 | `planeo-v1.1.1.7` | F5 | adk-go telemetry carry: `go.mod` `replace google.golang.org/adk/v2 v2.9.0 => github.com/planeodev/adk-go/v2 v2.9.0-planeo.1`. adk-go v2.9.0 hard-codes a 60 KiB cap and silently drops `gen_ai.input.messages` / `gen_ai.output.messages` on long conversations; the fork trims the oversized payloads (tool results, long parts), keeps every turn and marks them `truncated:true`. Replaces the v2.6.0 carry of https://github.com/planeodev/kagent/pull/37 (`github.com/pboers1988/adk-go/v2`). The fork is https://github.com/planeodev/adk-go (public, parent google/adk-go, branch `planeo/v2.9.0`, tag `v2.9.0-planeo.1`, owner decision 2026-12-29). `ohanalabs-ai/adk-go` also exists with the same tag and is NOT used. | this PR (feat/adk-telemetry-trim); test `TestADKOversizedInputIsTrimmedNotDropped` in `go/adk/pkg/telemetry` | (filled by the owner when tagging) | Open upstream PR https://github.com/google/adk-go/pull/2909 (not merged at v2.9.0); stock v2.9.0 drops the attribute. Drop the `replace` once a released adk-go carries the trim. |

Note on F4 images: the fork builds only the controller, golang-adk and claude-harness images. The managed **sandbox guest**
(`go/sandbox/guest`, upstream image `ghcr.io/kagent-dev/kagent/sandbox-guest:1.1.1`) and the Codex harness are not built by
the fork, so a SandboxTemplate with several repositories (or a `dir`) needs a fork-built guest image
(`config.sandboxes.guestImage`); a single repository without `dir` still compiles to the v1.1.1 argument and works with the stock guest.

Conflicts met when porting from `planeo/v1.0.2` (all resolved as a union, no behaviour dropped): `go/adk/cmd/main.go`
(v1.1.1's `startupCtx` + our `ensureSkills` return), `go/api/v1alpha3/agenttemplate_types.go` and
`docs/architecture/credential-injection.md` (both sides kept), `go/core/internal/translator/compiler.go` and
`go/harness/claude/config/config.go` (v1.1.1's `Workspace` field + our `AgentAnnotations` / `Namespace` / `Peers`),
`python/.../adk_pb2.py` (regenerated with the repo's `buf generate`, so it matches `adk.proto` exactly).

### Earlier lines

`planeo/v1.0.2` (head `planeo-v1.0.2.5`), `planeo/v1.0.1` (`planeo-v1.0.1.3`, image `planeo-v1.0.1-af68fec`), `planeo/v1.0.0`
(`planeo-v1.0.0.3`): see the `PLANEO-CARRY.md` of each branch.

### Non-versioned commits (CI / build metadata, no N)

The three `planeo-image-*.yml` workflows and `docker-compose.planeo.yaml` (build with upstream release v1.1.1). The Vionix
reusable workflow tags images `planeo-v1.1.1-<sha7>`.

## Releasing a new carry change

1. Branch from `origin/planeo/v1.1.1`, make the change, open a PR to `planeo/v1.1.1` that **adds a row** to the table (next N, id, PR URL, summary, upstream status). The row's commit column is filled in a follow-up docs commit, or by the owner when tagging, because a merge commit sha does not exist before the merge.
2. The owner merges (merge commit only), then tags the merge commit (annotated, not pushed by agents):
   `git tag -a planeo-v1.1.1.<N> <merge-sha> -m "planeo-v1.1.1.<N>: <summary>" && git push origin planeo-v1.1.1.<N>`.
3. CI builds `<service>:planeo-v1.1.1-<sha7>`; pin it in planeo-infra with the `# carry: planeo-v1.1.1.<N>` marker
   next to the tag (checked by `tests/scripts/check-kagent-version-pins.sh`).

No tag or script is created automatically: a tag is an outward-facing act and stays with the owner.
