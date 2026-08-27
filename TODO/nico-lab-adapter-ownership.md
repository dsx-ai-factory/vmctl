<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo host lifecycle lab adapter source ownership

Status: blocked

Priority: MEDIUM

Blocked on: selecting an owning repository and release boundary for the Go
host-lifecycle adapter whose binary and systemd unit are required by
`examples/nico-local` but whose source is not present in this checkout.

## Motivation

The NICo lab uses real `bmc-mock`, `forge-scout`, `forge-dpu-agent`, and
`forge-dhcp-server` components. The reusable `library/bmc` image now owns the
reproducible BMC boundary: its in-tree Go shim translates the small virsh power
subset to vm's existing guest protocol. The reusable `library/dpu` image
similarly owns the NVUE and flint hardware shims.

Only `nico-host-discovery` remains externally sourced. It reports QEMU host
inventory and lifecycle through NICo's supported interfaces. Cached image
artifacts are usable in one development environment, but a clean host-image
build still requires an ambient binary and systemd-unit input with no current
source owner. NICo is example work built on vm and does not gate the core vm
release.

## Scope

- Select one explicit source owner and repository for `nico-host-discovery`.
- Keep the adapter and its build tooling in Go.
- Define its narrow NICo, guest, and vm lifecycle boundary.
- Ship the architecture-correct binary and systemd unit from one immutable
  source revision.
- Give `examples/nico-local` one documented source or verified-release input
  instead of two unrelated ambient Packer paths.
- Record the adapter version and source revision in the built image provenance.
- Add unit tests for protocol parsing, identity binding, bounded retry, and
  fail-closed behavior.
- Rebuild the dependent image from empty vm/image caches and rerun the full
  twelve-VM NICo verification against an unmodified NICo checkout.

## Non-goals

- Moving host lifecycle behavior into `library/bmc`, `library/dpu`, or their
  hardware shims.
- Reintroducing `nico-redfish-overlay`; BMC power is owned by `library/bmc` and
  the existing vm daemon guest protocol.
- Reimplementing NICo discovery, Redfish, DPU enrollment, HBN, NVUE, Flint, or
  DHCP behavior.
- Patching NICo host-lifecycle or controller code, writing NICo databases
  directly, or inventing managed-machine records outside public NICo APIs. The
  separately owned pinned `bmc-mock` firmware patch does not expand this plan.
- Hiding a prebuilt adapter binary in this repository.
- Adding adapter paths or versions to the vm stack YAML schema.

## Proposed CLI and data model

The owning product should expose one ordinary source/build boundary. A
representative checkout layout is:

```text
cmd/nico-host-discovery/
packaging/systemd/nico-host-discovery.service
build/linux-amd64/nico-host-discovery
```

The example may accept one source checkout or verified release bundle:

```sh
export NICO_HOST_ADAPTER_SOURCE=/path/to/nico-host-adapter
./examples/nico-local/run.sh /path/to/infra-controller
```

The example-owned build adapter resolves that source into the existing binary
and unit Packer inputs. A release bundle, if supported, must carry a versioned
manifest with source revision, Go module identity, target OS/architecture,
file modes, sizes, and SHA-256 digests. No CLI, stack YAML, or persisted vm
data-model change is proposed.

## Implementation phases

1. Decide the repository owner, maintenance boundary, license, module path,
   and whether the adapter ships from source or as a verified release bundle.
2. Recover or reimplement the narrow Go command from its documented protocol.
3. Add systemd packaging, build recipes, exact protocol tests, and architecture
   checks.
4. Replace the two ambient Packer inputs with one explicit source or bundle
   input while retaining resolved paths internally.
5. Add provenance and reject missing, wrong-ISA, unversioned, or
   digest-mismatched inputs before image publication.
6. Perform a clean-cache build and full NICo discovery, agent, Redfish power,
   VPC, and isolation run using unmodified pinned NICo source.
7. Move the accepted ownership and fidelity boundary into durable docs, remove
   this TODO, and update the roadmap.

## Verification strategy

- Package-local unit tests cover request validation, bounded polling, NICo
  response handling, identity mismatch, unavailable dependencies, and exact
  structured diagnostics.
- Build checks reject a binary that is not Linux x86_64 and validate the unit's
  bounded restart and dependency policy.
- Packer preflight rejects a missing binary/unit, invalid manifest, digest
  mismatch, and source-version disagreement before image publication.
- Clean acceptance removes prior adapter outputs and vm image artifacts,
  builds from the selected source owner, boots all twelve VMs, enrolls three
  real DPU agents, exercises paired Redfish power, configures the two-host VPC,
  and proves host 3 remains isolated.
- The acceptance audit confirms no infra-controller patch, direct database
  write, cached adapter binary, or hidden hardware-shim fallback was used.

## Acceptance criteria

- One named repository owns buildable Go source and the systemd unit.
- A clean checkout produces the architecture-correct inputs through one
  documented source or verified-release boundary.
- The NICo example fails before image mutation when the adapter source,
  version, architecture, service unit, or digest is invalid.
- Built images record enough non-secret provenance to reproduce the input.
- The full twelve-VM lab passes from empty relevant caches against unmodified
  pinned NICo source.
- Documentation distinguishes production NICo components, in-tree behavioral
  hardware/BMC shims, and the lab-only host lifecycle adapter.
- NICo acceptance remains outside the core vm release gate.

## Risks

- Recovered behavior may preserve undocumented coupling to one NICo revision.
- A separate product adds another dependency to version, publish, and secure.
- Host lifecycle access can become a broader remote-control surface if request
  identity or operation bounds are weakened.
- Architecture checks can miss runtime ABI incompatibility until image boot.
- External NICo dependencies make clean acceptance expensive.

## Unresolved decisions

- Which repository and team own the host adapter.
- Which license and versioning policy apply.
- Whether releases use a source checkout, checksummed archive, OCI artifact,
  or more than one explicitly supported form.
- Which NICo revision range the first owned release supports.
- How long clean-run images, manifests, and redacted diagnostics are retained.
