<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Native HBN fidelity checks

Two native HBN instances in one disposable ARM64 VM exercise NVUE, FRR,
Linux VRFs and EVPN/VXLAN. `--tor` adds a stock-FRR fabric VM.
The pinned image is in [guest.sh](guest.sh); no HBN/NVUE/FRR source is patched.
Native NVUE uses Git internally.

## Run

Requires an ARM64 host with writable KVM, the installed `vm` matching its
daemon, Go, jq, tar, cached `library/ubuntu-26.04-arm64:latest`, and access to
Ubuntu mirrors/NVIDIA's public registry. Confirm previous tests have stopped.

```sh
bash examples/nico-local-dpf/hbn-fidelity/run.sh
```

For the ToR variant, build the FRR parent and site-configured child explicitly:

```sh
vm image build -t library/tor-arm64:latest library/network/tor/arm64/build
PKR_VAR_nico_fabric_arch=aarch64 vm image build \
  -t nico-local-dpf/fabric:latest examples/nico-local-dpf/fabric
bash examples/nico-local-dpf/hbn-fidelity/run.sh --tor
```

The [parent rebuild rule](../README.md#images-and-configuration) applies.
Neither mode modifies the main lab. The runner removes its VMs/networks on
success or failure, retains logs and prints a retry command if cleanup fails.
Containers are privileged: never run `guest.sh` on the development host.

## Coverage and boundary

[topology.json](topology.json) defines two overlapping tenant address spaces;
[config.jq](config.jq) renders native NVUE input. Checks require learned BGP/EVPN
routes, bidirectional traffic and full 1500-byte DF packets in both VRFs,
tenant-specific route withdrawal, uplink failure and forwarding recovery.
ToR mode also checks preserved next hops and an unaffected peer during failure;
the ToR does not terminate tenant VNIs.

The [hbn-ip adapter](../src/hbn-ip/main.go) annotates real inventory-backed
interfaces for native discovery. It does not synthesize missing links or
routing state. Mount the inventory directory read-only, not an individual
file, so atomic replacements remain visible. HBN/FRR own overlay devices,
routes and forwarding; the fixture supplies only endpoints and physical links.

This is not DPF service attachment or full NICo E2E acceptance. DOCA/DPDK
offload, PCI fidelity, routed ACL/security-group enforcement, IPv6 tenant
routing and ECMP are outside its coverage. The disposable guest unloads
restrictive FRR AppArmor profiles; the main OS instead uses scoped permissions.

## Local regressions

```sh
bash examples/nico-local-dpf/tests/hbn-fidelity/test.sh
```

These test rendering, discovery and runner cleanup without launching VMs.
