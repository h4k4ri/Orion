# distributions/ — perfis de distribuição do Orion

A Fase 6 define **perfis de distribuição**: nem toda instalação do Orion precisa
rodar todos os serviços. Este diretório traz quatro perfis prontos, cada um
sob a forma de uma **sobreposição** do compose de desenvolvimento canônico.

## Regra de composição

- A base é sempre `docker-compose.dev.yml` (na raiz do repositório) e ela é a
  única dona de `postgres`, `nats`, `orion-operation` e `orion-node-agent`.
- Os perfis **não duplicam serviços da base**: cada `distributions/<perfil>/compose.yaml`
  só **acrescenta** serviços (e volumes/redes) que a base não tem.
- Caminhos de `build.context`/`dockerfile` são resolvidos em relação ao
  **primeiro** arquivo passado com `-f` (a raiz do repositório), por isso os
  overlays usam `context: .`.
- A rede `orion` é declarada na base; os serviços dos perfis entram nela
  (para alcançar `orion-operation` e `orion-node-agent`) e também na rede
  `default` (para alcançar `postgres` e `nats`).

```bash
# sobe o perfil (raiz do repositório)
docker compose -f docker-compose.dev.yml -f distributions/<perfil>/compose.yaml up -d

# para
docker compose -f docker-compose.dev.yml -f distributions/<perfil>/compose.yaml down
```

### Perfil "full" (implícito)

Não existe diretório `full/`: **o perfil completo é o próprio compose base**.

```bash
docker compose -f docker-compose.dev.yml up -d      # = make dev-up
```

## Perfis

|  | `full` (implícito) | `minimal` | `minicp` | `private-cloud` | `automation` |
|---|---|---|---|---|---|
| **Serviços core** (além da base) | nenhum (a base já tem `orion-operation`) | `orion-api` | `orion-api`, `orion-identity` | `orion-api`, `orion-identity`, `orion-placement`, `orion-compute`, `orion-image`, `orion-network`, `orion-volume`, `orion-baremetal` | `orion-api` |
| **Plugins** | nenhum | `billing` (memória) | `billing`, `secrets`, `terraform`, `zfs` | `zfs` | `terraform`, `billing`, `secrets` |
| **Agentes** | `orion-node-agent` (base) | `orion-node-agent` (base) | `orion-node-agent` (base) | `orion-node-agent` (base) | `orion-node-agent` (base) |
| **Uso** | desenvolvimento completo (compose base) | experimentação local do kernel v12 | fundação para o mini-cp consumir a API v12 | control plane completo com infra | automação/IaC (terraform + billing + secrets) |

A base (`docker-compose.dev.yml`) sempre sobe, em qualquer perfil:

| Serviço base | Portas |
|---|---|
| `postgres` (postgres:18) | `5432` |
| `nats` (JetStream) | `4222`, `8222` |
| `orion-operation` | `8090` (HTTP), `50052` (gRPC) |
| `orion-node-agent` | `8084` (HTTP), `50051` (gRPC) — `privileged` |

Para rodar só um subconjunto do que a base + perfil define, liste os serviços:

```bash
docker compose -f docker-compose.dev.yml -f distributions/minimal/compose.yaml \
  up -d postgres nats orion-api plugin-billing
```

## Imagens dos serviços dos perfis

O repositório só tem Dockerfile para `services/orion-operation` e
`agents/orion-node-agent` (os da base). Para os demais serviços e plugins os
perfis usam os Dockerfiles **novos** deste diretório:

| Arquivo | Uso |
|---|---|
| `dockerfiles/Dockerfile.service` | qualquer binário Go do workspace, via `build.args.ORION_BUILD_TARGET` (ex.: `./services/orion-api/cmd/orion-api`) |
| `dockerfiles/Dockerfile.zfs-plugin` | plugin ZFS (`ubuntu:24.04` + `zfsutils-linux`, mesmo padrão de `deployments/test-zfs/Dockerfile`) |
| `dockerfiles/*.dockerignore` | contextos enxutos (`target/`, `tmp/`, `docs/`, `packaging/`…) lidos pelo BuildKit ao lado do Dockerfile |

O binário dentro do container é o mesmo que o `go run ./<alvo>` compila na raiz
do repositório; o compose usa `build/context` porque é o padrão do compose base.

## Matriz de variáveis de ambiente

`✓` = definida pelo perfil; `—` = não definida (o serviço usa o default do
código); `base` = definida pelo `docker-compose.dev.yml`.

