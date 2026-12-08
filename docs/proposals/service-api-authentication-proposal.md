# Proposal: Access Control for Service APIs

| | |
|---|---|
| **Status** | Implemented in code and unit-tested on branch `authnz`. Live deployment verification pending. |
| **Audience** | Product, service owners, security, deployment and documentation teams |
| **Scope** | Digitize, Chat, Similarity, Summarize, Extract, Translate, Forecast |
| **Related** | [`manageiq-authn-authz-plan.md`](manageiq-authn-authz-plan.md), [`vllm_authentication.md`](vllm_authentication.md) |

---

## 1. Summary

AI Services exposes several service APIs. This proposal adds access control to all of them, using the
catalog as the single place that decides who may call what.

A caller signs in to the catalog and receives a credential for one specific service. The service checks the
credential on every request and allows only the actions that the caller's role permits. Services never
manage users themselves.

## 2. Goals and non-goals

**Goals**

1. Every service API requires the caller to identify itself.
2. One model across all services, runtimes and deployment topologies.
3. Roles that separate reading, changing and administering.
4. A good experience for browser users, CLI and script users, and other services.
5. No new infrastructure. The catalog is the only dependency.
6. No change in behaviour for a caller who is allowed to make the call.

**Non-goals**

- Managing end users, groups or tenants. This proposal uses the catalog's existing administrator.
- Changing how the catalog authenticates its own users.
- Fine-grained, per-resource permissions.
- Network-level controls. They complement this work and are tracked separately.

## 3. Architecture

### 3.1 Logical architecture

```mermaid
flowchart LR
  subgraph Callers
    B[Browser user]
    C[CLI or script user]
    S[Another service]
  end
  subgraph UIs[User interfaces]
    CUI[Catalog UI]
    SUI[Chat and Digitize UIs]
  end
  subgraph Catalog
    ISS[Sign-in and<br/>credential issuing]
    REG[Registry of services]
    DEP[Deployer]
  end
  subgraph Services[Services, each with the shared access check]
    D[Digitize]
    CH[Chat]
    SI[Similarity]
    SU[Summarize]
    EX[Extract]
    TR[Translate]
    FO[Forecast]
  end
  B --> SUI
  SUI -- redirect to sign in --> CUI
  CUI --> ISS
  C -- CLI sign in --> ISS
  S -- limited access --> ISS
  ISS --- REG
  DEP -- deploys with identity<br/>and connection details --> Services
  B -- request + credential --> Services
  C -- request + credential --> Services
  S -- request + credential --> Services
  Services -. verify credentials .-> ISS
```

