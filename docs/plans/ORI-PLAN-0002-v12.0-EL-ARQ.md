---
id: ORI-PLAN-0002
evento: PLAN
numero: "0002"
versao: v12.0
ee: EL
tc: ARQ
titulo: "Orion — Implementation Roadmap v12"
atualizado_em: 2026-12-16
---

# Orion — Implementation Roadmap v12

Checklist das 6 fases do plano v12, marcado com **evidência verificável**
(commit ou caminho de teste) para cada item.

Convenções: `[x]` concluído · `[~]` parcial · `[ ]` não iniciado/bloqueado · `[-]` cancelado/removido.

> Direção de produto e releases: ver [`ORI-PLAN-0005`](ORI-PLAN-0005-v0.1-EL-PROD.md).

Documentos relacionados: [`plugin-system-architecture.md`](../specs/ORI-SPEC-0002-v12.0-CG-ARQ.md)
(v12.0), [`nats-subjects.md`](../refs/ORI-REF-0001-v1.0-AP-API.md), e o roadmap anterior
[`IMPLEMENTATION_ROADMAP_v11.1.md`](ORI-PLAN-0001-v11.1-CG-ARQ.md).

---

## Baseline de testes (executado em 2026-12-10)

| Escopo | Comando | Resultado |
|---|---|---|
| Domain core | `cd core && go test ./...` | 9 pacotes OK — 57 testes (1 pulado: integração PostgreSQL exige `ORION_PG_SMOKE_DSN`) |
| Contracts | `cd contracts && go test ./...` | 2 pacotes OK — 26 testes |
| Plugin SDK | `cd sdk/go && go test ./...` | 1 pacote OK — 8 testes |
| Client SDK | `cd sdk/client && go test ./...` | 1 pacote OK — 29 testes (54 execuções com subtestes) |
| Conformance | `cd tests/conformance && go test ./...` | 1 pacote OK — 8 testes (17 execuções com subtestes) |
| Módulo raiz | `go test ./...` | 11 pacotes OK — 26 testes |
| PostgreSQL ao vivo | `ORION_PG_SMOKE_DSN=... go test ./adapters/postgres/ -count=1` | 1 teste — verde contra PostgreSQL 18 real (migrations 0001–0004 aplicadas por boot do kernel) |

Total: **154 testes de nível superior + 1 integração ao vivo, nenhuma falha**.
A integração ao vivo (`core/adapters/postgres/store_integration_test.go`)
exercita os 5 repositórios, o índice único de idempotência e as máquinas de
estado do saga; ela revelou e corrigiu 5 bugs só-visíveis-em-Postgres (ver
`Fixed` do CHANGELOG em `12.0.0`). Testes dos módulos de
plugin não foram re-executados nesta passada: billing (32) e terraform (44)
batem com a contagem estática de `func Test` no tree atual; secrets é citado
como "23 testes" conforme o commit `ffd4907` (17 funções `func Test` hoje).

---

## Fase 1 — SDK de plugin, manifesto v12 e execução (6 itens)

- [x] **1. Registro por kind/version/role com rejeição de duplicatas** —
  `7cffa32`. Chaves `ContractRef`/`RelationshipRef` para resources,
  relationships, services, events e workflows; registro duplicado retorna
  erro; ambos os lados de um relacionamento podem coexistir no mesmo plugin.
  Evidência: `sdk/go/plugin/` (`plugin.go`, `server_test.go`).
- [x] **2. Manifesto v12** com `provides`, `requires`, `permissions`,
  `subscriptions`, `publishes`, `configuration`, `persistence`,
  `compatibility`, `execution`, `endpoints`, `lifecycle` + seções
  `implements*` — `7cffa32` (workflows em `a6c5b78`/`6fdd9ed`).
  Evidência: `sdk/go/plugin/manifest.go`, `sdk/go/plugin/manifest_test.go`.
- [x] **3. Dispatch `Invoke`: recurso → relação → serviço → workflow** —
  `7cffa32` + `a6c5b78`. Evidência: `sdk/go/plugin/server.go`
  (`TestExecutorServerInvokesResourceHandler` etc.).
