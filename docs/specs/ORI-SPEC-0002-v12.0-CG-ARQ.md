---
id: ORI-SPEC-0002
evento: SPEC
numero: "0002"
versao: v12.0
ee: CG
tc: ARQ
titulo: "Orion Plugin System"
atualizado_em: 2026-12-16
---

# Orion Plugin System

> Versão: 12.0
> Data: 2026-12-10
> Status: **Orion Plugin Protocol v1.0 - CONGELADO**

---

## Conceito Central

> **"Para adicionar funcionalidade no OpenStack, preciso integrar com o ecossistema. Para adicionar funcionalidade no Orion, preciso implementar um contrato."**

O Orion é um **microkernel de infraestrutura** com um **State Store** no centro.

---

## Os três registries

O v12 separa três responsabilidades que antes se confundiam:

| Registry | Pergunta que responde | Onde vive |
|---|---|---|
| **ContractRegistry** | O que pode existir? (kinds, versões, roles, schemas) | `contracts/registry` (`registry.go`, `install.go`) |
| **PluginRegistry** | Quem implementa esse contrato? (manifesto v12 declarado no registro) | `core/services/plugin_registry` |
| **ProviderRegistry** | Qual instância configurada roda esse plugin? (endpoints, heartbeat) | `core/services/provider` |

- **Namespace oficial `orion.io`**: reservado — só o pacote oficial carregado por `LoadOfficial(specsDir)` pode declarar kinds nesse namespace (`contracts/registry/registry.go`).
- **Pacotes de terceiros**: namespace reverse-DNS próprio (mínimo dois rótulos, ex.: `acme.io/storage.foobar`), instalados explicitamente pelo administrador a partir de um diretório com `package.yaml` (`apiVersion: orion.io/v1`) via `Registry.Install` (`contracts/registry/install.go`).
- **Pacote oficial instalável**: `contracts/specs/v1` — 16 resources, 8 events, 4 services, 6 workflows, 1 relationship.

---

## Arquitetura de Contratos

```
┌─────────────────────────────────────────────────────────────┐
│                     PUBLIC CONTRACT                           │
│  ResourceSpec                                                 │
│  - modelo lógico do recurso                                   │
│  - usa ID global Orion                                       │
│  - inclui ProviderContractSpec (oficial, mantido pelo Orion) │
└─────────────────────────────────────────────────────────────┘
                              │
                              ▼ transform
┌─────────────────────────────────────────────────────────────┐
│                    INTERNAL CONTRACT                         │
│  ProviderContract (da ResourceSpec oficial)                  │
│  - inclui externalId                                         │
│  - Runtime resolve provider/externalId                       │
└─────────────────────────────────────────────────────────────┘
```

**Regra (v12)**: contratos no namespace oficial `orion.io` são **oficiais**, mantidos pelo Orion. Um plugin **não define** contratos oficiais — ele declara, no manifesto, quais `kind@version` ele implementa. Contratos de terceiros existem como pacotes instaláveis em namespace reverse-DNS próprio, instalados explicitamente pelo administrador; o ContractRegistry é a única fonte do que pode existir.

---

## Resource Specifications

### Resource Kinds: `orion.io/*`

```
orion.io/storage.volume
orion.io/storage.snapshot
orion.io/storage.filesystem
orion.io/storage.object
orion.io/storage.share

orion.io/compute.instance
orion.io/compute.host
orion.io/compute.baremetal

orion.io/network.network
orion.io/network.subnet
orion.io/network.port
orion.io/network.router
orion.io/network.floatingIp

orion.io/loadbalancer.loadbalancer
orion.io/loadbalancer.listener
orion.io/loadbalancer.pool
orion.io/loadbalancer.member
orion.io/loadbalancer.healthmonitor

orion.io/secret.secret
orion.io/secret.key
orion.io/secret.certificate

orion.io/dns.zone
orion.io/dns.record

orion.io/image.image
orion.io/backup.job
orion.io/database.instance
orion.io/monitoring.metric
orion.io/monitoring.alarm
orion.io/ha.protection
```

### Relationship Kinds: `orion.io/*`

```
orion.io/storage.attachment
orion.io/network.portAttachment
orion.io/network.floatingIpBinding
orion.io/loadbalancer.membership
orion.io/secret.attachment
orion.io/loadbalancer.certificateBinding
```

---

## Modelo de registro: kind / version / role

