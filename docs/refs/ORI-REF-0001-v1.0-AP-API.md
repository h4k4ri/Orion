---
id: ORI-REF-0001
evento: REF
numero: "0001"
versao: v1.0
ee: AP
tc: API
titulo: "Orion NATS subject catalog"
atualizado_em: 2026-12-16
---

# Orion NATS subject catalog

Subjects are versioned and use the form `orion.<kind>.<domain>.<resource>.<action>.v1`.

| Kind | Subject | Owner |
|---|---|---|
| command | `orion.command.compute.instance.create.v1` | orion-compute |
| command | `orion.command.compute.instance.destroy.v1` | orion-compute |
| command | `orion.command.network.port.create.v1` | orion-network |
| command | `orion.command.volume.volume.create.v1` | orion-volume |
| event | `orion.event.compute.instance.created.v1` | orion-compute |
| event | `orion.event.compute.instance.failed.v1` | orion-compute |
| event | `orion.event.network.port.created.v1` | orion-network |
| event | `orion.event.volume.volume.created.v1` | orion-volume |
| event | `orion.event.resource.created.v1` | orion-core (kernel) |
| event | `orion.event.resource.updated.v1` | orion-core (kernel) |
| event | `orion.event.resource.deleted.v1` | orion-core (kernel) |
| event | `orion.event.operation.completed.v1` | orion-core (kernel) |
| desired | `orion.desired.compute.<host>.v1` | orion-compute |
| desired | `orion.desired.volume.<cell>.v1` | orion-volume |
| dead letter | `orion.dlq.<domain>.<resource>.<action>.v1` | owning consumer |

Kernel event subjects are derived, not hand-written: `core/events.SubjectFor`
strips the `orion.io/` prefix from the event kind and wraps the remainder as
`orion.event.<rest>.v1` (for example `orion.io/resource.created` →
`orion.event.resource.created.v1`, `orion.io/operation.completed` →
`orion.event.operation.completed.v1`). Contract events outside the official
namespace follow the same derivation when they are published — billing events
such as `orion.io/usage.recorded` become `orion.event.usage.recorded.v1`.

Breaking changes create a `v2` subject; tags are never reused.
