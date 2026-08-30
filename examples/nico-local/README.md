<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo, DPU, and BMC local acceptance lab

This example builds and runs a self-contained NICo development lab with one
control-plane VM and one selected modeled system by default. Each system
contains an x86_64 host, an arm64 DPU, a host BMC, and a DPU BMC, for five VMs
in the default run. Private host/DPU links prevent a host from bypassing its
paired DPU.

The example is an end-to-end behavioral test of NICo orchestration, DPU
discovery and enrollment, Redfish power control, and control-plane restart
portability. It is not a claim that generic QEMU reproduces BlueField firmware,
PCIe, DMA, offload performance, or physical hardware sanitization.

## Self-contained build

The host supplies the repository-built `vm` CLI and its ordinary hypervisor
dependencies. It does not supply a NICo checkout, Helm, kubectl, Docker,
MicroK8s, a container registry, or prebuilt NICo payloads.

The expensive work belongs to the grouped NICo library chain under
`library/nico/`:

1. `deps/` builds `library/nico-deps` and installs and initializes MicroK8s, its embedded registry,
   and the guest-local build and deployment tooling.
2. `images/` builds `library/nico-images` and clones the configured NICo revision inside its build
   VM.
3. That library layer builds the AMD64 Core and REST images, the ARM64 `forge-scout`,
   `forge-dpu-agent`, and `forge-dhcp-server` payloads. The upstream payloads
   are pushed to the MicroK8s registry stored in the image.
4. `control-plane/` builds `library/nico` and deploys those retained images at build time with one Vault
   instance and one PostgreSQL instance.
5. `lab/` builds `library/nico-lab`. This is the first layer containing local
   behavioral payloads: the patched `bmc-mock` image, the exported DPU disk
   containing the QEMU hardware boundaries, and the PXE artifact container.
   Its `dpu-input/` recipe is a generated build input rather than another
   publishable image. It does not clone, build, or deploy upstream NICo.

The library build-input hook pulls or selects `library/dpu`, builds the
site-specific child through `vm image build`, and transports it into the final
image only through `vm image export`. All mkosi, Docker, package, source, and
container work runs inside VM image builds. The running lab never builds its
PXE payload on demand.

## Runtime portability

During construction the final library layers record certificate
fingerprints and transient build addresses. On the first runtime boot it
uses the example's cloud-init environment to create its final internal bridges,
refreshes the staged MicroK8s certificates once, and verifies that neither
build-time nor runtime IP addresses leaked into the serving certificate.
Ordinary restarts reuse that refreshed identity.

MicroK8s restarts the deployed pods after a VM start. The image-owned Vault is
unsealed after MicroK8s recovers; NICo and the DPU agents must then recover
without redeployment from the host.

## Production components and modeled hardware

The lab runs NVIDIA's public `bmc-mock`, ARM64 `forge-scout`,
`forge-dpu-agent`, and `forge-dhcp-server` components. NICo remains
authoritative for discovery, machine identity, lifecycle, allocation, and VNI
selection. The example uses public NICo APIs and does not write its database
directly.

`bmc-mock` is built from the exact public `infra-controller` commit pinned by
[`library/bmc/bmc-mock`](../../library/bmc/bmc-mock). A readable downstream
patch makes its existing DPU firmware fields configurable. The BMC image
defaults model BlueField BMC, UEFI, CEC, and NIC firmware versions and can be
overridden through the corresponding Packer variables.

Generic QEMU does not emulate BlueField PFs, VFs, representors, firmware VPD,
HBN, or an accelerated dataplane. The reusable
[`library/dpu`](../../library/dpu) image supplies two explicit compatibility
boundaries:

- `nico-hardware-shim` implements the authenticated NVUE calls used by the real
  DPU agent and projects NICo-selected VNI intent onto Open vSwitch; and
- `nico-flint`, installed as `flint`, supplies the minimum BlueField-3 firmware
  VPD unavailable from generic QEMU.

Each DPU runs the official Scout before its production agent starts. Scout must
complete controller-selected discovery, after which the agent enrolls with a
Core-issued certificate. The ordinary host VMs complete the BMC system model
but do not claim production GPU, TPM, disk, PCIe, or host-Scout discovery
coverage.

