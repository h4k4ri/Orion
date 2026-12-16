# Orion

**Orion is an open-source, contract-driven, extensible cloud platform built around a microkernel and an independent plugin ecosystem.**

The core is a small Go microkernel: it stores state, dispatches operations, and enforces policy — it never hard-codes a specific backend (ADR-001). Everything else — resources, relationships, services, workflows, and events — is contributed by plugins that implement versioned contracts. Adding a capability means implementing a contract, not patching the core.

## Vision

- **IaaS as a composition of plugins.** Compute, storage, networking, secrets, billing, and automation are not privileged subsystems of the core; they are plugins discovered at runtime through the registries and invoked through the Service Bus.
- **Contract-driven extension.** A contract declares what can exist (kinds, versions, roles, schemas); a plugin manifest declares who implements it; a provider entry declares which configured instance runs it. The official namespace `orion.io` is reserved for contracts maintained by Orion; third parties use their own reverse-DNS namespace in packages installed explicitly by the administrator.
- **A frozen wire protocol, a versioned declaration surface.** The *Orion Plugin Protocol v1.0* is frozen; the v12 manifest adds declaration sections (`provides`, `requires`, `permissions`, `subscriptions`, `publishes`, `configuration`, `persistence`, `compatibility`, `execution`, `endpoints`, `lifecycle`) without breaking that protocol.
- **OpenStack heritage, smaller scope.** Orion keeps the operational concepts that make OpenStack useful and drops a decade of overlapping services.

### What Orion reuses from OpenStack

- a clean separation between control plane, executor, and host;
- an identity model with `project` and `system` scopes;
- a scheduler driven by traits and inventory;
- asynchronous tasks for long-running operations;
- strong host agents that apply real state.

### What Orion deliberately simplifies

- no competing hypervisors in the first cut (only `KVM/libvirt`);
- no live migration in the MVP;
- no external identity federation out of the box (the interface exists and connectors are added on demand);
- no trust chains, MFA, or distributed token provider;
- no legacy Nova service topology;
- no hundreds of network and volume drivers — only what the target scenario needs.

The full mapping between OpenStack services and the Orion model is in [`docs/refs/ORI-REF-0002-v1.0-AP-ARQ.md`](docs/refs/ORI-REF-0002-v1.0-AP-ARQ.md).

## Architecture in summary

| Layer | Where | Role |
|---|---|---|
| **Core (Go)** | `core/`, `services/` | Microkernel: State Store (resources + operations), `ContractRegistry`, `PluginRegistry`, `ProviderRegistry`, Service Bus, durable events (outbox/dispatcher), plugin supervisor, and the public API v12 (`services/orion-api`). |
| **Contracts (versioned)** | `contracts/` | Official contract package `contracts/specs/v1` (16 resources, 8 events, 4 services, 6 workflows, 1 relationship), the registry with installable `package.yaml` packages, and schema validation. |
| **Plugin SDK (Go)** | `sdk/go` | gRPC plugin protocol: registration by kind/version/role, v12 manifest builder, dispatch `resource → relationship → service → workflow`, handlers with retry and the `{success, result, error}` envelope. |
| **Client SDK (Go)** | `sdk/client` | Consumer library for the public API (`orion.NewClient`): resources, services, workflows, operations, contracts, plugins, providers, capabilities, typed `APIError`. |
| **Plugins** | `plugins/` | 27 plugin modules built on the plugin SDK; the v12 reference plugins are **billing**, **secrets**, and **terraform**. |
| **Host agents (Rust)** | `agents/` | Apply real state over `KVM/libvirt`, `OVS/OVN`, and `LVM`. |
| **Distribution profiles** | `distributions/` | Four profiles: **minimal**, **minicp**, **private-cloud**, **automation**. |

Communication fabric: `PostgreSQL` for state and durable events, `NATS JetStream` for tasks and events, `gRPC` for the plugin protocol, `REST + JSON` for the public API.

### Technical direction

- Control plane in Go 1.27+.
- Host agents in Rust 2021 edition.
- `PostgreSQL` as the primary database; an in-memory adapter backs tests and database-less runs.
- `NATS` as the default broker for tasks, events, and reconciliation.
- `OpenTelemetry` + Prometheus for control plane observability.
- `OVS/OVN` as the network backend.
- `LVM` as the default volume backend in the first cut.
- Unified `orion` CLI for day-to-day operations.
- Official `.deb` packaging for control plane and host agents.
- Pluggable identity connectors (`azure`, `keycloak`, `ldap`).

## Repository layout

```text
core/           shared domain core in Go (adapters, domain, events, runtime,
                scheduler, reconciliation, services: executor, operation,
                plugin_registry, provider, relationship, resource, servicebus,
                supervisor)
contracts/      versioned contracts: specs/v1 official package, registry with
                installable packages, validation
sdk/go/         official plugin SDK (gRPC protocol, v12 manifest builder)
sdk/client/     client SDK for the public API (module github.com/horizon/orion/sdk/client)
sdk/python/     Python SDK (`orion_sdk`)
sdk/rust/       Rust SDK (crate + examples)
plugins/        plugin modules (billing, secrets, terraform, kvm, zfs, ...)
distributions/  distribution profiles: minimal, minicp, private-cloud, automation
services/       control plane services in Go (orion-api hosts the API v12, plus
                identity, compute, network, image, volume, placement,
                baremetal, operation)
agents/         host agents in Rust (node, network-host, volume-host)
migrations/     Postgres migrations, embedded and applied at boot
tests/          conformance tests for the plugin SDK and registration rules
connectors/     external identity connectors (azure, keycloak, ldap)
cli/            unified `orion` CLI (binary `orion-cli`)
proto/          `.proto` files for internal and public APIs
gen/            Go code generated from protos
libs/           shared libraries per language
deploy/         manifests, scripts, and development environment
deployments/    examples of real-environment deployments
packaging/      `.deb` packaging recipes (control plane and host agents)
docs/           architecture, execution plan, OpenStack mapping, plugin system
docs-site/      documentation site (Starlight/Astro)
docker-compose.dev.yml  local dependency stack (postgres, nats, orion-operation,
                orion-node-agent)
```

