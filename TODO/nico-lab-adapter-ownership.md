<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo host/BMC lab adapter source ownership

Status: blocked

Priority: MEDIUM

Blocked on: selecting an owning repository and release boundary for two Go
VM-lab adapters whose binaries and systemd units are required by
`examples/nico-local` but whose source is not present in this checkout or the
in-tree NVUE and flint shim components.

## Motivation

The NICo lab has accepted behavioral evidence and deliberately keeps NVUE and
flint simulation in separate `library/dpu/shims` components. DPU enrollment no
longer needs an example-owned adapter: the real `forge-dpu-agent` init-container uses
the live site root and guest hardware snapshot before the ordinary agent
registers. Two different integration boundaries still remain around the
production NICo components:

- `nico-host-discovery` reports the QEMU host inventory and lifecycle; and
- `nico-redfish-overlay` connects the real BMC simulator to the narrow vm power
  protocol.

Their cached image artifacts remain usable in one development environment, but
a clean image build requires four ambient Packer inputs: one binary and one
systemd unit for each adapter. No current source repository owns those inputs.
That makes the highlighted NICo example non-reproducible from source despite
its recorded behavioral result. NICo is example work built on vm, not part of
the core product or its 1.0 release qualification.

## Scope

- Select one explicit source owner and repository for the two adapters.
- Keep both adapter implementations and their build tooling in Go.
- Define each command's narrow NICo, guest, and vm protocol boundary without
  expanding it into a hardware shim or NICo control plane.
- Ship the two architecture-correct binaries and their systemd units from one
  immutable source revision.
- Give `examples/nico-local` one documented source/release input instead of
  four unrelated ambient file paths while keeping the resolved Packer inputs
  explicit and auditable.
- Record adapter version and source revision in the built image provenance.
- Add unit tests for protocol parsing, identity binding, bounded retry, and
  fail-closed behavior at each adapter boundary.
- Rebuild every dependent image from empty vm/image caches and rerun the full
  twelve-VM NICo verification against an unmodified NICo checkout.
- Keep clean-run evidence in the separately maintained example acceptance
  suite without making it a vm release gate.

## Non-goals

- Moving the adapters into the NVUE or flint shims merely to make Packer inputs
  available.
- Reintroducing a DPU bootstrap adapter or standalone Scout guest process; DPU
  enrollment belongs to the real agent's supported init-container workflow.
- Reimplementing HBN, NVUE, Flint, DHCP, the DPU agent, Redfish, or NICo Core
  behavior.
- Patching infra-controller, writing NICo databases directly, or inventing
  managed-machine records outside the public NICo APIs.
- Turning the adapters into a general guest agent, remote command runner, or
  privileged host daemon.
- Hiding prebuilt binaries in this repository or treating cached qcow images as
  source provenance.
- Adding adapter paths or versions to the vm stack YAML schema.

## Proposed CLI and data model

The owning product should expose one ordinary source/build boundary. A
representative checkout layout is:

```text
cmd/
├── nico-host-discovery/
└── nico-redfish-overlay/
packaging/systemd/
├── nico-host-discovery.service
└── nico-redfish-overlay.service
build/linux-amd64/
├── nico-host-discovery
└── nico-redfish-overlay
```

The example may accept one source checkout or one verified release bundle:

```sh
export NICO_LAB_ADAPTER_SOURCE=/path/to/nico-lab-adapters
./examples/nico-local/run.sh /path/to/infra-controller
```

The example-owned build adapter resolves that source into the existing four
Packer variables. Packer templates continue to declare every copied binary and
unit explicitly. A release bundle, if supported, must carry a versioned
manifest with source revision, Go module identity, target OS/architecture,
file modes, sizes, and SHA-256 digests. It must not contain credentials, NICo
tokens, machine identities, or site-specific configuration.

## Implementation phases

1. Decide the repository owner, maintenance boundary, license, module path, and
   whether the adapters ship from source only or as verified release bundles.
2. Recover or reimplement the two narrow Go commands from their documented
   protocols, with no dependency on removed hardware-shim code or patched NICo
   source.
3. Add systemd packaging, build recipes, exact protocol tests, and architecture
   checks for all four artifacts.
4. Replace the four user-facing ambient Packer inputs with one explicit source
   or verified-bundle input while retaining the four resolved paths internally.
5. Add provenance to the dependent image builds and reject missing, wrong-ISA,
   unversioned, or digest-mismatched inputs before image publication.
6. Perform a clean-cache build and full NICo discovery, agent, Redfish power,
   VPC, and isolation run using unmodified pinned NICo source.
7. Document the accepted ownership and fidelity boundary, retain it as
   non-gating example evidence, remove this TODO, and update the roadmap in the
   completing change.

## Verification strategy

- Package-local unit tests cover request validation, bounded polling, NICo
  response handling, identity mismatch, unavailable dependencies, and exact
  structured diagnostics.
- Build checks inspect both binaries' target architecture and reject binaries
  that do not match their x86_64 host or BMC image.
- Service-unit tests prove least privilege, bounded restart policy, explicit
  dependencies, and no embedded site credentials or machine identity.
- Packer preflight tests reject each missing binary/unit, non-executable file,
  wrong architecture, invalid manifest, digest mismatch, and source-version
  disagreement before a VM image is published.
- A clean acceptance run removes prior adapter outputs and vm image artifacts,
  builds from the selected source owner, boots all twelve VMs, enrolls three
  real DPU agents, exercises paired Redfish power, configures the two-host VPC,
  and proves host 3 remains isolated.
- The acceptance audit confirms no infra-controller patch, direct database
  write, cached adapter binary, or hidden hardware-shim fallback was used.

## Acceptance criteria

- One named repository owns buildable Go source and systemd units for both
  adapters.
- A clean checkout can produce all four architecture-correct inputs through
  one documented source or verified-release boundary.
- The NICo example fails before image mutation when the adapter source,
  version, architecture, service unit, or digest is invalid.
- Built images record enough non-secret provenance to reproduce the exact
  adapter inputs.
- The full twelve-VM lab passes from empty relevant caches against unmodified
  pinned NICo source.
- Documentation distinguishes production NICo components, behavioral hardware
  simulation, and lab-only lifecycle adapters without assigning one product
  responsibility to another.
- Release documentation continues to exclude the NICo suite from the core
  supported and release-gating matrix.

## Risks

- Recovered behavior may accidentally preserve undocumented coupling to one
  NICo revision or local cluster layout.
- A new product can become another dependency to version, publish, and secure.
- Combining the adapters in one repository may encourage shared abstractions
  that blur their deliberately separate trust boundaries.
- BMC power and host lifecycle paths can become broader remote-control surfaces
  if request identity or target binding is weakened.
- Architecture checks can appear successful while packaging an incompatible
  helper that fails only after an expensive image rebuild.
- Capacity and external NICo dependencies can make clean acceptance expensive
  and difficult to reproduce on ordinary CI workers.

## Unresolved decisions

- Which repository and team own the two adapters.
- Whether both commands belong in one product or share only release tooling
  while retaining separate modules and ownership.
- Which license and versioning policy apply to the owning product.
- Whether the release input is a source checkout, a checksummed archive, an OCI
  artifact, or more than one explicitly supported form.
- Which NICo revision range the first adapter release supports.
- How long clean-run images, manifests, and redacted diagnostics are retained.
