# Perfil `minicp`

Fundação do **mini-cp** sobre o Orion: o mini-cp é um *consumidor* da API
v12 — ele não executa os serviços de workload do control plane.

> O modelo de integração acordado (minicp consumindo a API v12 por um
> deployer `orion` próprio, via `sdk/client`) está em
> [`docs/specs/ORI-SPEC-0001-v1.0-AP-ARQ.md`](../../docs/specs/ORI-SPEC-0001-v1.0-AP-ARQ.md).

```bash
docker compose -f docker-compose.dev.yml -f distributions/minicp/compose.yaml up -d
```

## O que inclui

| Serviço | Origem | Papel |
|---|---|---|
| `postgres`, `nats`, `orion-operation`, `orion-node-agent` | base | infra + operações + agent local |
| `orion-api` | este perfil | API v12 com microkernel embutido (Postgres) |
| `orion-identity` | este perfil | emissão/validação de token (`admin`/`orion-admin`) |
| `plugin-billing` | este perfil | billing em modo memória |
| `plugin-secrets` | este perfil | secrets em modo memória |
| `plugin-terraform` | este perfil | automação/IaC, estado persistido em volume |
| `plugin-zfs` | este perfil | **provider real** de armazenamento (ZFS) |

## O que NÃO inclui (e por quê)

- `orion-placement`, `orion-compute`, `orion-image`, `orion-network`,
  `orion-volume`, `orion-baremetal`: o mini-cp consome a API, não agenda nem
  executa workloads — esses serviços pertencem ao perfil `private-cloud`.
- Agents Rust distribuídos: o `orion-node-agent` já vem da base e os
  `network`/`volume host agent` são de hosts de borda
  (`docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md`), não fazem parte de uma fundação de control plane.
- Sem `orion-compute`/`orion-volume`, as rotas **pré-v12** de servidores e
  volumes (`/v1/servers`, `/v1/volumes`) respondem erro de upstream — o
  mini-cp deve usar as rotas v12 da tabela abaixo.

## O mini-cp fala com a API v12 (rotas novas)

O `orion-api` deste perfil expõe o microkernel v12 em `/v1`:

| Rota | Uso pelo mini-cp |
|---|---|
| `GET /v1/contracts`, `GET /v1/contracts/{ns}/{name}/{ver}` | catálogo de contratos oficiais |
| `GET|POST /v1/plugins`, `GET|DELETE /v1/plugins/{id}` | registro/health dos plugins |
| `GET|POST /v1/providers`, `DELETE /v1/providers/{id}` | provedores apontando para plugins |
| `POST /v1/resources`, `GET /v1/resources…`, `POST /v1/resources/{id}/actions/{action}` | CRUD/lifecycle genérico de resources |
| `GET /v1/operations?resourceId=...`, `GET /v1/operations/{id}`, `POST /v1/operations/{id}/cancel` | operações (criação devolve `resource.operationId`) |
| `POST /v1/services/{ns}/{name}/{ver}/invoke/{method}` | invocação de serviços de contrato |
| `POST /v1/workflows/{ns}/{name}/{ver}/executions` + `/v1/executions/{id}` | workflows/execuções |
| `GET /v1/services`, `GET /v1/capabilities` | descoberta agregada |

Todas as rotas acima passam pelo `withAuth` (bearer token do `orion-identity`);
`/healthz` e `/readyz` são públicas.

## Variáveis

| Variável | Valor | Observação |
|---|---|---|
| `ORION_DB_DSN` | `postgres://orion:orion@postgres:5432/orion?sslmode=disable` | `orion-api` (kernel) e `orion-identity` |
| `ORION_NATS_URL` | `nats://nats:4222` | audit events do identity + serviços da base |
| `ORION_IDENTITY_URL` | `http://orion-identity:8081` | validação de token no `orion-api` |
| `ORION_OPERATION_GRPC_ADDR` | `orion-operation:50052` | serviço da base |
| `ORION_CONTRACTS_DIR` | `/contracts/specs/v1` | contratos oficiais na imagem |
| `ORION_IDENTITY_LISTEN_ADDR` | `:8081` | porta do identity |
| `ORION_PLUGIN_ENDPOINT` | `:50061` billing, `:50062` secrets, `:50067` terraform, `:50065` zfs | evita colisão com `:50051` do node-agent |
| `ORION_BILLING_DATABASE_URL`, `ORION_SECRETS_DATABASE_URL` | `""` | stores in-memory |
| `ORION_TERRAFORM_STATE_DIR` | `/var/lib/orion/terraform` (volume) | `state.json` persistido |
| `ORION_TERRAFORM_BIN` | não definido | binário é resolvido só na execução (ver `distributions/automation`) |

## Provider real: ZFS

`plugin-zfs` segue o padrão de `deployments/test-zfs`
(`privileged: true`, imagem `ubuntu:24.04` + `zfsutils-linux`, volume
`zfs-pool:/tank`). **Requer host com módulo ZFS e pool criado**: sem isso o
plugin sobe e aceita registro, mas as operações `zfs create/…` falham.

## Registro dos plugins

```bash
TOKEN=$(
  curl -fsS -H 'Content-Type: application/json' \
    -d '{"username":"admin","password":"orion-admin","scope":{"type":"project","project_id":"proj_admin"}}' \
    http://127.0.0.1:8081/v1/auth/tokens | jq -r '.token.value'
)

for p in "plugin-billing:billing-plugin:50061" \
         "plugin-secrets:secrets-plugin:50062" \
         "plugin-terraform:terraform-plugin:50067" \
         "plugin-zfs:zfs-plugin:50065"; do
  svc=${p%%:*}; rest=${p#*:}; name=${rest%%:*}; port=${rest##*:}
  curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"name\":\"$name\",\"version\":\"1.0.0\",\"vendor\":\"Orion\",\"endpoint\":\"$svc:$port\"}" \
    http://127.0.0.1:8080/v1/plugins
done

curl -fsS -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/v1/plugins
```

> O `endpoint` é o endereço **dentro da rede do compose** (o container
> `orion-api` resolve os serviços pelo nome).