No SDK (`sdk/go/plugin`) tudo que um plugin implementa é registrado por uma chave explícita:

- `ContractRef{kind, version}` para resources, services, events e workflows;
- `RelationshipRef{kind, version, role}` para relacionamentos — **ambos os
  lados** de um relacionamento podem coexistir no mesmo plugin (o manifesto
  declara `implementsRelationships` com `role: source` / `role: target`);
- um registro duplicado (mesma chave) retorna **erro**, nunca sobrescreve
  silenciosamente;
- `RelationshipBuilder.Version()` escolhe a versão do contrato (padrão `v1`);
- o lado interno do contrato (`ProviderContract`) resolve `providerId` +
  `externalId`; o lado externo (`ResourceSpec`) usa só o ID global Orion.

---

## ResourceSpec: `orion.io/storage.volume` v1

```yaml
kind: orion.io/storage.volume
version: v1

capabilitiesSchema:
  type: object
  properties:
    snapshots:
      type: boolean
      requires:
        kind: orion.io/storage.snapshot
        version: v1
    clones:
      type: boolean
    thinProvisioning:
      type: boolean
    multiAttach:
      type: boolean
    maxVolumeSizeGb:
      type: integer
    compression:
      type: object
      properties:
        supported:
          type: array
          items:
            type: string
            enum: [off, lz4, zstd, zstd-19, zstd-22]
        default:
          type: string
    encryption:
      type: object
      properties:
        supported:
          type: boolean
        default:
          type: boolean

operations:
  - name: create
    async: true
    cancellable: true
    inputSchema:
      type: object
      required: [name, sizeGb]
      properties:
        name:
          type: string
        sizeGb:
          type: integer
          minimum: 1
        compression:
          type: string
          enum: [off, lz4, zstd]
        encrypted:
          type: boolean
          default: false

  - name: delete
    async: true
    inputSchema:
      type: object
      required: [resourceId]
      properties:
        resourceId:
          type: string

  - name: resize
    async: true
    inputSchema:
      type: object
      required: [resourceId, sizeGb]
      properties:
        resourceId:
          type: string
        sizeGb:
          type: integer

# Official ProviderContract - maintained by Orion
providerContract:
  version: v1
  operations:
    - name: create
      inputSchema:
        type: object
        required: [name, sizeGb]
        properties:
          name:
            type: string
          sizeGb:
            type: integer
          compression:
            type: string
          encrypted:
            type: boolean
      outputSchema:
        type: object
        properties:
          externalId:
            type: string

    - name: delete
      inputSchema:
        required: [externalId]
        properties:
          externalId:
            type: string

    - name: resize
      inputSchema:
        required: [externalId, sizeGb]
        properties:
          externalId:
            type: string
          sizeGb:
            type: integer
```

---

## Capability Validation

```
ResourceSpec: snapshots: true
Requires: orion.io/storage.snapshot/v1

Registry valida:
  manifest declares storage.snapshot/v1?
  ├── sim → accepted
  └── não → REJECTED: snapshots requires storage.snapshot
```

---

## Plugin Manifest: Exemplo Correto

```yaml
pluginId: zfs-plugin
name: ZFS
version: 1.2.0
vendor: community

runtime:
  protocol: grpc
  protocolVersion: v1

implements:
  - kind: orion.io/storage.volume
    version: v1
    operations: [create, delete, resize]
    capabilities:
      snapshots: true
      compression:
        supported: [lz4, zstd, off]
        default: lz4
    providerConfigSchema:
      type: object
      required: [pool]
      properties:
        pool:
          type: string
        mountRoot:
          type: string
          default: /srv/volumes
    providerSecretsSchema:
      - name: sshKey
        kind: ssh.privateKey
        required: true

  - kind: orion.io/storage.snapshot
    version: v1
    operations: [create, delete, restore, clone]
    capabilities: {}

implementsRelationships:
  - kind: orion.io/storage.attachment
    version: v1
    role: source
    operations: [prepare, release]
```

---

### Manifesto v12: seções de declaração

O builder do SDK (`sdk/go/plugin/manifest.go`) emite sempre `apiVersion:
orion.io/v1`, `pluginId`, `name`, `version`, `vendor`,
`runtime{protocol: grpc, protocolVersion: v1}` e os arrays `implements`,
`implementsRelationships`, `implementsServices`, `implementsWorkflows`,
`subscriptions`, `requires`, `permissions`, `publishes`, além de `provides`
(agregado derivado de tudo o que o plugin implementa). O manifesto v12
adiciona as seções opcionais:

