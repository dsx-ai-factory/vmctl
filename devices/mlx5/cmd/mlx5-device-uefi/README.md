<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# mlx5 with stock ARM64 UEFI

This device package supplies the existing upstream iPXE `golan` Ethernet driver
as an ARM64 PCI expansion ROM on its `host` port. Stock EDK II/AAVMF firmware
loads that driver from the emulated NIC and uses its Simple Network Protocol
(SNP) interface for HTTP boot. The firmware image and guest disk do not contain
the driver. The `dpu`, `dpu-b`, and `server` ports retain their usual interfaces.

Build the ROM before building the device package:

```sh
./devices/mlx5/cmd/mlx5-device-uefi/build-rom.sh
```

The script downloads and verifies a pinned iPXE source archive. Building on
an x86 host requires the `aarch64-linux-gnu-` cross compiler; `CROSS` can override
that prefix. Standard iPXE build dependencies, curl, Python 3, make, tar, patch,
and a host C compiler (`HOST_CC`, default `cc`)
are required. `IPXE_BUILD_DIR`, `IPXE_JOBS`, and `IPXE_DEBUG` are optional.
Generated ROM bytes, their hash and provenance (`../../internal/optionrom/rom/SOURCE.json`), and the iPXE
license are generated in `../../internal/optionrom/rom/` and kept outside Git.
This directory is shared with the consolidated `mlx5-direct` entrypoint. The generated ROM is embedded by Go when the
device package is built. Keep the corresponding source archive with any
distributed ROM.

The build uses upstream `CONFIG=qemu`. This selects `EFI_DOWNGRADE_UX`, leaving
boot selection and the first HTTP download to UEFI's network stack instead of
installing iPXE's competing LoadFile boot service. A local patch binds each
successful NODNIC probe to its own removal callback. Upstream re-queries PCI
capabilities during removal; a failed query at `ExitBootServices` can select
normal-driver cleanup for NODNIC private state and crash the firmware.
The patch avoids that teardown-time query, without changing normal-driver
cleanup. Its SHA-256 is recorded in `../../internal/optionrom/rom/SOURCE.json`, and patched source trees
are cached separately by patch hash. No proprietary NVIDIA option ROM is used.
The generated ROM is unsigned;
the tested firmware has Secure Boot disabled.

The ROM build runs `test-driver-dispatch.py` with the host C compiler before
cross-compiling. It compiles the actual iPXE probe/remove dispatch with mocked
hardware operations and covers capability changes, mixed driver modes, and
failed probes. It fails on the unpatched pinned source. A live regression must
chainload an ARM64 Linux kernel and initramfs through the native NIC and reach
Linux past `ExitBootServices`; an iPXE banner alone does not exercise teardown.

Point the existing stack device build entry at this directory. A blank host
can use `firmware: /usr/share/AAVMF/AAVMF_CODE.fd`, `arch: aarch64`, and an
explicit `nics: []` under stack format `0.6`. Bind its sole native device to
this package's `host` port. Bind the DPU to the same device's `dpu` and `server`
ports and configure its existing software OVS forwarding to the PXE network.
Use the normal `vm stack up` workflow; provision the DPU backend and forwarding
before booting the blank host. The private native QEMU frontend must include
PCI ROM support. Older frontends cannot run a device declaring `pci_rom_bytes`.

The DHCP service should return an ARM64 EFI payload for the UEFI HTTP client
(architecture 19, vendor class `HTTPClient`). A downloaded `snponly.efi` uses
the same SNP interface; return its second script when DHCP user class is `iPXE`.
Stock firmware may try PXE IPv4 and IPv6 before reaching HTTP IPv4, so allow
those attempts to time out when only HTTP boot is provisioned.

The emulator implements the Ethernet NODNIC revision 1 register interface,
one port, UAR send doorbells, DMA receive descriptors, and polling completions.
Preboot traffic traverses the same DPU packet connection and port policy as
the Linux driver. DMA faults stop preboot queues; disabling the interface or
resetting the device releases their state. The firmware interface has a
4 KiB ring limit and a 1024-entry completion queue. Interrupt delivery and
InfiniBand preboot are not advertised as part of this interface.
