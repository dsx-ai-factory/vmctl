<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# RShim device proposal

This directory reserves the home for a modeled BlueField RShim device. It
contains investigation notes and an implementation proposal, not a runnable
device. No RShim package, stack integration, or passing HostAgent result is
claimed by this change.

The first acceptance target is DPF HostAgent provisioning and its dependent
upstream tests. The eventual target is replacing the NICo example's repository
disk-image BFB workaround with an unmodified NVIDIA BFB and its installation
flow. Those are separate milestones: implementing the host RShim registers
alone does not establish that BlueField firmware can boot on the virtual DPU.

## Findings

Investigation used DPF v26.4.0, the existing [standalone DPF
example](../../examples/dpf/README.md), and the consolidated
[mlx5 device](../mlx5/README.md).

### HostAgent consumes a hardware-backed RShim interface

DPF's [DMS pod construction][dms-pod] starts `rshim --force --foreground` in a
privileged sidecar, shares `/dev` between containers, and uses host networking.
The intended compatibility target is that stock daemon discovering the modeled
device. Creating ordinary files under `/dev/rshim0` would not exercise this
path.

The upstream [RShim daemon][rshim-source] exposes `boot`, `console`, `rshim`,
and `misc` device files and a virtual network interface. Its PCI backend
recognizes BlueField-2 device ID `0xc2d3` and BlueField-3 IDs `0xc2d4` and
`0xc2d5`; the BlueField-3 register window is 8 MiB. The generation, revision,
register layout, and BAR behavior must be selected together. These observations
come from upstream revision `3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d`;
the exact daemon version shipped in the selected DPF image still needs checking.

DPF's [RShim query][rshim-query] enumerates `/dev/rshim*`, writes
`DISPLAY_LEVEL 2`, and matches the reported PCI address. It also parses UEFI
Secure Boot status. The RShim function must identify the same board as the mlx5
PF: the existing topology places the host PF at `0000:08:00.0`. Confirm sibling
function placement and matching with the actual daemon before choosing a
binding; a new unrelated PCI slot is not automatically sufficient.

The [reboot handler][reboot] uses `mlxfwreset` and checks the last RShim log line
for `System Off`. That observation must follow the DPU's actual shutdown state,
not be a fixed string. The existing [power/reset controller][power] establishes
host-reset-to-DPU-power-on behavior, but does not model RShim boot/reset
registers or BlueField firmware reset sequencing.

### TMFIFO is a transport, including on the DPU side

The [HostAgent installation service][host-service] discovers `tmfifo_netN`,
assigns host IPv6 link-local address `fe80::1`, and serves port 11029.
The [DPU agent][dpu-client] contacts `http://[fe80::1%25tmfifo_net0]:11029`;
the expected DPU-side address is `fe80::2`. Network traffic and console traffic
share the RShim FIFO transport, with framing, queue limits, and flow control.

Linux's [BlueField TMFIFO driver][linux-tmfifo] is a platform driver with ACPI
identity `MLNXBF01`, RX/TX MMIO resources, and interrupt requirements; it creates
virtio console/network devices. A host PCI model does not supply that DPU-side
platform interface. Investigate whether the current native device framework can
represent it before committing to a stock DPU-driver design. A development
adapter could test the transport earlier, but would not count as stock-driver
or genuine-BFB compatibility.

### Installation is more than accepting bytes

The [HostAgent install phase][host-install] stages the BFB and configuration via
`dmsc os install`, then invokes `dmsc os activate --no-reboot` and waits for the
DPU agent. It does not directly invoke `bfb-install` in that handler. Capture
the DMS-to-RShim interaction from the selected container image; source inspection
of HostAgent alone does not establish the full register and boot protocol.

The current example [exports the repository DPU image][package-bfb] and its
[firmware installer][raw-installer] writes the selected BFB as a raw disk image.
This is useful Redfish provisioning infrastructure, but it is not execution of
an NVIDIA BFB boot stream. Genuine BFB support also requires a compatible boot
consumer, firmware handoff, memory/platform description, storage, and enough
BlueField platform behavior for the bundled installer and kernel. The required
subset is still unknown. Merely renaming or unpacking a disk image is not the
eventual acceptance target.

## Proposed scope and boundaries

Implement one logical device per host/DPU board, with a host-facing RShim PCI
function and a paired DPU transport/boot endpoint. Keep it separate from mlx5's
packet/firmware implementation while defining a consistent board identity and
reset relationship. Reuse authenticated device peer transport and daemon-owned
state/capabilities where they fit; do not embed VM names, host paths, or direct
hypervisor commands in the device.

The first implementation should cover:

- Stock host-daemon enumeration, register access, ownership negotiation, and
  the selected generation's reset/boot controls.
- Bounded boot FIFO and bidirectional TMFIFO queues, including partial writes,
  framing, backpressure, cancellation, reset, and peer loss.
- Console and status/log behavior derived from board and boot state.
- Host/DPU network transport sufficient for HostAgent/DPUAgent communication.
- A documented DPU boot-consumer boundary and explicit failure when an image
  or platform requirement is unsupported.
- Structured diagnostics preserving operation, attachment ownership, and the
  underlying error. No silently dropped transport errors or fabricated success.

USB RShim, every BlueField generation, hardware throughput, general RDMA,
live migration, and complete SoC emulation are outside the initial scope.
Secure Boot validation is relevant to HostAgent; actual authenticated boot is
not implied by reporting a status value and needs its own evidence.