## Quickstart

Local dependencies: `Go 1.27+`, `Rust 1.80+` (stable toolchain), `Docker` and `Docker Compose`.

```bash
make dev-up     # docker compose -f docker-compose.dev.yml up -d (postgres, nats,
                # orion-operation, orion-node-agent)
make build      # Go control-plane binaries into bin/ + cargo build --workspace
make test       # go test on libs, services, gen, and cli packages + cargo test --workspace
make check      # go test ./... (root module) + cargo check --workspace
make dev-down   # stop the local stack
```

Distribution profiles live under `distributions/`: **minimal**, **minicp**, **private-cloud**, **automation**.

## Tests (v12 batch, real runs)

| Scope | Command | Result |
|---|---|---|
| Domain core | `cd core && go test ./...` | 9 packages OK — 57 tests |
| Contracts | `cd contracts && go test ./...` | 2 packages OK — 26 tests |
| Plugin SDK | `cd sdk/go && go test ./...` | 1 package OK — 8 tests |
| Client SDK | `cd sdk/client && go test ./...` | 1 package OK — 29 tests (54 runs incl. subtests) |
| Conformance | `cd tests/conformance && go test ./...` | 1 package OK — 8 tests (17 runs incl. subtests) |
| Root module | `go test ./...` | 11 packages OK — 26 tests |

Total: 154 top-level tests, no failures (run on 2026-12-10).

## Status

**Implemented and committed (v12, phases 1–6):**

- Plugin SDK: registration by kind/version/role with duplicate rejection, v12 manifest, dispatch `resource → relationship → service → workflow`, `OperationService` as the single idempotency path, `Idempotency-Key` on resource creation, unified attach/detach saga in the plugin executor (`7cffa32`, `a6c5b78`).
- Contracts: `ContractRegistry` with installable `package.yaml` packages, reserved `orion.io` namespace, reverse-DNS namespaces for third parties, official `ServiceSpecs` and `EventSpecs` (`2230734`).
- Core: durable events (`events` / `event_outbox` tables, envelope, dedup + replay store, at-least-once outbox dispatcher with exhausted handling, consumer dedup, NATS publisher) (`cb1c24e`); Service Bus with discovery, authorization (`requires` / `services.invoke`), `ErrUnmetDependency`, 30 s heartbeat selection and `orion-caller-plugin` metadata (`27052c1`); plugin supervisor `HEALTHY`/`UNHEALTHY`/`UNKNOWN` without automatic restart (`ca5842c`).
- API: public API v12 with kernel wiring (Postgres | embedded migrations | in-memory) and in-memory repository adapter (`3c12dc8`); independent client SDK (`bea3b97`).
- Plugins: **billing** (`d6f4d18`), **secrets** (`ffd4907`), **terraform** (`6fdd9ed`, 6 `automation.*` workflow contracts), plus an end-to-end integration test with real in-process gRPC plugins covering invocation, health, authorization, idempotency, and tenant isolation (`a980dc2`).
- Distribution: the four profiles above (`85c1ab7`).

**Not yet (see the roadmap):** extension-management CLI (`search`/`upgrade`), asynchronous workflow execution runtime, real plugin-side event emission through an event bridge, and end-to-end coverage on owned Orion infrastructure (see [`docs/plans/ORI-PLAN-0005-v0.1-EL-PROD.md`](docs/plans/ORI-PLAN-0005-v0.1-EL-PROD.md)).

The per-phase checklist with commit-level evidence is in [`docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md).

## Documentation

- [`docs/README.md`](docs/README.md) — índice da documentação e padrão de nomenclatura (`ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`).
- [`docs/plans/ORI-PLAN-0005-v0.1-EL-PROD.md`](docs/plans/ORI-PLAN-0005-v0.1-EL-PROD.md) — roadmap geral da Orion Cloud (arquitetura-alvo, releases `0.0.1+` e gate E2E).
- [`docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md`](docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md) — plugin system, registries, v12 manifest, Service Bus, durable events (v12.0).
- [`docs/refs/ORI-REF-0001-v1.0-AP-API.md`](docs/refs/ORI-REF-0001-v1.0-AP-API.md) — NATS subject catalog, including kernel event subjects.
- [`docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md) — v12 checklist with evidence.
- [`docs/plans/ORI-PLAN-0004-v1.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0004-v1.0-EL-ARQ.md) — phases `MVP -> v0.1 -> v0.2 -> v1` and minimum contracts.
- [`docs/plans/ORI-PLAN-0001-v11.1-CG-ARQ.md`](docs/plans/ORI-PLAN-0001-v11.1-CG-ARQ.md) — previous per-release roadmap.
- [`docs/refs/ORI-REF-0004-v1.0-AP-OPS.md`](docs/refs/ORI-REF-0004-v1.0-AP-OPS.md) — plugin model and real-backend criteria.
- [`docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md`](docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md) — installing on two VMs (`control plane` + `edge host`).
- [`docs/plans/ORI-PLAN-0003-v1.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0003-v1.0-EL-ARQ.md) — consolidation plan for the OpenStack-style services.

## License

Apache-2.0.
