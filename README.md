<p align="center">
  <img src="docs/assets/orion-icon.png" alt="Orion icon" width="128" height="128">
</p>

# Orion Cloud

**Open, Extensible and Sovereign Cloud Infrastructure.**

Orion is an open-source, contract-driven cloud platform built around a small Go
microkernel and an independent plugin ecosystem. It is designed to run native
compute, storage, networking, security, observability and operations on its own
physical infrastructure, using open-source backends such as KVM/QEMU, Ceph,
ZFS, OVN/OVS, FRRouting, Envoy, OpenBao, Prometheus and OpenTelemetry.

Google Compute Engine (GCE) is treated only as a **functional reference** for
parity planning. Orion does not depend on Google Cloud, does not consume Google
APIs and does not manage resources hosted there.

## Vision

- **Native cloud, one microkernel.** API, CLI, SDK, portal and Terraform/OpenTofu
  provider are Orion-native; capabilities are composed through versioned
  contracts and plugins, never hard-coded in the core (ADR-001).
- **Contract-driven extension.** A contract declares what can exist (kinds,
  versions, roles, schemas); a plugin manifest declares who implements it; a
  provider entry declares which configured instance runs it. The official
  namespace `orion.io` is reserved for Orion contracts; third parties use their
  own reverse-DNS namespace.
- **Provider-agnostic domain model.** The public API expresses infrastructure
  semantics without exposing KVM, Ceph or OVN implementation details. Backends
  advertise proven capabilities and fail explicitly for unsupported operations.
- **OpenStack heritage, smaller scope.** Orion keeps proven operational concepts
  (control plane/executor/host separation, project/system identity scopes,
  trait-based scheduling, asynchronous tasks and strong host agents) while
  avoiding a decade of overlapping services.
- **Evidence-driven delivery.** A capability only counts as delivered when
  contracts, implementation, tests and real-backend evidence are present.

## Architecture in summary

| Layer | Where | Role |
|---|---|---|
| **Core (Go)** | `core/`, `services/` | Microkernel: State Store (resources + operations), `ContractRegistry`, `PluginRegistry`, `ProviderRegistry`, Service Bus, durable events (outbox/dispatcher), plugin supervisor and public API v12 (`orion-api`). |
| **Contracts (versioned)** | `contracts/` | Official contract package `contracts/specs/v1`, installable `package.yaml` registry and schema validation. |
| **Plugin SDK (Go)** | `sdk/go` | gRPC plugin protocol: registration by kind/version/role, v12 manifest builder, dispatch `resource → relationship → service → workflow`, handlers with retry and `{success, result, error}` envelope. |
| **Client SDK (Go)** | `sdk/client` | Consumer library for the public API (`orion.NewClient`): resources, services, workflows, operations, contracts, plugins, providers, capabilities and typed `APIError`. |
| **Plugins** | `plugins/` | 27 plugin modules built on the plugin SDK; real backends include Ceph, ZFS, LVM, NFS, SMB, GlusterFS, iSCSI, NVMe-oF, S3, OpenBao, PowerDNS, HAProxy and restic-based backup. |
| **Host agents (Rust)** | `agents/` | Apply real state over `KVM/libvirt`, `OVS/OVN`, `LVM` and `Ceph`. |
| **Distribution profiles** | `distributions/` | Existing profiles: **minimal**, **minicp**, **private-cloud**, **automation**. The **cloud** distribution is planned in the roadmap. |

Communication fabric: `PostgreSQL` for state and durable events, `NATS
JetStream` for tasks and events, `gRPC` for the plugin protocol and `REST +
JSON` for the public API. The public API has an OpenAPI 3.1 specification and
an interactive **Scalar** reference in `docs-site` (`/api-reference/`).

### Technical direction

- Control plane in Go 1.27+.
- Host agents in Rust (stable toolchain).
- `PostgreSQL` as primary database; an in-memory adapter backs tests and
  database-less runs.
- `NATS` as default broker for tasks, events and reconciliation.
- `OpenTelemetry` + Prometheus for observability.
- `OVS/OVN` as network backend; `LVM`/Ceph/ZFS for storage; `KVM/QEMU/libvirt`
  for virtualization.
- Unified `orion` CLI and official `.deb` packaging.
- Pluggable identity connectors (`azure`, `keycloak`, `ldap`).

## Repository layout

```text
core/           shared domain core in Go (adapters, domain, events, runtime,
                scheduler, reconciliation, services)
contracts/      versioned contracts: specs/v1, registry, validation
sdk/go/         official plugin SDK (gRPC protocol, v12 manifest builder)
sdk/client/     client SDK for the public API
sdk/python/     Python SDK (`orion_sdk`)
sdk/rust/       Rust SDK (crate + examples)
plugins/        plugin modules (billing, secrets, terraform, kvm, zfs, ceph, ...)
distributions/  minimal, minicp, private-cloud, automation (cloud planned)
services/       control plane services in Go (api, identity, compute, network,
                image, volume, placement, baremetal, operation)
agents/         host agents in Rust (node, network-host, volume-host)
migrations/     Postgres migrations, embedded and applied at boot
tests/          conformance tests for plugin SDK and registration rules
connectors/     external identity connectors (azure, keycloak, ldap)
cli/            unified `orion` CLI
proto/          `.proto` files for internal and public APIs
gen/            Go code generated from protos
libs/           shared libraries per language
scripts/        repository tooling (including coverage gate)
packaging/      `.deb` packaging recipes
docs/           engineering documentation (see docs/README.md)
docs-site/      documentation site (Astro/Starlight + Scalar API reference)
docker-compose.dev.yml  local dependency stack
```

## Quickstart

