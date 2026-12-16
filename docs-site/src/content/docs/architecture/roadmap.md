---
title: Roadmap Geral
description: Direção nativa da Orion Cloud e releases incrementais.
---

O Orion evolui como uma plataforma de infraestrutura cloud própria, usando o
Google Compute Engine apenas como referência funcional. A plataforma não
depende do Google Cloud, não consome APIs do Google e não gerencia recursos
hospedados nele.

- API, CLI (`orion`), SDK e Terraform Provider são nativos do Orion.
- Toda capacidade entra por contratos e plugins do Orion.
- Backends open source (KVM/QEMU, Ceph, ZFS, OVN/OVS, FRRouting, Envoy,
  OpenBao, Prometheus/OpenTelemetry) são integrados, não reescritos.
- Releases começam em `0.0.1` (com `-rc` opcional) e só fecham com E2E em
  infraestrutura real.

## Arquitetura-alvo

![Arquitetura-alvo da Orion Cloud](/assets/orion-cloud-architecture.svg)

## Roadmap de releases

![Roadmap geral de releases da Orion Cloud](/assets/orion-cloud-roadmap.svg)

O detalhamento completo está em
[`docs/plans/ORI-PLAN-0005-v0.1-EL-PROD.md`](https://github.com/h4k4ri/Orion/blob/main/docs/plans/ORI-PLAN-0005-v0.1-EL-PROD.md).
