# Documentação de engenharia do Orion

Este diretório guarda a documentação técnica, decisões, especificações,
planejamento e guias operacionais do Orion. A documentação publicada do site
(`docs-site/`) segue as rotas do Starlight; esta convenção vale para `docs/`.

## Padrão de nomenclatura

Todo documento versionado em `docs/` (exceto este índice e os templates em
`docs/_templates/`) DEVE seguir:

```text
ORI-<EVENTO>-<NUMERO>-v<VERSAO>-<EE>-<TC>.md
```

Exemplo: `ORI-SPEC-0001-v1.0-AP-ARQ.md`.

| Campo | Significado | Regra |
|---|---|---|
| `ORI` | Prefixo fixo do Orion | Sempre `ORI`. |
| `EVENTO` | Classe documental | Um código da tabela de eventos. |
| `NUMERO` | Identificador sequencial | Quatro dígitos, único por `EVENTO`, nunca reutilizado. |
| `VERSAO` | Versão do documento | `v<MAJOR>.<MINOR>`; ver regras de versionamento. |
| `EE` | Estado de Evolução | Um código da tabela de estados. |
| `TC` | Tipo de Conteúdo | Um código da tabela de conteúdo. |

### EVENTO — classes documentais

| Código | Uso | Diretório |
|---|---|---|
| `ADR` | Architecture Decision Record (decisão arquitetural imutável) | `docs/adr/` |
| `RFC` | Proposta aberta para discussão / pedido de comentários | `docs/rfc/` |
| `SPEC` | Especificação normativa de arquitetura, contrato, API ou distribuição | `docs/specs/` |
| `PARITY` | Catálogo/relatório de paridade funcional com referência externa (ex.: GCE) | `docs/parity/` |
| `PLAN` | Roadmap, plano de execução ou planejamento vivo | `docs/plans/` |
| `REF` | Referência técnica, catálogo ou modelo descritivo | `docs/refs/` |
| `GUIDE` | Guia de instalação, operação ou uso passo a passo | `docs/guides/` |
| `RUNBOOK` | Procedimento operacional de resposta a incidente/manutenção | `docs/runbooks/` |
| `REPORT` | Auditoria, análise de lacunas ou relatório pontual | `docs/reports/` |

### EE — Estado de Evolução

| Código | Estado | Uso |
|---|---|---|
| `EL` | Em elaboração | Rascunho ativo, ainda sem aprovação. |
| `RV` | Em revisão | Candidato a aprovação; comentários abertos. |
| `AP` | Aprovado / vigente | Normativo ou publicado para uso. |
| `CG` | Congelado | Estável; mudança exige novo documento/versão maior. |
| `OB` | Obsoleto | Não usar; deve apontar `substituido_por`. |

### TC — Tipo de Conteúdo

| Código | Tema |
|---|---|
| `ARQ` | Arquitetura, componentes, domínios e modelos. |
| `API` | API pública, contratos, protocolos e eventos. |
| `PROD` | Produto, requisitos, paridade funcional e roadmap. |
| `OPS` | Instalação, operação, configuração e manutenção. |
| `SEG` | Segurança, identidade, políticas e isolamento. |
| `DAD` | Dados, persistência, migrações e consistência. |
| `GOV` | Processos, convenções e governança documental. |

## Regras de versionamento e ciclo de vida

- `v0.x`: documento ainda não aprovado (`EL` ou `RV`).
- `v1.0` em diante: primeira versão aprovada (`AP`).
- Incremento **MINOR**: mudança compatível, correção ou ampliação que não
  invalida o que já foi aprovado.
- Incremento **MAJOR**: mudança incompatível de escopo, contrato, arquitetura
  ou substituição de decisão.
- O `id` (`ORI-<EVENTO>-<NUMERO>`) é imutável e nunca muda de dono ou
  significado. Para substituir um documento, crie o próximo `NUMERO` do mesmo
  `EVENTO` (ou de outro, se a classe mudar) e registre `substitui` /
  `substituido_por`.
- O nome do arquivo reflete a versão vigente; ao promover versão, renomeie o
  arquivo e atualize os links e este índice no mesmo lote.
- Documentos `OB` permanecem no diretório apenas como histórico e não devem
  receber novos links operacionais.

## Cabeçalho obrigatório

Todo documento nomeado pelo padrão DEVE começar com o bloco YAML:

```yaml
---
id: ORI-SPEC-0001
evento: SPEC
numero: "0001"
versao: v1.0
ee: AP
tc: ARQ
titulo: "Título humano do documento"
atualizado_em: 2026-12-16
substitui: null
substituido_por: null
---
```

Use o template em [`_templates/ORI-TEMPLATE-0000-v0.1-EL-GOV.md`](_templates/ORI-TEMPLATE-0000-v0.1-EL-GOV.md).

## Estrutura

```text
docs/
├── README.md
├── _templates/
├── adr/
├── rfc/
├── specs/
├── parity/
├── plans/
├── refs/
├── guides/
├── runbooks/
└── reports/
```

## Índice de documentos

