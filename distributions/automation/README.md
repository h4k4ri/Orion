# Perfil `automation`

Overlay de automação/IaC: API v12 + plugins de automação (terraform, billing,
secrets). O `nats` e o `postgres` necessários vêm da base.

```bash
docker compose -f docker-compose.dev.yml -f distributions/automation/compose.yaml up -d
```

## O que inclui

| Serviço | Origem | Papel |
|---|---|---|
| `postgres`, `nats`, `orion-operation`, `orion-node-agent` | base | infra |
| `orion-api` | este perfil | API v12 com microkernel embutido |
| `plugin-terraform` | este perfil | execução de Terraform/OpenTofu, plan/apply/drift |
| `plugin-billing` | este perfil | billing em modo memória (medição/faturamento da automação) |
| `plugin-secrets` | este perfil | credentials usadas pelas execuções (modo memória) |

## O que NÃO inclui (e por quê)

- `orion-identity`: fora do escopo deste overlay (sem ele as rotas `/v1/*`
  respondem `401 missing_token` — veja a limitação abaixo); o fluxo completo
  está em `minicp`/`private-cloud`.
- Serviços de workload (`placement`, `compute`, `image`, `network`, `volume`,
  `baremetal`): automação fala com a API e com o runner, não agenda VMs.
- Plugins `zfs`/`kvm`/`network` e demais backends: dependem de host/ backend
  externo; este perfil é puramente control-plane + IaC.

## Variáveis

| Variável | Valor | Observação |
|---|---|---|
| `ORION_DB_DSN` | `postgres://orion:orion@postgres:5432/orion?sslmode=disable` | kernel do `orion-api` em Postgres |
| `ORION_NATS_URL` | `nats://nats:4222` | base (identity/operation/compute…) |
| `ORION_OPERATION_GRPC_ADDR` | `orion-operation:50052` | serviço da base |
| `ORION_CONTRACTS_DIR` | `/contracts/specs/v1` | contratos oficiais na imagem |
| `ORION_PLUGIN_ENDPOINT` | `:50067` terraform, `:50061` billing, `:50062` secrets | evita colisão com `:50051` |
| `ORION_TERRAFORM_STATE_DIR` | `/var/lib/orion/terraform` (volume `orion-terraform-state`) | diretório ⇒ `state.json` dentro dele |
| `ORION_TERRAFORM_BIN` | `""` | ver bloco abaixo |
| `ORION_BILLING_DATABASE_URL` / `ORION_SECRETS_DATABASE_URL` | `""` | stores in-memory |

## Binário `terraform`/`tofu` opcional (`ORION_TERRAFORM_BIN`)

O registro do plugin **nunca** exige o binário: o runner resolve o executável
só na execução, na ordem `ORION_TERRAFORM_BIN` → `terraform` → `tofu`
(`plugins/terraform/runner/exec.go`). Sem nenhum deles o plugin sobe normal e
as execuções retornam `BinaryNotFoundError`.

Se existir `terraform` (ou `tofu`) no host, monte-o na imagem do perfil e
aponte a variável — o bloco correspondente já está documentado no
`compose.yaml`:

```yaml
  plugin-terraform:
    # ...
    volumes:
      - orion-terraform-state:/var/lib/orion/terraform
      # bind mount do binário do host (somente leitura):
      # - /usr/local/bin/terraform:/usr/local/bin/terraform:ro
    environment:
      ORION_TERRAFORM_BIN: ""
      # ORION_TERRAFORM_BIN: /usr/local/bin/terraform
```

Alternativa sem bind mount: bakear o binário na imagem do perfil (copiá-lo em
um estágio final do `Dockerfile` do perfil).

## Registro dos plugins

```bash
TOKEN=$(
  curl -fsS -H 'Content-Type: application/json' \
    -d '{"username":"admin","password":"orion-admin","scope":{"type":"project","project_id":"proj_admin"}}' \
    http://127.0.0.1:8081/v1/auth/tokens | jq -r '.token.value'
)
```

> **Limitação:** `orion-identity` não faz parte deste perfil, então o comando
> acima só funciona se um identity estiver acessível (por exemplo, vindo de
> `distributions/minicp/compose.yaml`). Sem token, `/healthz` e `/readyz` do
> `orion-api` seguem válidos, mas `POST /v1/plugins` responde `401`.
