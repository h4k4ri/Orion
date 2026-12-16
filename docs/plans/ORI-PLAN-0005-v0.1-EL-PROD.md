---
id: ORI-PLAN-0005
evento: PLAN
numero: "0005"
versao: v0.1
ee: EL
tc: PROD
titulo: "Roadmap Geral da Plataforma Orion Cloud"
atualizado_em: 2026-12-16
substitui: null
substituido_por: null
---

# Roadmap Geral da Plataforma Orion Cloud

> Status: rascunho em elaboração (`v0.1`, `EL`).
> Escopo: direção de produto e releases da plataforma Orion Cloud. Este plano
> complementa os planos técnicos existentes e prevalece sobre eles na direção
> de produto.

## 1. Objetivo

Transformar o Orion em uma **plataforma de infraestrutura cloud própria**, com
**paridade funcional com o Google Compute Engine (GCE) como catálogo de
referência**, usando infraestrutura física própria e tecnologias open source.

O Orion **não** depende do Google Cloud, **não** consome APIs do Google e
**não** gerencia recursos hospedados nele.

### Decisões de escopo (removidas do plano)

- **Provider GCP:** eliminado. Não há provider, plugin ou backend Google Cloud
  no roadmap; o destino é infraestrutura própria.
- **Compatibilidade com `gcloud`:** eliminada. A CLI nativa é a `orion`.
- **Camada de compatibilidade com a API REST do Google:** eliminada. A API
  pública é a API nativa do Orion (`orion-api`), com contratos e OpenAPI
  próprios.
- **Itens cancelados/reescritos:** o item 29 do `ORI-PLAN-0002` (testes com
  `gcloud`/`terraform google`) foi cancelado e os itens equivalentes de
  "Próximos passos"/README foram removidos. Testes de nuvem só existem contra
  infraestrutura Orion própria (ver seção 7).
- **Numeração v13–v21 do rascunho anterior:** descartada. As releases seguem o
  gate de release do `AGENTS.md`: começam em **`0.0.1`** (com `-rc` opcional)
  e evoluem de forma incremental.
- **O que permanece:** API, CLI, SDK e Terraform Provider **nativos do Orion**;
  toda funcionalidade nova entra por **contratos e plugins do Orion**, não por
  código específico no core ou no provider de nuvem externa.

### Relação com os planos existentes

| Documento | Papel após este roadmap |
|---|---|
| `ORI-PLAN-0001` (v11.1) | Histórico congelado; baseline do protocolo v11.1. |
| `ORI-PLAN-0002` (v12) | Plano técnico do microkernel/API v12; base arquitetural. Item 29 cancelado. |
| `ORI-PLAN-0003` (consolidação) | Plano técnico de consolidação/distribuição do control plane. |
| `ORI-PLAN-0004` (execução inicial) | Plano técnico das fases MVP/v0.1/v0.2/v1 da plataforma. |
| `ORI-PLAN-0005` (este) | **Roadmap geral de produto/releases da Orion Cloud.** |

## 2. Arquitetura-alvo

![Arquitetura-alvo da Orion Cloud](../assets/orion-cloud-architecture.svg)

Fonte editável: [`orion-cloud-architecture.d2`](../assets/orion-cloud-architecture.d2).

- **Experiência do usuário:** Portal, API nativa, CLI `orion`, SDKs e
  Terraform Provider nativo do Orion.
- **Microkernel:** Contract Registry, Plugin Registry, Service Bus, Workflow
  Engine, Event Bus, State Management, Reconciliation e Policy Enforcement.
- **Domínios nativos:** Compute, Storage, Networking, Load Balancing,
  Placement, Autoscaling, Security, Guest Manager, Observability, Image
  Service, Billing e Backup & DR.
- **Infrastructure Providers:** KVM/QEMU, Ceph, ZFS, OVN/OVS, FRRouting,
  Envoy, OpenBao, Host Agents e Guest Agents.
- **Infraestrutura física própria:** Compute Nodes, Storage Nodes e
  Network Nodes, organizados em regiões/zonas/células.

Separação obrigatória:

- **Global Control Plane:** API Gateway, Identity, Organization, Billing,
  Contract Registry, Global Resource Catalog.
- **Regional Control Plane:** Scheduler, Controllers, Network, Storage e
  reconciliação da região.
- **Data Plane:** nós/agentes que executam workloads, volumes e rede.

