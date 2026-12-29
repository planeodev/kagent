# Prepared repository workspaces

`Agent` and `SandboxTemplate` can select an initial set of Git
repositories. Kagent checks them out under `/data/workspace` during golden preparation,
before runtime readiness. Substrate captures the checkout in its VOLUMES snapshot;
new instances receive independent writable copies before their first turn or
guest operation. Repository setup is independent of the agent's prompt.

Use a full commit SHA for reproducible source contents. A branch or tag is resolved
when the runtime is prepared; newly created Sessions and Sandboxes can therefore
start from an older commit even after the remote ref moves.

```yaml
apiVersion: api.kagent.dev/v1alpha3
kind: Agent
metadata:
  name: repo-coder
spec:
  template:
    ref: {name: coding-agent}
  harnessRef: {name: codex}
  workspace:
    repositories:
      - url: https://github.com/org/repo.git
        ref: 0123456789abcdef0123456789abcdef01234567
        credentialRef: {name: github-git, key: authorization}
```

The same `spec.workspace.repositories` list applies to SandboxTemplates. An
omitted or empty list selects an empty initial workspace.

## One repository or several

| Selection | Layout |
|---|---|
| one repository, no `dir` | the repository **is** `/data/workspace` (the layout of kagent v1.1.1, unchanged) |
| one repository with `dir: services/api` | `/data/workspace/services/api`; `/data/workspace` itself is not a repository |
| N repositories (2 to 8), each with a `dir` | `/data/workspace/<dir>` for each; `/data/workspace` is a plain directory |

```yaml
workspace:
  repositories:
    - url: https://github.com/org/api.git
      ref: 0123456789abcdef0123456789abcdef01234567
      dir: services/api
      credentialRef: {name: github-git, key: authorization}
    - url: https://github.com/org/web.git
      ref: fedcba9876543210fedcba9876543210fedcba98
      dir: services/web
      credentialRef: {name: github-git, key: authorization}
```

The working directory of the runtime, of the Sandbox guest's processes and of
the file API stays `/data/workspace` in every layout; with several repositories
each repository is a subdirectory, so the agent runs `git` inside it
(`cd services/api && git status`). Repository instruction files (`AGENTS.md`,
`CLAUDE.md`) that the harness discovers from the working directory are found
only for a repository checked out at the root; with `dir` they sit one level
down and the agent reads them like any other file. Codex's rejection of a
project `.codex/config.toml` is checked at the workspace root only.

Rules, enforced twice: by the CRD schema (CEL, at admission) and by the
compiler (so a controller never trusts an unvalidated object):

* At most **8** repositories (`workspace.MaxRepositories`, one constant in
  `go/pkg/workspace`; the CRD `maxItems` and the compiled-config protobuf repeat the literal
  and unit tests keep them in step). Beyond eight, preparation does not fit a
  sensible wakeup budget; ask before raising it.
* `dir` is optional with exactly one repository and **required on every entry**
  when there are several.
* `dir` is a clean relative path: letters, digits, `.`, `_`, `-` per segment,
  segments separated by one `/`, at most 256 characters. Absolute paths, `.`,
  `..`, any segment that starts with `.` (so also `.git`), empty segments,
  a trailing `/` and backslashes are rejected.
* `dir` values are unique, and no `dir` equals or is a path prefix of another
  (`a` and `a/b` conflict, `api` and `api-gateway` do not). A duplicate would
  otherwise delete the first repository's tracked files while the second is
  checked out. The same URL may appear twice with different `dir`.
* The existing per-repository rules are unchanged: HTTPS only, no credentials in
  the URL, no `ssh://`, no option-like or malformed refs, at most one of
  `credentialRef` and `credentialProvider`.

Error messages (admission and compiler): `dir is required on every repository when more than one repository is configured`,
`repository dirs must be unique`, `a repository dir must not be inside another repository's dir`,
`workspace.repositories supports at most 8 repositories`, and, from the compiler,
`workspace dir "<dir>" must be a clean relative path ...`.

Repository selection belongs to the concrete Agent. AgentTemplates contain reusable
behavior and have no workspace field, including when used inline. Several Agents
can reuse the same template with different repositories. Shared subagents use the
root Agent's disk.

## Commit selection