- [x] **4. `OperationService` como caminho único de idempotência +
  `ResourceRuntime` grava operações** — `7cffa32`.
  Evidência: `core/services/operation/service.go`,
  `core/runtime/resource_runtime.go`.
- [x] **5. `ResourceService` com `Idempotency-Key`** — `7cffa32`. Retry com a
  mesma chave resolve para o mesmo resource, sem reprovisionar.
  Evidência: `core/services/resource/service.go` (linhas ~99–160),
  `services/orion-api/internal/adapters/http/handler_v12_test.go`.
- [x] **6. Saga attach/detach unificada no `PluginExecutor`** — `7cffa32`.
  Evidência: `core/services/executor/executor.go` (`AttachResources`,
  `DetachResources`, `compensate`), `core/services/executor/executor_test.go`.

## Fase 2 — ContractRegistry e contratos oficiais (4 itens)

- [x] **7. `ContractRegistry` com pacotes instaláveis** (`package.yaml`,
  `apiVersion: orion.io/v1`) — `2230734`.
  Evidência: `contracts/registry/install.go`,
  `contracts/registry/registry_test.go`.
- [x] **8. `LoadOfficial` + namespace `orion.io` reservado + reverse-DNS para
  terceiros** — `2230734`. Evidência: `contracts/registry/registry.go`
  (`OfficialNamespace`, `LoadOfficial`, padrão de namespace de dois rótulos),
  `TestLoadOfficialFromSpecsDir`.
- [x] **9. ServiceSpecs oficiais** — `2230734` (+ `d6f4d18` para billing).
  Evidência: `contracts/specs/v1/services/` — `billing.invoice`,
  `billing.metering`, `billing.report`, `secret.manager` (4 specs).
- [x] **10. 8 EventSpecs oficiais** — `2230734`.
  Evidência: `contracts/specs/v1/events/` — `resource.created`,
  `resource.updated`, `resource.deleted`, `operation.completed`,
  `usage.recorded`, `secret.rotated`, `quota.exceeded`,
  `provider.unavailable`.

## Fase 3 — Core: eventos duráveis, Service Bus, supervisão (8 itens)

- [x] **11. Tabelas `events` e `event_outbox`** — `cb1c24e`.
  Evidência: `migrations/0002_events.sql`.
- [x] **12. Envelope + `Store` com dedup e replay** — `cb1c24e`.
  Evidência: `core/events/event.go`, `core/events/store.go`,
  `core/events/memory.go`, `core/events/event_test.go`,
  `core/events/memory_test.go`.
- [x] **13. Outbox + Dispatcher at-least-once com `exhausted`** — `cb1c24e`.
  Evidência: `core/events/outbox.go`, `core/events/dispatcher.go`,
  `core/events/outbox_test.go`, `core/events/dispatcher_test.go`.
- [x] **14. Consumer com dedup + `NatsPublisher` + emissão nos caminhos
  vivos** — `cb1c24e`. Evidência: `core/events/consumer.go`,
  `core/events/nats.go`, `core/events/emitter.go`; emissão em
  `core/services/resource/service.go` (`resource.created/updated/deleted`) e
  `core/runtime/resource_runtime.go` (`operation.completed`);
  `core/events/integration_test.go`.
- [x] **15. Service Bus `Resolve`/`Invoke` com autorização** (core, chamador
  registrado, `requires` do contrato ou permissão `services.invoke`) —
  `27052c1`. Evidência: `core/services/servicebus/bus.go`,
  `core/services/servicebus/bus_test.go`.
- [x] **16. `ErrUnmetDependency` + seleção por heartbeat de 30 s + metadata
  `orion-caller-plugin`** — `27052c1`. Evidência:
  `core/services/servicebus/bus.go`, `core/services/servicebus/errors.go`,
  `core/services/servicebus/health.go` (`HealthWindow = 30s`),
  `core/services/plugin_registry/registry.go` (`UnmetDependencies`).
