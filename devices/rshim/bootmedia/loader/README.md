<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# ARM64 EFI boot adapter

`just build` rebuilds `bootaa64.efi` using Clang and LLD. The checked-in binary
is embedded in the RShim device package; it contains only the accompanying
source. It loads `LINUX.EFI` from its own filesystem and supplies the bounded
ASCII `CMDLINE` as UTF-16 EFI load options. The Linux initrd vendor device
path exposes `INITRD` through the standard `LoadFile2` protocol, using reads
of at most 1 MiB. This avoids firmware rejecting a single large initramfs read.
`just test` checks size negotiation, chunking, buffer bounds and read failures.
Errors identify the failed stage and EFI status
on the firmware console.

The adapter implements the standard
[UEFI boot-services and system-table ABI](https://github.com/tianocore/edk2/blob/master/MdePkg/Include/Uefi/UefiSpec.h)
and [loaded-image protocol](https://github.com/tianocore/edk2/blob/master/MdePkg/Include/Protocol/LoadedImage.h).
The initrd protocol follows the
[Linux boot protocol](https://docs.kernel.org/arch/x86/boot.html#efi-handover-protocol-deprecated)
and the
[Linux EFI stub](https://github.com/torvalds/linux/blob/v6.18/drivers/firmware/efi/libstub/efi-stub-helper.c).
It supplies a virtual-platform boot handoff, not BlueField ROM/ATF emulation or
firmware authentication. BFB record validation precedes media creation.
