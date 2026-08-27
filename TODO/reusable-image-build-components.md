<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable image library migration and acceptance

Status: in progress

Priority: HIGH

## Motivation

The recipe-owned parent, catalog-only resolution, image build arguments,
stack format 0.2, optional inferred tags, and Ubuntu, BMC, DHCP, DPU, NAT,
NICo, and PXE library images are implemented. Their durable contracts live in
[`docs/image-layering.md`](../docs/image-layering.md),
[`docs/stack-file-specification.md`](../docs/stack-file-specification.md), and
[`library/README.md`](../library/README.md).

The cross-ISA live-acceptance slice is complete. `simple-pxe` consumes the
shared DHCP, NAT, and PXE recipes; the primary `getting-started` walkthrough
consumes the Ubuntu root plus the shared DHCP and NAT recipes. CI publishes the
amd64 and arm64 roots in parallel, then builds the BMC, DHCP, DPU, NAT, NICo,
and PXE children in a six-job matrix. Each image owns a colocated stack test
for its boot, ancestry, and functional contract. The BMC case derives a test fixture,
pairs it with the amd64 root, and proves authenticated Redfish `ForceRestart`
through the packaged virsh shim into vmd. The separate `network-stack`
composition case waits for its revision-tagged inputs, pulls them from NVCR,
and passes the live DHCP, NAT, PXE, DNS, and HTTP contracts without making
library validation part of core L0 functional acceptance. The arm64 builder and runtime use
`cortex-a72` under QEMU 10 TCG because the synthetic `max` CPU can leave AAVMF
spinning before disk boot. Ubuntu's runtime-generated `sshd-vsock.socket`
provides management transport without a duplicate socat bridge.

The accepted DPU layer is an arm64 NICo guest base containing curl, the TPM2
runtime libraries, Open vSwitch, OpenSSL, Podman, the real agent launcher
units, their HBN filesystem layout, and the independently testable NVUE and
flint QEMU shims. NICo-owned agent payloads remain OCI images. Site trust,
credentials, control-plane defaults, topology, container references, service
enablement, and product readiness remain outside the reusable layer.

The accepted BMC layer is an amd64 guest base containing Podman, the inert
`bmc-mock` launcher unit, and an independently tested Go shim that maps the
bounded virsh power subset to vm's existing AF_VSOCK protocol. The derived
deployment owns the `bmc-mock` OCI reference, hardware profile, role, instance
identity, network topology, and service enablement. Boot override, virtual
media, suspend, resume, and NMI remain outside the current power-only contract.

The accepted NICo control-plane layer is an amd64 guest with final runtime
defaults of 8 vCPUs, 16 GiB of memory, and a sparse 150 GiB disk. It installs
MicroK8s on first boot so every VM generates its own cluster CA,
administrator identity, and dqlite state; reusable artifacts contain no live
cluster credentials or NICo workloads.

The remaining work is migration and publication policy. Other examples still
contain candidate duplicate or derived recipes that must be compared by
behavior before consolidation.

That cross-ISA TCG cell protects portable development behavior; it is not the
performance target for heterogeneous labs. Architecture-specific images should
also be usable from independent catalogs on matching native hosts, with image
transfer explicit and network pairing independent from catalog ownership.

## Scope

- Inventory exact duplicate and narrowly derived example recipes, then migrate
  one independently reviewable consumer group at a time.
- Migrate NICo-local onto the shared DPU package, agent-unit, and shim boundary
  while keeping site-specific trust and topology in its derived child.
- Remove an example-local recipe only after its migrated consumer passes its
  existing validation.
- Decide which library artifacts remain build-only and which are published
  under immutable registry references.

## Non-goals

- Changing the accepted image-build CLI, parent metadata, or stack 0.2 schema
  as part of migration.
- Automatically discovering, building, or pulling missing parents.
- Hiding site trust, credentials, topology, or control-plane defaults inside
  the reusable DPU artifact.