| Seção | Conteúdo | Builder |
|---|---|---|
| `provides` | todos os `kind@version` implementados (derivado) | `buildProvides()` |
| `requires` | dependências `kind@version` que precisam ser providas por outro plugin | `AddRequire` |
| `permissions` | permissões exigidas (ex.: `events.consume`, `services.invoke`) | `AddPermission` |
| `subscriptions` | eventos consumidos (espelha os handlers registrados) | `AddSubscription` |
| `publishes` | eventos publicados pelo plugin | `AddPublish` |
| `configuration` | JSON Schema da configuração do plugin | `SetConfiguration` |
| `persistence` | declaração de persistência gerenciada | `SetPersistence` |
| `compatibility` | runtimes/protocolos suportados | `SetCompatibility` |
| `execution` | restrições e requisitos de execução | `SetExecution` |
| `endpoints` | interfaces expostas pelo plugin | `AddEndpoint` |
| `lifecycle` | hooks de inicialização, upgrade e desligamento | `SetLifecycle` |

Exemplo real — trecho do manifesto do plugin Billing
(`plugins/billing/cmd/billing/main.go`):

```yaml
apiVersion: orion.io/v1
pluginId: billing-plugin
name: Billing
version: 1.0.0
vendor: Orion
runtime:
  protocol: grpc
  protocolVersion: v1

implements:
  - kind: orion.io/billing.account
    version: v1
    operations: [create, delete]
    capabilities: { appendOnlyLedger: true, creditBalance: 0.0 }

implementsServices:
  - { kind: orion.io/billing.metering,  version: v1, methods: [recordUsage] }
  - { kind: orion.io/billing.invoice,   version: v1, methods: [issueInvoice, getInvoice] }
  - { kind: orion.io/billing.report,    version: v1, methods: [getProjectCosts, getCostBreakdown] }

subscriptions:
  - { kind: orion.io/resource.created, version: v1 }
  - { kind: orion.io/usage.recorded,   version: v1 }

permissions: [events.consume]
publishes:
  - { kind: orion.io/usage.recorded, version: v1 }
persistence: { mode: managed, namespace: billing }
provides: [ ...kind@version derivados de implements/implementsServices/... ]
```

---

## RelationshipSpec: `orion.io/storage.attachment` v1

```yaml
kind: orion.io/storage.attachment
version: v1

participants:
  - role: source
    resourceKind: orion.io/storage.volume
    requiredOperations: [prepare, release]
    operations:
      - name: prepare
        outputSchema:
          type: object
          required: [connection]
          properties:
            connection:
              type: object
      - name: release
        inputSchema:
          type: object
          required: [connection]
          properties:
            connection:
              type: object

  - role: target
    resourceKind: orion.io/compute.instance
    requiredOperations: [attach, detach]
    operations:
      - name: attach
        inputSchema:
          type: object
          required: [connection, config]
          properties:
            connection:
              type: object
            config:
              type: object
        outputSchema:
          type: object
          properties:
            attachmentHandle:
              type: string
      - name: detach
        inputSchema:
          type: object
          required: [attachmentHandle]
          properties:
            attachmentHandle:
              type: string

workflow:
  attach:
    - role: source
      operation: prepare
      compensateWith: release
    - role: target
      operation: attach
      compensateWith: detach

  detach:
    - role: target
      operation: detach
      compensateWith: attach
    - role: source
      operation: release
      compensateWith: prepare
```

---

## Saga / Compensation

```protobuf
message SagaStepExecution {
  int32 index = 1;
  string role = 2;
  string operation = 3;

  google.protobuf.Struct input = 4;      // what was passed to this step
  google.protobuf.Struct output = 5;     // what this step returned
  StepState state = 6;

  bool compensation_required = 7;        // step produced effects
  google.protobuf.Struct compensation_input = 8;  // what to pass to compensation

  OrionError error = 9;
}
```

**Compensation only for completed steps:**
```
step 0: source.prepare
  state: SUCCEEDED
  output: { connection: { protocol: "rbd", ... } }
  compensation_required: true

step 1: target.attach
  state: FAILED

Compensation (reverse order):
  step 1: NOT executed (failed)
  step 0: source.release(connection)
```

**If plugin reports partial effects:**
```
step 1: target.attach
  state: FAILED
  compensation_required: true
  compensation_input: { attachmentHandle: "..." }

Compensation:
  target.detach(attachmentHandle)
  source.release(connection)
```