This proposal adds no stack YAML fields. First attempt composition through the
existing device bindings. Any required multifunction PCI, platform-device,
boot-handoff, or lifecycle API extension needs a separate design review. Any
stack schema change requires the repository author's explicit approval of its
exact shape and compatibility behavior.

## Implementation sequence

1. Pin a BlueField generation, genuine BFB version/checksum, and the RShim/DMS
   versions shipped with DPF. Record the daemon's actual register accesses,
   PCI matching, reset sequence, and boot-stream behavior.
2. Build a small register/FIFO model with unit tests for widths, byte order,
   queue bounds, reset, malformed traffic, and terminal versus retryable errors.
   Prove stock host-daemon enumeration in an isolated host/DPU fixture.
3. Bring up console and bidirectional TMFIFO networking; exercise link loss,
   daemon restart, DPU shutdown, and board isolation with two device instances.
4. Integrate boot consumption and lifecycle control. Decide the DPU platform
   representation based on evidence from the real boot stream and kernel.
   Do not promote a transport-only prototype to firmware compatibility.
5. Enable the DPF HostAgent provisioning profile and collect the acceptance
   evidence below. Keep the Redfish baseline independently runnable.
6. Qualify the selected genuine BFB end to end, then replace the NICo workaround
   in a separate integration change with rollback and reprovisioning coverage.

## Success criteria

Each gate requires logs, exact source/image versions, and machine-readable test
reports where available. Mocked unit tests support these gates but cannot
replace guest execution or upstream DPF tests.

| Gate | Required evidence |
|---|---|
| Device discovery | Unmodified RShim daemon discovers both modeled boards; each PCI identity maps to the correct mlx5 PF; device files survive daemon restart without cross-board state leakage. |
| Transport | Console and bidirectional host/DPU networking work through modeled TMFIFO, including IPv6 link-local access to HostAgent port 11029; bounded queues, disconnect, and reset tests pass. |
| Provisioning | Unmodified HostAgent/DMS installs and activates the chosen payload through RShim; DPUAgent registers; DPU and node readiness are reached without manually patching status conditions. |
| Lifecycle | Real DPU shutdown yields the expected status/log observation; host reboot and DPU restart complete; failed/interrupted installation can be retried without corrupting the other board. |
| DPF acceptance | The five RShim-dependent upstream cases below execute and pass in their required profiles, with zero prerequisite-based skips counted as passes. |
| Genuine BFB / NICo | A pinned, unmodified NVIDIA BFB installs and boots on the modeled DPU, including its DPU-side driver path; NICo discovery and provisioning work without the raw-disk BFB installer workaround. |

The [existing DPF coverage inventory][coverage] identifies five prerequisite gaps:

- Host SR-IOV device-plugin management, including `HostNetworkReady=True`.
- Kubernetes API variable propagation into HostAgent/DMS pods.
- Bad-configuration standard-service disruptive upgrade with host drain.
- Bad-configuration service-chain disruptive upgrade with host drain.
- DMS pod upgrade validation.

RShim is a prerequisite for these cases, not proof that no other blockers exist.
Capture exact test selectors and configuration profiles from the pinned suite
when running them. Preserve failure reports instead of adjusting the tests to
accept a partially modeled device.

## Investigation evidence and remaining questions

On 2026-10-19 an ARM64 EC2 lab host with KVM was prepared for the standalone
DPF example. Updating its installed client and daemon to vmctl main revision
`80d5525d1c4e8df75030a620026b1aafa5963b0e` resolved an embedded SDK module-path
mismatch that prevented building the current mlx5 package. Host readiness,
client/daemon matching, stack validation, and an mlx5 package build succeeded.

Image builds were partially completed and then stopped when this investigation
was narrowed to a documentation-only draft. No standalone DPF stack was brought
up, no HostAgent acceptance tests were run, and no genuine BFB was tested in
this investigation. The example's historical coverage reports are prior
evidence, not results from this run. Deployment-script fixes found during setup
are deliberately outside this change.

Resolve before implementing the full device:

- Which BlueField generation and released BFB provide the smallest useful,
  supportable compatibility target?
- What does the DPF-shipped DMS/RShim combination actually read and write,
  including PCI sibling selection and firmware-reset behavior?
- Can the native device API supply the DPU platform resources, interrupts,
  firmware handoff, and host multifunction placement, or what narrowly scoped
  API extensions are needed?
- Which firmware stages and peripheral models are required by that BFB, and
  which can be exercised unchanged on the existing ARM virtual machine?
- Which state persists across host restart, daemon restart, DPU reset, and
  interrupted installation, and which component owns each transition?

[dms-pod]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/controllers/util/dms/util.go
[rshim-source]: https://github.com/Mellanox/rshim-user-space/tree/3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d
[rshim-query]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/util/secureboot.go
[reboot]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/phase/reboot/sync.go
[host-service]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/service/installation_service.go
[dpu-client]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/dpuagent/client/trustedhost/trustedhost_client.go
[host-install]: https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/phase/install/install.go
[linux-tmfifo]: https://github.com/torvalds/linux/blob/v6.18/drivers/platform/mellanox/mlxbf-tmfifo.c
[power]: ../power_reset_controller/README.md
[package-bfb]: ../../examples/dpf/build-provisioning.sh
[raw-installer]: ../../examples/dpf/src/firmware-installer/main.go
[coverage]: ../../examples/dpf/test-configs/RESULTS.md