`ref` is a required full commit SHA, branch, or tag. Preparation fetches that ref and
checks out its commit with detached HEAD, retaining `.git`. New Sessions and
Sandboxes reuse the prepared commit even if the branch moves. There is no fetch
at Session creation, first turn, resume, or checkpoint fork.
Both SHA-1 and SHA-256 Git repositories are supported.

For example, if `main` points to commit A during preparation and later advances
to B, new instances may continue to receive A. A configuration change that causes
another preparation, such as a runtime image update, can resolve `main` to B.
Branch and tag names therefore do not guarantee either the latest commit on every
Session or the same commit across preparations. Pin a full SHA when the exact
source version matters, and update `ref` to a new SHA to select a new version.

Wait for the desired revision to become Ready before creating instances that
require the updated source. A preparation failure leaves the previous successful
revision available. Existing instances, create retries, and forks retain their
pinned revision and saved files.

Every repository in the list is pinned by its own `ref`; changing a `ref`, a
`dir`, a `url`, a credential reference, the order, or adding or removing a
repository changes the compiled configuration and therefore the prepared revision.

Failed workspace preparations use the shared Agent/Sandbox golden retry
controller. Failed template identity, failure time, and retry count survive
controller restarts. Retries wait 15 seconds, 1 minute, 4 minutes, then 10 minutes,
with up to 20% jitter; deletion is fenced to the failed template's UID.
`ActorTemplateRetrying` reports this state. Correcting a credential can recover a
failed preparation without changing the source specification. A successful
snapshot is retained when credentials rotate.

## Ownership and lifecycle

```mermaid
flowchart LR
    S[Resolve effective source] --> C[Compile configuration and preparation access]
    C --> G[Golden actor checks out repository]
    G --> R[Runtime readiness]
    R --> V[VOLUMES golden snapshot]
    V --> P[Publish successful revision]
    P --> I[New instance restores private files]
```

The compiler resolves source references; it never clones repositories. Agent
workspace configuration travels in the existing immutable bootstrap bundle with
the harness configuration and Agent Card. The runtime verifies and saves that
bundle under `/data/kagent/bootstrap`, then initializes the workspace before
readiness. Restores reuse both the bundle and the checkout. Standalone Sandbox
uses its managed guest's compiled startup configuration and has no Agent bundle.

The shared Go runtime initializer stages a checkout on the durable filesystem and publishes
it before readiness. A receipt in `/data/.kagent-workspace/complete.json` records
the source fingerprint and, for **every** repository, its `url`, `ref`,
resolved `commit` and `dir` (receipt version 2; the version 1 receipt of kagent
v1.1.1 is still read, so an upgrade never fetches an existing workspace again).
Repositories are cloned one after another, in list order, into a private
staging tree; the receipt is written and the tree published as `/data/workspace`
only after **all** of them succeeded. A failure of any repository fails the whole
preparation (nothing is published, nothing is marked complete) and the
shared golden retry controller above retries the entire set from an empty
staging tree. Interrupted publication can resume;
unexpected nonempty files without a receipt cause initialization to fail.

The receipt sits outside the checkout. Restarts preserve changed HEAD, edited and
untracked files, and deliberate removal of `.git` or the checkout. Runtime tools
may recreate an empty working directory when it is absent, but never repopulate
it from Git. Removing the private initialization metadata is state corruption,
not a refresh mechanism.

Substrate owns golden actors, outbound access before readiness, snapshotting,
and cleanup. Kagent publishes only prepared revisions. Normal Actor creation uses
Substrate's default, which freezes the template's current golden snapshot at
creation. Checkpoint forks select their checkpoint tag explicitly. Session creation
remains suspended/lazy: disk restoration occurs when the Actor wakes.
No new Session phase, database schema, or activation RPC is needed.

## Credentials and runtime support

HTTPS is the supported transport. `credentialRef` is an optional same-namespace
Secret key containing the complete Authorization header value, for example
`Basic <base64(user:token)>`. The golden sends an inert header which Substrate
replaces at its egress gateway. The real value never enters runtime configuration,
Git remotes, environment variables, or the durable snapshot. Redirects, interactive
credential prompts, inherited Git configuration, and checkout hooks are disabled.

`credentialProvider` is the alternative to `credentialRef`, for a credential
that does not live in a Secret, such as a short-lived token; set at most one:

```yaml
workspace:
  repositories:
    - url: https://github.com/org/repo.git
      ref: main
      credentialProvider:
        name: github-app.example.com
        path: my-org/git-authorization
```

