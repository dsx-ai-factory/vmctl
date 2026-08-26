<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable image library migration and acceptance

Status: in progress

Priority: HIGH

## Motivation

The recipe-owned parent, catalog-only resolution, image build arguments,
stack format 0.2, optional inferred tags, and initial Ubuntu/DHCP/NAT/PXE
library are implemented. Their durable contracts live in
[`docs/image-layering.md`](../docs/image-layering.md),
[`docs/stack-file-specification.md`](../docs/stack-file-specification.md), and
[`library/README.md`](../library/README.md).

The cross-ISA live-acceptance slice is complete. `simple-pxe` consumes the
shared DHCP, NAT, and PXE recipes; the primary `getting-started` walkthrough
consumes the Ubuntu root plus the shared DHCP and NAT recipes. CI publishes the
amd64 root first, then builds the arm64 root and the DHCP, NAT, and PXE children
in a four-job matrix. The combined `library-images` L1 case waits for all five
revision-tagged publications, pulls them from NVCR, boots both roots, verifies
capability ancestry, and passes its live DHCP, NAT, PXE, DNS, and HTTP
contracts. The arm64 builder and runtime use `cortex-a72` under QEMU 10 TCG
because the synthetic `max` CPU can leave AAVMF spinning before disk boot.
Ubuntu's runtime-generated `sshd-vsock.socket` provides management transport
without a duplicate socat bridge.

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
- Add a reusable DPU capability image only after its stable package, service,
  ISA, firmware, and simulation boundary is explicit.
- Remove an example-local recipe only after its migrated consumer passes its
  existing validation.
- Decide which library artifacts remain build-only and which are published
  under immutable registry references.

## Non-goals

- Changing the accepted image-build CLI, parent metadata, or stack 0.2 schema
  as part of migration.
- Automatically discovering, building, or pulling missing parents.
- Hiding example-specific behavior inside a generic capability image.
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
```

Child recipes declare `local.vm_from`; the named parent must already exist in
the selected catalog. Stack 0.2 consumers use either an existing string tag or
the accepted VM-local `image.build` mapping. Plain `vm stack up` does not build
or pull, and `vm stack up --build` authorizes only the build requests present
in the stack.

Runtime topology such as DHCP, NAT, and PXE CIDRs remains in VM `env`. Packer
`--arg` and stack `build.args` remain non-secret artifact inputs. No migration
may add a second source of truth for those lifecycle inputs.

## Implementation phases

1. Compare remaining example recipes structurally and behaviorally, select one
   exact duplicate or derived group, migrate it, and run its existing checks.
2. Define the DPU capability boundary before adding a shared ARM image; keep
   NICo-specific hardware simulation and external source ownership outside the
   generic layer.
3. Decide immutable publication names and retention, update durable docs, then
   remove this TODO when the selected migrations and acceptance criteria are
   complete.

## Verification strategy

- `just check-ci` for parser, Packer-client, stack, diagnostics, recovery, race,
  vet, build, and SPDX-header coverage.
- `just check-l1` for launcher, shell, and checked-in stack validation without
  starting L1 guests.
- `just test-library-full` for root ISA, layer ancestry, boot, and live
  DHCP/NAT/PXE/DNS/HTTP behavior.
- A targeted `just test-full` selection for `simple-pxe` and every subsequently
  migrated example.
- Exact missing-parent and missing-image tests proving no implicit build, pull,
  network, or machine mutation.
- Before deleting an example-local recipe, compare its package, file, service,
  first-boot, runtime-input, and architecture contract with the proposed
  library replacement.

## Acceptance criteria

- Every selected migrated consumer retains its previous behavior and contains
  no now-unused duplicate recipe.
- A future DPU capability layer has a documented generic boundary and does not
  absorb NICo-specific mock behavior.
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
- Which stable DPU prerequisites belong in a generic library image rather than
  the NICo example or its external shim product.
- Which library artifacts are published and what immutable tag or digest
  convention examples use.
