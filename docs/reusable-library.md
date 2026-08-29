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
  vm_name        = "library/dhcp"
  vm_from        = "library/ubuntu-26.04-amd64"
  vm_input_paths = ["runtime"]
}
```

`local.vm_name` is required and contains the complete `library/` tag. A root
omits `local.vm_from`; every non-root names exactly one discovered parent.
`local.vm_input_paths` is optional and lists normalized paths beneath
`library/` for shared inputs outside the image's owning directory. Paths must
be literal strings; absolute paths, parent traversal, duplicates, symbolic
links, and non-regular files are rejected.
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

## Image input hashes

The planner owns the image input hash. For each image it records the content
digest, library-relative path, and permission mode of every regular file in the
directory that owns `build/`. It excludes `tests/` and generated `output/`
subtrees from that implicit input. Declared `local.vm_input_paths` are included
in full, and a child includes its parent's composite input hash.

This makes invalidation follow the build graph: an image-owned change affects
that image and its descendants; a declared shared-input change affects only
images that declare it and their descendants; test, documentation, workflow,
and unrelated source changes do not rebuild the image matrix. Artifact-affecting
changes to shared builder semantics require an intentional bump of
`imageInputHashDomain` in `tools/builder/hash.go`.

Print a stable tab-separated input report or only the composite hash:

```sh
build/bin/library-builder --library-dir library inputs library/dhcp
build/bin/library-builder --library-dir library node library/dhcp input-hash
```

The report contains one `file` or `parent` row per input followed by an `image`
row containing the composite hash. CI writes this report to the job log before
asking the planner to resolve the corresponding remote artifact.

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

For each image, the planner inspects
`<repository>/library-<slug>:inputs-<input-hash>`. An existing tag returns its
OCI manifest digest and skips the build. A missing tag requests a build and
publication under that canonical tag. Forced runs publish a run-specific
immutable tag rather than replacing an existing canonical artifact. A child
job pulls its immediate parent using the recorded digest, not a moving tag.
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
