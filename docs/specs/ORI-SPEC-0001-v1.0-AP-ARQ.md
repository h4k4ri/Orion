---
id: ORI-SPEC-0001
evento: SPEC
numero: "0001"
versao: v1.0
ee: AP
tc: ARQ
titulo: "Modelo de integração Orion ↔ minicp"
atualizado_em: 2026-12-16
---

# Modelo de integração Orion ↔ minicp

> Status: **definido** (2026-12-16)
> Escopo: arquitetura de integração entre o Orion (`h4k4ri/Orion`) e o
> minicp (`mini-cp/minicp`); não implementa ainda o deployer nem os fluxos.
> Relacionado: item 23 do [`IMPLEMENTATION_ROADMAP_v12.md`](../plans/ORI-PLAN-0002-v12.0-EL-ARQ.md),
> [`distributions/minicp/README.md`](../../distributions/minicp/README.md) e
> RFC 0016 do minicp (`mini-cp/docs`: deployers).

## 1. Decisão

Adotar o **Modelo A: o minicp consome a API v12 do Orion**.

O ponto de integração é um novo **deployer `orion`** do lado do minicp — um
processo que fala o protocolo Google/minicp na entrada e usa o **Client SDK Go
do Orion** (`github.com/horizon/orion/sdk/client`) na saída:

```text
cliente GCP (gcloud, Terraform, SDKs, console)
        │  Google API protocol (Discovery, REST/gRPC)
        ▼
gateway do minicp
  rota por Discovery · identity deployer · IAM deployer · routing table
        │  protocolo de deployer + X-Minicp-Principal
        ▼
deployer `orion` (lado minicp)
  traduz a chamada GCP → requisição v12 do Orion
        │  HTTP + Bearer token (sdk/client)
        ▼
orion-api (/v1/resources, /v1/services/.../invoke, /v1/workflows/.../executions)
        │  microkernel v12 · Service Bus · contratos · operações
        ▼
plugins/providers do Orion (billing, secrets, terraform, zfs, ...)
```

O Orion **não** implementa a API do Google Cloud, Discovery, IAM simulado ou
semântica de erros GCP. Ele continua agnóstico de provedor (ADR-001) e expõe
somente a API v12.

### Alternativa rejeitada

**Modelo B — Orion exposto como deployer compatível com Google atrás do
gateway do minicp** (implementar no Orion um frontend Google/Discovery que
fala com o microkernel): rejeitado para o v1 porque:

- duplicaria no Orion responsabilidades que o minicp já tem (Discovery,
  identidade GCP, IAM, roteamento, fusão de listas, formato de erro Google);
- acoplaria o core/plugins do Orion a caminhos e semântica do Google Cloud,
  contrariando o ADR-001 e o escopo dos contratos oficiais;
- o Orion já possui a superfície genérica e o Client SDK necessários para ser
  consumido por um adaptador externo.

Se no futuro for necessário servir clientes GCP diretamente sem o gateway do
minicp, isso deve ser um adaptador fino **fora** do core, que continua chamando
a API v12 — o mesmo desenho do deployer `orion`, apenas hospedado do lado do
Orion.

## 2. Fronteiras e responsabilidades

| Componente | Onde vive | Responsabilidade |
|---|---|---|
| Gateway minicp | `mini-cp/minicp` | Rotear por Discovery, autenticar/identificar chamador, consultar IAM, escolher deployer pela routing table, merge de listas, formato de erro GCP, control API. |
| Deployer `orion` | lado minicp (recomendado: repositório próprio `mini-cp/orion`, como `kvm`, `iam`, `pubsub`, etc.; pode começar como pacote interno) | Servir o protocolo Google para os métodos que reivindica; traduzir chamadas GCP ↔ API v12; manter o mapa de IDs e o estado de operações GCP; usar `sdk/client`. |
| `orion-api` + microkernel | `h4k4ri/Orion` (`services/orion-api`, `core/`) | API v12: contracts, plugins, providers, resources, operations, services invoke, workflows/executions; autorização e tenant. |
| `orion-identity` | `h4k4ri/Orion` (`services/orion-identity`) | Emitir/validar bearer tokens com escopo `project`/`system`; provedor de projetos/roles. |
| Contratos oficiais e plugins | `contracts/specs/v1`, `plugins/` | Semântica dos recursos/serviços/workflows: `orion.io/compute.instance`, `storage.volume`, `network.network`, `secret.secret`, `billing.account`, `automation.*`, etc. |
| Perfil `distributions/minicp` | `h4k4ri/Orion` | Fundação server-side do Orion para o consumidor: API, identity, plugins billing/secrets/terraform/zfs, sem serviços de workload (`compute`, `placement`, etc.). |