- [x] **17. `PluginManifest` v12 no domain + `Provides()` /
  `UnmetDependencies()`** — `27052c1`. Evidência:
  `core/domain/resource.go` (`PluginManifest`),
  `core/services/plugin_registry/registry.go` (linhas 419 e 436).
- [x] **18. Supervisor `CheckOnce`/`Run` (HEALTHY/UNHEALTHY/UNKNOWN,
  heartbeat renovado, sem restart automático) + endpoint de health no
  registry** — `ca5842c`. Evidência: `core/services/supervisor/supervisor.go`
  ("never restarts", `DefaultInterval = 30s`), `supervisor_test.go`.

## Fase 4 — API pública e Client SDK (5 itens)

- [x] **19. API v12 no `orion-api`** — `3c12dc8`: `/v1/contracts`,
  `/v1/plugins` (POST/GET/DELETE com health e `unmetRequires`),
  `/v1/services`, `/v1/providers`, `/v1/capabilities`, `/v1/resources` +
  `/{id}/actions/{action}` com `Idempotency-Key`, `/v1/operations`
  (GET no grupo legado + cancel), `invoke` de serviços,
  `/v1/workflows/.../executions` + `/v1/executions/{id}`.
  Evidência: `services/orion-api/internal/adapters/http/handler_v12.go`
  (`mountV12`, linhas 168–199), `handler_v12_test.go`.
- [x] **20. Kernel com Postgres | migrations embutidas | memória** —
  `3c12dc8` (+ `0003`/`0004` na validação ao vivo). Evidência:
  `services/orion-api/internal/kernel/kernel.go`, `pg.go`,
  `migrations/embed.go` (`migrations/embed_test.go`); boot real com
  `ORION_DB_DSN` (healthz 200, migrations 0001–0004 aplicadas) e
  `core/adapters/postgres/store_integration_test.go` verde contra
  PostgreSQL 18.
- [x] **21. Adapter de repositórios em memória** — `3c12dc8`.
  Evidência: `core/adapters/memory/` (5 repositórios thread-safe,
  sentinelas `ErrNotFound`/`ErrAlreadyExists`).
- [x] **22. Client SDK independente (`sdk/client`)** — `bea3b97`.
  Evidência: `sdk/client/` — `orion.NewClient`, serviços Resources/Services/
  Workflows/Operations/Contracts/Plugins/Providers/Capabilities, `APIError`
  com predicates, retry só em `GET`/`HEAD`; 54 execuções verdes com e sem
  `-race` no commit (29 testes nesta baseline).
- [~] **23. Migrar a execução genérica do minicp** — parcial: o Client SDK e
  a API genérica (`POST /v1/workflows/.../executions`) estão prontos para
  consumir qualquer workflow registrado; o minicp é um perfil de
  distribuição externo e a execução genérica dele não foi migrada no escopo
  v12. O **modelo de integração** foi definido em
  [`minicp-integration-model.md`](../specs/ORI-SPEC-0001-v1.0-AP-ARQ.md): o minicp
  consome a API v12 por um deployer `orion` próprio, via `sdk/client`;
  o lado Orion já expõe `resource.operationId` no `POST /v1/resources` e
  `GET /v1/operations?resourceId=...` (SDK: `Operations.ListByResource`);
  falta implementar o deployer, o mapeamento de recursos/operações e o teste
  ponta a ponta.

## Fase 5 — Plugins de referência e integração (6 itens)

- [x] **24. Plugin Billing** — `d6f4d18`. Resource `orion.io/billing.account`
  (capabilities `appendOnlyLedger`/`creditBalance`), services
  `billing.metering|invoice|report`, ledger append-only, pricing por
  configuração, dedup de eventos, store memória/Postgres.
  Evidência: `plugins/billing/` (32 testes no commit).
