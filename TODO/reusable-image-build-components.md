<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Image recipes, build inputs, and reusable image library

Status: in progress

Priority: HIGH

## Motivation

The repository's image and stack surfaces currently mix artifact construction
with runtime deployment. Stack `images:` entries map catalog tags to Packer
directories so `vm stack build` and `vm stack up --build` can manufacture
images while interpreting a runtime topology. At the same time, the Packer
recipes do not record their own parent image, so the `--from` relationship must
be supplied by a caller that does not own the recipe.

The checked-in examples amplify both problems. Seventeen Packer templates
independently start from the same Ubuntu release families, DHCP and PXE recipes
are duplicated exactly, and NAT, BMC, DPU, vsock-to-SSH, package-install, and
machine-cleanup behavior is repeated with small variations. The example stacks
therefore contain image-manufacturing declarations while their image
directories repeat infrastructure that could be built and transferred once.

The intended direction is a repository-level `library/` of ordinary managed
images. A Packer recipe owns its direct parent declaration, builds and pulls
remain explicit operations, and a stack primarily describes machines and
networks that consume existing catalog images. Before removing the current
stack `images:` block, the project must decide whether a VM may alternatively
contain a local image-build request with typed build arguments. That decision
must be made as an explicit stack-format revision rather than inferred during
implementation.

For heterogeneous labs, architecture-specific images should also be usable
from independent catalogs on matching native hosts, with image transfer
explicit and network pairing independent from catalog ownership.

## Scope

- Define reserved, inspectable Packer metadata for the recipe's direct parent
  image.
- Resolve a declared parent only from the local managed image catalog; never
  search for, recursively build, or automatically pull a missing parent.
- Retain explicit root and child build order under the caller's control.
- Keep recipes portable to architecture-matched hosts without assuming one
  shared catalog or embedding host placement into stack YAML.
- Add a repeatable, typed build-argument surface to the image-build CLI and
  pass it through the Packer client without shell interpolation.
- Define exact missing-image and missing-parent diagnostics with build/pull
  guidance.
- Create a root-level `library/` containing reusable Ubuntu roots and narrowly
  scoped DHCP, NAT, PXE, and DPU capability images.
- Move reusable packages, files, services, and first-boot behavior into library
  images while keeping example-specific topology and validation in examples.
- Decide the next stack format and whether it is runtime-only or permits a
  VM-local `image.build` request with `path` and `args`.
- Remove the top-level stack `images:` block from the selected new format.
- Define migration and compatibility behavior for existing format-0.1 stacks,
  `vm stack build`, and `vm stack up --build`.
- Keep normalized stack output, validation, documentation, examples, and tests
  synchronized with the approved stack shape.

## Non-goals

- Automatically finding a parent recipe from an image name.
- Automatically building or pulling a missing parent or final stack image.
- Adding a general-purpose configuration-management or image-component
  framework.
- Hiding packages, services, listeners, files, or security-sensitive behavior
  from the Packer recipe that selects them.
- Treating build arguments and first-boot/runtime environment variables as the
  same lifecycle input.
- Allowing plaintext secrets to enter image provenance, diagnostics, process
  arguments, normalized stack output, or durable state.
- Making examples or the image library part of the core 1.0 release gate.
- Supporting multiple parents for one QCOW child layer.

## Proposed image recipe contract

A child Packer entrypoint declares its direct managed parent through one
reserved local:

```hcl
locals {
  vm_from = "library/ubuntu-26.04-amd64"
}

variable "vm_parent_url" {
  type = string
}

variable "vm_parent_checksum" {
  type = string
}

variable "vm_parent_virtual_size_bytes" {
  type = string
}

source "qemu" "dhcp" {
  iso_url          = var.vm_parent_url
  iso_checksum     = var.vm_parent_checksum
  disk_image       = true
  format           = "qcow2"
  use_backing_file = true
  skip_compaction  = true
}
```

A scratch/root recipe omits `local.vm_from`. The local is intrinsic recipe
metadata: it names an image, not a filesystem path, registry, or fallback build
directory. `vm` asks the Packer client to inspect the entrypoint and returns a
typed recipe description before invoking the build.

