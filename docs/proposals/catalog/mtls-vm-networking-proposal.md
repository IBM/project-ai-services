# Cross-Node Service Mesh with mTLS and Caddy — Design Proposal

**Version:** 2.0  
**Date:** December 2026  
**Status:** Implemented (Podman and OpenShift) for control plane ↔ worker. Worker ↔ worker is **not done**.

---

## Table of Contents

1. [Overview](#1-overview)
2. [Goals and Non-Goals](#2-goals-and-non-goals)
3. [Architecture](#3-architecture)
   - [3.1 Roles and Topology](#31-roles-and-topology)
   - [3.2 Ports, Roles and Trust Zones](#32-ports-roles-and-trust-zones)
   - [3.3 Traffic Flows](#33-traffic-flows)
4. [Certificate Authority and PKI](#4-certificate-authority-and-pki)
   - [4.1 Reuse of the Gateway CA](#41-reuse-of-the-gateway-ca)
   - [4.2 Identities](#42-identities)
   - [4.3 Private Key Protection](#43-private-key-protection)
5. [Worker Onboarding — Certificate Provisioning](#5-worker-onboarding--certificate-provisioning)
6. [Public TLS — Certificate Modes](#6-public-tls--certificate-modes)
7. [Caddy](#7-caddy)
   - [7.1 Custom Image and Plugins](#71-custom-image-and-plugins)
   - [7.2 Private Ingress](#72-private-ingress)
   - [7.3 Private Egress](#73-private-egress)
8. [Dynamic Route Registration](#8-dynamic-route-registration)
9. [Startup Ordering](#9-startup-ordering)
10. [Deployment Variants](#10-deployment-variants)
11. [Key Design Decisions](#11-key-design-decisions)
12. [Security Considerations](#12-security-considerations)

---

## 1. Overview

This proposal describes how Caddy secures and routes traffic between the **control plane** (catalog node) and **worker** nodes in the AI-Services platform. There are two distinct concerns:

- **Private (node to node):** Services on one node call services on another over mutual TLS (mTLS). No unauthenticated or unencrypted cross-node traffic is allowed.
- **Public exposure:** Each node exposes services to end users over standard HTTPS.

Services never handle TLS themselves. They speak plain HTTP to the Caddy on **their own node**, and Caddy secures the hop across the network.

The base Caddy configuration (listeners and TLS policy) is rendered from a template. Per-service routes are **dynamic**: they are added at runtime through the Caddy Admin API as services are deployed, with no restart.

Private keys are **never stored in plaintext**. Caddy decrypts them in memory through custom plugins ([section 7.1](#71-custom-image-and-plugins)).

---

## 2. Goals and Non-Goals

| Goal | Approach |
|---|---|
| Encrypted cross-node communication | mTLS on the private ingress, with the catalog gateway CA as the shared trust root |
| Authenticated callers only | Client certificate required and verified; workers additionally accept only the control plane |
| No plaintext private keys at rest | Keys are stored encrypted and decrypted in memory by Caddy plugins |
| Simple for services | Services use plain HTTP to local Caddy; mTLS is contained in Caddy |
| No manual Caddy restarts | Routes are added through the Admin API; certificate rotation needs no reload |
| Certificate lifecycle tied to onboarding | A worker receives its certificate when it joins the catalog |
| Reuse existing PKI | The gateway CA is reused; no separate CA is created for mTLS |

**Non-goals**

- **Worker ↔ worker communication — not done.** Only control plane ↔ worker traffic is implemented. Workers cannot call each other, and the worker private ingress rejects any caller other than the control plane.
- A user-provided certificate for the *private* path. User-provided certificates apply only to the public listener.
- Wildcard or per-service certificates. Each node has a single identity.
- Exposing every control-plane service to workers. Only explicitly registered routes are reachable.

---

## 3. Architecture

### 3.1 Roles and Topology

**Implementation status**

| Path | Status |
|---|---|
| Control plane → worker | Done |
| Worker → control plane | Done |
| Worker → worker | **Not done** |

The mesh is hub-and-spoke: every private connection has the control plane at one end. The diagram below shows only the implemented paths.

- **Control plane (catalog node):** runs the catalog API, the worker gateway (worker registry and PKI), LiteLLM and Caddy.
- **Worker:** runs a worker daemon, Caddy and workloads such as model pods.
- **Local worker:** the control-plane node also registers itself as a worker named `Local`. It shares the control-plane network, so it needs no private routes.

```mermaid
graph TB
  subgraph CP["Control plane"]
    CaddyCP["Caddy\n:443 · :9443 · :8080"]
    CPS["Catalog API / Gateway"]
    LLM["LiteLLM"]
    CaddyCP --> CPS
    CaddyCP --> LLM
  end

  subgraph W1["Worker 1"]
    Caddy1["Caddy\n:443 · :9443 · :8080"]
    Svc1["Model pod"]
    Caddy1 --> Svc1
  end

  subgraph W2["Worker 2"]
    Caddy2["Caddy\n:443 · :9443 · :8080"]
    Svc2["Model pod"]
    Caddy2 --> Svc2
  end

  CaddyCP -- "mTLS (:9443)" --> Caddy1
  CaddyCP -- "mTLS (:9443)" --> Caddy2
  Caddy1 -- "mTLS (:9443)" --> CaddyCP
  Caddy2 -- "mTLS (:9443)" --> CaddyCP
```

### 3.2 Ports, Roles and Trust Zones

| Role | Port | Who connects | Security |
|---|---|---|---|
| Public ingress | `443` | End users (UI, CLI, external consumers) | TLS — Caddy-issued or customer certificate |
| Private ingress | `9443` | Other platform nodes (service to service) | mTLS — gateway CA |
| Private egress | `8080` | Pods on the same node calling another node | Plain HTTP, local only. Caddy forwards over mTLS |
| Admin API | `2019` | Platform tooling on the same host | Not exposed externally (published on loopback only) |

**Two trust zones**

- Public certificates (Caddy-issued or customer-provided) protect `:443`.
- Private certificates signed by the gateway CA protect `:9443`. Both ends present a certificate, so a node outside the platform cannot connect even if it can reach the port.

**Guardrails**

- Platform services never call each other through `:443`. Internal traffic goes through `:8080` and then `:9443`.
- A worker's private ingress accepts only the control plane, not other workers.

> **Mental model:** `443` is the front door for people, `9443` is the staff entrance for platform nodes, and `8080` is the internal phone a pod picks up to call out.

### 3.3 Traffic Flows

**End user → service** (the only flow that uses `:443`)

```mermaid
sequenceDiagram
  participant C as Client
  participant CA as Caddy (:443)
  participant S as Service

  C->>CA: HTTPS (TLS)
  CA->>S: HTTP (internal)
  S-->>CA: response
  CA-->>C: response
```

**Control plane → workload on a worker** (for example LiteLLM calling a model)

```mermaid
sequenceDiagram
  participant L as LiteLLM
  participant CE as CP Caddy Egress (:8080)
  participant WI as Worker Caddy Ingress (:9443)
  participant M as Model pod

  L->>CE: HTTP
  Note over CE: presents the control-plane client certificate
  CE->>WI: mTLS
  Note over WI: verifies certificate against the gateway CA<br/>and accepts only the control plane
  WI->>M: HTTP (internal)
  M-->>WI: response
  WI-->>CE: response
  CE-->>L: response
```

**Worker service → control plane** (for example a service calling LiteLLM or catalog auth)

```mermaid
sequenceDiagram
  participant S as Worker service
  participant WE as Worker Caddy Egress (:8080)
  participant CI as CP Caddy Ingress (:9443)
  participant T as Control-plane service

  S->>WE: HTTP (plain)
  Note over WE: presents the worker client certificate
  WE->>CI: mTLS
  Note over CI: verifies certificate against the gateway CA
  CI->>T: HTTP (internal)
  T-->>CI: response
  CI-->>WE: response
  WE-->>S: response
```

---

## 4. Certificate Authority and PKI

### 4.1 Reuse of the Gateway CA

The PKI is rooted in the **catalog gateway CA**, which already exists to secure the worker gateway. It is reused for private mTLS; no new CA is created. The CA is generated by the catalog process on startup, so operators do not run any certificate commands.

Only the CA **certificate** and the control-plane server certificate are shared with Caddy. The CA **private key** stays with the catalog process and is never mounted into Caddy.

### 4.2 Identities

| | Control plane | Worker |
|---|---|---|
| Common name | `catalog-worker-gateway` (reserved) | The worker name |
| Usage | Server **and** client authentication | Server **and** client authentication |
| Name (SAN) on Podman | Control-plane gateway names under the deployment's domain suffix | `<worker>-ingress.<domainSuffix>` |
| Name (SAN) on OpenShift | The Caddy Route host and gateway service endpoint | The worker's Caddy Route host |

Key points:

- The **SAN is chosen by the gateway**, not copied from the worker's request, so a worker cannot claim an identity it does not own.
- Worker names must be valid DNS labels and cannot use the reserved control-plane name.
- The control plane connects to a worker using that worker's SAN as the expected server name, so the connection is verified against the exact identity.

### 4.3 Private Key Protection

Server and worker private keys are stored **encrypted** (AES-256-GCM). The encryption secret is supplied through a platform secret (Podman or OpenShift) and made available to both the owning process and Caddy.

- No plaintext private key is written to disk.
- Caddy decrypts the key **in memory** when it needs it.
- Without the secret, the key files on disk are useless.

---

## 5. Worker Onboarding — Certificate Provisioning

A worker obtains its certificate by joining the catalog. The worker generates its own key and a certificate signing request (CSR), and the gateway signs it during registration.

```mermaid
flowchart TD
  A([worker join]) --> B[Worker generates key + CSR]
  B --> C[Worker registers with the gateway\nusing a pre-shared token and its CSR]
  C --> D[Gateway validates token and worker name]
  D --> E[Gateway signs CSR with the gateway CA\nSAN chosen by gateway]
  E --> F[Signed certificate + CA certificate returned]
  F --> G[Worker stores certificate and encrypted key]
  G --> H[Worker Caddy starts and serves private ingress]
  H --> I[Gateway adds base routes to the worker]
  I --> J([Worker ready])
```

- The pre-shared token authorises registration.
- The worker's private key never leaves the worker; only the CSR is sent.
- After registration the worker keeps an outbound stream open to the control plane. The control plane uses it to send management commands, including route registration on that worker.

---

## 6. Public TLS — Certificate Modes

The public listener (`:443`) supports two modes:

| Mode | When to use | How it works |
|---|---|---|
| **Automatic (internal issuer)** | Non-production or air-gapped environments | Caddy's internal issuer provisions the certificate. No operator input. |
| **User-provided certificate** | Production environments with a CA-signed certificate | The operator supplies a certificate and key at `catalog configure`; Caddy loads them. |

This choice affects **only** the public listener. The private listeners (`:9443`, `:8080`) always use the gateway PKI.

---

## 7. Caddy

### 7.1 Custom Image and Plugins

Stock Caddy cannot read encrypted private keys, so the platform ships a **custom Caddy image** (a pinned Caddy release plus a small patch and the platform plugins). It runs as a non-root user. The build verifies that the plugins below are present.

| Plugin | Used by | Purpose |
|---|---|---|
| `tls.get_certificate.encrypted_file` | Private ingress (server side) | Loads a certificate and an **encrypted** key, and decrypts the key in memory at handshake time |
| `http.reverse_proxy.transport.encrypted_mtls` | Private egress (client side) | Presents the node's client certificate to the remote ingress, using the same encrypted key loader |

Behaviour:

- **No reload on rotation.** `encrypted_file` re-reads its files when they change, so a rotated certificate takes effect without a reload.
- **Starts before certificates exist.** If the files are not there yet (for example before a worker joins), the plugin reports "not available yet" instead of failing the configuration.
- **No plaintext keys by mistake.** The egress transport rejects client-key settings in the stock TLS block, so a plaintext key cannot be configured.

### 7.2 Private Ingress

Private ingress (`:9443`) is a TLS listener that requires and verifies a client certificate signed by the gateway CA. It uses the encrypted certificate loader for its own identity.

| | Control plane | Worker |
|---|---|---|
| Client certificate | Any certificate signed by the gateway CA | Signed by the gateway CA **and** identity must be the control plane |
| Health endpoint | Yes | Yes |

On workers, any client other than the control plane is rejected, even if its certificate is validly signed by the same CA. This prevents worker-to-worker access.

### 7.3 Private Egress

Private egress (`:8080`) accepts plain HTTP from local pods only. Routes registered on it forward to a remote node's private ingress over mTLS, using the encrypted client certificate transport and verifying the remote node by its expected name.

---

## 8. Dynamic Route Registration

Routes are not written to static files. They are registered at runtime through the Caddy Admin API, so existing routes see no downtime.

**Route model**

| Route type | Where | Behaviour |
|---|---|---|
| **Ingress** | On the node that owns the service | Matches a path prefix, strips it, and forwards to the local service |
| **Egress** | On the node that *calls* the service | Matches the same prefix, keeps it, and forwards to the remote node's private ingress over mTLS |

- Routes are **path-based**, so no per-service DNS name is required.
- The egress route keeps the prefix because the remote ingress is the single place that strips it.
- An ingress route can optionally restrict access to an exact list of methods and paths. Anything else returns 404. This exposes only specific endpoints of a service.
- Each route has an ID. Registration is **idempotent**, so repeating it is safe.

**Who registers routes**

The control plane registers routes on its own Caddy directly. To configure a **worker's** Caddy, it sends the registration over the worker's management stream, and the worker applies it to its local Caddy.

**Routes registered today**

| Feature | Ingress route (on) | Egress route (on) | Notes |
|---|---|---|---|
| Models | Worker | Control plane | LiteLLM reaches the model through the control-plane egress. If egress registration fails, the worker route is rolled back. Deleting a model removes both routes. Not created for the `Local` worker. |
| LiteLLM | Control plane | Each worker | Ingress is registered at `catalog configure`; egress is added when a worker connects. |
| Catalog auth | Control plane | Each worker | Only the service-auth endpoints (JWKS, code exchange, service credential token) are exposed. |

---

## 9. Startup Ordering

mTLS depends on material that exists only after other components start:

1. `catalog configure` starts the catalog, and the gateway PKI is created.
2. The catalog's Caddy starts after the PKI exists.
3. A worker starts and joins the catalog, receiving its certificate.
4. The worker's Caddy starts after the join. An init step waits (up to a timeout) for the worker certificate to appear.
5. The gateway adds the base routes on the worker.

---

## 10. Deployment Variants

| Aspect | Podman | OpenShift |
|---|---|---|
| Control-plane Caddy | Podman pod | Deployment with Route, volume and NetworkPolicy |
| Worker Caddy | Podman pod | Helm chart |
| Control-plane names | Under the deployment's domain suffix | Caddy Route host and gateway service endpoint |
| Worker certificate name | `<worker>-ingress.<domainSuffix>` | Worker's Caddy Route host |
| Workers reach the control plane on | Private ingress port | `443` via the Route |
| External entry | Published ports | Route with **passthrough** TLS, so mTLS terminates at Caddy and not at the router |

---

## 11. Key Design Decisions

| Decision | Rationale |
|---|---|
| Caddy as ingress and egress proxy | One component handles TLS, client certificates and proxying without a per-service sidecar |
| Reuse the gateway CA | One trust root already exists; avoids a second CA and its distribution |
| Gateway-chosen SANs | A worker cannot claim another identity |
| Encrypted keys and Caddy plugins | No plaintext key on disk; stock Caddy cannot read encrypted keys |
| Certificate loader watches files | Rotation needs no reload |
| Base Caddy config plus dynamic routes | Ports and TLS policy are static and reviewable; service routes appear at runtime |
| Path-based routes | No per-service DNS names or certificates |
| Worker ingress accepts only the control plane | A compromised worker cannot reach other workers |
| Egress through local Caddy on `:8080` | Services stay plain HTTP; mTLS complexity is contained in Caddy |
| `Local` worker has no private routes | It shares the control-plane network; extra hops would add overhead only |

---

## 12. Security Considerations

- **CA private key** is encrypted at rest, kept only by the catalog process, and never mounted into Caddy.
- **No plaintext private keys at rest.** Protect the encryption secret accordingly, since it is what makes the stored keys usable.
- **Client certificates are required and verified** on every private ingress, so unauthenticated connections fail at the handshake.
- **Workers accept only the control plane**, preventing lateral worker-to-worker access.
- **Reserved control-plane identity.** Workers cannot register under the control-plane name, so they cannot impersonate it.
- **Registration needs a pre-shared token**, and the issued certificate's name is decided by the gateway.
- **Least-privilege routes.** Only registered routes are reachable, and sensitive services can be limited to specific endpoints.
- **Rotation without downtime.** Replacing the certificate and encrypted key is enough; Caddy picks up the new files without a reload.
- **Admin API** is published on loopback only. It can modify routes, so host access should be restricted accordingly.
- **Non-root Caddy** with only the capability needed to bind low ports.
