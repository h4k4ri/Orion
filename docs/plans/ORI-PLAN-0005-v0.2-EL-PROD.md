---
id: ORI-PLAN-0005
evento: PLAN
numero: "0005"
versao: v0.2
ee: EL
tc: PROD
titulo: "Orion Cloud — Roadmap de paridade funcional com o Google Compute Engine"
atualizado_em: 2026-12-16
substitui: null
substituido_por: null
---

# Orion Cloud — Roadmap de paridade funcional com o Google Compute Engine

> Status: proposta arquitetural e plano de implementação (`v0.2`, `EL`). Não
> representa funcionalidades já comprovadas nem compromisso de releases.
> Escopo de releases: **`0.0.1` a `0.0.9`** (com `-rc` opcional), conforme o
> gate de release do `AGENTS.md`; `1.0.0` somente após estabilidade formal.
> Datas: a definir após inventário e dimensionamento.

## Sumário

1. [Conformidade com as regras do repositório](#1-conformidade-com-as-regras-do-repositório)
2. [Visão e objetivos](#2-visão-e-objetivos)
3. [Princípios e limites](#3-princípios-e-limites)
4. [Arquitetura-alvo](#4-arquitetura-alvo)
5. [Aproveitamento do Orion atual](#5-aproveitamento-do-orion-atual)
6. [Contratos, plugins e backends](#6-contratos-plugins-e-backends)
7. [Catálogo de capacidades](#7-catálogo-de-capacidades)
8. [Roadmap por release](#8-roadmap-por-release)
9. [Trilhas contínuas e dependências](#9-trilhas-contínuas-e-dependências)
10. [Distribuição e implantação](#10-distribuição-e-implantação)
11. [Operação, segurança e resiliência](#11-operação-segurança-e-resiliência)
12. [Matriz de paridade e testes](#12-matriz-de-paridade-e-testes)
13. [Organização do repositório](#13-organização-do-repositório)
14. [Backlog inicial](#14-backlog-inicial)
15. [Riscos, decisões e referências](#15-riscos-decisões-e-referências)

## 1. Conformidade com as regras do repositório

Este plano segue os gates obrigatórios do [`AGENTS.md`](../../AGENTS.md) e o
padrão documental de [`docs/README.md`](../README.md):

- **Arquitetura limpa e ADR-001:** microkernel genérico, regras de domínio em
  contracts/plugins/controllers, sem lógica de negócio em handlers/CLI/SQL.
- **Sem dependência GCP:** nenhum provider GCP, compatibilidade com `gcloud` ou
  camada REST do Google; o GCE é somente referência funcional.
- **Test-first e cobertura mínima de 80%:** toda feature/correção nasce de
  teste que falha; o gate `make coverage-gate` exige ≥80% por pacote/módulo Go
  e no workspace Rust, excluindo somente código gerado.
- **Latest stable:** toolchains, dependências, imagens e ações devem seguir a
  última versão estável suportada, com lockfiles atualizados.
- **Documentação:** documentos versionados em `docs/` seguem
  `ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md`, frontmatter obrigatório,
  índice em `docs/README.md` e verificação de links.
- **Release gate:** releases começam em `0.0.1`, evoluem incrementalmente e
  podem ter `-rc` (`0.0.1-rc`); a versão final exige todos os gates verdes,
  `CHANGELOG.md` e evidências reais.
- **Backends reais:** stub, mock ou resposta vazia não conta como funcionalidade
  entregue; a evidência de `conformant` exige teste real no perfil aplicável.
- **Nomenclatura de releases:** a numeração `v13`–`v21` do rascunho anterior
  foi substituída pela série `0.0.1`–`0.0.9`; a tabela abaixo mantém o
  rastro histórico.

| Rótulo histórico | Release atual |
|---|---|
| v13 — Cloud Foundation | `0.0.1` |
| v14 — Compute Engine | `0.0.2` |
| v15 — Elastic Compute | `0.0.3` |
| v16 — Advanced Storage | `0.0.4` |
| v17 — Advanced Networking | `0.0.5` |
| v18 — Distributed Cloud | `0.0.6` |
| v19 — Enterprise Compute | `0.0.7` |
| v20 — Cloud Operations | `0.0.8` |
| v21 — Production Readiness | `0.0.9` |

## 2. Visão e objetivos

Transformar o Orion em uma plataforma IaaS nativa capaz de oferecer as
funcionalidades do Google Compute Engine (GCE) sobre infraestrutura própria,
com API, CLI, SDK, portal e provider Terraform/OpenTofu próprios. O Google é
exclusivamente referência funcional, não backend nem dependência operacional.

| Meta de produto | Como medir |
|---|---|
| Paridade funcional | 100% das capacidades aplicáveis do escopo, verificadas em testes; exclusões justificadas e reportadas separadamente |
| Independência | Nenhuma dependência operacional de APIs GCP, contas Google ou infraestrutura Google |
| Extensibilidade | Contratos versionados, plugins substituíveis, descoberta de capabilities e testes de conformidade |
| Escala | Perfis single-node, single-zone, multi-zone e multi-region, com limites validados por perfil |
| Resiliência | SLOs, RPO/RTO, recuperação e testes de isolamento de falhas por perfil |
| Operabilidade | Instalação, upgrade, rollback, backup, observabilidade, documentação e automação |

### Não objetivos

- Gerenciar recursos hospedados no Google Cloud ou implementar provider GCP.
- Replicar a REST API do Google, `gcloud`, nomes proprietários ou o Google
  Terraform Provider.
- Reproduzir tecnologias proprietárias internas (Titanium, TPU, backbone
  global) sem equivalente disponível.
- Expandir automaticamente o escopo para todos os produtos GCP (BigQuery, GKE,
  etc.).
- Prometer SLA, throughput, latência ou escala equivalentes ao Google sem
  evidência experimental.

IAM, DNS, load balancing, KMS, guest management, observabilidade, backup e
billing são serviços complementares incluídos para que a cloud seja autônoma;
sua cobertura deve ser contabilizada separadamente da API Compute v1.

## 3. Princípios e limites

1. **Contract-first:** recursos, operações, eventos, serviços e relacionamentos
   possuem contratos explícitos e versionados.
2. **Plugin-first:** lógica de domínio vive fora do microkernel.
3. **Provider-agnostic:** a API pública expressa semântica de infraestrutura,
   não detalhes de KVM, Ceph ou OVN.
4. **Desired state:** recursos convergem para o estado desejado; operações
   imperativas têm semântica explícita.
5. **Real backends:** nenhum stub, mock ou resposta de sucesso vazia conta como
   funcionalidade entregue.
6. **Secure by default:** identidade, isolamento, autorização, auditoria e
   criptografia desde a fundação.
7. **Incremental delivery:** cada release produz uma plataforma utilizável e
   preserva contratos compatíveis.
8. **Capability-aware:** backends anunciam capabilities comprovadas, limites e
   pré-requisitos; operações não suportadas falham de modo explícito.
9. **Failure-aware:** operações idempotentes, recuperação de falhas parciais e
   reconciliação durável.
10. **Evidence-driven:** critérios de aceite, testes reais e evidências
    versionadas determinam cobertura.

## 4. Arquitetura-alvo

![Arquitetura-alvo da Orion Cloud](../assets/orion-cloud-architecture.svg)

Fonte editável: [`orion-cloud-architecture.d2`](../assets/orion-cloud-architecture.d2).

| Camada | Responsabilidades |
|---|---|
| Global control plane | Identidade, organizações, projetos, catálogo de regiões, políticas globais, visão agregada de recursos e billing |
| Regional control plane | APIs/serviços regionais, scheduler, controladores, estado autoritativo regional, workflows, inventário e quotas locais |
| Data plane | VMs, volumes, interfaces, encaminhamento de rede, dataplanes de balanceamento e agentes |
| Plugins de backend | Traduzir contratos internos para KVM/QEMU, Ceph, ZFS, OVN, etc.; reportar estado observado |
| Host agents | Execução local, inventário, monitoramento, operações idempotentes, autenticação e isolamento |
| Guest agents | Inventário de SO, configuração, patching e integração com metadata, mediante autorização |

A perda do control plane não deve desligar VMs ou interromper o encaminhamento
já instalado por si só. Funcionalidades dependentes de tokens renováveis,
chaves, rotas dinâmicas, armazenamento com quorum ou outros serviços têm
dependências específicas que devem ser documentadas e testadas.

### Estado, operações e reconciliação

![Fluxo de operação e reconciliação](../assets/orion-cloud-operation-flow.svg)

Fonte editável: [`orion-cloud-operation-flow.d2`](../assets/orion-cloud-operation-flow.d2).

A intenção e o evento inicial devem ser persistidos de forma consistente (ex.:
outbox transacional). Consumidores tratam entregas repetidas e fora de ordem.
Leases com fencing, controle de geração, retries com backoff, timeouts,
compensações, finalizers e operações assíncronas devem ser definidos.
Cancelamento é best-effort quando o backend não permite reversão; não presumir
exatamente-uma-vez em sistemas distribuídos.

Recursos devem ter identidade estável, projeto proprietário, escopo
global/regional/zonal, spec e status, geração observada, condições, timestamps
e referências a dependências. Placement e quota precisam de reservas atômicas
ou protocolo equivalente que previna dupla alocação. Import/discovery deve
distinguir recursos gerenciados dos apenas observados.

## 5. Aproveitamento do Orion atual

Antes de implementar, confirmar commit-base, manifests, contratos, handlers,
backends e testes de cada módulo. A presença de um diretório ou módulo não
prova paridade.

| Frente | Base a inspecionar | Evolução proposta |
|---|---|---|
| Kernel | Contract/Plugin/Provider Registry, Service Bus, operações, eventos | Workflows persistentes, event bridge, leases, reconciliação, discovery e políticas |
| Compute | kvm, baremetal, agentes | Ciclo completo, flavors, migração, aceleradores, segurança e metadata |
| Storage e imagens | ceph, zfs, image, backup | Classes, QoS, snapshots, consistência, replicação e DR |
| Networking | network, loadbalancer, dns | VPC, BGP, NAT, VPN, peering, interconnect e LB avançado |
| Operações | telemetry, billing, orchestration, terraform | Elasticidade, medição, guest management, advisor e IaC |
| Segurança | secrets, openbao e serviços de identidade | IAM, chaves, políticas, atestação e identidade de workload |

Preservar a API nativa, a separação de contratos públicos e de provider e o
protocolo gRPC existente enquanto possível. Alterações incompatíveis exigem
ADR, estratégia de migração e testes de compatibilidade.

## 6. Contratos, plugins e backends

### 6.1 Contratos de domínio (nomes propostos)

Nomes ilustrativos no namespace `orion.io/`, a adaptar à convenção e ao schema
efetivos do Contract Registry. Nem toda capacidade exige recurso persistente ou
plugin independente.

| Domínio | Contratos candidatos |
|---|---|
| Compute | `compute.instance`, `compute.machineType`, `compute.instanceTemplate`, `compute.machineImage`, `compute.instanceGroup`, `compute.managedInstanceGroup`, `compute.autoscaler`, `compute.acceleratorType`, `compute.nodeType`, `compute.nodeTemplate`, `compute.nodeGroup`, `compute.reservation`, `compute.placementPolicy`, `compute.maintenancePolicy`, `compute.instanceSchedule`, `compute.host`, `compute.baremetal` |
| Storage | `storage.volume`, `storage.volumeType`, `storage.snapshot`, `storage.instantSnapshot`, `storage.snapshotSchedule`, `storage.storagePool`, `storage.replicationPolicy`, `storage.consistencyGroup`, `storage.backupPolicy` |
| Network | `network.network`, `network.subnet`, `network.port`, `network.router`, `network.route`, `network.floatingIp`, `network.address`, `network.firewall`, `network.firewallPolicy`, `network.nat`, `network.peering`, `network.vpnGateway`, `network.vpnTunnel`, `network.interconnect`, `network.interconnectAttachment`, `network.forwardingRule`, `network.endpointGroup`, `network.serviceAttachment`, `network.networkAttachment`, `network.packetMirroring` |
| Load balancer | `loadbalancer.loadbalancer`, `loadbalancer.listener`, `loadbalancer.pool`, `loadbalancer.member`, `loadbalancer.healthmonitor`, `loadbalancer.backendService`, `loadbalancer.urlMap`, `loadbalancer.targetProxy`, `loadbalancer.sslPolicy`, `loadbalancer.securityPolicy` |
| Placement | `Region`, `Zone`, `FailureDomain`, `HostInventory`, `Allocation`, `Quota` |
| IAM/security | `Organization`, `Project`, `Role`, `Policy`, `ServiceAccount`, `WorkloadIdentity`, `SecurityProfile`, `Attestation`, `EncryptionPolicy` |
| Image/guest | `Image`, `ImageFamily`, `ImageImport`, `ImageExport`, `GuestPolicy`, `PatchDeployment`, `GuestInventory` |
| Operations/billing | `Metric`, `Alarm`, `LogSink`, `UptimeCheck`, `SKU`, `PricingPlan`, `Commitment`, `UsageRecord`, `Recommendation` |

Para cada contrato: definir escopo, ownership, schema de criação/atualização/
estado, operações, idempotência, erros, eventos, relações, permissões, quotas,
capabilities, versões e testes. Conectar discos e NICs preferencialmente por
relacionamentos compatíveis com o modelo de saga do Orion.

Operações candidatas de `compute.instance`: `create`, `delete`, `get`, `list`,
`start`, `stop`, `reset`, `suspend`, `resume`, `resize`, `update`, `migrate`,
`rebuild`, `clone`, atualização de metadata/labels/tags, scheduling, identidade
de workload, proteção de exclusão, perfil de segurança e acesso autorizado à
serial console.

### 6.2 Stack de referência

| Camada | Backend candidato | Observação |
|---|---|---|
| Kernel / agentes | Go / Rust | Preservar decisões existentes |
| Virtualização | KVM, QEMU, libvirt | CPU model, migração, dispositivos e capabilities |
| Bare metal | Redfish, IPMI, PXE/iPXE | Inventário, provisionamento e sanitização |
| Storage distribuído | Ceph RBD | Replicação, snapshots, multiattach conforme semântica |
| Storage local | ZFS, LVM, NVMe | Classes locais/efêmeras |
| SDN | OVN/OVS | VPC, ACLs, roteamento, NAT |
| BGP / VPN | FRRouting / strongSwan ou WireGuard | Interoperabilidade e controle de rotas |
| Load balancing | Envoy, HAProxy, OVN | L7/L4 conforme implementação |
| DNS | PowerDNS | DNS interno/externo conforme perfil |
| KMS/secrets | OpenBao | Rotação, acesso e integração com criptografia |
| Guest init | cloud-init / Cloudbase-Init | Linux / Windows |
| Guest management | QEMU Guest Agent + Orion Guest Agent | Privilégios mínimos e autenticação |
| Shielded/confidential | UEFI, swtpm, SEV-SNP, TDX | Suporte dependente de hardware e cadeia de confiança |
| State / messaging | PostgreSQL / NATS JetStream (candidatos) | Validar com arquitetura v12; não exigir duplicação |
| Observabilidade | Prometheus, OpenTelemetry, Loki | Métricas, traces e logs |
| IaC | Terraform/OpenTofu | Provider nativo Orion |

Novos controladores/plugins candidatos: `instance-groups`, `autoscaler`,
`reservations`, `spot`, `maintenance`, `metadata`, `guest-manager`,
`attestation`, `storage-policy`, `replication`, `vpn`, `interconnect` e
`advisor`. Consolidar no plugin existente quando domínio e ciclo de vida
justificarem; evitar proliferação de módulos.

### 6.3 Exemplo: Managed Instance Group

![Controlador de Managed Instance Group](../assets/orion-cloud-mig-controller.svg)

Fonte editável: [`orion-cloud-mig-controller.d2`](../assets/orion-cloud-mig-controller.d2).

Contrato candidato: criar, consultar, listar, redimensionar, atualizar template,
rolling update, recriar, abandonar membros, excluir. Spec: template versionado,
`targetSize`, zonas, política de distribuição, autohealing, rollout, política
stateful e proteção contra scale-in. Status: geração observada, tamanho atual,
membros saudáveis, rollout, condições e referências às operações. O autoscaler
altera o tamanho desejado; o grupo reconcilia membros e respeita quota,
capacidade e disponibilidade. Evitar que dois controladores disputem a
propriedade do mesmo campo.

## 7. Catálogo de capacidades

Todas as caixas abaixo representam requisitos planejados, não estado atual.
Algumas capacidades dependem do hardware ou perfil; outras são extensões
complementares à API Compute. A matriz granular da seção 12 será a fonte de
verdade após o inventário.

### 7.1 Compute (0.0.2, 0.0.7)

- [ ] VMs: create/get/list/update/delete, start/stop/reset/suspend/resume
- [ ] Resize de CPU e memória, reboot, rebuild, clone e proteção de exclusão
- [ ] Machine types/flavors predefinidos e customizados, famílias e catálogo zonal
- [ ] Imagens públicas/privadas, famílias, importação/exportação, depreciação, licenças
- [ ] Instance templates imutáveis/versionados e machine images
- [ ] Metadata por instância/projeto, guest attributes, startup/shutdown scripts
- [ ] Serial console autenticada, histórico e controle de acesso
- [ ] Linux e Windows; arquiteturas x86 e ARM conforme hardware
- [ ] Discos de boot/dados, Local SSD, interfaces múltiplas, hotplug quando suportado
- [ ] CPU pinning, NUMA, hugepages, nested virtualization
- [ ] GPU passthrough, vGPU/particionamento conforme hardware/licença e aceleradores
- [ ] Bare metal: inventário, provisionamento, power control, sanitização
- [ ] Migração live/cold, manutenção, automatic restart, host evacuation
- [ ] Dedicated hosts/sole-tenant, spot/preemptible, instance schedules, placement policies

### 7.2 Elasticidade (0.0.3)

- [ ] Grupos gerenciados e não gerenciados, zonais e regionais
- [ ] Autohealing com health checks, períodos de inicialização e limites de recuperação
- [ ] Autoscaling por CPU, métricas customizadas, load balancing e schedules
- [ ] Autoscaling por memória quando a métrica de guest estiver disponível
- [ ] Scale-in controls, cooldown, estabilização, min/max e proteção de instâncias
- [ ] Rolling update, canary, max surge/max unavailable e rollback
- [ ] Stateful groups: preservação de discos, IPs e metadata conforme política
- [ ] Standby instances/pools, reparo e recriação, distribuição por zona
- [ ] Integração com placement, quotas, load balancing, eventos e observabilidade

### 7.3 Storage e recuperação (0.0.4)

- [ ] Block storage persistente zonal/regional e storage local efêmero
- [ ] Classes de desempenho e capacidade, IOPS/throughput configuráveis e limites publicados
- [ ] Snapshots standard/instant/archival quando suportados; clone, restore, schedules e retenção
- [ ] Snapshots consistentes em múltiplos volumes; declarar crash/application consistency
- [ ] Replicação e failover entre zonas, storage pools, thin provisioning e capacidade reservada
- [ ] Resize online, read-only, multiattach com semântica e fencing documentados
- [ ] Criptografia em repouso e trânsito, chaves gerenciadas e chaves do cliente
- [ ] Import/export de discos, imagens e backups, backup incremental
- [ ] DR, testes de restore, RPO/RTO medidos e isolamento de cópias

### 7.4 Networking (0.0.5)

- [ ] VPCs isoladas, subnets IPv4/IPv6, dual-stack, endereços internos/externos
- [ ] IPs estáticos/efêmeros, reservas, alias IP, múltiplas NICs
- [ ] Firewall stateful, regras/policies hierárquicas e security groups nativos
- [ ] Roteamento estático/dinâmico, BGP, route priority e rotas customizadas
- [ ] NAT público/privado conforme topologia, DNS interno e resolução privada
- [ ] VPC peering, shared VPC e delegação cross-project
- [ ] VPN site-to-site, HA VPN, interconnect dedicado/parceiro conforme infraestrutura
- [ ] Private service endpoints, service/network attachments e endpoint groups
- [ ] Packet mirroring autorizado, network logging e flow visibility
- [ ] Bandwidth/QoS, SR-IOV e RDMA quando suportados
- [ ] IPAM, MTU, isolamento, controle de rotas e lifecycle de endereços

### 7.5 Load balancing (0.0.5, 0.0.6)

- [ ] L4 TCP/UDP e L7 HTTP/HTTPS, proxy e passthrough quando suportado
- [ ] Balanceamento interno/externo, zonal/regional e global conforme footprint
- [ ] Forwarding rules, listeners, pools, backend services, endpoint groups
- [ ] Health checks, URL routing, TLS termination e certificados
- [ ] Session affinity, connection draining, rate limiting, políticas TLS
- [ ] Failover, integração com grupos e autoscaler, métricas e logs

### 7.6 Placement e capacidade (0.0.1, 0.0.6, 0.0.7)

- [ ] Regions, availability zones, racks, hosts e failure domains
- [ ] Inventário, alocações, quotas, host aggregates e capacity discovery
- [ ] Affinity/anti-affinity, compact/spread, bin packing e constraints
- [ ] CPU/RAM overcommit, CPU model, NUMA, GPU e storage-aware scheduling
- [ ] Reservas imediatas/futuras, consumo, expiração, devolução e prevenção de dupla alocação
- [ ] Sole-tenant/dedicated hosts, node types/templates/groups
- [ ] Spot capacity, políticas de preempção, manutenção e evacuação
- [ ] Capacity forecasting, rebalancing, isolamento de falhas e auditoria de decisões

### 7.7 Segurança e identidade (0.0.1, 0.0.7)

- [ ] Organizações/projetos, multi-tenancy, RBAC/IAM e políticas herdadas
- [ ] Service accounts, workload identity, tokens de curta duração
- [ ] OS Login equivalente via IAM/SSH CA, revogação e trilha de auditoria
- [ ] Secure Boot, UEFI, vTPM, measured boot e integridade
- [ ] Remote attestation e Confidential VMs com AMD SEV-SNP/Intel TDX quando disponíveis
- [ ] KMS/secrets, criptografia, rotação e customer-managed keys
- [ ] Organization policies, isolamento de control/data plane, mTLS e gestão de certificados
- [ ] Audit logs, segregação de funções, least privilege e segurança de cadeia de suprimentos

### 7.8 Guest management (0.0.2, 0.0.8)

- [ ] Guest agent, metadata e inicialização de SO
- [ ] OS inventory, software inventory, guest attributes
- [ ] Patch management, schedules, políticas de configuração e compliance
- [ ] Vulnerability reporting, rollback ou recuperação documentados
- [ ] Image families, suporte Linux/Windows, licenciamento e controle de acesso

### 7.9 Operações e observabilidade (0.0.1–0.0.9)

- [ ] Métricas, logs, distributed tracing, alerting e uptime checks
- [ ] Resource health, operation history e maintenance notifications
- [ ] Inventário, dashboards de capacidade e status de regiões/zonas
- [ ] Drift detection, import/discovery e automated remediation com guardrails
- [ ] Advisor: rightsizing, idle resources, capacidade e recomendações explicáveis
- [ ] Backup/restore do control plane, runbooks, upgrades e rollback

### 7.10 Billing e FinOps (0.0.1, 0.0.8)

- [ ] Metering idempotente de CPU/RAM/GPU/storage/tráfego por projeto
- [ ] SKU e catálogo versionado, preços por região/classe, billing por unidade/tempo
- [ ] Spot pricing e reservas de capacidade com regras explícitas
- [ ] Committed-use discounts, quando definido o produto comercial
- [ ] Budgets, alertas, cost allocation, relatórios e forecasting
- [ ] Invoices/exports e integração fiscal/financeira conforme jurisdição (não presumir pronta)
- [ ] Reconciliação de usage records, auditoria, correções e prevenção de dupla cobrança

### 7.11 Experiência do usuário (0.0.1–0.0.9)

- [ ] API nativa versionada, CLI, SDK e documentação de contratos
- [ ] Portal self-service e RBAC para administrar recursos e operações
- [ ] Provider Terraform/OpenTofu nativo: CRUD, import, drift e lifecycle
- [ ] Catálogo de capabilities, erros estáveis, paginação, filtros e operações assíncronas
- [ ] Instalação, configuração, upgrade, rollback e exemplos por perfil

## 8. Roadmap por release

A sequência é de marcos de entrega, não de isolamento das equipes. Segurança,
rede, storage e placement mínimos são pré-requisitos para o compute básico;
0.0.4–0.0.7 entregam capacidades avançadas, não o primeiro contato com esses
domínios.

![Roadmap geral de releases da Orion Cloud](../assets/orion-cloud-roadmap.svg)

Fonte editável: [`orion-cloud-roadmap.d2`](../assets/orion-cloud-roadmap.d2).

Cada marco é publicado primeiro como **`X.Y.Z-rc`** e só vira versão final
**`X.Y.Z`** após gate E2E em infraestrutura real, testes, documentação e
`CHANGELOG.md` verdes. `1.0.0` só após declaração formal de estabilidade.

### Ciclo 1 — Cloud Foundation (0.0.1–0.0.3)

#### `0.0.1-rc` → `0.0.1` — Microkernel & Controllers

Objetivo: criar as garantias comuns que sustentam recursos gerenciados.

- [ ] Auditar baseline v12, contratos/plugins/backends e registrar ADRs (`ORI-ADR-0001`…).
- [ ] Criar inventário versionado de requisitos de paridade e testes de contrato.
- [ ] Implementar workflow runtime persistente, operações assíncronas, compensação e recovery.
- [ ] Implementar event bridge/outbox, replay, deduplicação e controle de concorrência.
- [ ] Implementar runtime de reconciliação, leases com fencing, finalizers, discovery/import e dependências.
- [ ] Definir escopos, quotas, placement/allocation, identidade de recurso, IAM e isolamento mínimo.
- [ ] Instrumentar métricas, logs, traces, trilha de auditoria e metering básico.
- [ ] Definir instalação e perfis single-node/single-zone com testes de upgrade.

Aceite: após reinício de kernel/plugin, uma operação em andamento retoma ou
compensa sem duplicar recursos; duas alocações concorrentes não excedem
capacidade; um tenant não acessa recursos de outro; testes de contrato,
eventos e E2E mínimos passam (`make test-e2e`).

#### `0.0.2-rc` → `0.0.2` — Compute Engine

Objetivo: entregar VMs nativas completas em uma zona.

- [ ] Completar contrato de VM e provider KVM com ciclo de vida, resize e estado observado.
- [ ] Catálogo de flavors, tipos customizados, inventário de hosts e placement básico.
- [ ] Imagens, famílias, templates, boot, cloud-init, metadata e serial console.
- [ ] Integrar block storage, NICs, IPAM, firewall, rede privada e quotas mínimas.
- [ ] Expor API/CLI/SDK e Terraform/OpenTofu para operações suportadas.
- [ ] Documentar suporte de arquiteturas e sistemas operacionais reais.

Aceite: provisionar uma VM com disco, rede, IP e imagem via API e IaC; validar
acesso e persistência após restart; excluir sem deixar recursos órfãos; importar
VM preexistente de forma controlada; testes negativos de quotas e isolamento.

#### `0.0.3-rc` → `0.0.3` — Elastic Compute

Objetivo: oferecer grupos de instâncias que se recuperam e escalam automaticamente.

- [ ] Implementar grupos gerenciados/não gerenciados e templates versionados.
- [ ] Implementar autohealing, health checks e reconciliação de membros.
- [ ] Implementar autoscaling por CPU, métricas customizadas e horários; estabilização e cooldown.
- [ ] Implementar rolling update, canary, max surge/unavailable e rollback.
- [ ] Implementar políticas stateful, proteção de scale-in e standby conforme escopo.
- [ ] Integrar LB básico, placement, quotas e métricas.

Aceite: criar grupo de três VMs, provocar falha, recuperar membro, gerar carga,
escalar e executar rollout com limites de disponibilidade; testar falha do
controlador durante rollout e falta de capacidade. Funcionalidade regional
completa será validada em 0.0.6.

Marco do ciclo: cloud computacional funcional, com instâncias self-service e
elasticidade em zona validada.

### Ciclo 2 — Infrastructure at Scale (0.0.4–0.0.6)

#### `0.0.4-rc` → `0.0.4` — Advanced Storage

Objetivo: disponibilizar classes de armazenamento avançadas, proteção e recuperação de dados.

- [ ] Evoluir Ceph/ZFS/LVM para volumes, snapshots, clones e classes de desempenho.
- [ ] Implementar QoS, limites de IOPS/throughput, resize, multiattach controlado e pools.
- [ ] Implementar schedules, retenção, consistência de snapshots e machine images.
- [ ] Integrar KMS/chaves do cliente, backup incremental, import/export e restore.
- [ ] Preparar replicação entre zonas e políticas de failover; validar em topologia 0.0.6.

Aceite: restaurar volume/snapshot/backup com integridade; demonstrar resize
online, comportamento de QoS sob concorrência e recuperação de falha; documentar
limitações de multiattach e RPO/RTO por perfil.

#### `0.0.5-rc` → `0.0.5` — Advanced Networking

Objetivo: fornecer rede virtual completa, conectividade híbrida e balanceamento.

- [ ] Evoluir OVN/OVS para VPCs, IPv4/IPv6, múltiplas NICs, firewall policies e rotas.
- [ ] Implementar NAT, peering/shared VPC, DNS e endpoints privados.
- [ ] Integrar FRRouting/BGP, VPN, interconnect e controle de rotas.
- [ ] Implementar L4/L7 com Envoy/HAProxy/OVN, health checks, TLS, URL routing e draining.
- [ ] Implementar flow logs, packet mirroring autorizado, QoS e capabilities SR-IOV/RDMA.

Aceite: duas VPCs isoladas, comunicação apenas por políticas autorizadas,
conectividade híbrida via VPN/BGP, failover de backend LB, TLS e comportamento
IPv6 testados; validar interconnect real somente onde houver infraestrutura.

#### `0.0.6-rc` → `0.0.6` — Distributed Cloud

Objetivo: entregar alta disponibilidade regional, zonas independentes e operação multi-region.

- [ ] Definir autoridade de estado por região, IDs/escopos, API routing e catálogo global.
- [ ] Implementar control plane HA, leases/fencing distribuídos e isolamento de falhas.
- [ ] Evoluir scheduler para failure domains, distribuição zonal e quotas regionais.
- [ ] Validar replicação, storage regional, failover, grupos regionais e LB regional/global.
- [ ] Implementar perfis multi-zone/multi-region, DR do control plane e exercícios de recuperação.

Aceite: perda de zona não derruba recursos nas zonas independentes; partição de
rede não causa dupla alocação ou split-brain; recuperação de região segue
política documentada; medir RPO/RTO e disponibilidade. Não chamar de zonas
independentes hosts que compartilham a mesma falha física crítica.

Marco do ciclo: cloud distribuída e resiliente com compute, storage e
networking avançados.

### Ciclo 3 — Enterprise Cloud (0.0.7–0.0.9)

#### `0.0.7-rc` → `0.0.7` — Enterprise Compute

Objetivo: oferecer classes de compute avançadas, capacidade reservada e controles de segurança.

- [ ] Dedicated hosts, node groups, reservas, placement policies e capacity forecasting.
- [ ] Spot/preemptible, políticas de manutenção, live/cold migration e evacuação.
- [ ] GPU/vGPU, CPU pinning, NUMA, hugepages, nested virtualization e bare metal.
- [ ] Shielded VMs com Secure Boot/vTPM, measured boot e atestação.
- [ ] Confidential VMs com hardware compatível e política de chaves/atestação.
- [ ] Evoluir IAM, workload identity, SSH CA, organization policies e auditoria.

Aceite: reservas não podem ser consumidas indevidamente; spot respeita política
de preempção; migração preserva serviço dentro do limite publicado; atestação
rejeita estado inválido; capacidades de GPU/confidential são demonstradas em
hardware adequado ou registradas como não verificadas.

#### `0.0.8-rc` → `0.0.8` — Cloud Operations

Objetivo: tornar o Orion operável como produto de infraestrutura.

- [ ] Guest Manager: inventário, patching, schedules, configuração e compliance.
- [ ] Orion Advisor: rightsizing, recursos ociosos e recomendações de capacidade.
- [ ] Observabilidade completa, dashboards, alertas, runbooks e status de serviços.
- [ ] Billing: catálogo, medição, custo por projeto, budgets, reservas/commitments e exportação.
- [ ] Portal, CLI, SDK, IaC, documentação e operação delegada por projeto.

Aceite: executar patch controlado com relatório e recuperação; medir uso em
workload conhecido, reconciliar sem duplicação e gerar relatório; recomendação
tem justificativa e não altera recurso sem política autorizada; operadores
investigam falhas por traces/logs/métricas.

#### `0.0.9-rc` → `0.0.9` — Production Readiness

Objetivo: comprovar maturidade e paridade funcional no escopo publicado.

- [ ] Encerrar lacunas da matriz de requisitos; justificar itens fora de escopo sem ocultá-los.
- [ ] Executar suítes de conformidade por perfil/backend e testes end-to-end em infraestrutura real.
- [ ] Executar testes de carga, soak, chaos, partição, segurança e recuperação.
- [ ] Validar upgrades/rollback, migrações de schema, backup e disaster recovery.
- [ ] Publicar limites, SLOs, RPO/RTO, compatibilidade, capabilities e known issues.
- [ ] Revisar documentação, licenças, supply chain, procedimentos de incidentes e release gates.

Aceite: 100% dos requisitos aplicáveis declarados no escopo passam nos testes
exigidos; requisitos não comprovados não são promovidos a conformes. A meta de
paridade não implica equivalência universal de escala, hardware, SLA ou
desempenho com GCE.

Marco do ciclo: Orion Cloud independente, com paridade funcional comprovada
para o escopo e perfis publicados.

## 9. Trilhas contínuas e dependências

Legenda: B = base mínima; E = evolução; V = validação e maturidade. A tabela
não indica progresso atual.

| Trilha | 0.0.1 | 0.0.2 | 0.0.3 | 0.0.4 | 0.0.5 | 0.0.6 | 0.0.7 | 0.0.8 | 0.0.9 |
|---|---|---|---|---|---|---|---|---|---|
| Microkernel e contratos | B | E | E | E | E | E | E | E | V |
| Compute | B | E | E | E | E | E | E | E | V |
| Elasticidade | B | B | E | E | E | E | E | E | V |
| Storage | B | B | E | E | E | E | E | E | V |
| Networking/LB | B | B | B | E | E | E | E | E | V |
| Placement e distribuição | B | B | E | E | E | E | E | E | V |
| IAM e segurança | B | E | E | E | E | E | E | E | V |
| Observabilidade | B | E | E | E | E | E | E | E | V |
| Billing e metering | B | B | E | E | E | E | E | E | V |
| API, CLI, SDK, IaC e portal | B | E | E | E | E | E | E | E | V |
| Testes, docs e releases | B | E | E | E | E | E | E | E | V |

Dependências críticas:
- Compute necessita de identidade, placement, volume de boot, imagem e rede básica.
- Grupos e autoscaling necessitam de compute estável, reconciliação, health checks e quotas.
- Storage regional e LB global necessitam de failure domains reais e topologia distribuída.
- Reservas e spot necessitam de accounting de capacidade e scheduler com concorrência segura.
- Billing completo depende de metering consistente desde as primeiras releases.
- Confidential VMs dependem de hardware, firmware, atestação, chaves e compatibilidade de guest.
- A conformidade deve ser validada em todas as releases, e não adiada integralmente para 0.0.9.

## 10. Distribuição e implantação

Proposta: evoluir `private-cloud` ou introduzir uma distribuição `cloud`, após
decisão em ADR (`ORI-ADR-0007`) sobre como evitar duplicidade entre perfis
existentes. A distribuição é composição de contratos, plugins, controladores e
políticas, não um fork do kernel.

| Perfil | Topologia | Validações principais |
|---|---|---|
| Single Node | Um host; desenvolvimento e laboratório | Fluxos básicos e instalação; sem promessa de HA |
| Single Zone | Vários hosts, uma zona | HA interna conforme desenho, scheduler e falha de host |
| Multi Zone | Zonas com domínios de falha independentes | Distribuição zonal, replicação e failover |
| Multi Region | Regiões com autonomia e conectividade definida | Isolamento de falhas regionais, routing global, DR e políticas de dados |

Documentar dependências, recursos mínimos, dimensionamento validado, rede de
gestão, armazenamento, certificados, backups, upgrade e limites de cada perfil.
Não exigir hardware enterprise em laboratório. Funcionalidades indisponíveis
em um perfil devem aparecer como capabilities não suportadas.

Estrutura conceitual da distribuição (adaptar ao formato real do repositório):

```text
distributions/cloud/
├── distribution.yaml
├── contracts.yaml
├── plugins.yaml
├── controllers.yaml
├── policies.yaml
└── profiles/
    ├── single-node.yaml
    ├── single-zone.yaml
    ├── multi-zone.yaml
    └── multi-region.yaml
```

## 11. Operação, segurança e resiliência

| Área | Requisito de produção |
|---|---|
| IAM | Escopos de projeto, autenticação e autorização em todos os pontos de entrada, políticas de serviço e acesso revogável |
| Metadata | Isolamento por instância e workload, proteção contra acesso indevido e tokens de curta duração |
| Agentes | Identidade individual, mTLS, rotação/revogação, comandos autorizados e updates autenticados |
| Supply chain | SBOM, assinatura de artefatos, verificação de dependências e processo de atualização de segurança |
| State store | Backups consistentes, restore testado, migrações compatíveis, ownership e proteção contra split-brain |
| Storage | Integridade de dados, fencing, criptografia, recuperação e política de retenção |
| Networking | Isolamento entre tenants, proteção de control plane, política de rotas, limites e auditoria |
| Observabilidade | Métricas de API, filas, workflows, reconciliação, scheduler e backends; logs e traces correlacionados |
| Metering | Eventos de uso deduplicados, rastreabilidade, precisão e reconciliação |
| Disaster recovery | Runbooks, restauração periódica, testes de falha e RPO/RTO por perfil |
| Releases | CI de contratos, testes E2E reais, upgrades, rollback, migrações e critérios de bloqueio |

Definir SLOs e indicadores para latência da API, tempo de provisionamento,
convergência, disponibilidade de recursos, performance de storage/rede e
recuperação. Publicar hardware, topologia e metodologia de benchmark. Metas
numéricas serão estabelecidas após baseline; não utilizar números arbitrários
como promessa comercial.

## 12. Matriz de paridade e testes

### 12.1 Inventário de referência

Usar a documentação pública do GCE como fonte de requisitos e, opcionalmente, o
Discovery Document da API Compute v1 como inventário complementar de métodos. A
consulta ao documento é somente pesquisa/versionamento, nunca dependência
operacional do Orion.

1. Fixar data, versão/revisão e hash das fontes de referência.
2. Extrair recursos, métodos e escopos (global, regional, zonal) da API v1;
   distinguir funcionalidades beta/alpha se forem incluídas.
3. Agrupar métodos em capacidades semânticas e complementar com guias de
   comportamento, limites e casos de uso.
4. Definir requisitos individuais e mapeá-los para contratos e operações
   nativos; não exigir relação 1:1 entre endpoints Google e Orion.
5. Classificar funcionalidades aplicáveis, complementares, proprietárias sem
   equivalente e fora de escopo, com justificativa revisável.
6. Registrar capacidades por perfil/backend, testes e evidências; revisar
   periodicamente diferenças da referência.

O Discovery Document não descreve todos os comportamentos, garantias ou
serviços adjacentes; sozinho, não prova cobertura funcional.

### 12.2 Estados de cobertura

| Estado | Evidência exigida |
|---|---|
| `unmapped` | Requisito identificado, ainda sem mapeamento |
| `mapped` | Semântica, domínio e responsável definidos |
| `contract-defined` | Contrato validado e testes de schema |
| `implemented` | Handler/controlador e backend implementados |
| `backend-verified` | Teste real de backend aprovado |
| `conformant` | Testes semânticos, negativos, falha e isolamento exigidos aprovados no perfil aplicável |
| `unsupported` | Requisito aplicável não atendido; permanece no denominador |
| `out-of-scope` | Exclusão explícita, aprovada, justificada e reportada separadamente |

Um recurso pode ter suporte parcial. A unidade de medição é o requisito
semântico atômico, não o número de endpoints ou plugins. Exemplo: criar
snapshot, restaurar snapshot e manter consistência multi-volume são requisitos
distintos.

### 12.3 Exemplo de matriz (não auditada)

| ID | Referência funcional | Orion (proposto) | Release | Status inicial | Aceite |
|---|---|---|---|---|---|
| CMP-001 | Criar VM | `compute.instance.create` | 0.0.2 | mapped | Boot real, IP, disco, quota |
| CMP-002 | Resize de VM | `compute.instance.resize` | 0.0.2 | mapped | Mudança de capacidade e preservação de dados |
| ELA-001 | Autohealing MIG | `compute.managedInstanceGroup` | 0.0.3 | mapped | Recuperar membro com falha |
| ELA-002 | Autoscaling | `compute.autoscaler` | 0.0.3 | mapped | Escalar sob carga e estabilizar |
| STO-001 | Snapshot e restore | `storage.snapshot` | 0.0.4 | mapped | Dados íntegros após restore |
| NET-001 | Firewall VPC | `network.firewall` | 0.0.5 | mapped | Tráfego permitido/bloqueado conforme política |
| DST-001 | Grupo regional | `compute.managedInstanceGroup` | 0.0.6 | mapped | Recuperação após perda de zona |
| ENT-001 | Reserva de capacidade | `compute.reservation` | 0.0.7 | mapped | Consumo e liberação sem dupla alocação |
| SEC-001 | Confidential VM | `compute.instance` + `SecurityProfile` | 0.0.7 | mapped | Atestação válida em hardware suportado |
| OPS-001 | Patch management | `GuestPolicy`/`PatchDeployment` | 0.0.8 | mapped | Patch autorizado e relatório |

Exemplo de registro YAML para automação, a adaptar ao schema escolhido:

```yaml
id: ELA-001
name: Autohealing de grupo gerenciado
reference:
  product: Google Compute Engine
  capability: Managed Instance Group autohealing
  source: https://docs.cloud.google.com/compute/docs/instance-groups
scope: compute-core
applicability: applicable
orion:
  contract: orion.io/compute.managedInstanceGroup
  controller: instance-groups
  targetRelease: "0.0.3"
profiles:
  single-zone:
    status: mapped
    tests:
      - e2e/mig/autohealing
    evidence: []
  multi-zone:
    status: mapped
    tests:
      - e2e/mig/zone-failure
    evidence: []
```

### 12.4 Métricas

- **Cobertura de mapeamento** = requisitos aplicáveis mapeados / requisitos aplicáveis
- **Cobertura funcional por perfil** = requisitos aplicáveis conformes / requisitos aplicáveis ao perfil
- **Cobertura global** = requisitos do escopo conformes em todos os perfis exigidos / requisitos do escopo aplicável

Publicar numerador, denominador, perfil, versão, revisão das fontes e número
de exclusões; publicar também percentual sobre o inventário total de referência.
Não excluir `unsupported` para aumentar o indicador. Se o denominador for zero,
indicar N/A. A meta de 100% se refere ao escopo aplicável publicado, não a
todos os produtos Google ou toda a infraestrutura interna do GCE.

### 12.5 CI e critérios de conclusão

- Validar schemas de contratos e manifests e consistência das referências na matriz.
- Detectar métodos novos no inventário de referência sem mapeamento; revisão
  humana das capacidades semânticas.
- Exigir **teste primeiro** e cobertura mínima de 80% (`make coverage-gate`)
  para todo código novo/alterado, conforme `AGENTS.md`.
- Exigir testes unitários, integração e E2E conforme a natureza do requisito.
- Exigir cenários de erro, autorização, isolamento, idempotência, concorrência
  e recovery quando aplicáveis.
- Verificar evidências com commit, versão do backend, hardware/perfil,
  resultado e data.
- Bloquear promoção automática a `conformant` sem evidência válida; mocks não
  contam como backend real.
- Bloquear release quando regressões violarem o baseline ou critérios da fase;
  documentar exceções de release sem marcar requisitos como conformes.
- Todos os releases seguem o gate de release (`0.0.1`+, `-rc` opcional,
  `CHANGELOG.md`, árvore limpa e evidências reais).

## 13. Organização do repositório

Estrutura adaptada às regras documentais e ao estado real do repositório:

```text
Orion/
├── README.md
├── AGENTS.md
├── docs/
│   ├── README.md                         # índice e padrão ORI-...
│   ├── plans/
│   │   └── ORI-PLAN-0005-v0.2-EL-PROD.md # este documento
│   ├── parity/
│   │   └── ORI-PARITY-0001-v0.1-EL-PROD.md # matriz versionada (a criar)
│   ├── adr/
│   │   └── ORI-ADR-0001-v0.1-EL-GOV.md   # ADRs (a criar)
│   ├── refs/
│   ├── specs/
│   └── assets/
│       ├── orion-cloud-architecture.d2/.svg
│       ├── orion-cloud-operation-flow.d2/.svg
│       ├── orion-cloud-mig-controller.d2/.svg
│       └── orion-cloud-roadmap.d2/.svg
├── contracts/specs/v1/
├── plugins/
├── distributions/
│   ├── minimal/
│   ├── minicp/
│   ├── private-cloud/
│   ├── automation/
│   └── cloud/                            # a criar
├── docs/parity/upstream/gce/compute-v1.json # referência fixada (a criar)
├── docs/parity/capabilities.yaml            # dados da matriz (a criar)
└── tests/
    ├── conformance/
    ├── e2e/
    ├── resilience/
    └── performance/
```

O arquivo `ORI-PARITY-0001` pode ser gerado a partir da matriz estruturada;
este roadmap é o documento consolidado de visão e implementação. Dados não
Markdown em `docs/parity/` não seguem o padrão de nome `ORI-...`, mas seus links
e versões devem ser rastreados no índice.

## 14. Backlog inicial

Priorizar entregas que reduzam risco arquitetural e comprovem um fluxo vertical
real antes da expansão de funcionalidades.

| Prioridade | Issue / épico | Entregável |
|---|---|---|
| P0 | `ORI-BASELINE` | Commit-base, inventário de plugins, contratos, backends e testes |
| P0 | `ORI-PARITY` | Inventário de requisitos e matriz versionada com estados e evidências |
| P0 | `ORI-ADR-SCOPE` | Escopo, perfis, critérios de paridade e limites de compatibilidade |
| P0 | `ORI-STATE` | Modelo de spec/status, escopos, ownership e gerações |
| P0 | `ORI-WORKFLOW` | Workflow durável e recuperação de falhas parciais |
| P0 | `ORI-EVENTS` | Event bridge/outbox, replay e deduplicação |
| P0 | `ORI-CONTROLLERS` | Reconciliation runtime, leases, fencing e finalizers |
| P0 | `ORI-IDENTITY` | IAM e isolamento de projetos, auditoria e agentes autenticados |
| P0 | `ORI-PLACEMENT` | Inventário, reservas atômicas de recursos e quotas |
| P1 | `ORI-E2E-VM` | VM real com imagem, disco, NIC, IP, lifecycle e limpeza |
| P1 | `ORI-DISCOVERY` | Import/discovery, drift e dependências |
| P1 | `ORI-DIST` | Perfil cloud inicial, instalação, backup e upgrade |
| P1 | `ORI-OBS` | Métricas, logs e traces de operações e metering básico |
| P1 | `ORI-IAC` | API, CLI e Terraform nativos cobrindo o fluxo vertical |

Cada issue deve incluir objetivo, contratos afetados, dependências, testes
(incluindo teste primeiro), documentação e evidências de conclusão. Os
identificadores são sugestões, não issues abertas no GitHub.

## 15. Riscos, decisões e referências

### Riscos e mitigação

| Risco | Mitigação |
|---|---|
| Kernel virar monólito de infraestrutura | Manter regras de domínio em plugins/controladores; revisão de ADRs |
| Contratos divergirem dos backends | Capability negotiation, testes de provider e semântica documentada |
| Estado inconsistente e recursos órfãos | Outbox, idempotência, sagas, reconciliação, finalizers e testes de falha |
| Split-brain e sobrealocação | Autoridade regional, quorum quando necessário, fencing e reservas atômicas |
| Isolamento multi-tenant incompleto | IAM, políticas SDN/storage, testes negativos e threat modeling |
| Escopo crescer além do IaaS | Baseline explícito de Compute e serviços complementares separados |
| Paridade enganosa de hardware/desempenho | Publicar capabilities por hardware/perfil e resultados de benchmark |
| Recursos insuficientes para multi-region | Entregas graduais e laboratório; não declarar HA sem topologia real |
| Subestimação de guest management e billing | Projetar interfaces cedo, testar segurança, integridade e reconciliação |
| Dependência de versões/licenças de terceiros | Inventário, compatibilidade, SBOM, política de atualização e revisão de licenças |

### ADRs prioritários

- `ORI-ADR-0001` — escopo e critérios de paridade funcional, sem API/provider GCP.
- `ORI-ADR-0002` — contratos públicos, internos e negociação de capabilities.
- `ORI-ADR-0003` — estado, workflows, reconciliação, idempotência e eventos.
- `ORI-ADR-0004` — autoridade regional, escopo de recursos e isolamento de falhas.
- `ORI-ADR-0005` — scheduler, alocação de capacidade, quota e reservas.
- `ORI-ADR-0006` — IAM, workload identity, metadata e identidade de agentes.
- `ORI-ADR-0007` — distribuição cloud versus extensão de private-cloud.
- `ORI-ADR-0008` — estratégia de testes, evidências e release gates.
- `ORI-ADR-0009` — arquitetura de metering, billing e reconciliação de consumo.
- `ORI-ADR-0010` — suporte de backends, hardware, licenças e política de compatibilidade.

### Referências técnicas

- Orion — repositório, arquitetura de plugins, roadmap v12 e plugins/backends.
- Google Compute Engine — documentação, REST v1 e Discovery Document (apenas
  referência de requisitos).
- libvirt, Ceph, OVN, FRRouting, Envoy, OpenBao, OpenTelemetry.

### Limitações deste plano

Este documento consolida a discussão anterior e adapta a proposta às regras do
repositório. Não houve nova auditoria completa do repositório, execução de
testes de paridade, verificação de cada contrato nem extração completa do
Discovery Document durante sua elaboração. Nomes de módulos, caminhos,
contratos, backends candidatos, ADRs e numeração devem ser confirmados contra o
commit-base. O catálogo é um ponto de partida abrangente, não uma certificação
de cobertura exaustiva. Prazos, equipe, orçamento e SLOs quantitativos
permanecem em aberto. Nenhum recurso foi implementado ou alterado por este
documento.

**Orion Cloud:** uma plataforma IaaS própria, extensível por contratos e
plugins, com paridade funcional verificável e sem dependência operacional do
Google Cloud.