It follows the rules of an
[EgressPolicy credential provider](egress-policies.md#use-an-external-credential-provider):
the provider must be registered with the egress gateway,
reserved names are refused, and the credential is always requested under the
namespace of the Agent or SandboxTemplate. There is no prefix: like the Secret,
the provider must return the complete Authorization header value. The provider
sees the identity of the golden actor that prepares the workspace, not of a
later instance, and must authorize that identity.

The immutable Agent golden policy combines source access with controller
bootstrap access using the dedicated `kagent-bootstrap` Actor JWT audience.
Conflicting credentials for the same origin and header are rejected. Egress
stays per host: the golden policy allows the origin of every repository, and
**two repositories on one host (for example `github.com`) must use the same
credential**, because the gateway replaces one `Authorization` header per
origin. A configuration that gives two different Secrets to one host is refused
at compile time (`repositories on one host must use the same credential`). Use
one token that can read both repositories, or put them on different hosts. General
runtime grants and live `egressPolicyRefs` are excluded. The source grant is
never added to an instance's runtime policy. Grant ongoing Git access separately
when an agent needs to fetch or push after preparation.

The Go ADK, Codex, Claude, and managed Sandbox guest initialize the source before
serving traffic. Native instruction discovery remains the harness's behavior;
source preparation does not turn AGENTS.md or CLAUDE.md into a prompt. Codex's
existing rejection of project `.codex/config.toml` still applies. All managed
Claude agents load workspace instructions through explicit additional-directory
support, including agents without a Git source and instruction files written
during a Session. Project settings and hooks remain disabled. Python ADK and
BYO runtimes explicitly reject configured sources.

Sandbox tools images must contain Git. The managed guest is mounted as an
executable volume, so Git in the guest image is not available to a different
tools image. Missing Git fails preparation. Each repository has its own three-minute checkout
timeout and the whole preparation is bounded by N times that
(`workspace.StartupBudget(N)`), inside a wakeup probe of that budget plus one
minute: four minutes for one repository (as before), seven for two, twenty-five
for eight. Submodules, LFS downloads, dependency installation, setup scripts,
SSH, and a clone depth other than 1 are not implemented; every repository is a
shallow (`--depth=1`) checkout.

The kagent installer enables the `GoldenEgressPolicy` and
`PerTemplateSnapshotLocation` previews in Substrate. Substrate installs golden
egress before resume. Ordinary Actors receive their own policies.

The workspace wakeup probe (four minutes for one repository, one more
three-minute budget per additional repository) includes bootstrap and harness
startup around the checkout budget. Substrate's actor workflow deadline
also covers image downloads and boot time; operators need to account for those
costs when configuring it. The current workers can still wait for the full probe
window after an early application exit. Shared retries do not shorten that
failure-detection interval.
The original commit can be read from the receipt; no public resolved-commit
status is synthesized from a mutable ref.

## Upgrading from v1.1.1 (multi-repository patch)

The Planeo fork `planeo/v1.1.1` carries this change (`PLANEO-CARRY.md`); it is not in upstream
kagent v1.1.1.

* **Existing single-repository workspaces behave as before**: same layout, same
  receipt semantics, same sandbox startup argument. An existing `complete.json`
  (version 1) is honored.
* **Agents** (Kagent, Codex and Claude runtimes): the compiled workspace is now a list.
  The revision identity of an Agent that already has a workspace changes once,
  so the first reconcile after the upgrade prepares a new golden snapshot (one
  clone) and keeps serving the previous revision until it is Ready. Sandboxes
  with one repository and no `dir` keep their revision.
* **Roll out controller and runtime images together.** The compiled
  configuration is a JSON array under `workspace`; an old runtime image given a new
  configuration fails to parse it, and an old controller that sees a CR with
  several repositories or a `dir` rejects it (`maxItems: 1`, unknown field `dir`
  under strict validation) and an old CRD prunes `dir`. Apply the new CRDs first,
  then the controller, then let revisions roll.
* **Sandboxes with several repositories need a guest image that contains this
  patch** (`config.sandboxes.guestImage`): the guest parses `--workspace-source`
  and the stock v1.1.1 guest only understands a single JSON object. One repository
  without `dir` is still sent as that object and works with the stock guest.
* Downgrading: remove `dir` and extra repositories from every `Agent` and
  `SandboxTemplate` first.
