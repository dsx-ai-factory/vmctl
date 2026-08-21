# Roadmap

This directory contains agreed work that is not yet implemented and accepted.
Each linked plan remains the detailed source for scope, behavior, verification,
risks, and unresolved decisions. This index is the concise source for current
status, priority, dependencies, and the next decision.

Completed work does not remain in this index. Its lasting behavior and
verification requirements belong in the relevant contract under `docs/`.

## Vocabulary

Statuses:

- `proposed`: the problem is recorded, but scope or key decisions are not yet
  approved for implementation;
- `planned`: scope is approved, but implementation has not started;
- `in progress`: implementation or acceptance work has started; and
- `blocked`: no meaningful progress can continue until the named decision,
  authorization, environment, or external dependency changes.

Priorities:

- `HIGH`: current or next work that closes an active project, removes a major
  risk, or unblocks several other plans;
- `MEDIUM`: valuable sequenced work with a known purpose but no immediate
  commitment; and
- `LOW`: opportunistic or strategic work that should not displace higher
  priorities without an explicit decision.

## Active roadmap

| Plan | Status | Priority | Dependencies or overlap | Next decision |
| --- | --- | --- | --- | --- |
| [Automated live acceptance](automated-live-acceptance.md) | planned | HIGH | Vmd runtime daemon; multi-host capacity; QEMU software emulation for the TCG tier | Select the runner and define the first fast and privileged suites. |
| [Dynamic machine network attachments](dynamic-network-attachments.md) | in progress | HIGH | Vmd runtime daemon; automated live acceptance; persistent-storage PCI topology | Finish current live evidence, then define daemon-owned live device reconciliation. |
| [Redacted diagnostic bundles](diagnostic-bundles.md) | planned | MEDIUM | Vmd runtime daemon; automated live acceptance | Choose the archive format and privileged-collector boundary. |
| [External-tool client isolation](external-tool-client-isolation.md) | in progress | HIGH | Vmd runtime daemon; focused live acceptance | Finish the accepted direct-QEMU adapter boundaries and daemon worker ownership. |
| [Native BMC power requests through vmd](vmd-runtime-daemon.md) | in progress | HIGH | External-tool isolation; dynamic attachments; automated acceptance; state backup; releases | Define crash-idempotent power phases and independent QEMU/network supervision, then run live reboot acceptance. |
| [Wait for machine readiness](machine-wait.md) | planned | MEDIUM | Existing probe and observation contracts | Decide the late cloud-init observation contract. |
| [QEMU software-emulation mode](qemu-software-emulation.md) | proposed | MEDIUM | Vmd runtime daemon; automated live acceptance | Decide how accelerator selection is represented in daemon-owned runtime capabilities. |
| [Releases and compatibility policy](release-and-compatibility.md) | planned | HIGH | Vmd runtime daemon; state backup; automated acceptance | Select the license and first stable public surfaces. |
| [Reusable guest-image build components](reusable-image-build-components.md) | planned | LOW | Stable image-build and release contracts | Choose whether the first prototype is a VM feature or repository authoring aid. |
| [Shared stack network references](shared-network-reference-counting.md) | proposed | MEDIUM | Stable stack deployment identity | Select the durable owner/reference identity model. |
| [Stack configuration inputs and diagnostics](stack-config-inputs-and-diagnostics.md) | in progress | HIGH | Canonical path and diagnostic contracts | Define source-location retention and deterministic aggregate errors. |
| [State backup and restore](state-backup-and-restore.md) | planned | HIGH | Vmd runtime daemon; release and upgrade policy | Define archive inclusion, daemon quiescing, secret handling, and atomic restore. |
| [Persistent storage and bind mounts](storage-and-bind-mounts.md) | planned | MEDIUM | Vmd runtime daemon; block topology; `virtiofsd`; stack ownership | Decide whether block volumes and bind mounts become separate deliverables. |

## Maintenance

Update this index in the same logical change whenever a plan is added, removed,
renamed, reprioritized, changes status, gains or loses a dependency, or reaches
a new next decision. The plan and index must agree. When work is accepted,
move lasting behavior to `docs/`, record its verification in tests and the
relevant durable contract, remove the plan, and remove its index row.
