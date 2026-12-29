# Runtime credential injection

Kagent requires Substrate **v1.0.0**. The runtime compiler turns
ModelConfig API keys and Secret-backed RemoteMCPServer headers into pinned
destination-scoped bindings. Independently, EgressPolicy admission supplies
additional live bindings. Substrate's gateway fetches the referenced Kubernetes Secret and
replaces the outgoing HTTP header when the request carries a placeholder. SDKs
receive an inert placeholder where they require an API key; real credentials never enter compiled environments,
runtime configuration, or revision provenance.

Inferred integration bindings are persisted with the prepared revision; their
Secret names, keys, destinations, and headers affect revision identity. Explicit
EgressPolicy bindings are resolved from current policies and update live actors
without changing that revision. Conflicts hold new grants and report the
independent [EgressPoliciesApplied condition](egress-policies.md#preparation-and-lifecycle);
they do not block runtime compilation. Both are installed before execution, including
creation retries, resume, and checkpoint forks. Secret values and Secret UIDs
do not affect revision identity. Rotation is handled by the gateway; its credential cache can
take up to five minutes to refresh, without recompiling or restarting an agent.

## Installation

The Substrate chart installs the credential provider and HTTPS interception gateway.
Grant each agent atespace access to its credential namespace in the Substrate
release values:

```yaml
credentialProvider:
  namespacePolicies:
    - atespace: kagent
      allowedNamespaces: [kagent]
```

For an embedded Substrate chart, put these values under `substrate:` in the
kagent chart. Empty grants deny all credential fetches. Kagent compiles namespace-qualified references such as
`ate-secret://k8s.io/default/kagent/model-auth/api-key`.
For [shared models and MCP servers](cross-namespace-references.md), grant the
consuming actor atespace access to the target Secret namespace explicitly.
Resource reference permission does not change credential-provider grants.

Create the gateway CA in the Substrate release namespace before waiting for
the rollout (alongside the other Substrate CA pools):

```sh
kubectl-ate admin make-ca-pool --ca-id=1 --name=egress-mitm-ca-pool \
  --secret-namespace=ate-system --key-type=ECDSAP256
```

The local setup script and CI install both the grant and CA. ActorTemplates
project `egress-mitm.ate.dev` into `/run/kagent/egress/trust-bundle.pem` and set
the Go/OpenSSL, Node, Python requests, AWS, curl, and git CA environment variables.
Custom BYO clients must honor the configured trust bundle. Harness environment
overrides of these variables are rejected.

## Supported credentials

| Source | Header |
| --- | --- |
| OpenAI API key | `authorization: Bearer <key>` |
| Anthropic API key | `x-api-key: <key>` |
| Azure OpenAI and Foundry OpenAI API key | `api-key: <key>` |
| Foundry Anthropic API key | `x-api-key: <key>` |
| Gemini API key | `x-goog-api-key: <key>` |
| Bedrock bearer token | `authorization: Bearer <token>` |
| RemoteMCPServer Secret-backed header | Configured header; Secret contains its full value |
| AgentTemplate `skills[].source.git.authorizationFrom` | `authorization`; Secret contains its full value |

Provider endpoint overrides determine the allowed HTTP(S) origin. Egress rules
and credential bindings both match its scheme, DNS name, and port. Different
credentials for the same origin and header are rejected, including conflicts
between models, memory embeddings, MCP servers, and explicit policies. Distinct
ports on the same DNS name can use different credentials. IP-address destinations
are unsupported by Substrate egress policies.

The v1alpha3 revision format stores full origins. It assumes a clean installation;
previously persisted hostname-only credential bindings are rejected rather than
reinterpreted across every port on that host.

Harness and SandboxTemplate environment entries accept only literal `value`
strings, including empty strings. Configure Secret-backed credentials on
ModelConfig, RemoteMCPServer, or [EgressPolicy](egress-policies.md) for gateway injection.

AWS IAM signing keys, Google service-account keys, and OAuth client credentials
require mechanisms beyond static header injection and are rejected rather than
serialized into runtimes.

Caller-token passthrough is set with `tokenPassthrough` on ModelConfig or
RemoteMCPServer. It forwards the bearer token from the incoming A2A request
instead of a gateway credential. A passthrough model or MCP server cannot share
an origin with static gateway credentials, which would override the caller's
authentication. A passthrough RemoteMCPServer cannot set `Authorization` in
`headersFrom`.

Compilation records each passthrough client as a target {origin, header,
prefix} in the revision. It rejects a client with no credential target (SAP AI
Core), a client that shares its origin with an MCP server or model that did not
opt in, and an explicit header that matches a target header.

RemoteMCPServer passthrough is implemented only by the Go kagent runtime.
Codex and Claude reject it at compilation, and the Python runtime fails at
startup. A request without a caller token fails instead of connecting
anonymously. The runtime discovers tools on first use, because startup has no
caller token. Controller discovery also has no caller token, so servers that
require one should set the `kagent.dev/discovery: disabled` label. The runtime
shares one MCP session per server. The standalone SSE stream and session
teardown therefore carry the token of the caller that opened the session.

### Gateway token passthrough

Without `app.Options.EgressPolicyCompilers`, runtimes forward the caller token
as described above. To keep it out of runtimes, an embedding program registers
compilers and its `Authenticator.UpstreamAuth` must replace the caller's
`Authorization` with `Bearer kagent-credential-injected`; registering compilers
alone changes nothing, and a forwarding authenticator still exposes the token.
The runtime forwards the placeholder as usual. Compilers run in order after the
built-in EgressPolicy compiler and may change anything it produced. Kagent then
validates the result, and every target must have a header. New create and resume
operations compile the policy before they are issued, so a failure stops them
before any lifecycle mutation. If a later compile or this validation fails, the
actor gets no egress until a retry succeeds. Kagent's own compiler names only the
`k8s.io` provider and the [external providers](#external-credential-providers)
an EgressPolicy selects.

This covers Go ADK MCP servers and models, OpenAI, Azure and Foundry memory
embeddings, and Python OpenAI and Anthropic models. Python MCP, Claude and
Codex still do not support passthrough.

## External credential providers

An EgressPolicy destination, or the Git repository of an Agent or SandboxTemplate
[workspace](workspace-sources.md#credentials-and-runtime-support), can take its
credential from a provider other than the built-in Kubernetes Secret provider:

```yaml
rules:
- header: Authorization
  prefix: "token "
  credentialProvider:
    name: github-app.example.com
    path: my-org/token
```

Kagent compiles this to `ate-secret://<name>/<resource namespace>/<path>` and
persists only that URI. The administrator registers the provider with the
Substrate egress gateway, in the Substrate release values (under `substrate:`
for an embedded chart):

```yaml
atenetEgress:
  extraCredentialProviders:
    - name: github-app.example.com
      address: github-app-provider.credentials.svc.cluster.local:8443
      cacheTtl: 60s
```

Registering a provider is what makes it available: kagent validates the shape
of the name and path but keeps no list of providers, so every namespace can
name a registered one. `k8s.io`, `kagent.dev`, and names under `kagent.dev`
are reserved.

### Provider contract

The gateway calls the provider's `FetchSecret(uri, actor_spiffe_id)` RPC for each
credential and injects the value it returns. `uri` is the compiled
`ate-secret://<name>/<namespace>/<path>` and `actor_spiffe_id` is the identity
of the Actor making the request.

**The provider must authorize by `actor_spiffe_id`.** The identity comes from
the gateway and the workload cannot forge it. The namespace segment of the URI
is always the namespace of the resource naming the provider, and a team cannot write one
that produces another namespace, so a provider can use it as a second check
that the request belongs to the tenant the Actor runs for. It is not a
substitute for the identity check: the URI says which credential is wanted, not
who is asking. A provider that returns a credential for any caller that knows
its URI is not safe to share between namespaces.

The gateway caches a returned value for the provider's `cacheTtl`, so a
credential revoked at the provider can stay in use for that long.

## Actor JWT authentication

`ModelConfig.spec.actorJwt` and `RemoteMCPServer.spec.actorJwt` select the
executing Actor's identity independently of the invocation caller:

```yaml
actorJwt:
  audiences: [my-service]
  expirationSeconds: 900
```

Substrate mints, injects, and refreshes this token at the gateway. The runtime
only receives an inert SDK placeholder. Models use their provider's existing
credential header from the table above; MCP uses `Authorization: Bearer`.
The destination must trust Substrate's issuer and validate its own audience.
This option supports providers with configurable endpoints and header credentials.
Bedrock and Gemini use fixed AWS and Google endpoints, and Ollama's credential
path only targets its hosted service. These providers reject `actorJwt`; Kagent
does not exchange Actor JWTs for their credentials. Vertex and SAP OAuth
authentication are also unsupported.

The option is mutually exclusive with `tokenPassthrough` and model API-key
Secrets. Omit unused credential fields: `tokenPassthrough: false` still counts
as a set field for this union. MCP `headersFrom` may still supply other headers,
but cannot supply `Authorization`. Model `defaultHeaders` cannot override the
credential header.
Global MCP discovery is disabled automatically for Actor authentication;
the executing runtime discovers tools using its own identity. Control-plane
MCP calls cannot authenticate as an Actor.
These servers publish no global tool catalog, so their tools do not appear in
the UI tool picker; agents discover them at runtime.

EgressPolicy uses the same token settings as an alternative to `secretKeyRef`:

```yaml
spec:
  destinations:
    - origin: https://my-service.example.com
      rules:
      - header: Authorization
        prefix: "Bearer "
        actorJwt:
          audiences: [my-service]
          expirationSeconds: 900
```

An Actor JWT rule can sit beside Secret or provider rules on the same
destination, one rule per header; see
[Call an API with a credential](egress-policies.md#call-an-api-with-a-credential).
The single-rule `authentication` field is deprecated in favour of `rules`.

EgressPolicy retains its explicit header and prefix. A client must send that
header for the gateway to replace it; arbitrary tools and BYO clients supply
their own placeholder. Managed model and MCP compilers set it automatically.

Audiences contain 1–16 unique, nonempty values. The `kagent-runtime` audience is
reserved for internal control-plane calls and cannot be exported. Lifetimes
range from 300 to 3600 seconds and default to 900 seconds. Actor JWT settings
follow the same grant lifetimes as Secret credentials: model and MCP bindings
are pinned in revisions, while EgressPolicy bindings update existing Actors.

## Token exchange

`tokenExchange` is for a destination that does not accept the Actor JWT itself
but trusts a token endpoint that does. The gateway mints an Actor JWT, sends it
to the endpoint as the subject token of an
[RFC 8693](https://www.rfc-editor.org/rfc/rfc8693) exchange, and injects the
access token it gets back. `ModelConfig.spec.tokenExchange`,
`RemoteMCPServer.spec.tokenExchange`, and an EgressPolicy rule's
`tokenExchange` take the same settings:

```yaml
tokenExchange:
  tokenUrl: https://sts.example.com/v1/token
  subjectActorJwt:
    audiences: [my-identity-pool]
    expirationSeconds: 900
  audiences: [my-service]
  resources: [https://my-service.example.com]
  scopes: [read]
  requestedTokenType: urn:ietf:params:oauth:token-type:access_token
  additionalParameters:
    - name: options
      value: '{"userProject":"my-project"}'
```

Only `tokenUrl` and `subjectActorJwt` are required. `subjectActorJwt` follows
the [Actor JWT](#actor-jwt-authentication) rules; its audience is what the
token endpoint validates, not the final destination. `audiences`, `resources`,
`scopes`, and `requestedTokenType` become the RFC 8693 request parameters of
the same names. `additionalParameters` adds other form fields in order and
cannot repeat a parameter that has its own field.

Admission applies the same rules as Substrate to `tokenUrl` and `resources`, so
a value Substrate cannot use is rejected when the resource is applied. If
Substrate still rejects a compiled policy as invalid, kagent denies the Actor
all egress and reports the error, instead of leaving the Actor on its previous
policy.

The exchanged token replaces the header exactly as an Actor JWT would: models
use their provider's credential header, MCP uses `Authorization: Bearer`, and
an EgressPolicy rule names its header and prefix. Gemini sends the exchanged
token as `Authorization: Bearer` instead of an API key. The same exclusions
apply: `tokenExchange` cannot be combined with `actorJwt`, `tokenPassthrough`,
or an API-key Secret; Bedrock, Ollama, Vertex, and SAP AI Core reject it; and
an MCP server that uses it has no global tool discovery and cannot be called
from the control plane.

Limits of the exchange:

- The identity is the Actor's. The invoking user's token is not part of the
  request, so this is not on-behalf-of delegation.
- The gateway sends no client credentials and no `actor_token`. The endpoint
  must accept the Actor JWT alone, as workload identity federation endpoints
  do. Endpoints that require a client secret or a signed request cannot be
  used.
- The endpoint must trust Substrate's issuer and support its signing
  algorithm. New installations sign Actor JWTs with ES384; an endpoint that
  accepts only RS256 or ES256 rejects them.
- `tokenUrl` must be HTTPS. The gateway calls it directly, so it does not need
  to be an allowed destination, and a workload cannot reach it by this route.
  Trust for a private token endpoint's certificate is configured on the
  Substrate egress gateway, not on these resources: the Substrate chart's
  `atenetEgress.tokenExchangeCABundle` adds a `ClusterTrustBundle` or ConfigMap
  to the gateway's roots, read at startup.
- The gateway caches the exchanged token per Actor and configuration until it
  nears expiry. A token revoked at the endpoint can stay in use until then.
- A failed or slow exchange fails the outbound request; no header is injected.

## Private Git skill sources

A standalone skill can use a private HTTPS Git repository. Its Secret must be
in the AgentTemplate's namespace. The Secret owner grants access to one exact
HTTPS origin with the `kagent.dev/git-credential-origin` annotation.

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: skills-auth
  annotations:
    kagent.dev/git-credential-origin: https://github.com
stringData:
  # GitHub: base64 of "x-access-token:<token>". Other forges may accept "Bearer <token>".
  authorization: Basic eC1hY2Nlc3MtdG9rZW46PHRva2VuPg==
---
apiVersion: api.kagent.dev/v1alpha3
kind: AgentTemplate
metadata:
  name: reviewer
spec:
  skills:
    - name: review
      source:
        git:
          url: https://github.com/acme/private-skills
          commit: 0123456789abcdef0123456789abcdef01234567
          authorizationFrom:
            name: skills-auth
            key: authorization
```

The compiler checks the Secret, its non-empty key, and its authorized origin.
Missing references or an incorrect grant set `ResolvedRefs=False`.
Changes to the Secret trigger recompilation, including references from shared
child templates. HTTPS, DNS name, and port must match the grant.
Wildcards, IP addresses, URL credentials, and path-scoped grants are unsupported.

The gateway replaces `Authorization` only when the request includes that header.
The runtime sends a placeholder scoped to the repository URL through Git's
`http.<url>.extraHeader` setting. Authenticated fetches reject redirects.
Neither the Git configuration nor the runtime receives the Secret value.

The gateway binding covers the whole origin, not just the repository path.
Actor tools can also send an authorization header to that origin.
Use a read-only token restricted to the required repositories.
Separate permission to write Secrets from permission to write AgentTemplates.
Template writers cannot grant a Secret to another origin through a template.

The annotation is a compilation-time grant. Removing it prevents new successful
compilations; it does not revoke credentials from existing pinned Actors.
Use the platform's credential and egress controls for immediate revocation.
Do not give the shared golden Actor unrestricted access to namespace Secrets.

`authorizationFrom` is unsupported on `plugins[]`. SSH authentication and
token exchange are also unsupported.

### When skills are fetched

Go ADK, Claude, and Codex attempt standalone Git and S3 fetches at startup.
The startup attempt has a 30-second limit. A failed attempt logs a warning
and permits startup to continue.

Before each task, the runtime retries skills that are not installed.
A failed fetch fails the task with `skills_unavailable: …`.
A later task retries the missing skills. Installed skills need no further
network access while their files remain available.

OCI sources use worker-mounted image files. The runtime installs these skills
during preparation and fails preparation if a mounted source is invalid.
Plugin packages also remain eager.

Golden preparation can lack network access or credential bindings.
The startup fallback permits preparation without fetching remote skills.
If startup fetching succeeds, snapshots can contain private skill files.
Snapshots do not contain the injected credential. Apply snapshot access controls
that protect the private repository content.

## Deferred API fields

The source retains commented declarations for Harness and SandboxTemplate
`env[].credentialRef`, ModelConfig `openAI.tokenExchange`, and TLS
`caCertSecretRef`, `caCertSecretKey`, and `disableSystemCAs`. These fields are
absent from the served CRDs until their runtime paths are implemented. The
RemoteMCPServer TLS rotation `status.secretHash` is deferred with custom CAs.

ModelConfig and RemoteMCPServer TLS settings currently expose only
`disableVerify`, supported by the kagent compiler. Codex and Claude reject model
TLS settings and warn when ignoring RemoteMCPServer TLS settings. Runtime trust
for gateway injection is configured by the platform.

`apiKeySecret` remains available for supported gateway credentials. Secret-backed
AWS IAM signing, Vertex service-account, and SAP OAuth credentials still fail
compilation; sharing this field with supported providers does not enable those
credential modes.
