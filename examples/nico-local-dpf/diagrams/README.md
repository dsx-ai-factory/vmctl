<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPU_OS process diagram

[Open the scalable overview](DPU_OS.svg) · [PNG](DPU_OS.png) ·
[Detailed call graph](DPU_OS-detail.svg) · [Editable Mermaid source](DPU_OS-detail.mmd)

![DPU OS process boundaries, component origins, and calls](DPU_OS.svg)

The overview shows one **installed** arm64 DPU from `nico-local-dpf`.
It separates host services, Kubernetes pods, containers within HBN, the host
CNI invocation, and the shared Linux kernel. The SVG is editable vector artwork;
the Mermaid companion expands the calls and dependencies without preserving
the overview's manual layout.

Green means an official NVIDIA component, blue an OSS component, and amber a
local software shim or adapter. These colors describe component origin, not
exclusive license categories: NVIDIA projects may also be open source.
DOCA-packaged Open vSwitch is green; FRR, ifupdown2, Kubernetes, and containerd
are blue. External services are gray and appear once each, with their internal
components collapsed.

Lettered call ports refer to the matching external box; **K** refers to the
shared Linux kernel. Solid arrows show calls or protocol access, dashed arrows
show launch/configuration/data dependencies, and thick arrows show the simplified
packet path. Request arrows omit replies. The node-local HBN Service names the
NVUE API's routing boundary; it is not another process.

The hardware CLI and Flannel boxes are explicitly marked process families.
Other boxes name selected processes; they are not a complete PID inventory.
The two layers inside the host `ovs` CNI box are **in-process code**, with the
local adapter calling the unchanged shipped OSS handlers. They are not two
executables. HBN's sidecar is a separate container, outside `doca-hbn`'s process
boundary. Additional FRR helpers, init processes, runtime helpers, and ancillary
telemetry processes are omitted from the overview.

## Main ownership and call paths

- `firmware-media` exposes DPF's exact cloud-init seed. Cloud-init installs the
  native DPF `dpu-agent`, which runs its firmware/SF/OVS lifecycle and the real
  kubeadm join. This host agent is separate from NICo's pod agent.
- First-boot integration runs native Scout for discovery and the machine
  certificate. The NICo `forge-dpu-agent` pod consumes `/opt/forge`, calls the
  NICo Core API, configures native NVUE through the node-local HBN Service,
  and configures the DHCP and FMDS services through their gRPC APIs.
- Kubelet calls containerd through CRI. CNI dispatch reaches Multus, which
  selects primary networking or invokes the adapted host `ovs` executable.
  The unchanged OVS CNI handlers configure OVSDB and Linux interfaces.
- DPF's SFC controller owns service-chain forwarding through OVSDB/OpenFlow.
  HBN's native NVUE, ifupdown2, and FRR own tenant configuration and routing.
  Hardware adapters supply modeled identity, inventory, and links.

## Source anchors

| Diagram area | Local example source |
|---|---|
| Installed OS, first boot, package installation | [DPU image](../dpu/Image.pkr.hcl), [Kubernetes installation](../dpu/install-kubernetes.sh), [DOCA OVS packages](../dpu/install-doca-openvswitch.sh) |
| Seed, Scout, hardware setup | [Media service](../dpu/nico-local-dpf-media-seed.service), [Scout runner](../dpu/run-scout.sh), [hardware service](../dpu/nico-local-hardware-init.service) |
| Native agent and HBN service routing | [Provisioning](../provision-dpf.sh), [agent environment](../dpu/native-agent-env.jq) |
| HBN process/container adaptations | [HBN template](../dpu/native-hbn-template.jq), [supervisor preparation](../dpu/configure-hbn-supervisor.sh), [discovery adapter](../src/hbn-ip/main.go) |
| CNI process versus code layers | [Linked CNI entry point](../src/ovs-cni/linked.go), [CNI packaging](../cni-image/README.md) |
| Software forwarding and hardware ownership | [Host link](../src/host-link/main.go), [flavor OVS script](../../../library/nico/lab/configure-static-dpf.sh), [ownership model](../README.md#ownership-model) |
| Native services and FMDS ports | [Site configuration generator](../../../library/nico/control-plane/prepare-core-values.py) |

Native RPC ports and process roles were also cross-checked against the locally
available NICo `bluefield/charts/` templates and DPF 26.4 source under
`internal/provisioning/dpuagent/` and
`deploy/charts/dpu-networking/charts/sfc-controller/`.

This is a source architecture diagram, not a running-process capture or a
readiness result. It begins after OS installation: the external Redfish/BMC
installation flow is outside its scope. The example's
[current installation limitation](../README.md#owner-visible-flow) still applies.
The legacy `nico-hardware-shim` NVUE service is disabled, `nl2doca` remains
stopped, and the local dataplane does not model hardware offload or DPDK.

## Rendering the detailed graph

With Mermaid CLI available, regenerate the companion with:

```sh
mmdc -i DPU_OS-detail.mmd -o DPU_OS-detail.svg
```

The overview SVG and its PNG are maintained separately from the detailed graph.