---

## Dispatch `Invoke` (SDK)

O servidor do executor (`sdk/go/plugin/server.go`) resolve cada `Invoke` nesta ordem:

1. **recurso** — `GetResourceHandler(kind, version)` + operação;
2. **relação** — `splitRelationshipOperation` → `GetRelationshipHandler(kind, version, role)`; se o plugin implementa o relationship mas não aquele `role` → erro `ROLE_MISMATCH`;
3. **serviço** — `GetServiceHandler(kind, version)` + método;
4. **workflow** — `GetWorkflowHandler(kind, version)` + operação (dispatch de workflows acrescentado em `a6c5b78`).

Nada corresponde → `NOT_SUPPORTED`. Cada handler roda com retry (`callWithRetry`) e responde o envelope `{success, result, error}` consumido pela API e pelo Client SDK.

---

## Service Bus (`core/services/servicebus`)

- **Descoberta**: o índice `PluginRegistry.Provides()` mapeia `kind@version` para os plugins que o implementam; a API expõe isso em `GET /v1/services` (com o `pluginId` escolhido) e em `GET /v1/plugins/{id}` (`unmetRequires`).
- **Autorização**: em `Resolve`/`Invoke` o caller precisa ser conhecido (o próprio core, ou um plugin registrado) e satisfazer `requires` do contrato **ou** possuir a permissão `services.invoke`; caso contrário `ErrUnauthorized` — o core sempre pode invocar.
- **Dependências não satisfeitas**: `PluginRegistry.UnmetDependencies(pluginID)` devolve os `kind@version` declarados em `requires` sem provedor → `ErrUnmetDependency`.
- **Seleção por saúde**: ordem determinística — primeiro provedor ordenado com heartbeat dentro de `HealthWindow = 30s` (`servicebus/health.go`); heartbeat zerado ou expirado → falha de invocação (testada em `bus_test.go`).
- **Rastreabilidade**: metadata `orion-caller-plugin` identifica qual plugin invocou — no teste ponta a-ponta o caller com `requires` aparece 2×, o intruder 0×.

---

## Eventos duráveis (`core/events`)

- **Envelope**: `Event{ID, Type, Version, Source, TenantID, ProjectID, ResourceID, CorrelationID, OccurredAt, Data}` — RFC 3339 (`core/events/event.go`).
- **Persistência**: tabelas `events` e `event_outbox` (`migrations/0002_events.sql`); `Store` com `Append` idempotente por id, `Get` e `List` filtrado para **replay** (implementação em memória thread-safe).
- **Outbox + Dispatcher**: gravação síncrona no caminho de mudança de estado; publicação **at-least-once** (`claim → append → publish → mark`); falha incrementa `attempts` e após `maxAttempts` a entrada é marcada **exhausted** — sem loop infinito.
- **Consumer**: dedup por `event id` no consumidor (falha do handler libera o id — at-least-once com retry); `NatsPublisher` adapta `libs/go/kit/natsx`.
- **Subjects**: derivados por `SubjectFor` → `orion.event.<resto do kind sem o prefixo orion.io/>.v1` — ver [`nats-subjects.md`](../refs/ORI-REF-0001-v1.0-AP-API.md).
- **Emissão nos caminhos vivos**: `ResourceService` emite `orion.io/resource.created|updated|deleted` (correlationId = `Idempotency-Key`) e `ResourceRuntime` emite `orion.io/operation.completed` em todas as saídas.

---

## Plugins de referência (v12)

### Billing (`d6f4d18`)

- Resource `orion.io/billing.account` (create/delete) com capabilities `creditBalance` e `appendOnlyLedger`;
- services `orion.io/billing.metering` (`recordUsage`), `billing.invoice` (`issueInvoice`/`getInvoice`, idempotente por projeto+período) e `billing.report` (`getProjectCosts`/`getCostBreakdown`);
- ledger **append-only**, preço estático por métrica via configuração, subscriptions `resource.created` + `usage.recorded` com dedup por event id, `Publishes usage.recorded`;
- store em memória ou PostgreSQL (`ORION_BILLING_DATABASE_URL`); sem dependência de `core/` — 32 testes.

### Secrets (`ffd4907`)