The direct build contract is:

```sh
vm image build -t library/ubuntu-26.04-amd64 \
  ./library/roots/ubuntu-26.04-amd64
vm image build -t library/dhcp ./library/dhcp
```

`vm build` is the existing spelling. Whether it remains the canonical command,
becomes an alias for `vm image build`, or is deprecated is part of the CLI
compatibility decision. Neither spelling recursively builds the parent.

When the DHCP parent is absent, the build stops before Packer mutation with a
diagnostic shaped like:

```text
image recipe parent is unavailable
  child image: library/dhcp
  parent image: library/ubuntu-26.04-amd64
  hint: build or pull the parent into this local image catalog, then retry
```

An explicit CLI `--from` remains useful for a generic recipe that omits
`local.vm_from`. Supplying `--from` for a recipe that already declares
`local.vm_from` should fail rather than create two competing sources of truth.

## Proposed build arguments

The candidate CLI accepts repeatable string arguments:

```sh
vm image build -t site/dhcp \
  --arg DHCP_CIDR=10.77.0.0/24 \
  --arg DHCP_ROUTER=10.77.0.1 \
  ./library/dhcp
```

The initial contract should map each argument directly to the equally named
Packer input variable. Names must use a documented portable identifier syntax;
malformed names, empty names, and duplicate keys should be rejected before
Packer starts. Argument order must not affect the semantic request. The typed
Packer client receives a map and remains the only layer that translates values
to `PKR_VAR_*` environment entries.

Build arguments are not automatically runtime environment values. They are
inputs to artifact construction and may change allocated disk content and the
resulting image hash. The stack-design checkpoint must decide which non-secret
arguments are recorded for reproducibility, how secret-capable inputs are
excluded or represented, and whether a DHCP range is better modeled as an
immutable build input or a first-boot `env` value when one library image should
serve multiple stacks.

## Accepted stack format

The agreed baseline removes the top-level `images:` block. The smallest format
is runtime-only:

```yaml
version: "0.2"
name: simple-pxe

vms:
  dhcp:
    image: library/dhcp
    env:
      DHCP_CIDR: {value: 10.77.0.0/24}
```

`vm stack up` resolves every referenced image before creating a network or
machine. It reports all missing images together and tells the operator to build
or pull them. It never attempts to discover their source directories.

Format 0.2 also permits a VM-local build request:

```yaml
version: "0.2"
name: simple-pxe

vms:
  dhcp:
    image:
      tag: library/dhcp
      build:
        path: ../../library/dhcp
        args:
          RELEASE: "26.04"
```

`tag` is optional and normalizes to `<stack-name>/<VM-key>`. Reuse requires the
same explicit tag and an identical path/argument map; conflicts fail
validation. `vm stack build` builds each unique definition once. Plain 0.2
`stack up` never invokes Packer, while `stack up --build` is the explicit build
authorization. String-form images are always prebuilt catalog references.
Missing references are aggregated before runtime reconciliation or stack
resource mutation. Format 0.1 remains unchanged throughout 1.x.

## Proposed library layout

```text
library/
  roots/
    ubuntu-26.04-amd64/
    ubuntu-26.04-arm64/
  dhcp/
  nat/
  pxe/
  dpu-arm64/
```

Roots own only the OS bootstrap and stable build access needed by child
recipes. Capability images own reusable packages and behavior:

- `library/dhcp` owns dnsmasq and validated DHCP configuration inputs.
- `library/nat` owns forwarding, nftables, and validated interface/CIDR inputs.
- `library/pxe` owns the shared HTTP/TFTP/PXE service behavior.
- `library/dpu-arm64` owns stable OVS, Podman, TPM, and DPU prerequisites.

Example-specific children remain appropriate when an example adds behavior
that should not become a generic library contract. Empty PXE installation
targets remain scratch disks rather than inheriting an operating-system layer.

## Implementation phases

1. Accept this roadmap and retain the current stack behavior while the image
   recipe boundary is implemented.