Regra de ouro: **nenhum código específico de GCP entra no Orion**; **nenhuma
chamada direta do gateway minicp ao Orion** — toda chamada passa pelo deployer
`orion`, que é quem fala `sdk/client`.

## 3. Contrato de integração v1

### 3.1 Projeto, tenant e identidade

- Um `projectId` do minicp corresponde a **um projeto/tenant no Orion**:
  - `tenantFor(actor)` no `orion-api` usa `actor.Scope.ProjectID` como tenant;
    logo, o token usado deve ter escopo
    `{"type":"project","project_id":"<projectId>"}`.
  - `POST /v1/resources` aceita `projectId`, mas a visibilidade (`visibleTo`) é
    sempre limitada ao tenant do token; portanto **não usar um único token
    `system` compartilhado** entre projetos do minicp.
- O deployer `orion` mantém, por projeto do minicp, um token de projeto do
  Orion (bootstrap via `orion-identity`: `POST /v1/projects` e
  `POST /v1/auth/tokens`, com um token administrativo de sistema usado apenas
  no provisionamento). Tokens são segredo do deployer: não trafegam para o
  cliente GCP, não vão para logs nem para respostas de erro.
- A identidade GCP do chamador (`X-Minicp-Principal`) continua sendo resolvida
  pelo identity/IAM do minicp. O Orion vê apenas a identidade de serviço do
  deployer; o mapeamento de autorização GCP → Orion é responsabilidade do
  minicp (IAM deployer), não do Orion.
- Não há autenticação de clientes no minicp (RFC 0011 do minicp: loopback-only,
  browser guard, `public_hosts` atrás de proxy autenticado). O deployer `orion`
  também deve escutar apenas na rede interna do compose/loopback.

### 3.2 Recursos

- Chamadas GCP de criação/leitura/atualização/exclusão de recursos mapeiam
  para `POST/GET/PATCH/DELETE /v1/resources` via `sdk/client.Resources`
  (`Create`, `Get`, `List`, `Update`, `Delete`, `Action`).
- O deployer traduz o nome/identificadores GCP (projeto, zona/região, nome,
  selfLink) para:
  - `kind` + `version` do contrato oficial escolhido (ex.:
    `orion.io/compute.instance@v1`, `orion.io/storage.volume@v1`,
    `orion.io/network.network@v1`);
  - `providerId` configurado para aquele tipo de recurso no deployer;
  - `projectId` = projeto do minicp;
  - `spec` = campos desejados traduzidos (sem campos server-owned do GCP).
- **Mapa de IDs** fica no deployer (estado persistente próprio): chave GCP
  (projeto, coleção, escopo, nome) ↔ `resource.ID` do Orion. O Orion não ganha
  campos específicos de GCP para isso.
- Criação responde `202` com o recurso em estado inicial; o deployer acompanha
  o estado do recurso no Orion e o expõe como operação GCP (ver 3.4).

### 3.3 Serviços e workflows

- Operações síncronas de serviço (ex.: billing, secrets) mapeiam para
  `POST /v1/services/{namespace}/{name}/{version}/invoke/{method}` via
  `sdk/client.Services.Invoke`.
- Workflows (`automation.*` ou novos workflows de domínio) são invocados via
  `POST /v1/workflows/{namespace}/{name}/{version}/executions`
  (`sdk/client.Workflows.Start`), com `GET /v1/executions/{id}` para leitura.