- Treating build arguments as runtime environment or as a secret-input path.
- Making library or example acceptance a core 1.0 release gate.
- Migrating recipes that merely look similar without proving their package,
  file, service, first-boot, and guest-visible contracts are equivalent.

## CLI and data model

No new CLI or persisted data model is proposed. Migration uses the accepted
contracts:

```sh
vm image build -t library/ubuntu-26.04-amd64 \
  ./library/roots/ubuntu-26.04-amd64
vm image build -t library/dhcp ./library/dhcp
vm image layers library/dhcp
vm image build -t library/ubuntu-26.04-arm64 \
  ./library/roots/ubuntu-26.04-arm64
vm image build -t library/dpu ./library/dpu
vm image layers library/dpu
vm image build -t library/bmc ./library/bmc
vm image layers library/bmc
vm image build -t library/nico ./library/nico
vm image layers library/nico
```

Child recipes declare `local.vm_from`; the named parent must already exist in
the selected catalog. Stack 0.2 consumers use either an existing string tag or
the accepted VM-local `image.build` mapping. Plain `vm stack up` does not build
or pull, and `vm stack up --build` authorizes only the build requests present
in the stack.

Runtime topology such as DHCP, NAT, and PXE CIDRs remains in VM `env`. The DPU
base installs inert agent and shim units but has no runtime topology contract.
Packer `--arg` and stack `build.args`
remain non-secret artifact inputs. No migration may add a second source of
truth for those lifecycle inputs.

## Implementation phases

1. Compare remaining example recipes structurally and behaviorally, select one
   exact duplicate or derived group, migrate it, and run its existing checks.
2. Complete the NICo-local migration onto the shared ARM DPU layer and retain
   its live site CA, control-plane defaults, and topology in the derived child.
3. Decide immutable publication names and retention, update durable docs, then
   remove this TODO when the selected migrations and acceptance criteria are
   complete.

## Verification strategy

- `just check-ci` for parser, Packer-client, stack, diagnostics, recovery, vet,
  build, and SPDX-header coverage, plus `just test-race` for race-detector
  coverage.
- `just check-acceptance` for L0/L1 harness, shell, and checked-in stack
  validation without starting guests.
- `just test-library-all` for root ISA, layer ancestry, boot, the packaged BMC
  and DPU contracts, the first-boot MicroK8s control plane, the paired Redfish
  power path, and live DHCP/NAT/PXE/DNS/HTTP behavior when every image exists
  in the selected local catalog.
- A targeted `just test-acceptance simple-pxe` run for `simple-pxe` and every
  subsequently migrated example.
- Exact missing-parent and missing-image tests proving no implicit build, pull,
  network, or machine mutation.
- Before deleting an example-local recipe, compare its package, file, service,
  first-boot, runtime-input, and architecture contract with the proposed
  library replacement.

## Acceptance criteria

- Every selected migrated consumer retains its previous behavior and contains
  no now-unused duplicate recipe.
- The DPU capability layer packages the agent units and shims without absorbing
  live site trust, credentials, topology, or control-plane defaults.
- The BMC capability layer packages the launcher and power shim without
  absorbing a deployment's `bmc-mock` image, identity, profile, or topology.
- Build-only versus published library artifacts have an explicit immutable
  naming and retention policy.
- Durable docs describe the accepted behavior and this TODO is removed.

## Risks

- Nested arm64 TCG may exceed practical scheduled-run budgets even when the
  guest is correct.
- Increasing a timeout can conceal a boot regression unless architecture and
  readiness are observed explicitly.
- Similar Packer files may have materially different runtime or security
  behavior.
- Shared layers amplify a package, service, or first-boot defect across every
  consumer.
- Per-stack build arguments can fragment reusable images when first-boot
  configuration would suffice.
- Mutable registry tags can make examples non-reproducible.

## Unresolved decisions

- Which exact example recipe group follows `getting-started`.
- Which library artifacts are published and what immutable tag or digest
  convention examples use.
