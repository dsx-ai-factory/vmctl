<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Reusable library builds

Every publishable library image owns a directory named `build` beneath
`library/`. The standalone Go tool in `tools/builder/` discovers those
directories recursively. Each build directory must contain exactly one regular
file named `Image.pkr.hcl`; generated output, test fixtures, and other Packer
files are not build nodes unless they are deliberately placed beneath their own
literal `build/` directory. Symbolic links are rejected during discovery.

The Packer recipe declares build-graph metadata as literal local values:

```hcl
locals {
  vm_name = "library/dhcp"
  vm_from = "library/ubuntu-26.04-amd64"
}
```

`local.vm_name` is required and contains the complete `library/` tag. A root
omits `local.vm_from`; every non-root names exactly one discovered parent.
Library VM images therefore form a rooted forest: a node has zero or one
parent, while one parent may have any number of children. Multiple child image
artifacts are never merged.

Names use slash-separated lowercase path segments. Physical organization and
logical naming are independent, so `library/network/dhcp/build` can continue
to publish `library/dhcp`. Names must be unique. Their CI slugs replace `/`
after the `library/` prefix with `--`; the planner rejects names whose encoded
slugs would collide.

## Planning and dependency depth

The builder validates missing parents, self-parenting, duplicate names,
ambiguous recipes, slug collisions, and parent cycles before producing a plan.
For the single-parent graph, a node's layer is its parent-chain length:

```text
layer(root)  = 0
layer(child) = layer(parent) + 1
```

The checked-in CI contract supports a maximum layer number of 6, representing
the seven possible waves 0 through 6. Planning fails before image work begins
when any node would exceed that limit. The JSON plan always contains all seven
layer entries, including empty later layers, and sorts nodes by logical name so
identical source trees produce stable matrices.

Build and inspect the plan from the repository root:

```sh
just build
build/bin/library-builder --library-dir library --max-layer 6 plan
build/bin/library-builder --library-dir library matrix 1
```

The tool can build exactly one planned node through the repository-built `vm`
CLI:

```sh
build/bin/library-builder --library-dir library \
  build --vm vm --state-dir .state library/dhcp
```

It runs an optional image-owned `build-inputs.sh` adjacent to `build/`, then
invokes `vm image build`. It does not recursively build or pull the parent. A
caller must make the declared parent available first, locally or through the
CI registry workflow.

## CI layering and registry handoff

The Library acceptance planning job builds and runs `library-builder` with the
layer-6 limit. The current image set occupies layers 0 and 1; the plan format
also supports the deeper single-parent NICo builds without changing its
schema. Fixed CI jobs can consume `matrix <layer>` in order, running every node
within one layer in parallel and waiting for the entire prior layer before
starting.

Each completed job publishes its image to NVCR and records the returned OCI
manifest digest. A child job pulls its immediate parent using that digest, not
a moving tag. Run-scoped immutable tags locate temporary pipeline artifacts
without allowing concurrent branches or attempts to replace one another.
Registry retention policy owns eventual cleanup.

## Network images

DHCP, NAT, and PXE live beneath `library/network/` as three independent VM
images. Each is a direct child of `library/ubuntu-26.04-amd64`; there is no
combined Router image or multi-parent composition:

```text
library/ubuntu-26.04-amd64
├── library/dhcp
├── library/nat
└── library/pxe
```

NAT uses subnet offset 1, PXE offset 2, and DHCP offset 3. Each image installs
its own first-boot hook plus the shared guest-environment dispatcher so runtime
configuration is reapplied after later boots.

## Acceptance metadata

`library/catalog.yaml` remains a small companion index for focused acceptance
test ownership and the existing publication workflow. Image build directories
and parent edges in it mirror the checked-in recipes while that workflow is
being migrated to consume arbitrary planner layers. Runtime resources,
component ownership, and generated image composition are not catalog data.

Each image owns one focused test. The separate `network-stack` test runs after
all image publications and verifies DHCP, DNS, NAT, HTTP/TFTP configuration,
and lease delivery across the three standalone network VMs.