- **Limitação v1 conhecida**: o runtime de workflows do Orion v12 é síncrono e
  o `ExecutionStore` é em memória; `cancel` de execução concluída retorna 409.
  Portanto:
  - v1 só usa workflows para operações síncronas com timeout compatível com o
    gateway (ex.: plan/apply Terraform de curta duração);
  - operações GCP longa duração devem ser modeladas como ciclo de vida de
    recurso/operação do Orion, ou aguardar o runtime assíncrono do Orion
    (item explícito dos próximos passos do roadmap v12).
- Ações GCP além de CRUD (`start`, `stop`, `reset`, `attachDisk`, etc.) mapeiam
  para `POST /v1/resources/{id}/actions/{action}` ou para `Services.Invoke`,
  conforme o contrato/plugin escolhido.

### 3.4 Operações, idempotência e erros

- **Operações GCP**: o deployer mantém o registro da operação GCP e traduz:
  - estado do recurso/operação do Orion (`PENDING`, `RUNNING`,
    `SUCCEEDED`/`FAILED` conforme o tipo) → `PENDING`/`RUNNING`/`DONE` do GCP;
  - resultado/erro do Orion → resposta de operação GCP (`targetLink`, `error`
    com `code`/`message`/`errors[]`).
  - O Orion v12 expõe `operationId` na resposta `202` de
    `POST /v1/resources` (`resource.operationId`) e lista as operações de um
    recurso em `GET /v1/operations?resourceId=...` (mais recentes primeiro;
    tenant do caller; recurso ausente/estrangeiro → 404). O Client SDK tem
    `Operations.ListByResource`. Para update/action/delete, cuja operação é
    criada pelo `ResourceRuntime` de forma assíncrona, o deployer acompanha o
    estado do recurso e/ou consulta a lista por `resourceId`.
- **Idempotência**: o deployer calcula uma `Idempotency-Key` determinística
  (<=128 caracteres, sem CR/LF) a partir de projeto + método + recurso +
  `requestId`/nome GCP e a envia no header `Idempotency-Key` do
  `Resources.Create`/`Action`. Retry de criação com a mesma chave devolve o
  mesmo recurso do Orion. O Client SDK só repete automaticamente `GET`/`HEAD`.
- **Erros**: converter o envelope de erro do Orion
  (`{"error":{"code","message"}}`, envelopes de invoke/workflow e erros HTTP)
  para o formato de erro Google que o gateway/minicp já produz (HTTP status
  coerente + `error.code`, `error.message`, `errors[].reason`/`domain`).
  Mapeamento mínimo:
  - `invalid_request`/validação → 400 `INVALID_ARGUMENT`;
  - não encontrado/`not_found` → 404 `NOT_FOUND`;
  - conflito/estado inválido → 409 `ABORTED`/`ALREADY_EXISTS`;
  - sem ator/token inválido → 401/403 no Orion, reportado como
    `UNAUTHENTICATED`/`PERMISSION_DENIED` ao cliente (sem vazar token);
  - provider/plugin indisponível/timeout → 503 `UNAVAILABLE`;
  - método não mapeado → manter o comportamento do minicp (501), sem fingir
    sucesso.
- **Retry/timeout**: respeitar os timeouts do gateway; chamadas ao Orion usam
  `Config.Timeout` e retry padrão do `sdk/client`; criação não é repetida sem a
  mesma `Idempotency-Key`.

### 3.5 Configuração do deployer (proposta)

| Variável | Uso |
|---|---|
| `ORION_API_URL` | Base URL do `orion-api` (ex.: `http://orion-api:8080`). |
| `ORION_IDENTITY_URL` | Emissão/provisionamento de projetos e tokens (`http://orion-identity:8081`). |
| `MINICP_GATEWAY_URL` | Control API do minicp para registro (`POST /minicp/v1/deployers`) e claim de rotas. |
| `ORION_DEPLOYER_LISTEN_ADDR` | Endpoint do deployer na rede do compose; expõe `GET /minicp/deployer/v1/health` e os caminhos Google reivindicados. |
| `ORION_DEPLOYER_ROUTES` / `ORION_PROVIDERS` | Mapa declarativo: API/coleção GCP → `kind@version`, `providerId`, ação/plugin. |
| `ORION_DEPLOYER_STATE_DIR` | Estado persistente do deployer (mapa de IDs e operações GCP). |
| Credenciais/perfis por projeto | Tokens de projeto do Orion (arquivo/segredo 0600 ou mount), nunca em logs. |