| ID | Título | Versão | EE | TC | Arquivo |
|---|---|---|---|---|---|
| `ORI-PLAN-0001` | Orion Implementation Roadmap v11.1 | v11.1 | CG | ARQ | [`plans/ORI-PLAN-0001-v11.1-CG-ARQ.md`](plans/ORI-PLAN-0001-v11.1-CG-ARQ.md) |
| `ORI-PLAN-0002` | Orion — Implementation Roadmap v12 | v12.0 | EL | ARQ | [`plans/ORI-PLAN-0002-v12.0-EL-ARQ.md`](plans/ORI-PLAN-0002-v12.0-EL-ARQ.md) |
| `ORI-PLAN-0003` | Orion — Plano de Consolidação Arquitetural | v1.0 | EL | ARQ | [`plans/ORI-PLAN-0003-v1.0-EL-ARQ.md`](plans/ORI-PLAN-0003-v1.0-EL-ARQ.md) |
| `ORI-PLAN-0004` | Plano de Execução Inicial | v1.0 | EL | ARQ | [`plans/ORI-PLAN-0004-v1.0-EL-ARQ.md`](plans/ORI-PLAN-0004-v1.0-EL-ARQ.md) |
| `ORI-PLAN-0005` | Orion Cloud — Roadmap de paridade funcional com o GCE | v0.2 | EL | PROD | [`plans/ORI-PLAN-0005-v0.2-EL-PROD.md`](plans/ORI-PLAN-0005-v0.2-EL-PROD.md) |
| `ORI-SPEC-0001` | Modelo de integração Orion ↔ minicp | v1.0 | AP | ARQ | [`specs/ORI-SPEC-0001-v1.0-AP-ARQ.md`](specs/ORI-SPEC-0001-v1.0-AP-ARQ.md) |
| `ORI-SPEC-0002` | Orion Plugin System | v12.0 | CG | ARQ | [`specs/ORI-SPEC-0002-v12.0-CG-ARQ.md`](specs/ORI-SPEC-0002-v12.0-CG-ARQ.md) |
| `ORI-REF-0001` | Orion NATS subject catalog | v1.0 | AP | API | [`refs/ORI-REF-0001-v1.0-AP-API.md`](refs/ORI-REF-0001-v1.0-AP-API.md) |
| `ORI-REF-0002` | OpenStack Service Model Reference | v1.0 | AP | ARQ | [`refs/ORI-REF-0002-v1.0-AP-ARQ.md`](refs/ORI-REF-0002-v1.0-AP-ARQ.md) |
| `ORI-REF-0003` | Orion plugin manager | v1.0 | AP | OPS | [`refs/ORI-REF-0003-v1.0-AP-OPS.md`](refs/ORI-REF-0003-v1.0-AP-OPS.md) |
| `ORI-REF-0004` | Plugins com backends reais | v1.0 | AP | OPS | [`refs/ORI-REF-0004-v1.0-AP-OPS.md`](refs/ORI-REF-0004-v1.0-AP-OPS.md) |
| `ORI-GUIDE-0001` | Orion em Duas VMs | v1.0 | AP | OPS | [`guides/ORI-GUIDE-0001-v1.0-AP-OPS.md`](guides/ORI-GUIDE-0001-v1.0-AP-OPS.md) |
| `ORI-REPORT-0001` | OpenStack gap closure | v1.0 | AP | ARQ | [`reports/ORI-REPORT-0001-v1.0-AP-ARQ.md`](reports/ORI-REPORT-0001-v1.0-AP-ARQ.md) |

## Reservas para a iniciativa Orion Cloud

Os próximos documentos previstos no plano de paridade funcional com o GCE
devem usar estes identificadores (ainda não criados):

| ID reservado | Título previsto | EVENTO/TC |
|---|---|---|
| `ORI-PARITY-0001` | Catálogo de paridade funcional GCE ↔ Orion | `PARITY` / `PROD` |
| `ORI-SPEC-0003` | Distribuição `cloud` e perfis de implantação | `SPEC` / `ARQ` |
| `ORI-SPEC-0004` | Controladores nativos e reconciliação | `SPEC` / `ARQ` |
| `ORI-RFC-0001` | Propostas de evolução da plataforma | `RFC` / `ARQ` |

Próximos números livres: `ADR-0001`, `RFC-0001`, `SPEC-0003`, `PARITY-0001`,
`PLAN-0006`, `REF-0005`, `GUIDE-0002`, `RUNBOOK-0001`, `REPORT-0002`.

## Migração dos nomes anteriores

| Nome anterior | Documento atual |
|---|---|
| `docs/IMPLEMENTATION_ROADMAP_v11.1.md` | `docs/plans/ORI-PLAN-0001-v11.1-CG-ARQ.md` |
| `docs/IMPLEMENTATION_ROADMAP_v12.md` | `docs/plans/ORI-PLAN-0002-v12.0-EL-ARQ.md` |
| `docs/architecture-roadmap.md` | `docs/plans/ORI-PLAN-0003-v1.0-EL-ARQ.md` |
| `docs/execution-plan.md` | `docs/plans/ORI-PLAN-0004-v1.0-EL-ARQ.md` |
| `docs/minicp-integration-model.md` | `docs/specs/ORI-SPEC-0001-v1.0-AP-ARQ.md` |
| `docs/plugin-system-architecture.md` | `docs/specs/ORI-SPEC-0002-v12.0-CG-ARQ.md` |
| `docs/nats-subjects.md` | `docs/refs/ORI-REF-0001-v1.0-AP-API.md` |
| `docs/openstack-gap-closure.md` | `docs/reports/ORI-REPORT-0001-v1.0-AP-ARQ.md` |
| `docs/openstack-service-model.md` | `docs/refs/ORI-REF-0002-v1.0-AP-ARQ.md` |
| `docs/plugin-manager.md` | `docs/refs/ORI-REF-0003-v1.0-AP-OPS.md` |
| `docs/plugins-real-backends.md` | `docs/refs/ORI-REF-0004-v1.0-AP-OPS.md` |
| `docs/two-vm-install.md` | `docs/guides/ORI-GUIDE-0001-v1.0-AP-OPS.md` |