Uma falha no control plane não pode interromper VMs, volumes ou encaminhamento
de rede já provisionados.

## 3. Estratégia de evolução

### 3.1 Reaproveitar (base existente)

KVM, Ceph, ZFS, Network, Load Balancer, Image, Backup, Bare Metal, Billing,
Telemetry, DNS, OpenBao, Terraform e Orchestration (27 módulos de plugins,
agentes Rust e serviços de control plane já no repositório).

### 3.2 Expandir (capacidades transversais)

Placement e Scheduler, Workflow Runtime, Reconciliation, IAM e Quotas, Event
Bus, dependências de resources, multi-region/multi-zone, provider capabilities
e alta disponibilidade.

### 3.3 Introduzir (capacidades novas)

Managed Instance Groups, Autoscaler, Capacity Reservations, Spot Instances,
Dedicated Hosts, Maintenance Controller, Metadata Server, Guest Manager,
Confidential Computing, Resource Advisor, VPN e Interconnect.

Os backends não são reescritos: o Orion desenvolve API, contratos, microkernel,
scheduler, controllers, agents, portal e SDKs; hypervisor, storage, SDN,
roteamento, load balancing, secrets e observabilidade são integrados de
tecnologias open source.

## 4. Domínios funcionais

| Domínio | Foco | Referência funcional |
|---|---|---|
| Compute | VMs KVM/QEMU, lifecycle, migração, resize, flavors, templates, metadata, serial console, bare metal, hosts dedicados, spot, GPU/NUMA | Compute Engine |
| Elasticidade | Instance Groups zonais/regionais, autoscaling, autohealing, rolling updates, canary, stateful, scale-in protection | Managed Instance Groups / Autoscaler |
| Storage | Block (Ceph RBD), premium/QoS (Ceph+NVMe), local (NVMe/ZFS/LVM), snapshots, machine images, replicação e backup/DR | Persistent Disk / Hyperdisk / Snapshots |
| Networking | VPC (OVN/OVS), router (FRRouting), NAT, VPN (strongSwan), interconnect, load balancing (Envoy/OVN), DNS (PowerDNS) | VPC / Router / NAT / VPN / LB / DNS |
| Placement e capacidade | Inventário, traits, regiões/zonas, reservas, políticas de placement, spot, scheduler | Node/Placement |
| Segurança | Shielded/Confidential (UEFI/vTPM/SEV-SNP/TDX), IAM, instâncias dedicadas, acesso via SSH CA, KMS (OpenBao) | Shielded VM / Confidential VM / OS Login / KMS |
| Guest Management | Guest Agent, inventário de SO/pacotes/patches, execução de comandos, metadata server | VM Manager |
| Operação e observabilidade | Prometheus, Loki, OpenTelemetry, auditoria, health/ready, upgrade/rollback | Cloud Monitoring / Logging |
| Billing | Medição, ledger, invoices, quotas, custos por tenant/projeto | Cloud Billing |
| Advisor e DR | Recomendações via telemetria, backup e recuperação de desastre | Recommender / Backup and DR |

O catálogo detalhado de requisitos e o mapeamento de paridade ficam em
`ORI-PARITY-0001` (reservado). Tecnologias proprietárias sem equivalência
exata em open source (ex.: Titanium/TPU) serão tratadas como alternativas
funcionais conforme o hardware disponível, sem prometer desempenho idêntico.

## 5. Roadmap de releases (visual)

![Roadmap geral de releases da Orion Cloud](../assets/orion-cloud-roadmap.svg)

Fonte editável: [`orion-cloud-roadmap.d2`](../assets/orion-cloud-roadmap.d2).

Cada marco é publicado primeiro como **`X.Y.Z-rc`** e só vira versão final
**`X.Y.Z`** após o gate de saída verde. A série começa em `0.0.1`.

