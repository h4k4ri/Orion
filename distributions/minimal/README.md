# Perfil `minimal`

Experimentação local do Orion v12 com o mínimo de serviços.

```bash
docker compose -f docker-compose.dev.yml -f distributions/minimal/compose.yaml up -d
```

## O que inclui

| Serviço | Origem | Papel |
|---|---|---|
| `postgres` (18) | base `docker-compose.dev.yml` | store do microkernel embutido no `orion-api` |
| `nats` | base | barramento usado pelos serviços da base |
| `orion-operation` | base | API de operações (`:50052`) usada pelo `orion-api` |
| `orion-node-agent` | base | agent local (único agente do perfil) |
| `orion-api` | este perfil | API v12 **com o microkernel embutido** (Postgres via `ORION_DB_DSN`) |
| `plugin-billing` | este perfil | plugin de exemplo em **modo memória** (`ORION_BILLING_DATABASE_URL=""`) |

## O que NÃO inclui (e por quê)

- `orion-identity`, `orion-placement`, `orion-compute`, `orion-image`,
  `orion-network`, `orion-volume`, `orion-baremetal`: não são necessários para
  exercitar o kernel v12 e o registro de plugins; sair deles mantém o perfil
  enxuto e sem portas extras.
- Demais plugins (secrets, terraform, zfs…): o `billing` já demonstra o
  ciclo completo de plugin sem backend externo. Não existe `plugins/mock` no
  repositório (só citado no roadmap), por isso o exemplo é o `billing`.
- Agentes Rust distribuídos: o único que existe com Dockerfile é o
  `orion-node-agent`, que já vem da base; `orion-network-host-agent` e
  `orion-volume-host-agent` pertencem a hosts de borda
  (`docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md`).

O `plugin-billing` roda exatamente como
`go run ./plugins/billing/cmd/billing` na raiz do repo, só que empacotado
pelo `distributions/dockerfiles/Dockerfile.service` (padrão `build/context` do
compose base).

## Variáveis

| Variável | Valor | Observação |
|---|---|---|
| `ORION_DB_DSN` | `postgres://orion:orion@postgres:5432/orion?sslmode=disable` | kernel em Postgres + migrations embutidas |
| `ORION_NATS_URL` | `nats://nats:4222` | usado pela base; o `orion-api` em si não consome NATS |
| `ORION_OPERATION_GRPC_ADDR` | `orion-operation:50052` | serviço da base (rede `orion`) |
| `ORION_CONTRACTS_DIR` | `/contracts/specs/v1` | contratos oficiais copiados na imagem |
| `ORION_PLUGIN_ENDPOINT` | `:50061` | billing (evita colisão com `:50051` do node-agent) |
| `ORION_BILLING_DATABASE_URL` | `""` | store in-memory do plugin |

## Limitação conhecida

Sem `orion-identity` não há como emitir bearer token, e todas as rotas
`/v1/*` (inclusive `POST /v1/plugins`) respondem `401 missing_token`.
Neste perfil dá para validar:

```bash
curl -fsS http://127.0.0.1:8080/healthz
curl -fsS http://127.0.0.1:8080/readyz
docker compose -f docker-compose.dev.yml -f distributions/minimal/compose.yaml ps
```

Para o ciclo completo token → registro de plugin → invocação, use o perfil
`minicp` (que inclui `orion-identity`) ou adicione o `orion-identity` a este
overlay seguindo `distributions/minicp/compose.yaml`.

## Só o subconjunto essencial

```bash
docker compose -f docker-compose.dev.yml -f distributions/minimal/compose.yaml \
  up -d postgres nats orion-api plugin-billing
```
