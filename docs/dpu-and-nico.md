<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo local lab fidelity boundary

[`examples/nico-local`](../examples/nico-local) connects twelve local VMs to
an existing NICo development cluster. Three systems each contain a host, an
arm64 DPU, a host BMC, and a DPU BMC. Private host/DPU links prevent a host
from bypassing its paired DPU, while exported admin and fabric networks attach
NICo through Multus.

This accepted example favors a reproducible single-workstation deployment:
x86_64 roles use KVM and arm64 DPU roles use TCG. It therefore demonstrates lab
composition, not the performance-oriented heterogeneous-host path in the
[lab model](lab-model.md); split architecture-native stacks are not part of
this example's accepted boundary.

## Production components

The lab runs NVIDIA's public `bmc-mock`, ARM64 `forge-scout`,
`forge-dpu-agent`, and `forge-dhcp-server` components. `bmc-mock` is built from
one exact public `infra-controller` commit with a readable library-owned patch
that makes its existing DPU firmware fields configurable. Its QEMU hosts
currently use the narrower disk-based lifecycle adapter documented by the
example rather than booting NICo's production host Scout artifact. NICo
remains authoritative for discovery, machine identity, lifecycle, VPC
allocation, and VNI selection. The example uses the public NICo APIs, does not
patch the controller or agents, and does not write its database directly.

The repository-built `vm daemon` owns local QEMU lifecycle. A BMC can request
power only for its stack-declared `power_target`; the host derives that target
from the calling guest's kernel-reported vsock CID. The BMC never receives a
state path, QMP socket, arbitrary machine selector, or general daemon API.

## Simulated hardware

Generic QEMU does not emulate BlueField PFs, VFs, representors, firmware VPD,
HBN, or an accelerated dataplane. The reusable-library source tree therefore
contains two independent development boundaries under `library/dpu/shims`:

- `nico-hardware-shim` serves the small authenticated HTTPS NVUE surface used
  by the real DPU agent and projects accepted NICo VNI intent onto OVS;
- `nico-flint`, installed as `flint`, supplies the minimum BlueField-3 firmware
  VPD that real NICo hardware enumeration expects.

Open vSwitch is the HBN/ASIC stand-in. It must fail closed, carry only the VNI
chosen by NICo, and never create a host-side tenant bypass. The shims do not
implement NICo discovery, agent bootstrap, DHCP, Redfish, BMC power control,
or Core behavior.

The reusable `library/dpu` guest layer installs both shim binaries, their
independent service packaging, the real NICo agent and DHCP launcher units, and
the writable HBN layout. A deployment-derived child still owns its live site
trust, OCI payload references, credentials, control-plane defaults, topology,
and decision to enable those services.

That child builds and installs the official ARM64 `forge-scout`, runs the
controller-selected discovery action once after its network, hardware shim,
and DHCP service are ready, and prevents `forge-dpu-agent` from starting until
Scout succeeds. The agent init-container remains responsible for its hardware
snapshot and bootstrap CA; it is not a substitute for Scout's
`DiscoveryCompleted` transition.

The independent reusable `library/nico` image supplies a single-node
MicroK8s target for NICo deployment. Its cluster identity and administrator
credentials are generated on first boot and no NICo workload, site secret, or
registry credential is stored in the reusable artifact.

The independent reusable `library/bmc` guest layer installs `bmc-mock` service
packaging, owns its full upstream commit/archive pin and downstream firmware
patch, and installs the image-only `vm-bmc-virsh` Go shim. The patch adds only
four generated-machine firmware options and retains `bmc-mock`'s existing
Redfish and libvirt implementation. The shim implements only `domstate`,
`start`, `shutdown`, `destroy`, `reboot`, and `reset`, translating them to the
existing host-vsock power protocol. It never sends a target identity. The
`vm daemon` process derives the only authorized target from the caller's CID
and `power_target` binding. Boot overrides, virtual media, suspend, resume, and
NMI are rejected rather than simulated.

## Acceptance

The recorded checks prove that all twelve VMs and their network attachments
exist, the real DPU Scouts complete discovery, the agents enroll,
authenticated Redfish restarts reach the
paired QEMU processes, and a two-host VPC permits hosts 1 and 2 while isolating
host 3. Detailed build, provisioning, verification, and cleanup commands stay
with the [example README](../examples/nico-local/README.md).

That behavioral result is accepted, and the BMC power boundary is now
reproducible from the in-tree `library/bmc` source. A clean checkout still
cannot rebuild the external host-lifecycle VM-lab adapter named by the
example. Its source ownership, versioning, and a clean-build acceptance run
are tracked in the
[NICo adapter roadmap](../TODO/nico-lab-adapter-ownership.md).
The entire NICo lab is example work built on vm; none of its components,
adapters, external repositories, or acceptance results are part of the core vm
1.0 support or release gate.

This contract demonstrates NICo control-plane behavior against behavioral
QEMU hardware. It is not evidence that QEMU reproduces physical BlueField
firmware, PCIe, DMA, offload performance, destructive bare-metal provisioning,
or hardware sanitization.