| Release | Foco | Entrega principal | Gate de saída (E2E real) |
|---|---|---|---|
| `0.0.1-rc` → `0.0.1` | **Cloud Foundation** | Kernel, workflow engine, controllers, reconciliação, event bus, policy enforcement, distribuição `cloud` inicial | Criar/observar/apagar um recurso via API/CLI nativa com reconciliação e auditoria em nó real; `make test` e E2E verdes |
| `0.0.2-rc` → `0.0.2` | **Compute** | VMs KVM, start/stop/reset/suspend/resume, resize, flavors predefinidos/custom, templates, metadata, serial console, deletion protection, automatic restart | Ciclo completo de VM em nó real, incluindo metadata e console; destruir e validar cleanup |
| `0.0.3-rc` → `0.0.3` | **Elastic Compute** | Managed/unmanaged instance groups, groups zonais/regionais, autoscaling (CPU/memória/métricas/agenda), autohealing, rolling updates, canary, stateful, scale-in protection | Criar grupo, provocar falha, validar autohealing, aumentar demanda e validar autoscaling e rolling update |
| `0.0.4-rc` → `0.0.4` | **Storage** | Block Ceph RBD, premium NVMe+QoS, local NVMe/ZFS/LVM, snapshots, machine images, replicação, backup/DR | Criar/anexar/snapshot/restaurar/resize de volume em storage real; validar integridade e cleanup |
| `0.0.5-rc` → `0.0.5` | **Networking** | VPC OVN/OVS, router FRRouting, NAT, VPN, interconnect, load balancing Envoy/OVN, DNS PowerDNS | Criar rede/rota/NAT VPN e LB, validar tráfego real entre VMs e conectividade externa; cleanup sem resíduos |
| `0.0.6-rc` → `0.0.6` | **Distributed Cloud** | Regiões, zonas, células, placement global, scheduler global, alta disponibilidade e continuidade com control plane indisponível | Provisionar em múltiplas células/zonas; derrubar control plane e provar que workloads ativos continuam e reconciliam ao voltar |
| `0.0.7-rc` → `0.0.7` | **Enterprise** | IAM/RBAC avançado, quotas, shielded/confidential instances, hosts dedicados, reservas, spot instances, KMS/OpenBao, gestão de acesso | Políticas de tenant/RBAC, quota e isolamento validados; instância protegida reserva/dedicada criada e destruída em hardware elegível |
| `0.0.8-rc` → `0.0.8` | **Cloud Operations** | Guest Manager/Guest Agent, metadata server completo, monitoring Prometheus, logging Loki, OpenTelemetry, advisor, billing/metering | Fluxo de guest management, métricas/logs/tracing ponta a ponta, faturamento e recomendação gerados a partir de uso real |
| `0.0.9-rc` → `0.0.9` | **Production Readiness** | Conformidade, performance, resiliência, caos, SLOs, upgrade/rollback, documentação operacional completa, pacotes e distribuição `cloud` completa | Suíte E2E/chaos/performance verde em ambiente real; upgrade/rollback validado; SLOs medidos e publicados; publicação `0.0.9-rc` → `0.0.9` |

> Depois de `0.0.9`, a promoção para `1.0.0` só ocorre quando o produto for
> formalmente declarado estável, conforme o gate de release do `AGENTS.md`.

## 6. Distribuição Orion Cloud

Será especificada em `ORI-SPEC-0003` (reservado), mantendo o microkernel
genérico e separando a composição de produto:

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

| Perfil | Finalidade |
|---|---|
| Single Node | Desenvolvimento e laboratório |
| Single Zone | Cloud de pequeno porte |
| Multi Zone | Cloud empresarial com isolamento de falhas |
| Multi Region | Provedor de nuvem distribuído |

## 7. Gate de conclusão e próximos documentos

Um release só fecha quando **todos** os critérios abaixo forem comprovados:

- Testes end-to-end em **infraestrutura real** (KVM/OVN/Ceph/ZFS/host agents),
  não apenas contratos ou handlers unitários.
- API nativa (`orion-api` + OpenAPI), CLI `orion`, SDK e Terraform Provider
  nativo exercitando o fluxo principal.
- Contratos, plugins, controllers e documentação atualizados no mesmo lote.
- Tenant/RLS, idempotência, auditoria, observabilidade e cleanup verificados.
- `CHANGELOG.md`, `docs/README.md` (índice) e docs do `docs-site` coerentes.
- Gates de código, documentação e release do `AGENTS.md` verdes.

Próximas entregas imediatas (nesta ordem):

1. `ORI-PARITY-0001` — catálogo de paridade funcional GCE ↔ Orion.
2. `ORI-SPEC-0003` — especificação da distribuição `cloud` e perfis.
3. `ORI-SPEC-0004` — controllers nativos, reconciliação e workflow runtime.
4. Implementação incremental de `0.0.1-rc` → `0.0.1`.