For a more detailed view of the components and credential flows, see [section 11](#11-architecture).

### 3.2 Deployment architecture

The same services and the same check run in every placement. Only the way a service reaches the catalog
differs, and the catalog arranges that at deploy time.

```mermaid
flowchart TB
  CAT[Catalog]
  subgraph PM[Podman]
    P1[Services on the catalog host]
    PW[Remote worker]
    P2[Services on the worker]
  end
  subgraph OC[OpenShift]
    O1[Services in the catalog cluster]
    O2[Services in a remote cluster]
  end
  P1 -- local network --> CAT
  P2 --> PW
  PW -- existing worker link --> CAT
  O1 -- inside the cluster --> CAT
  O2 -- catalog public address --> CAT
```

| Placement | How the service reaches the catalog |
|---|---|
| Podman, same host | Directly, on the local network |
| Podman, remote worker | Through the worker's existing link to the catalog |
| OpenShift, same cluster | Directly, inside the cluster |
| OpenShift, remote cluster | Through the catalog's public address for now. This is planned to move to the worker's existing link to the catalog, as on Podman, once worker connectivity is available for OpenShift |

At deploy time the catalog gives each service its own identity (the name it must be addressed as), the
shared catalog connection details, and, for services that call another service, access to their credential.
Operators configure nothing per service, and the catalog UI shows no new fields. Services read these details
when they start, so a changed address takes effect on redeploy.

### 3.3 What changes where

| Area | Where | Change |
|---|---|---|
| Catalog | `ai-services/internal/pkg/catalog` | Issues credentials, keeps the registry of the seven services, handles browser sign-in, creates service-to-service credentials, supplies connection details at deploy time |
| CLI | `ai-services catalog` | New command that prints a credential for a named service |
| Shared library | `services/common/auth` | Credential check, role check, readiness check, helper for calling other services |
| Services | `services/<name>` | Add the shared check, give every route a required role, add route-by-route tests |
| UIs | `ui/chatbot`, `ui/digitize`, `ui/catalog` | Service UIs sign in through a new catalog UI approval page and send the credential with requests |
| Templates | `ai-services/assets/services` | Pass identity and connection details, use the readiness check |
| MCP sidecar | `ai-services/assets/services` | Passes the caller's credential through to the service it fronts |
| Tests | `services/*/tests`, `ai-services/tests/e2e` | Route-by-route tests per service. End-to-end helper that fetches a credential per service |

## 4. Design

### 4.1 Credentials

- **Single issuer.** Only the catalog issues credentials. Services only verify them, so a service cannot
  create credentials for others.
- **One credential per service.** A credential for one service is not accepted by another.

### 4.2 Roles

Three roles, each including the ones below it. Each route declares the lowest role it needs.

```mermaid
flowchart TD
  adminRole["admin: administrative and bulk operations"]
  writeRole["write: create and change"]
  readRole["read: view and query"]
  adminRole -->|includes| writeRole
  writeRole -->|includes| readRole
```

| Service | `read` | `write` | `admin` |
|---|---|---|---|
| Digitize | | Connector operations | All other operations |
| Similarity | Search | | |
| Chat | Ask questions, list models, status | | Performance metrics |
| Summarize | List and fetch jobs | Submit a job, delete one job | Delete all jobs |
| Extract | List and fetch jobs, results and schemas | Submit a job, create a schema, delete one item | Delete all jobs or all schemas |
| Translate | List and fetch jobs and results | Submit text or a job | |
| Forecast | Fetch forecasts and connectors | Create forecasts, create or update connectors | |

Public on every service: health, readiness and the API documentation pages.

Today the catalog issues credentials for the administrator only, so every issued credential carries
`admin`. The model is in place so that future user and group features can grant narrower access without
changing the services.

### 4.3 Enforcement

A shared library in `services/common` does the checking and every service adds it, so all seven behave the
same way and a fix lands in one place. The check runs before a request is read or processed.

```mermaid
flowchart TD
  REQ[Incoming request] --> PUB{Public page?<br/>health, readiness, API docs}
  PUB -- yes --> OK[Handle request]
  PUB -- no --> CRED{Valid credential<br/>for this service?}
  CRED -- no --> R401[Refuse: not signed in]
  CRED -- yes --> ROLE{Role is enough<br/>for this route?}
  ROLE -- no --> R403[Refuse: not permitted]
  ROLE -- yes --> OK
```

A service refuses to start without its identity and connection details. It reports **not ready**, and so
receives no traffic, while it cannot verify credentials.

### 4.4 Getting a credential

| Caller | How they get access |
|---|---|
| **Browser user** | The service UI sends the user to the catalog UI to sign in, then returns them to the service. No manual step. |
| **CLI or script user** | Run `ai-services catalog login` once, then `ai-services catalog service-token --service <name>` to print a credential. |
| **Another service** | The catalog creates a limited credential when the service is deployed (see 4.5). |

```mermaid
sequenceDiagram
  participant U as User in browser
  participant UI as Service UI
  participant CUI as Catalog UI
  participant SVC as Service API
  U->>UI: Open the service
  UI->>CUI: Redirect to sign in
  U->>CUI: Sign in
  CUI-->>UI: Return the user, signed in
  UI->>SVC: Requests with credential
  SVC-->>UI: Responses
```

The API documentation page of each service opens without signing in. To try an endpoint there, a user
clicks **Authorize** and pastes a credential from the CLI command. Calling any endpoint still needs one.

### 4.5 Service-to-service calls

A service that needs to call another declares this, with the lowest role it needs, in its own configuration.
Currently only Chat does, to call Similarity with `read`. It works on Podman, OpenShift and remote workers.

```mermaid
sequenceDiagram
  participant U as User
  participant CH as Chat
  participant CAT as Catalog
  participant SI as Similarity
  U->>CH: Question, with Chat credential
  CH->>CH: Check credential and role
  CH->>CAT: Ask for limited access to Similarity
  CAT-->>CH: Limited credential
  CH->>SI: Search request, with limited credential
  SI->>SI: Check credential and role
  SI-->>CH: Results
  CH-->>U: Answer
```

```mermaid
flowchart LR
  A[Service declares<br/>the access it needs] --> B[Deploy: catalog<br/>creates a credential]
  B --> C[Stored with the<br/>service in the runtime]
  C --> D[Service is deleted]
  D --> E[Credential revoked<br/>and removed]
```

When the catalog itself calls a service (for example connector sync or backup and restore on Digitize), it
uses an internal credential, or passes on the user's own for user-initiated actions. No service has an
unauthenticated path for the catalog.

## 5. Security design

| Control | How it is applied |
|---|---|
| Deny by default | Every route is refused unless it is on the short public list, so a new route is protected without extra work |
| Least privilege | Credentials are scoped to one service. Routes ask for the lowest role that fits. Service-to-service credentials are never `admin` |
| Verify-only services | Credentials are digitally signed by the catalog. Services check them against public verification information and hold no signing material. Signing keys are stored encrypted and can be rotated without interrupting callers |
| Short-lived credentials | Credentials expire quickly. Browser credentials are kept in memory only, never in browser storage |
| Safe browser sign-in | A single-use code, bound to the browser that asked for it, is exchanged for a credential. The catalog returns users only to registered addresses of the service's own UI. UI pages cannot be embedded in other sites |
| Secrets stay secret | Service credentials, keys and connection details live in runtime secrets, never in visible configuration, release data or logs. Callers of the deploy API cannot set them. A caller's credential is never forwarded to the language model |
| Protected transport | Connections off the local network are encrypted. Remote workers use their existing authenticated link, so no new public endpoint is needed |
| Quiet failures | Refusals are generic. Reasons and internal errors go to the service's own log, without the credential |
| Trusted identity | The administrator is recognised by a stable identity, not a name. An external identity provider cannot take it over. Credentials can only be issued for registered services |
| Fail closed | Missing configuration stops a service from starting. Services that cannot verify credentials take no traffic |
| Layered defence | Service checks are authoritative. Edge controls (phase 4) are an added layer, not a replacement |

## 6. Delivery plan

```mermaid
flowchart LR
  P1[1. Catalog issuing,<br/>CLI, Digitize]:::done --> P2[2. Similarity, Summarize,<br/>Chat and Chat UI]:::done
  P2 --> P3[3. Extract, Translate,<br/>Forecast]:::done
  P3 --> V[Live verification]:::next
  V --> P4[4. Edge and<br/>network controls]:::todo
  P4 --> P5[5. Local users<br/>and grants]:::todo
  P5 --> P6[6. External identity<br/>provider]:::todo
  P6 --> P7[7. Tenancy]:::todo
  classDef done fill:#d7f0dd,stroke:#2e7d32,color:#000
  classDef next fill:#fff3cd,stroke:#b8860b,color:#000
  classDef todo fill:#eceff1,stroke:#78909c,color:#000
```

| Phase | Content | State |
|---|---|---|
| 1 | Credential issuing in the catalog, CLI command, Digitize enforcement | Code done |
| 2 | Similarity, Summarize and Chat, including the Chat UI sign-in and service-to-service calls | Code done |
| 3 | Extract, Translate and Forecast | Code done |
| 4 | Edge and network controls | Pending |
| 5 | Local users and per-service grants | Not started |
| 6 | External identity provider integration | Not started |
| 7 | Tenancy | Not started |

## 7. Compatibility and impact

- **Breaking for callers.** Every direct caller of a service API needs a credential, including scripts, the
  end-to-end tests and the MCP sidecar. The end-to-end helpers and MCP tests are updated.
- **Images and templates ship together.** The new templates require the new service images. An old image
  with the new templates is not supported.
- **Catalog version.** Deployments need a catalog that supports this feature.
- **Documentation.** Each service's post-install information page explains how to get a credential.

## 8. Testing

| Level | Coverage |
|---|---|
| Unit | Each service has route-by-route tests that a route refuses a missing credential, an insufficient role, a credential for another service, and an expired, wrongly signed or unexpected-algorithm credential. The access check is tested to run before a large request body is read. Source checks reject code that switches off certificate checking. The shared library and the catalog have their own suites |
| End-to-end | The suite obtains a credential per service. Negative cases against a live deployment are not yet written |
| Live | Not yet run on Podman or OpenShift. Required before release |

Current unit results: 3304 Python tests pass across eight suites. Six `forecast` training-worker tests fail
in the local environment used and are unrelated to this work. The catalog, worker and proxy Go tests pass.

## 9. Limitations and open items

**Known limitations**

- Only the administrator can obtain credentials, so narrower roles are not yet usable by people.
- Users who sign in through an external identity provider cannot yet obtain service credentials.
- In the Chat UI, a very long conversation can require signing in again, which resets the visible history.
- The OpenShift remote-cluster connection path is temporary (see 3.2).

**Open items**

1. Publish and verify the service images at the versions the templates now reference.
2. Run the live verification matrix: Podman and OpenShift, local and remote, browser and CLI.
3. Add negative end-to-end cases.
4. Decide the follow-on phases: user and grant management, external identity provider, tenancy.
5. Write release notes that call out the change for existing callers.

## 10. Decisions requested

- Approve the single-issuer, one-credential-per-service model.
- Approve the three-role model and administrator-only issuance for now.
- Approve shipping this as a breaking change, with release notes, once live verification passes.

## 11. Architecture

```mermaid
flowchart LR
  subgraph Catalog
    C[Catalog API] --> K[(signing_keys<br/>AES-256-GCM)]
    C --> A[(auth_codes)]
    C --> S[(service_credentials)]
    C -->|GET /.well-known/jwks.json| J[JWKS]
  end
  U[Browser SPA] -->|PKCE authorize + code exchange| C
  CLI[ai-services CLI] -->|service-token| C
  U -->|Bearer service token| D[Digitize]
  U -->|Bearer service token| CH[Chat]
  U -->|Bearer service token| SU[Summarize]
  U -->|Bearer service token| EX[Extract / Translate / Forecast]
  CH -->|service credential -> token| C
  CH -->|Bearer typ=service token| SI[Similarity]
  C -->|InternalTokenSource| D
  D -. fetch + cache .-> J
  SI -. fetch + cache .-> J
  CH -. fetch + cache .-> J
  SU -. fetch + cache .-> J
  EX -. fetch + cache .-> J
```
