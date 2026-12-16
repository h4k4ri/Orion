# Changelog

All notable changes to Orion are recorded here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project adopts [Semantic Versioning](https://semver.org/) starting from `v1.0.0`.

## [12.0.0] - 2026-12-10

### Added
- **SDK (Fase 1, `7cffa32`; workflows, `a6c5b78`)** — plugin SDK registers resources, relationships, services, events, and workflows by kind/version/role and rejects duplicate registrations; the v12 manifest declares `provides`, `requires`, `permissions`, `subscriptions`, `publishes`, `configuration`, `persistence`, `compatibility`, `execution`, `endpoints`, `lifecycle` plus `implements*`; `Invoke` dispatches `resource → relationship → service → workflow`; `OperationService` is the single idempotency path, `ResourceRuntime` records operations, `ResourceService` honours `Idempotency-Key`, and attach/detach sagas are unified in the plugin executor.
- **Contracts (Fase 2, `2230734`)** — `ContractRegistry` with installable `package.yaml` packages (`apiVersion: orion.io/v1`), `LoadOfficial` of the official package, reserved `orion.io` namespace with reverse-DNS namespaces for third parties; official `ServiceSpecs` (`billing.invoice`, `billing.metering`, `billing.report`, `secret.manager`) and 8 `EventSpecs`.
- **Core (Fase 3, `cb1c24e`, `27052c1`, `ca5842c`)** — durable events: `events`/`event_outbox` tables, envelope, append-only store with dedup and replay, at-least-once outbox dispatcher with exhausted handling, consumer dedup, NATS publisher, emission from live state-change paths; Service Bus with discovery, authorization (`core`/provider/`requires`/`services.invoke` permission), `ErrUnmetDependency` for unmet requirements, deterministic selection by 30 s heartbeat, and `orion-caller-plugin` metadata; `PluginManifest` in the domain with `Provides()`/`UnmetDependencies()`; plugin supervisor with `CheckOnce`/`Run`, `HEALTHY`/`UNHEALTHY`/`UNKNOWN` states, heartbeat renewal, and no automatic restart, plus endpoint health in the registry.
- **API (Fase 4, `3c12dc8`, `bea3b97`)** — public API v12 in `orion-api` (`/v1/contracts`, `/v1/plugins`, `/v1/services`, `/v1/providers`, `/v1/capabilities`, `/v1/resources` + `actions` with `Idempotency-Key`, `/v1/operations`, service `invoke`, `/v1/workflows` + `/v1/executions`), kernel with Postgres | embedded migrations | in-memory backends, in-memory repository adapter; independent client SDK (`sdk/client`, `orion.NewClient`, typed `APIError` with predicates, retry only for `GET`/`HEAD`).
- **Plugins (Fase 5, `d6f4d18`, `ffd4907`, `6fdd9ed`, `7aefdf2`, `a980dc2`)** — Billing plugin (`billing.account` resource, metering/invoice/report services, append-only ledger, config-driven pricing, event dedup, memory/Postgres stores); Secrets plugin (versioned `secret.secret` upsert, `accessSecret`, `secret.rotated` rotation, `FOR UPDATE` store, anti-leak test); Terraform/OpenTofu plugin (6 `automation.*` WorkflowSpecs, `workflow` contract type in registry and validator, `ExecRunner` for terraform/tofu, atomic JSON state, plans with approval, drift detection); `go.work` includes `plugins/secrets`; end-to-end integration test with real in-process gRPC plugins (invoke, supervisor health, caller/intruder authorization, resource cycle with idempotency, tenant isolation).
- **Distribution and documentation (Fase 6, `85c1ab7`)** — four distribution profiles layered on `docker-compose.dev.yml`: **minimal**, **minicp**, **private-cloud**, **automation**; generic multi-target `Dockerfile.service` and `Dockerfile.zfs-plugin`; README repositioned around the contract-driven microkernel; plugin system documentation updated to v12 (three registries, v12 manifest, Service Bus, durable events); NATS subject catalog extended with kernel event subjects; new v12 implementation roadmap with commit-level evidence.

### Changed
- `docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md`: the old rule "a plugin does not define contracts" now reads — official contracts live in the `orion.io` namespace and are maintained by Orion; third-party contracts are packages in their own reverse-DNS namespace, installed explicitly by the administrator; plugins only declare which kinds@version they implement.

### Fixed
- **PostgreSQL adapter hardened by live validation** — the new env-guarded integration test `core/adapters/postgres/store_integration_test.go` (`ORION_PG_SMOKE_DSN`) ran the five repositories, the idempotency unique index and the saga state machines against a real PostgreSQL 18 and caught five bugs that the in-memory adapter masked: NULL `error_code`/`error_message` scans failing every read of a fresh operation (5 scan sites now use `sql.NullString`), empty idempotency keys colliding with the partial unique index (now stored as `NULL`), nil JSONB configs on providers/relationships violating `NOT NULL` (coalesced to `{}`), the `relationship_executions.state` CHECK constrained to operation states instead of relationship states — which silently dropped saga completion updates (migration `0003_saga_execution_states.sql`), and an invalid `providers_updated_at` trigger referencing a nonexistent column that failed every provider UPDATE (migration `0004_drop_invalid_provider_trigger.sql`).

## [Unreleased]

### Added
- **Identidade visual e README revisado**: ícone do Orion em `docs/assets/orion-icon.png` (e cópias no `docs-site`), README reposicionado para Orion Cloud com visão, arquitetura, regras/gates do `AGENTS.md`, baseline de cobertura, status real e links da documentação; docs-site com logo/favicon e título Orion Cloud.
- **Gate de testes primeiro e cobertura mínima de 80%**: `AGENTS.md` passa a exigir TDD (teste falhando antes da implementação) e cobertura mínima de 80% por pacote/módulo Go e no workspace Rust; adicionado `scripts/coverage-gate.py` e alvo `make coverage-gate`, com exclusão apenas de código gerado. Baseline atual segue abaixo da meta e deve ser reduzida de forma incremental sem aceitar código novo abaixo do gate.
- **Roadmap de paridade funcional Orion Cloud** (`docs/plans/ORI-PLAN-0005-v0.2-EL-PROD.md`): direção nativa (sem provider GCP, sem `gcloud` ou camada REST do Google), arquitetura-alvo, catálogo de domínios, distribuição `cloud` prevista e releases `0.0.1` a `0.0.9` com `-rc` e gate E2E em infraestrutura real; inclui diagramas D2/SVG em `docs/assets/` e página no `docs-site`.
- **Limpeza de plano**: item 29 do roadmap v12 (`gcloud`/`terraform google`) marcado como cancelado/removido e substituído por E2E em infraestrutura Orion própria; referências a testes cloud GCP removidas do README e dos próximos passos.
- **Padrão e índice documental**: `docs/README.md` define a nomenclatura `ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`, estados (`EE`), tipos de conteúdo (`TC`), versionamento e o índice dos documentos; os docs existentes foram reorganizados em `docs/plans`, `docs/specs`, `docs/refs`, `docs/guides` e `docs/reports` seguindo o padrão, com frontmatter e links atualizados.
- **API Reference (Scalar + OpenAPI 3.1)**: `docs-site/public/openapi.yaml` documenta a API pública do `orion-api` (v12 e rotas legadas `servers`/`tasks`/`volumes`, auth bearer, schemas de resources/operations/services/workflows); a rota `/api-reference/` do `docs-site` renderiza a referência interativa com `@scalar/astro` 0.4.50 e `@scalar/api-reference` 1.88.2. O `docs-site` foi atualizado para Astro 7.5.2 e Starlight 0.43.3.
- **Operações v12 visíveis ao consumidor**: `POST /v1/resources` agora inclui `resource.operationId` (inclusive no replay idempotente) e `GET /v1/operations?resourceId=...` lista as operações do recurso, mais recentes primeiro, com escopo de tenant (recurso ausente/estrangeiro responde 404). O Client SDK ganhou `Operations.ListByResource` e o campo `Resource.OperationID`, fechando a lacuna que o deployer `orion` do minicp precisaria contornar.
- **Modelo de integração Orion ↔ minicp** (`docs/specs/ORI-SPEC-0001-v1.0-AP-ARQ.md`): decisão de o minicp consumir a API v12 do Orion por um deployer `orion` do lado do minicp, via `sdk/client`, sem acoplar o core do Orion às APIs Google; inclui mapeamento de projeto/tenant, recursos, operações, idempotência, erros e fatias de implementação. Referenciado no item 23 do roadmap v12 e no README do perfil `minicp`.
- Skeleton of 9 Go services in the control plane: `orion-api`, `orion-identity`, `orion-compute`, `orion-network`, `orion-image`, `orion-volume`, `orion-placement`, `orion-baremetal`, `orion-operation`.
- Three Rust host agents: `orion-node-agent`, `orion-network-host-agent`, `orion-volume-host-agent`.
- Shared domain core in `core/` (adapters, domain, scheduler, reconciliation, runtime).
- Identity connectors: `azure`, `keycloak`, `ldap`.
- Per-domain plugins (kvm, network, ceph, cephfs, glusterfs, nfs, smb, zfs, iscsi, nvmeof, s3, image, dns, loadbalancer, messaging, telemetry, orchestration, baremetal, backup, dbaas, containers, openbao, openbao-keys).
- Official SDKs in Go, Python, and Rust.
- Architecture documentation, OpenStack mapping, execution plan, and plugin system in `docs/`.

### Changed
- README rewritten to reflect Orion as a simpler OpenStack substitute, with corrected relative links.

## [0.1.0] - 2026-04-01

### Added
- Initial monorepo bootstrap with Go and Rust workspaces.
- First cut of `orion-identity` with local `username + password` authentication.
- Initial Postgres schema in `migrations/`.
- Unified `orion` CLI in `cli/orion-cli`.
- `docker-compose.dev.yml` with Postgres and NATS for local development.