- Resource `orion.io/secret.secret`: `create` faz **upsert versionado** por `(projectId, name)` (v1 → v2 → …) com registro de rotação; delete idempotente;
- service `orion.io/secret.manager` com o método oficial `accessSecret` (retorna `value`+`version`, `NOT_FOUND` quando ausente);
- store com interface + memória thread-safe + PostgreSQL (upsert transacional com `FOR UPDATE`, índice único `(project_id, name)`, `ORION_SECRETS_DATABASE_URL`);
- `secret.rotated` declarado em `Publishes` com envelope wire local — a **emissão real** fica para o wiring do event bridge (ver Próximos passos);
- teste anti-vazamento garante que respostas e logs nunca contêm campos além de `name`/`projectId`/`value`/`version` — 23 testes.

### Terraform / OpenTofu (`6fdd9ed`)

- 6 WorkflowSpecs oficiais `automation.{stack,workspace,plan,execution,state,module}@v1` e quinto tipo `TypeWorkflow` no registry + validador (`contracts/registry`, `contracts/validation`);
- 6 workflows registrados com `Permission workflows.execute`; dispatch real do SDK testado ponta a ponta;
- `ExecRunner`: `ORION_TERRAFORM_BIN` → `terraform` → `tofu`, com `BinaryNotFoundError`, timeout e env de credenciais sem log;
- state em arquivo JSON com **escrita atômica**; plans com máquina de estados `PENDING/APPROVED/REJECTED/APPLIED` (execution exige plano aprovado do mesmo workspace); drift via `PlanDiff` — 44 testes.

---


## Resource Lifecycle

```
POST /resources
       ↓
Resource criado (id existe, externalId vazio)
state: PROVISIONING
       ↓
ProviderContract.create()
       ↓
Provider retorna externalId
       ↓
Resource: AVAILABLE, externalId preenchido
       ↓
Observe() later
       ↓
actualState preenchido
observedAt: now
```

---

## CreateResource Response

```json
POST /v1/resources
{
  "kind": "orion.io/storage.volume",
  "version": "v1",
  "providerId": "zfs-dc1",
  "spec": { "name": "postgres", "sizeGb": 500 }
}

→

{
  "resource": {
    "id": "orion-volume-01HZX7Q...",
    "state": "PROVISIONING",
    "externalId": null
  },
  "operation": {
    "id": "op-9a712",
    "state": "PENDING"
  }
}
```

---

## CreateRelationship: Multi-Provider

```json
POST /v1/relationships
{
  "relationshipKind": "orion.io/storage.attachment",
  "sourceResourceId": "orion-vol-123",
  "targetResourceId": "orion-vm-456",
  "config": { "device": "/dev/vdb" }
}
```

**Saga Execution:**
```
RelationshipExecution:
  steps:
    - index: 0
      role: source
      operation: prepare
      input: {}
      output: { connection: { protocol: "rbd", path: "rbd/vol-x" } }
      state: SUCCEEDED
      compensation_required: true
      compensation_input: { connection: {...} }

    - index: 1
      role: target
      operation: attach
      input: { connection: {...}, config: {...} }
      output: { attachmentHandle: "hw-0001", device: "/dev/vdb" }
      state: SUCCEEDED
      compensation_required: true
      compensation_input: { attachmentHandle: "hw-0001" }

  state: ACTIVE
```

---

## Estados

### ResourceState
```
PENDING, PROVISIONING, AVAILABLE, UPDATING, DELETING, DELETED, ERROR, IMPORTING
```

### RelationshipState
```
PENDING, PREPARING, ATTACHING, ACTIVE, DETACHING, COMPENSATING, DELETED, ERROR
```

### OperationState
```
PENDING, RUNNING, SUCCEEDED, FAILED, CANCELLING, CANCELLED
```

### StepState
```
PENDING, RUNNING, SUCCEEDED, FAILED, COMPENSATING, COMPENSATED, COMPENSATION_FAILED
```

---

## REST API

### Implementada hoje — API v12 (`services/orion-api/internal/adapters/http/handler_v12.go`)

