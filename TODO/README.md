<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Roadmap

This directory contains agreed work that is not yet implemented and accepted.
Each linked plan remains the detailed source for scope, behavior, verification,
risks, and unresolved decisions. This index is the concise source for current
status, priority, dependencies, and the next decision.

Completed work does not remain in this index. Its lasting behavior and
verification requirements belong in the relevant contract under `docs/`.

The source reports `1.0.0`, but release preparation is still active. Do not
interpret that source version as a published compatibility promise or create a
release tag until the release row's acceptance criteria are satisfied.
Roadmap priority is not a release gate: only the release plan identifies core
1.0 gates. NICo and every other example are consumers of the tool and never
block the core release.

Roadmap work follows the accepted [lab model](../docs/lab-model.md): a lab is
the operator-facing environment, while projects, stacks, state, and placement
remain host-local. A plan must explicitly justify any future distributed
control plane instead of treating the word “lab” as one already exists.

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
| [Automated live acceptance](automated-live-acceptance.md) | in progress | HIGH | Nested KVM; NVCR L1 images; diagnostic bundles; heterogeneous native-host capacity; cross-ISA TCG tier | Define how mixed L2 ISA and acceleration observations extend the result schema, then add the explicit native-arm64 KVM cell; manifests remain non-gating evidence. |
| [Crash-safe BMC power operations](bmc-power-operation-durability.md) | in progress | HIGH | Runtime process supervision; automated live acceptance; releases | Define versioned request identity, retention, and action-specific recovery phases. |
| [Runtime NIC reconciliation and live acceptance](dynamic-network-attachments.md) | in progress | HIGH | Automated live acceptance; persistent-storage PCI topology | Select the machine-scoped recovery command and minimum QMP observation contract. |
| [Redacted diagnostic bundles](diagnostic-bundles.md) | planned | MEDIUM | Runtime process supervision; automated live acceptance | Choose the archive format and privileged-collector boundary. |
| [Wait for machine readiness](machine-wait.md) | planned | MEDIUM | Existing probe and observation contracts | Decide the late cloud-init observation contract. |
| [Mutation actions and recovery matrix](mutation-sdk-and-recovery-matrix.md) | in progress | HIGH | Operations and recovery; automated live acceptance; BMC operation durability; runtime NIC reconciliation | Register the remaining mutating CLI scenarios and define canonical dry-client oracles without expanding the production action API. |
| [Managed network links](network-links.md) | in progress | HIGH | Network exports; runtime NIC reconciliation; overlap with shared stack network references | Run multi-MAC live namespace acceptance on a host that permits user namespaces or supplies `CAP_NET_ADMIN`. |
| [NICo lab adapter source ownership](nico-lab-adapter-ownership.md) | blocked | MEDIUM | External source owner; NICo example maintenance | Choose the owning repository before the next clean example rebuild; this work never gates the core vm release. |
| [Releases and compatibility policy](release-and-compatibility.md) | in progress | HIGH | Core compatibility policy; build provenance; release artifacts; required CI | Qualify one exact prerelease revision in a clean capability-faithful amd64 host or VM, smoke-test arm64 when available, then decide whether to cut `v1.0.0`. |
| [Reusable image library migration and acceptance](reusable-image-build-components.md) | in progress | HIGH | QCOW image layering; stack format compatibility; automated live acceptance; example acceptance | Select the next exact duplicate example group to migrate, then decide the generic DPU capability boundary and immutable publication policy. |
| [Shared stack network references](shared-network-reference-counting.md) | proposed | MEDIUM | Stable stack deployment identity | Select the durable owner/reference identity model. |
| [Runtime process supervision](runtime-process-supervision.md) | proposed | HIGH | Automated live acceptance; release compatibility | Select transient user-service versus scope semantics and the logout/lingering/reboot matrix. |
| [Stack source diagnostics and portable paths](stack-config-inputs-and-diagnostics.md) | in progress | HIGH | Canonical path and diagnostic contracts; persistent-storage path inputs | Define source-span retention and deterministic aggregate errors. |
| [Stack format 0.3 managed network links](stack-format-0.3-network-links.md) | proposed | HIGH | Managed network links; stack compatibility; overlap with shared stack network references | Approve the exact `version: "0.3"` and `networks.<name>.link.interface` grammar and migration behavior. |
| [Foreground stack serving](stack-serve.md) | proposed | HIGH | Stack format 0.3 links; managed network links; overlap with runtime process supervision and daemon BMC ownership | Approve signal, startup-failure, serve-claim, command-only, and cleanup semantics. |
| [Persistent storage and bind mounts](storage-and-bind-mounts.md) | planned | MEDIUM | Runtime process supervision; block topology; `virtiofsd`; stack ownership | Decide whether block volumes and bind mounts become separate deliverables. |

## Maintenance

Update this index in the same logical change whenever a plan is added, removed,
renamed, reprioritized, changes status, gains or loses a dependency, or reaches
a new next decision. The plan and index must agree. When work is accepted,
move lasting behavior to `docs/`, record its verification in tests and the
relevant durable contract, remove the plan, and remove its index row.