No Orion, o perfil `distributions/minicp` continua sendo a fundação; a
diferença é que ele passa a ser consumido pelo deployer `orion`, não
diretamente pelos clientes GCP.

## 4. Fatias de implementação (backlog)

1. **Decisão e contrato** — este documento; atualizar item 23 do roadmap e o
   README do perfil `minicp` apontando para o modelo.
2. **Esqueleto do deployer `orion`** — processo Go usando `deployer` do minicp
   (health, registro, claim) e `sdk/client`; configuração e health check;
   nenhuma rota de API ainda.
3. **Autenticação/tenant** — provisionamento de projeto/token por `projectId`
   do minicp via `orion-identity`; armazenamento seguro e rotação; teste de
   isolamento entre dois projetos.
4. **Fatia vertical 1** — um recurso com plugin real do perfil `minicp` (por
   exemplo `storage.volume` via `plugin-zfs`, ou `secret.secret` via
   `plugin-secrets`): `insert/get/list/delete` GCP → `Resources` do Orion;
   mapa de IDs; operação GCP; erros; idempotência; teste ponta a ponta com
   gateway + deployer + Orion (compose).
5. **Serviços síncronos** — mapear serviços de contrato usados pelo minicp
   (`billing.*`, `secret.manager`, conforme o caso) para `Services.Invoke`.
6. **Workflows** — expor operações `automation.*`/workflows de domínio onde
   fizer sentido, respeitando a limitação síncrona do runtime v12.
7. **Ajustes no Orion** (quando necessários, sem acoplar GCP):
   - [x] exposição da operação de criação e listagem de operações por recurso
     (`resource.operationId` no `POST /v1/resources`,
     `GET /v1/operations?resourceId=...`, `Operations.ListByResource` no SDK);
   - [ ] persistência/execução assíncrona de workflows;
   - [ ] registro automático dos plugins no perfil (hoje é manual via `curl`);
   - [ ] persistência de billing/secrets se o caso de uso exigir;
   - [ ] validação de runtime do ZFS.
8. **Teste de integração e documentação** — compose do perfil `minicp` +
   minicp + deployer `orion`; exemplos de rota/configuração; atualização de
   `docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md` (item 23) e `CHANGELOG.md`.

## 5. Não-objetivos do v1

- Tornar o Orion compatível com `gcloud`/Terraform Google diretamente.
- Implementar no Orion todos os métodos das APIs GCP cobertas pelo minicp.
- Duplicar IAM/identity do minicp no Orion.
- Migrar workloads/agendamento (`orion-compute`, `orion-placement`) para o
  perfil `minicp`: o perfil continua sem serviços de workload; recursos que
  exigem execução real dependem dos plugins/hosts do perfil `private-cloud`.

## 6. Critérios de aceite da integração (quando implementada)

- O perfil `minicp` sobe com `orion-api`, `orion-identity` e plugins
  registrados automaticamente, e o deployer `orion` aparece registrado e
  healthy no gateway.
- Uma chamada GCP real (`gcloud`/Terraform/cliente) para o recurso da fatia
  vertical chega ao gateway, é roteada ao deployer `orion`, provisiona via API
  v12 e retorna recurso/operação/erro no formato GCP.
- Dois `projectId` distintos do minicp ficam isolados em tenants distintos do
  Orion (um não enxerga o recurso do outro).
- Retry de criação com a mesma chave/idempotência não duplica recurso no
  Orion; falha de plugin vira erro GCP coerente, sem vazar tokens.
- Teste de integração automatizado cobre o caminho felizes + erro + isolamento
  de tenant, e não requer credenciais cloud reais.
