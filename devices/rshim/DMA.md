<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# RShim bulk boot DMA

The RShim device supports an optional bulk transport for boot data. A patched
userspace `rshim` daemon registers guest memory through Linux VFIO, copies a
BFB chunk into that buffer, and writes its address, length, session and doorbell
sequence. The device copies the bytes synchronously into a bounded queue.
Acknowledgement means the guest buffer can be reused; it does not mean the BFB
has passed validation or that installation succeeded.

The extension is implemented entirely in the RShim device and its guest daemon.
It uses the existing `EnableDMA`, `Host().Memory()` and PCI vendor-capability
interfaces. It adds no vmctl daemon, CLI or stack-schema feature. Boot bytes
still pass through the existing BFB framing/CRC checks, managed boot media,
installer and readiness checks.

## Guest setup

The [guest source bundle](guest/) pins the upstream daemon revision and archive
checksum, applies a small integration patch, and builds the DMA transport. It
installs only `rshim`, preserving the image's `bfb-install`, service and config.
Build it inside the guest/image recipe:

```sh
bash guest/build.sh --prefix /usr/local --destdir /
```

The guest must have CUSE, VFIO PCI and a working IOMMU with a viable device
group. For an ARM `virt` guest, the existing stack setting
`machine_type: virt,iommu=smmuv3` enables the guest IOMMU. VFIO pins and maps
the process buffer; a raw userspace pointer is not a DMA address. No custom
guest kernel module is needed. Version 1 of this device extension promises a
coherent CPU copy from guest RAM through the existing native DMA interface.
The guest orders buffer stores before the doorbell and keeps the mapping alive
until acknowledgement. This is specific to the advertised RShim extension;
it does not enable DMA on an unrecognized physical device.