Local dependencies: `Go 1.27+`, latest stable `Rust` toolchain, `Docker` and
`Docker Compose`.

```bash
make dev-up          # postgres, nats, orion-operation, orion-node-agent
make build           # Go control-plane binaries + cargo build --workspace
make test            # Go test suites + cargo test --workspace
make check           # root Go tests + cargo check --workspace
make coverage-gate   # enforces >=80% coverage (Go modules/packages + Rust workspace)
make docs-install    # install docs-site dependencies
make docs-build      # build Starlight site including Scalar API reference
make dev-down        # stop the local stack
```

Distribution profiles live under `distributions/`: **minimal**, **minicp**,
**private-cloud** and **automation**. The end-to-end infrastructure scenario
lives in `cli/orion-cli/cmd/orion-e2e` (build tag `integration`, requires a
host with libvirt/OVN for real execution).

## Engineering rules and gates

Mandatory rules live in [`AGENTS.md`](AGENTS.md) and apply to every change:

- **Clean architecture:** dependencies point inward; domain is pure; use cases
  live in application/services; handlers, repositories and clients are thin
  adapters; composition roots wire implementations.
- **Comments:** default is no comments; only concise public API doc comments
  and non-obvious “why”/invariant/security/contract comments are allowed.
- **Latest stable versions:** toolchains, libraries, base images and contract
  snapshots must use the latest stable supported versions with lockfiles
  updated together.
- **Test-first and coverage:** write the failing test before implementation;
  `make coverage-gate` enforces **≥80%** statements per Go package/module and
  **≥80%** lines in the Rust workspace, excluding generated code.
- **Documentation gate:** versioned docs in `docs/` follow
  `ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`, mandatory frontmatter,
  index entry in `docs/README.md` and valid relative links.
- **Release gate:** releases start at **`0.0.1`** and evolve incrementally;
  release candidates use `-rc` (`0.0.1-rc`, `0.0.1-rc.1`). `1.0.0` requires
  formal stability and all release gates green.

Current baseline (2026-12-16): `make coverage-gate` passes with **Go aggregate
93.8%** across 42 modules and **Rust workspace 89.91%** line coverage. This
measures test coverage, not functional parity with GCE.

## Status and roadmap

**Implemented foundation (v12, phases 1–6):**

- Plugin SDK: registration by kind/version/role with duplicate rejection, v12
  manifest, dispatch `resource → relationship → service → workflow`,
  `OperationService` idempotency path, `Idempotency-Key`, unified attach/detach
  saga.
- Contracts: `ContractRegistry` with installable `package.yaml` packages,
  reserved `orion.io` namespace, official resource/service/event/workflow
  specs and validation.
- Core: durable events (`events`/`event_outbox`, dedup/replay, at-least-once
  outbox dispatcher, consumer dedup, NATS publisher), Service Bus with
  discovery/authorization/unmet dependencies, plugin supervisor and lease/
  heartbeat selection.
- API: public API v12 with PostgreSQL/embedded migrations/in-memory backends,
  resources, operations list by resource, services, workflows, OpenAPI 3.1 and
  Scalar reference; independent Client SDK.
- Plugins: billing, secrets and terraform reference plugins; real-backend
  plugins for storage, network, DNS, load balancing, secrets and backup.
- Distribution: **minimal**, **minicp**, **private-cloud**, **automation**.
- Quality: test-first/coverage gate, 80% minimum enforced.

**Next — Orion Cloud roadmap (`0.0.1`–`0.0.9`):** see
[`docs/plans/ORI-PLAN-0005-v0.2-EL-PROD.md`](docs/plans/ORI-PLAN-0005-v0.2-EL-PROD.md).
The current gaps are persistent asynchronous workflow runtime, event bridge,
reconciler/controllers wired to the kernel, policy enforcement, formal GCE
parity matrix, `distributions/cloud`, real-infrastructure E2E gate and the
advanced compute/storage/networking/security capabilities cataloged there.
GCE parity is a roadmap target, not a current claim.

## Documentation

- [`docs/README.md`](docs/README.md) — documentation index and naming standard
  (`ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`).
- [`docs/plans/ORI-PLAN-0005-v0.2-EL-PROD.md`](docs/plans/ORI-PLAN-0005-v0.2-EL-PROD.md)
  — Orion Cloud parity roadmap (architecture, capabilities, releases `0.0.1+`,
  parity matrix and ADR backlog).
- [`docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md)
  — v12 implementation checklist with commit-level evidence.
- [`docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md`](docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md)
  — plugin system, registries, v12 manifest, Service Bus and durable events.
- [`docs/refs/ORI-REF-0001-v1.0-AP-API.md`](docs/refs/ORI-REF-0001-v1.0-AP-API.md)
  — NATS subject catalog.
- [`docs/refs/ORI-REF-0002-v1.0-AP-ARQ.md`](docs/refs/ORI-REF-0002-v1.0-AP-ARQ.md)
  — OpenStack service model mapping and deliberate simplifications.
- [`docs/refs/ORI-REF-0004-v1.0-AP-OPS.md`](docs/refs/ORI-REF-0004-v1.0-AP-OPS.md)
  — plugins with real backends.
- [`docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md`](docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md)
  — two-VM installation guide.
- [`docs/plans/ORI-PLAN-0003-v1.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0003-v1.0-EL-ARQ.md)
  — architectural consolidation plan.
- [`docs/plans/ORI-PLAN-0004-v1.0-EL-ARQ.md`](docs/plans/ORI-PLAN-0004-v1.0-EL-ARQ.md)
  — initial execution phases (`MVP → v0.1 → v0.2 → v1`).

## License

Apache-2.0.
