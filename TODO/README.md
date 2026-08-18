# Roadmap

This directory contains agreed work that is not yet implemented and accepted.
Each linked plan remains the detailed source for scope, behavior, verification,
risks, and unresolved decisions. This index is the concise source for current
status, priority, dependencies, and the next decision.

Completed work does not remain in this index. Its lasting contract belongs in
`docs/`, and its verification evidence belongs in
[`docs/implementation-status.md`](../docs/implementation-status.md).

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
| [Automated live acceptance](automated-live-acceptance.md) | planned | HIGH | Multi-host capacity; QEMU software emulation for the TCG tier | Select the runner and define the first fast and privileged suites. |
| [Compatibility-path consolidation](compatibility-path-consolidation.md) | planned | HIGH | Release and compatibility policy | Decide which prerelease formats and aliases are public commitments. |
| [Redacted diagnostic bundles](diagnostic-bundles.md) | planned | MEDIUM | Automated live acceptance | Choose the archive format and privileged-collector boundary. |
| [External-tool client isolation](external-tool-client-isolation.md) | in progress | HIGH | Focused live acceptance | Revisit the remaining command-integration and live-acceptance boundary. |
| [Image size in listings](image-list-size.md) | planned | LOW | None | Choose IEC formatting and column placement. |
| [Kubernetes VMOperator](kubernetes-vm-operator.md) | proposed | LOW | Release policy; shared-network references; image distribution; storage | Select the first product shape before approving implementation. |
| [Wait for machine readiness](machine-wait.md) | planned | MEDIUM | Existing probe and observation contracts | Decide the late cloud-init observation contract. |
| [QEMU software-emulation mode](qemu-software-emulation.md) | proposed | MEDIUM | Automated live acceptance | Choose the persisted accelerator vocabulary and x86_64 TCG CPU model. |
| [Releases and compatibility policy](release-and-compatibility.md) | planned | HIGH | Compatibility inventory; state backup; automated acceptance | Select the license and first stable public surfaces. |
| [Reusable guest-image build components](reusable-image-build-components.md) | planned | LOW | Stable image-build and release contracts | Choose whether the first prototype is a VM feature or repository authoring aid. |
| [Shared stack network references](shared-network-reference-counting.md) | proposed | MEDIUM | Stable stack deployment identity | Select the durable owner/reference identity model. |
| [Stack configuration inputs and diagnostics](stack-config-inputs-and-diagnostics.md) | in progress | HIGH | Canonical path and diagnostic contracts | Define source-location retention and deterministic aggregate errors. |
| [State backup and restore](state-backup-and-restore.md) | planned | HIGH | Release and upgrade policy | Define archive inclusion, secret handling, and atomic restore. |
| [Persistent storage and bind mounts](storage-and-bind-mounts.md) | planned | MEDIUM | QEMU block topology; `virtiofsd`; stack ownership | Decide whether block volumes and bind mounts become separate deliverables. |

## Maintenance

Update this index in the same logical change whenever a plan is added, removed,
renamed, reprioritized, changes status, gains or loses a dependency, or reaches
a new next decision. The plan and index must agree. When work is accepted,
move lasting behavior to `docs/`, record its verification in implementation
status, remove the plan, and remove its index row.