`VFIO_DMA_CC_IOMMU` is not a prerequisite: Linux uses that query for the IOMMU's
ability to enforce coherency against PCIe no-snoop transactions, which this
device does not issue. A zero result does not imply that its ordinary memory
reads are non-coherent. See the [Linux VFIO implementation](https://github.com/torvalds/linux/blob/v6.18/drivers/vfio/vfio_iommu_type1.c#L2215-L2223)
and [QEMU SMMUv3 coherency declaration](https://github.com/qemu/qemu/blob/v10.2.0/hw/arm/smmuv3.c#L258).

The daemon accepts `RSHIM_VMCTL_DMA` in its environment:

| Value | Behavior |
| --- | --- |
| `auto` (default) | Use DMA when the device advertises the supported extension and VFIO setup succeeds; otherwise use the ordinary FIFO. |
| `off` | Use the ordinary FIFO, useful for comparison with the same daemon build. |
| `required` | Refuse the attachment when DMA cannot be enabled; acceptance tests use this to detect silent fallback. |

There is no FIFO fallback after a DMA stream begins. A transfer error fails
that stream; a new upload/reset starts a new session. Console and network
traffic continue to use the existing TMFIFO transport.

NICo attaches the host-side RShim function to its DPU BMC VM, isolated from the
host NIC. DPF attaches it to a host VM and runs its daemon in the DMS container;
that container needs the patched daemon. DPF's current multifunction PCI layout
is expected to place its NIC and RShim in one IOMMU group, so it should retain
FIFO until that topology permits isolated RShim ownership. This is a source-based
expectation, not a completed DPF integration result. The daemon must not detach
an active NIC to make that group viable; `auto` keeps the FIFO path available
when DMA cannot be established.

## Discovery and registers

Drivers first scan standard PCI capabilities for vendor capability ID `0x09`.
They must not probe arbitrary unused BAR addresses on older devices: those
accesses are unsupported by the legacy model.

The extension's 32-byte capability is little-endian:

| Byte offset | Value |
| --- | --- |
| 0–2 | PCI capability ID, next pointer, length; owned by the native frontend |
| 3 | Version `1` |
| 4 | Magic `0x4d485352` (`RSHM`) |
| 8 | BAR index `0` |
| 12 | Register base `0x700000` |
| 16 | Register span `0x100` |
| 20 | Maximum chunk size `1048576` bytes |
| 24 | Flags `1`: synchronous guest-memory copy |
| 28 | Reserved, zero |

Registers use aligned, little-endian 64-bit accesses relative to that base:

| Offset | Access | Meaning |
| --- | --- | --- |
| `0x00` | RW | Guest DMA address |
| `0x08` | RW | Length, a positive multiple of eight up to 1 MiB |
| `0x10` | R | Current DPU session |
| `0x18` | RW | Expected DPU session for this submission |
| `0x20` | W | Doorbell: nonzero, increasing sequence number |
| `0x28` | R | Last accepted sequence number |
| `0x30` | R | Status |
| `0x38` | R | Maximum chunk size |

Status values are `0` idle, `1` accepted, `2` busy, `3` invalid request,
`4` DMA fault, `5` stale session and `6` unavailable/reset pending. Busy accepts
no bytes and can be retried with the same descriptor and sequence. Other
failures accept no bytes from that submission and terminate the guest stream.

The guest retains the mapped buffer until the doorbell completes and checks
both status and accepted sequence. The device never stores a guest pointer or
performs DMA from the background boot worker. A failed memory read may have
copied a prefix into private storage; that entire chunk is discarded.

The queue holds at most four DMA chunks plus the stock 512-word FIFO. Both
paths retain submission order, including a final padded FIFO word from a stock
daemon. A duplicate of the last accepted descriptor and sequence acknowledges
the existing copy without enqueueing it again. Older sequences and changed
descriptors at an accepted sequence are rejected. Sequence gaps are allowed.

DPU reset/disconnect invalidates the session and queued data. PCI function
reset clears staged addresses and status but preserves accepted data and
replay protection for the current DPU session; it does not reboot the DPU.

## Validation

Host-safe device and transport tests:

```sh
just build-rshim-assets
go -C devices/rshim test -race ./...
go -C devices/rshim vet ./...
just test-rshim-guest
```

The normal `just test-short` CI recipe includes these guest transport and
report checks. Set `RSHIM_SOURCE_ARCHIVE` to the checksum-pinned upstream archive
to additionally exercise the actual patched upstream boot and teardown functions.

On a prepared ARM64 Linux host with the matching `vm` client/daemon and
`library/ubuntu-26.04-arm64:latest` available:

```sh
bash devices/rshim/standalone/dma-test.sh \
  build/rshim-dma-results /path/to/bf-bundle-3.4.0-92_26.04_ubuntu-24.04_64k_prod.bfb
```

Use a new artifact directory for each run. This workflow owns and removes its
two fixture VMs. It builds the daemon inside
the host guest, uploads the same checksum-verified stock BFB with DMA disabled
and required, verifies malformed-BFB rejection and the genuine BFB kernel and
initramfs boot in each run, and reports measured upload times. It requires a
successful DMA byte-count record for the complete BFB and verifies that the
baseline used FIFO, so fallback cannot produce a passing DMA comparison. It
does not qualify a complete NICo or DPF
installation; those examples retain their own end-to-end acceptance workflows.

### Measured acceptance run — October 28, 2026

The standalone workflow passed on the ARM64 EC2 test host (`m8g.metal-24xl`),
using a four-vCPU/4 GiB RShim host guest and a four-vCPU/16 GiB DPU guest. Both
runs used the same patched daemon and checksum-verified 1,556,838,472-byte BFB:

| Transport | Upload seconds | MiB/s |
| --- | ---: | ---: |
| FIFO (`off`) | 655.48 | 2.265 |
| DMA (`required`) | 7.32 | 202.830 |

That paired run measured an **89.5× upload speedup**. Timing covers opening,
writing and closing the boot stream, including its reset, but excludes the
subsequent kernel boot. DMA reported 95,022 chunks and the complete byte count
with no transport error. The initial implementation uses 16 KiB chunks.
Both modes rejected a malformed BFB, then booted the official BlueField kernel
and initramfs. The workflow exited zero and removed both fixture VMs.

Linux device race tests and vet, sanitizer-enabled guest transport/VFIO tests,
actual upstream write/close/teardown tests and the report checks passed. A
regression reproduced the overly strict `VFIO_DMA_CC_IOMMU` rejection with the
previous guest code and passed with the corrected check described above.

Local evidence is in `build/rshim-enhance-20261028/results-4/` (ignored build
output), including `result.json`, per-mode upload logs, scoped daemon journals
and serial transcripts. This qualifies the standalone transfer and boot path;
full NICo/DPF image builds and provisioning runs remain separate qualification
work, including the DPF PCI-isolation limitation described above.
