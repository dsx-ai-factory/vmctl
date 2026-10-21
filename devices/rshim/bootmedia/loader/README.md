<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# ARM64 EFI boot adapter

Only the C source is checked in. From the repository root, run
`just build-rshim-assets` with Clang and LLD on `PATH` before `vm devices build`,
`vm stack build`, or `vm stack up` compiles RShim. On Ubuntu, install the build
tools with `sudo apt-get install clang lld`. The repository's RShim Go test and
analysis recipes run this preparation automatically; building the core `vm`
command alone does not require LLVM.

The build writes `build/bootaa64.efi` in this directory. This ignored output is
embedded in the device package and included in the normal device build cache
inputs. Object files use a private temporary directory and are removed even on
failure. The EFI timestamp is fixed for reproducible output with the same
toolchain. Re-run preparation after changing the loader source or toolchain.
Published device packages contain the compiled loader and need no LLVM tools
at runtime. `just build` in this directory performs the same preparation.

The loader loads `LINUX.EFI` from its own filesystem and supplies the bounded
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
