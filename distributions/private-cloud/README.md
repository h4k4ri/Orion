# Perfil `private-cloud`

Control plane completo: a base sobe infra + `orion-operation` +
`orion-node-agent`, e este overlay acrescenta **todos os serviços `orion-*`
restantes** e o provider real de storage.

```bash
docker compose -f docker-compose.dev.yml -f distributions/private-cloud/compose.yaml up -d
```

## O que inclui

| Grupo | Serviços | Origem |
|---|---|---|
| Infra | `postgres`, `nats` | base |
| Operações / agent | `orion-operation`, `orion-node-agent` | base |
| API e identidade | `orion-api`, `orion-identity` | este perfil |
| Control plane | `orion-placement`, `orion-compute`, `orion-image`, `orion-network`, `orion-volume` | este perfil |
| Provisioning | `orion-baremetal` (gRPC `:15001`) | este perfil |
| Infra plugins | `plugin-zfs` (ZFS real, `privileged`) | este perfil |

## O que NÃO inclui (e por quê)

- **Host agents de borda** (`orion-network-host-agent`, `orion-volume-host-agent`):
  não têm Dockerfile no repositório, rodam em host de borda
  (`docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md`) e as portas deles colidem em compose único
  (o network host agent usa `8087`, a mesma porta do `orion-volume`).
  `ORION_VOLUME_HOST_AGENT_URL` fica indefinido por esse motivo.
- **Plugins `kvm` e `network`**: comentados no `compose.yaml` porque exigem
  dependências de host que a imagem genérica não traz — `kvm` só compila com
  `-tags libvirt` (`plugins/kvm/cmd/main.go` é stub sem a tag) e o plugin
  `network` executa `ovn-nbctl`/`ovs-vsctl`. `ORION_NETWORK_OVN_NB_DB` vem
  vazio: o `orion-network` sobe e responde `/healthz`, mas criar
  rede/sub-rete/porta exige um OVN NB DB real.
- **Plugins de backend externo** (`ceph`, `nfs`, `s3`, `openbao`…): exigem
  backend configurado (`docs/refs/ORI-REF-0004-v1.0-AP-OPS.md`).

## Variáveis

| Variável | Valor | Consumidor |
|---|---|---|
| `ORION_DB_DSN` | `postgres://orion:orion@postgres:5432/orion?sslmode=disable` | api, identity, placement, compute, network, volume |
| `ORION_NATS_URL` | `nats://nats:4222` | identity, placement, compute, network, volume |
| `ORION_IDENTITY_URL` | `http://orion-identity:8081` | api (validação de token) |
| `ORION_OPERATION_GRPC_ADDR` | `orion-operation:50052` | api, compute |
| `ORION_PLACEMENT_URL` | `http://orion-placement:8082` | compute, volume |
| `ORION_COMPUTE_URL` / `ORION_VOLUME_URL` | `http://orion-compute:8083` / `http://orion-volume:8087` | api (rotas pré-v12) |
| `ORION_IMAGE_URL` / `ORION_NETWORK_URL` | `http://orion-image:8085` / `http://orion-network:8086` | compute |
| `ORION_NODE_AGENT_URL` / `ORION_NODE_AGENT_GRPC_ADDR` | `http://orion-node-agent:8084` / `orion-node-agent:50051` | compute |
| `ORION_IMAGE_STORE_DIR` | `/var/tmp/orion-image` (volume `orion-image-store`) | image |
| `ORION_NETWORK_OVN_NB_DB` | `""` | network (OVN opcional) |
| `ORION_CONTRACTS_DIR` | `/contracts/specs/v1` | api (microkernel) |
| `ORION_PLUGIN_ENDPOINT` | `:50065` | plugin-zfs |
| `ORION_VOLUME_HOST_AGENT_URL` | não definido | host de borda |

## Fluxo de uso

```bash
# 1) subir
docker compose -f docker-compose.dev.yml -f distributions/private-cloud/compose.yaml up -d

# 2) saúde
for p in 8080 8081 8082 8083 8085 8086 8087; do
  printf '%s ' $p; curl -fsS http://127.0.0.1:$p/healthz || true; echo
done

# 3) token (admin semeado pelas migrations do identity)
TOKEN=$(
  curl -fsS -H 'Content-Type: application/json' \
    -d '{"username":"admin","password":"orion-admin","scope":{"type":"project","project_id":"proj_admin"}}' \
    http://127.0.0.1:8081/v1/auth/tokens | jq -r '.token.value'
)

# 4) registrar o provider ZFS
curl -fsS -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"zfs-plugin","version":"1.0.0","vendor":"OpenZFS","endpoint":"plugin-zfs:50065"}' \
  http://127.0.0.1:8080/v1/plugins
```

`plugin-zfs` precisa de host com módulo ZFS e pool (mesma ressalva de
`deployments/test-zfs`): sem isso o registro funciona, mas as operações de
storage falham.