```
# Discovery
GET    /v1/contracts
GET    /v1/contracts/{namespace}/{name}/{version}
GET    /v1/plugins                      # inclui health e unmetRequires
POST   /v1/plugins
GET    /v1/plugins/{pluginID}
DELETE /v1/plugins/{pluginID}
GET    /v1/services
GET    /v1/capabilities

# Providers
GET    /v1/providers
POST   /v1/providers
DELETE /v1/providers/{providerID}

# Resources e operações
POST   /v1/resources                    # Idempotency-Key: retry devolve o MESMO resource; 202 traz resource.operationId
GET    /v1/resources
GET    /v1/resources/{resourceID}
PATCH  /v1/resources/{resourceID}
DELETE /v1/resources/{resourceID}
POST   /v1/resources/{resourceID}/actions/{action}   # → 202
GET    /v1/operations?resourceId=...    # operações do recurso, mais recentes primeiro (escopo de tenant)
GET    /v1/operations/{operationID}     # grupo legado handler.go
POST   /v1/operations/{operationID}/cancel

# Service Bus e workflows
POST   /v1/services/{ns}/{name}/{version}/invoke/{method}
POST   /v1/workflows/{ns}/{name}/{version}/executions   # síncrona, ExecutionStore em memória
GET    /v1/executions/{executionID}
POST   /v1/executions/{executionID}/cancel              # 409 se COMPLETED
```

### Alvo (modelo de recursos completo)

```
# Resources
POST   /v1/resources
GET    /v1/resources
GET    /v1/resources/{id}
PATCH  /v1/resources/{id}
DELETE /v1/resources/{id}
POST   /v1/resources/{id}/observe

# Import
POST   /v1/resources/import

# Relationships
POST   /v1/relationships
GET    /v1/relationships
GET    /v1/relationships/{id}
DELETE /v1/relationships/{id}

# Providers
POST   /v1/providers
GET    /v1/providers
GET    /v1/providers/{id}
PATCH  /v1/providers/{id}
DELETE /v1/providers/{id}

# Discover
POST   /v1/providers/{id}/discover-unmanaged
# Only queries provider, returns unmanaged resources, does NOT modify State Store

# Operations
GET    /v1/operations/{id}
POST   /v1/operations/{id}/cancel
```

---

## ADR-001: Core Must Be Provider-Agnostic

```go
// CORRETO
runtime.Invoke(ctx, provider, "orion.io/storage.volume", "v1", "create", payload)

// ERRADO
if provider.Type == "zfs" {
    // ...
}
```

---

## Roadmap PoC — status em v12

O checklist completo das 6 fases do plano v12, com evidência por commit, está em [`IMPLEMENTATION_ROADMAP_v12.md`](../plans/ORI-PLAN-0002-v12.0-EL-ARQ.md). Abaixo, o status deste PoC:

### Fase 1: Foundation
- [x] State Store — kernel com Postgres | migrations embutidas | memória (`3c12dc8`)
- [x] ResourceService + RelationshipService — `core/services/resource`, `core/services/relationship`
- [x] PluginRegistry + ProviderRegistry — `core/services/plugin_registry`, `core/services/provider`
- [x] PluginExecutor (interno) — `core/services/executor`

### Fase 2: Relationships
- [x] Saga/compensation — `AttachResources`/`DetachResources` com `compensate` (`7cffa32`)
- [~] Multi-provider orchestration — a seleção de provedor por heartbeat existe no Service Bus; a API v12 ainda não expõe `/v1/relationships`
- [ ] Import/Discover — sem rotas `/v1/resources/import` e `/v1/providers/{id}/discover-unmanaged` na API v12

### Fase 3: Reference Plugins
- [~] ZFS → `storage.volume` + `storage.snapshot` + `attachment(source)` — `plugins/zfs` usa o SDK v12; não validado ponta a ponta nesta passada
- [~] OpenBao → `secret.secret` — `plugins/openbao` registra o kind; a cobertura validada hoje é do plugin `secrets`
- [~] Designate → `dns.zone`, `dns.record` — `plugins/dns` registra `orion.io/dns.zone`, mas não há specs `dns.*` em `contracts/specs/v1`
- [~] Mock compute (attachment target) — coberto nos testes do executor (`core/services/executor/executor_test.go`); não há plugin compute de referência anexado

---

## Glossário

| Termo | Definição |
|-------|-----------|
| ResourceSpec | Contrato público + ProviderContractSpec oficial |
| ProviderContractSpec | Contrato interno mantido pelo Orion (não pelo plugin); pacotes de terceiros seguem o mesmo formato em namespace reverse-DNS próprio |
| SagaStepExecution | input/output/state por step para compensation |
| compensation_required | Indica se step produziu efeitos que precisam ser revertidos |
| compensation_input | Dados necessários à compensação |
| observedAt | Só preenchido por Observe(), não por create() |