The repository-built `vm daemon` owns local QEMU lifecycle. Each BMC may act
only on its stack-declared `power_target`; the daemon derives that target from
the calling guest's kernel-reported vsock CID. A BMC never receives a state
path, QMP socket, arbitrary machine selector, or general daemon API.

## Networks

The control-plane VM connects directly to the same managed `vm` networks as
the other guests. Multus attaches NICo pods to guest-local bridges; no host
network export is required.

| Plane | CIDR | Reserved addresses |
|---|---|---|
| Admin | `192.168.49.0/24` | relay `.1`, DHCP/internal MetalLB `.200`-`.220`, external MetalLB `.221`-`.230`, PXE TFTP `.231`, control-plane registry `.250` |
| BMC underlay | `192.168.50.0/24` | relay `.1`, API `.176`, DHCP `.200`, proxy `.210` |
| Fabric | `10.120.0.0/24` | DPUs `.21`-`.23`, API `.176` |
| Private host links | `10.123.0.0/24` | one isolated network per DPU/host pair |

The DPU image pulls from `192.168.49.250:32000`. BMCs use the relay's
`192.168.50.1:32000` TCP endpoint, which forwards to that same image-owned
registry without routing the two lab subnets on the host. NICo PXE serves the
behavioral disk chain and ARM64 qcow-imager from direct Multus addresses.

## Run the acceptance test

Install the host dependencies and build `vm` first:

```sh
sudo vm host deps --install --build-tools
just build
```

Then run the complete workflow:

```sh
VM_BIN=vm ./examples/nico-local/test.sh
```

The default selects system `1`, avoiding concurrent ARM software-emulated PXE
installs. Select any non-empty, duplicate-free subset of the three modeled
systems with space-separated `NICO_LOCAL_DPU_NUMBERS`:

```sh
NICO_LOCAL_DPU_NUMBERS="1 2 3" VM_BIN=vm ./examples/nico-local/test.sh
```

The selected input scopes the workload stack, NICo Expected Machine
registration, agent enrollment checks, and Redfish restart target. The full
three-system topology contains 13 VMs including the control plane.

NICo onboarding performs a DPU restart before it begins waiting for the DPU
agent. Because the stack's BMC power binding requires its target to start
first, that reset can overlap the target's first PXE install. The example
observes the VM runtime change caused by the onboarding reset, removes only the
affected DPU and its paired BMC, and reconciles that pair with a fresh target
disk. The second PXE install then owns its reboot boundary. A DPU that completes
installation before any external lifecycle reset is retained. The interlock
waits up to 1,200 seconds by default; set
`NICO_LOCAL_LIFECYCLE_WAIT_SECONDS` to adjust that deadline.

KVM is optional. The runtime uses it when available and falls back to QEMU
software emulation when it is not. ARM64 DPUs use TCG on an x86_64 host in
either case. The first run is intentionally substantial because it builds the
Ubuntu roots, reusable NICo/BMC/DPU layers, a bootstrap control plane, the
behavioral DPU image, and then the final control-plane image with its PXE
artifact already installed.

The acceptance path verifies:

- all selected VMs and their guest-local network attachments;
- the PXE artifact and complete exported qcow layer chain;
- official Scout completion and DPU-agent enrollment on every selected DPU;
- DPU restart through its real `bmc-mock` Redfish endpoint;
- MicroK8s and NICo recovery after a control-plane stop/start;
- stable certificates across ordinary restart with no build-time or runtime IP
  SAN leakage; and
- DPU-agent recovery after the control-plane restart.

Successful tests tear down the disposable lab. Set `NICO_LOCAL_KEEP=true` to
retain it. Set `NICO_LOCAL_REUSE_IMAGES=true` while diagnosing an already-built
lab; the normal acceptance run rebuilds the images so stale tags cannot hide
changes.

Manual teardown is:

```sh
VM_BIN=vm ./examples/nico-local/down.sh
```

## Static validation

The host-safe checks validate the Scout lifecycle and self-contained
orchestration contracts without starting a VM:

```sh
just check-nico-local
```