- [x] **25. Plugin Secrets** — `ffd4907` (+ `7aefdf2` para o `go.work`).
  `orion.io/secret.secret` com upsert versionado, `accessSecret`,
  rotação `secret.rotated`, store com `FOR UPDATE`, teste anti-vazamento.
  Evidência: `plugins/secrets/` (23 testes no commit).
- [x] **26. Plugin Terraform/OpenTofu** — `6fdd9ed`. 6 WorkflowSpecs
  `automation.*`, tipo `workflow` no registry + validador, `ExecRunner`
  (terraform/tofu), state JSON atômico, plans com aprovação, drift.
  Evidência: `plugins/terraform/` (44 testes),
  `contracts/specs/v1/workflows/` (6 specs),
  `contracts/validation/workflows_test.go`.
- [x] **27. Teste de integração ponta-a-ponta com plugins gRPC reais** —
  `a980dc2`: invoke, health do supervisor, autorização caller/intruder,
  ciclo de resource com idempotência, isolamento por tenant.
  Evidência: `services/orion-api/internal/adapters/http/integration_v12_test.go`.
- [~] **28. Expandir o ecossistema de plugins** — parcial: 27 módulos em
  `plugins/`, todos sobre o SDK v12 (billing, secrets e terraform são os
  entregues com testes dedicados); não há marketplace nem CLI de gestão de
  extensões (ver Próximos passos).
- [-] **29. Testes com `gcloud` e `terraform google`** — **cancelado/removido**
  pela direção Orion Cloud nativa: o Orion não terá provider GCP, não precisará
  de compatibilidade com `gcloud` nem camada de compatibilidade com a API REST
  do Google. Testes de nuvem passam a ser E2E em infraestrutura Orion própria
  (ver [`ORI-PLAN-0005`](ORI-PLAN-0005-v0.1-EL-PROD.md)).

## Fase 6 — Distribuição e documentação (2 itens)

- [x] **30. Perfis de distribuição** — `85c1ab7`: **minimal**, **minicp**,
  **private-cloud**, **automation** (sobreposições sobre
  `docker-compose.dev.yml`) + `distributions/dockerfiles/`
  (`Dockerfile.service`, `Dockerfile.zfs-plugin`). Evidência: commit
  `85c1ab7` (diretório fora do escopo deste lote de documentação).
- [x] **31. Documentação v12** — esta passada: `README.md` reposicionado
  (visão, arquitetura, quickstart, status com números reais),
  `CHANGELOG.md` com a entrada `12.0.0`,
  `docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md` atualizado para v12.0 (três registries,
  manifesto, Service Bus, eventos duráveis, dispatch, plugins de referência),
  `docs/refs/ORI-REF-0001-v1.0-AP-API.md` com os subjects do kernel e este roadmap.

---

## Próximos passos

O que ficou de fora do plano v12:

- **CLI de gestão de extensões** (`search`/`upgrade`/`install` de plugins e
  de pacotes de contratos de terceiros) — hoje a instalação de pacotes é
  manual e feita pelo administrador (`contracts/registry/install.go`).
- **Runtime de workflows assíncrono** — as execuções são síncronas com
  `ExecutionStore` em memória; cancel em execução concluída retorna 409
  (`3c12dc8`). Falta persistência e execução em background.
- **Emissão real de eventos pelos plugins via event bridge** — o plugin
  Secrets declara `secret.rotated` em `Publishes` com envelope wire local e o
  Billing consome com dedup, mas a ponte para o outbox/NATS do core ainda não
  existe (`ffd4907` deixa isso explícito no código).
- **Testes end-to-end em infraestrutura própria Orion** — substituem os testes
  `gcloud`/`terraform google` cancelados no item 29; ver
  [`ORI-PLAN-0005`](ORI-PLAN-0005-v0.1-EL-PROD.md).
- **Relações expostas na API** (`/v1/relationships`), import e discover de
  recursos não gerenciados — ver a seção *Roadmap PoC — status em v12* de
  [`plugin-system-architecture.md`](../specs/ORI-SPEC-0002-v12.0-CG-ARQ.md).
- **Migração da execução genérica do minicp** (item 23 acima).
