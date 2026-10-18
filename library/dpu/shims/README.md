<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPU hardware-boundary shims

These development-only components model two independent BlueField boundaries
which generic QEMU does not provide. The `library/dpu` build cross-compiles and
installs both while keeping their source, tests, and replacement boundaries
independent.

| Component | Installed command | Boundary |
| --- | --- | --- |
| `nvue` | `nico-hardware-shim` | Serves the authenticated NVUE subset used by the real NICo DPU agent and projects accepted VNI intent onto Open vSwitch. |
| `flint` | `flint` | Reports the minimum BlueField-3 firmware VPD consumed by real NICo hardware enumeration. |

The components deliberately have separate source, tests, and packaging so one
can be replaced or removed without coupling its lifecycle to the other. Neither
component implements NICo discovery, enrollment, DHCP, Redfish, BMC power
control, or NICo Core behavior.

The NVUE domain code delegates its short-lived `ovs-vsctl`, `ovs-ofctl`, and
`ip` calls to the audited `internal/clients/dpuovs` process boundary. That thin
client is shared repository infrastructure, not another simulated behavior.

Build both commands for the behavioral ARM64 DPU with:

```sh
./library/dpu/shims/build-arm64.sh
```

The outputs are `build/linux-arm64/nico-hardware-shim` and
`build/linux-arm64/nico-flint`. The library image's own build writes equivalent
temporary outputs through its `library/dpu/build-inputs.sh` hook under
`library/dpu/output/shims`, then stages the binaries and DMA driver sources
inside `library/dpu/build/inputs` before cache lookup. Shared orchestration starts the integration
launcher. Packer consumes those host-built inputs without a Go toolchain in the
launcher and installs the second as `/usr/local/bin/flint`, matching the
production enumerator's command name.

The DPU library also packages ARM64 Scout, hardware initialization, firmware
media handling, and the DPU firmware installer. Their Go commands live in
`library/dpu/build/cmd/`; the build-input hook compiles them and builds Scout
before image cache lookup. `NICO_VERSION` selects Scout's upstream revision,
with the default from `library/nico/source.env`. The resolved revision is
written to `library/dpu/build/inputs/nico-revision` so a controller build can use
the same revision.

NICo child images inherit these executables and supply their site configuration
and service activation. The lab BFB builder reuses the library-produced
firmware installer from `build/inputs/nico_local_firmware_installer_binary`.

## NVUE component

`nico-hardware-shim` listens on `0.0.0.0:8765` by default and requires HTTP
Basic authentication. It implements the revision create, replace, apply, and
poll sequence used by the real DPU agent. Accepted access-VLAN or routed-VRF
intent is reduced to one VNI and reconciled into a fail-closed `br-vpc` OVS
bridge. The last projection is persisted atomically and restored at startup.

The service reads these required values from `/etc/vm/environment`:

| Variable | Purpose |
| --- | --- |
| `NVUE_USERNAME` | NVUE Basic-auth username. |
| `NVUE_PASSWORD` | NVUE Basic-auth password. |
| `DPU_FABRIC_ADDRESS` | Local fabric IPv4 prefix; its address becomes the VXLAN source. |
| `DPU_FABRIC_PEER_IPS` | Comma-separated, unique peer DPU IPv4 addresses. |

Its optional `NICO_HARDWARE_SHIM_LISTEN_ADDRESS`,
`NICO_HARDWARE_SHIM_CONFIG_DIR`, `NICO_HARDWARE_SHIM_STATE_DIR`,
`NICO_HARDWARE_SHIM_READY_FILE`, and
`NICO_HARDWARE_SHIM_BEHAVIORAL_READY_FILE` values override the documented
defaults in the source. TLS files default to
`/etc/nico-hardware-shim/tls.crt` and `tls.key`.

## Flint component

The flint component accepts the production query shape
`flint -d /dev/mst/mt*_pciconf0 q full`. It requires `DPU_FACTORY_MAC` and
prints only the firmware/VPD fields consumed by NICo. It does not create a
hardware snapshot, enroll a DPU, or emulate a Mellanox PCI device. The library
image creates an empty matching `/dev/mst` path at boot so NICo's production
enumerator reaches this explicit shim on generic QEMU hardware.

This component can be removed independently once the VM hardware model exposes
the BlueField PCI function, MST device, and firmware VPD expected by production
enumeration.