2. Add typed Packer inspection, `local.vm_from` validation, explicit catalog
   parent resolution, conflict diagnostics for CLI `--from`, and unit/dry-run
   tests. Do not add parent source discovery or recursive builds.
3. Design and implement the repeatable CLI build-argument surface, including
   validation and redaction. Decide durable provenance before permitting build
   arguments in stack configuration.
4. Prototype the Ubuntu roots plus DHCP, NAT, and PXE library images through
   explicit build commands and verify their layer chains and guest behavior.
5. Completed: approve the exact `0.2` image union, optional tag inference,
   inline `build.path` and `build.args`, sharing, explicit build authorization,
   and format-0.1 compatibility.
6. Completed: implement the parser, normalization, validation, preflight,
   command behavior, diagnostics, and compatibility policy.
7. In progress: convert `simple-pxe` first, then migrate exact DHCP/PXE duplicates,
   NAT-derived examples, and the NICo DPU base in reviewable groups.
8. Transfer accepted contracts to `docs/`, remove obsolete example recipes and
   commands, run the complete verification matrix, and remove this TODO.

## Verification strategy

- Packer-client unit and dry-run tests for absent, valid, malformed, and
  conflicting `vm_from` metadata.
- Exact diagnostics for missing parents and missing final stack images.
- Build-argument parser tests for names, values, duplicates, ordering, Unicode,
  empty values, and redaction boundaries.
- Fault injection before and after Packer inspection, parent resolution,
  Packer initialization/build, disk validation, canonical rebase, and image
  publication, followed by safe retry.
- Stack parser and normalized-output fixtures for every accepted old and new
  image form.
- Graph-free direct-build tests proving that a missing parent is never built or
  pulled implicitly.
- Live builds proving root-to-capability and root-to-capability-to-example
  chains with `vm image layers`.
- Example acceptance proving DHCP leases, NAT isolation/egress, PXE boot, and
  DPU prerequisites after migration.
- Normal, recovery, race, vet, build, stack validation, host-safe integration,
  and selected L1 acceptance suites.

## Acceptance criteria

- Every child recipe declares its parent exactly once in inspectable Packer
  source or receives it explicitly through `--from`, never both.
- A missing parent or final stack image causes no parent build, pull, network,
  machine, or other implicit mutation.
- Build arguments reach Packer through the typed client without shell
  evaluation and have an accepted redaction/provenance contract.
- The selected stack format has no top-level `images:` block.
- Stack image preflight reports all missing catalog images before runtime
  mutation.
- The library replaces exact duplicate DHCP and PXE implementations and
  supplies useful NAT and DPU parents without hiding example-specific behavior.
- Migrated examples remain runnable through their documented single entrypoint
  and retain their accepted behavioral checks.
- Compatibility and migration behavior for format 0.1 and removed stack build
  commands is documented before release.

## Risks

- Inline VM build requests can recreate the same build/runtime coupling that
  removing the top-level `images:` block is intended to eliminate.
- Per-stack build arguments can fragment reusable images into many nearly
  identical artifacts when first-boot configuration would suffice.
- Recording arguments improves reproducibility but can persist secrets;
  omitting them can make a build impossible to explain or reproduce.
- A VM-local unnamed build needs deterministic sharing and identity semantics
  or it may rebuild once per VM and leak catalog versions.
- Moving common behavior into a library amplifies package, service, or security
  mistakes across every consumer.
- Removing established stack commands without a deliberate compatibility
  policy can break automation even if stack YAML migration is simple.
- Packer inspection output is an external protocol and must remain isolated in
  its typed client with exact compatibility tests.

## Remaining decisions

Recipe-owned parent inspection, explicit catalog-only resolution, the nested
`vm image build` command, repeatable non-secret build arguments, format 0.2,
and the initial Ubuntu/DHCP/NAT/PXE library are implemented. Stack arguments
remain in the operator-owned YAML but are deliberately omitted from catalog
and transfer metadata, matching direct build arguments.

- Does a future secret build-input mechanism use a separate non-persisted
  source rather than plain `args`?
- Which library images are published to a registry, and what immutable tag or
  digest policy allows examples to choose build versus pull explicitly?