| Variável | full | minimal | minicp | private-cloud | automation | Consumidor |
|---|---|---|---|---|---|---|
| `ORION_DB_DSN` | base | ✓ | ✓ | ✓ | ✓ | `orion-api` (kernel), `orion-identity`, `orion-placement`, `orion-compute`, `orion-network`, `orion-volume`, `orion-operation` |
| `ORION_NATS_URL` | base | ✓ | ✓ | ✓ | ✓ | `orion-identity`, `orion-placement`, `orion-compute`, `orion-network`, `orion-volume`, `orion-operation` |
| `ORION_IDENTITY_URL` | — | — | ✓ | ✓ | — | `orion-api` (validação de token) |
| `ORION_OPERATION_GRPC_ADDR` | base | ✓ (`orion-operation:50052`) | ✓ | ✓ | ✓ | `orion-api`, `orion-compute` |
| `ORION_PLACEMENT_URL` | — | — | — | ✓ | — | `orion-compute`, `orion-volume` |
| `ORION_COMPUTE_URL` / `ORION_VOLUME_URL` | — | — | — | ✓ | — | `orion-api` (pré-v12) |
| `ORION_IMAGE_URL` / `ORION_NETWORK_URL` | — | — | — | ✓ | — | `orion-compute` |
| `ORION_NODE_AGENT_URL` / `ORION_NODE_AGENT_GRPC_ADDR` | base | — | — | ✓ | — | `orion-compute` |
| `ORION_IMAGE_STORE_DIR` | — | — | — | ✓ (`/var/tmp/orion-image` + volume) | — | `orion-image` |
| `ORION_NETWORK_OVN_NB_DB` | — | — | — | ✓ (vazio) | — | `orion-network` |
| `ORION_VOLUME_HOST_AGENT_URL` | — | — | — | — (host de borda) | — | `orion-volume` |
| `ORION_CONTRACTS_DIR` | default | ✓ `/contracts/specs/v1` | ✓ | ✓ | ✓ | `orion-api` (microkernel) |
| `ORION_PLUGIN_ENDPOINT` | — | ✓ `:50061` | ✓ `:50061`–`:50067` | ✓ `:50065` | ✓ `:50061`–`:50067` | plugins gRPC |
| `ORION_BILLING_DATABASE_URL` | — | ✓ `""` (memória) | ✓ `""` | — | ✓ `""` | plugin billing |
| `ORION_SECRETS_DATABASE_URL` | — | — | ✓ `""` (memória) | — | ✓ `""` | plugin secrets |
| `ORION_TERRAFORM_STATE_DIR` | — | — | ✓ volume | — | ✓ volume | plugin terraform |
| `ORION_TERRAFORM_BIN` | — | — | — (default `terraform`→`tofu`) | — | ✓ `""` (bloco de bind mount documentado) | plugin terraform |

## Portas publicadas

| Serviço | Portas | Perfil |
|---|---|---|
| `orion-api` | `8080` | minimal, minicp, private-cloud, automation |
| `orion-identity` | `8081` | minicp, private-cloud |
| `orion-placement` | `8082`, `50053` (gRPC) | private-cloud |
| `orion-compute` | `8083` | private-cloud |
| `orion-image` | `8085` | private-cloud |
| `orion-network` | `8086` | private-cloud |
| `orion-volume` | `8087` | private-cloud |
| `orion-baremetal` | `15001` (gRPC) | private-cloud |
| `plugin-billing` | `50061` (gRPC) | minimal, minicp, automation |
| `plugin-secrets` | `50062` (gRPC) | minicp, automation |
| `plugin-zfs` | `50065` (gRPC) | minicp, private-cloud |
| `plugin-terraform` | `50067` (gRPC) | minicp, automation |

Os plugins são processos gRPC independentes: `:50051` (default de billing,
secrets e zfs) colidiria com o `orion-node-agent` da base, por isso todos os
perfis definem `ORION_PLUGIN_ENDPOINT` explícito.

## Registrar um plugin na API v12

Os plugins sobem, mas só passam a responder chamadas depois de registrados em
`POST /v1/plugins` (a rota está atrás do `withAuth`, portanto exige token do
`orion-identity`, presente em `minicp` e `private-cloud`):

```bash
TOKEN=$(
  curl -fsS -H 'Content-Type: application/json' \
    -d '{"username":"admin","password":"orion-admin","scope":{"type":"project","project_id":"proj_admin"}}' \
    http://127.0.0.1:8081/v1/auth/tokens | jq -r '.token.value'
)

curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"billing-plugin","version":"1.0.0","vendor":"Orion","endpoint":"plugin-billing:50061"}' \
  http://127.0.0.1:8080/v1/plugins
```

O `endpoint` é resolvido **de dentro do container `orion-api`** (por isso o
nome do serviço compose, não `localhost`). O usuário `admin`/`orion-admin` e o
projeto `proj_admin` são semeados pelas migrations do `orion-identity`.

## Validação

```bash
for p in minimal minicp private-cloud automation; do
  docker compose -f docker-compose.dev.yml -f distributions/$p/compose.yaml config -q
done
```
