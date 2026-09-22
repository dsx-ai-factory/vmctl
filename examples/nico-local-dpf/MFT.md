<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NIC operations and lab board adapters

Removing the old PF/VF transport does not remove the rest of the BlueField
board model. Each host uses the stock driver and unmodified vendor MFT. The DPU
also installs MFT, with narrow command adapters earlier in PATH. Those adapters
call the vendor binaries in `/usr/bin` for implemented device operations.

| Operation | Owner |
| --- | --- |
| `mlxconfig` CPU model, SR-IOV enablement, VF count | Vendor MFT reads/writes the mlx5 device's VMD-backed state. |
| `mlxprivhost p`, `r`, `q` | Vendor MFT reads/writes the device's shared privilege authority. |
| `flint -d /dev/mst/mt41692_pciconf0 q full` | Board inventory adapter; used in the DPU OS and NICo DPU-agent container. Flash writes are unsupported. |
| SF allocation and activation | DPU OS runs stock `devlink` against the native mlx5 PF; kernel auxiliary devices and representors are used directly. |
| External uplinks and fixed board profile | Existing board adapters, with the restricted profile described below. |
| `mlxfwreset -d DEVICE s --json` | Adapter compares saved and effective PCI settings from the device's server snapshot. |
| NIC reset | Requires a host power cycle through the lab BMC. The adapter returns an error with that instruction. |
| BFB/OS installation and boot status | Existing Redfish, BMC, media, and installer adapters. |

The real `flint` is a NIC firmware client. Its query/flash access protocol is
not implemented by this mlx5 model yet. The inventory shim is temporary
coverage for that gap; it does not query the mlx5 device.

BFB installation on physical BlueField can use RShim. This example uses the
Redfish/media path. NIC configuration and privilege control are separate MFT
operations; replacing them with mlx5 does not implement RShim or board boot
firmware.

The inventory alias under `/dev/mst` contains only the board's factory MAC.
The DPU command adapters resolve it (including NPD's literal `mt*_pciconf0`
pattern) to the actual attached mlx5 PCI function before invoking MFT. They do
not create a fake PCI device or overwrite native PCI sysfs. The board inventory
continues to describe the lab's BF3 profile, independently of the modeled BF2
PCI function.

## Fixed software board profile

The `mlxconfig` adapter accepts only these values for the software board:

```
PF_BAR2_ENABLE=0 PER_PF_NUM_SF=1 PF_TOTAL_SF=63 PF_SF_BAR_SIZE=10
NUM_PF_MSIX_VALID=0 PF_NUM_PF_MSIX_VALID=1 PF_NUM_PF_MSIX=228
INTERNAL_CPU_OFFLOAD_ENGINE=0 LAG_RESOURCE_ALLOCATION=1
HIDE_PORT2_PF=True NUM_OF_PF=1 LINK_TYPE_P1=ETH LINK_TYPE_P2=ETH
```

These are the existing DPF software profile, not additional PCI capabilities.
For example, accepting `PF_NUM_PF_MSIX=228` does not enlarge the mlx5 device's
MSI-X table. Different values fail before writing any device settings. Unknown
fields go to MFT and retain its errors. Mixed `set` commands forward CPU model,
SR-IOV and VF settings to MFT; no guest NVConfig file shadows the device.
`mlxconfig reset` writes the implemented device defaults through MFT
(`INTERNAL_CPU_MODEL=1 SRIOV_EN=1 NUM_OF_VFS=2`).
For `--with_default set`, the adapter fills omitted values from those same
three defaults and passes an ordinary `set` to MFT. Full-device default
enumeration is not modeled; forwarding that option unchanged can make MFT
report "Nothing to set" without applying the requested values. Explicit values
always take precedence, and unknown parameters still reach MFT for validation.

The lab exposes no host RShim, tracer, hardware counter-read, or port-owner
management surface. The DPU adapter accepts the corresponding
`mlxprivhost r --disable_*` flags and forwards the actual restriction operation
to MFT. This does not implement those individual hardware restriction bits;
queries remain the vendor tool's view of the device. Adding any such surface
requires implementing its restriction before using this adapter with it.

Saved VF changes remain pending until a host power cycle. Neither the adapters
nor a DPU daemon restart marks them active. These CLI tests and the standalone
forwarding test do not establish full NICo/DPF provisioning acceptance.

The DPF provisioning agent runs with its supported `--skip-vf-mac` option.
The device assigns persistent, distinct function MACs; DPF's hardware VF-MAC
operation assumes fixed BlueField PCI addresses and `smart_nic` sysfs that this
model does not expose. Every other generated agent argument is retained.

The DPU agent also uses `--skip-sf-config`: the OS discovers and creates the native Ethernet SF pool
before provisioning and kubelet. DPF still assigns the pool through its native
device plugin and CNI. No SF veth, RXE or synthetic sysfs is present.
