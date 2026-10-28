<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# RShim userspace DMA extension

This directory is a self-contained build input for an optional virtual RShim
transport. `build.sh` verifies the upstream archive identified by `source.env`,
applies `rshim-vmctl-dma.patch`, adds `src/`, and builds the daemon with upstream
Autotools. It installs only `rshim`; the owning image retains its `bfb-install`,
service definitions, configuration and package notices. The upstream revision is
`3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d` (2.10.0), independent of the released
2.7.3 package supplying the existing installer scripts.

Stage this complete directory inside the image build context before cache
lookup. On Ubuntu, the build needs `build-essential autoconf automake pkg-config
libpci-dev libusb-1.0-0-dev libfuse3-dev curl ca-certificates patch`.

```sh
bash guest/build.sh --prefix /usr/local --destdir /
```

`RSHIM_SOURCE_ARCHIVE` can identify a previously downloaded archive; it must pass
the same pinned SHA256 check. `RSHIM_BUILD_JOBS` defaults to 2. Neither mode starts
the daemon or modifies an existing service.

## Activation and fallback

`RSHIM_VMCTL_DMA` is a daemon environment variable:

| Value | Behavior |
| --- | --- |
| `auto` (default) | Enable DMA only after recognizing the capability and registering a buffer; otherwise select FIFO before the stream starts. |
| `off` | Use the legacy FIFO with the same patched daemon. |
| `required` | Reject device setup if DMA cannot be enabled; do not fall back to UIO/direct access. |

DMA needs the existing Linux `vfio-pci`/TYPE1 interface, a guest IOMMU, a viable
IOMMU group and enough locked-memory allowance for the bounded
buffer. It never unbinds sibling devices to make a group viable. Plain QEMU ARM
`virt` has no guest IOMMU by default. UIO/direct access remains available to the
automatic and off policies, but cannot activate this extension.

The exact 32-byte PCI vendor capability and register definitions are validated
before extension MMIO is accessed. Version 1, flag 1 guarantees a synchronous,
coherent CPU-memory copy by the virtual device. `VFIO_DMA_CC_IOMMU` reports
whether an IOMMU can enforce coherency against PCIe NoSnoop requests; this
CPU-copy transport cannot issue such requests and does not require that separate
capability. See [Linux's enforcement rationale](https://github.com/torvalds/linux/blob/v6.18/drivers/vfio/vfio_iommu_type1.c#L2215-L2223)
and [QEMU's RAM-copy path](https://github.com/qemu/qemu/blob/v10.2.0/system/physmem.c#L3127-L3133).
Unknown versions or flags retain FIFO behavior. The buffer is registered device-readable
only, at a page-aligned IOVA inside a kernel-reported usable range. The initial
implementation retains upstream's 16 KiB write chunks; an advertised lower limit
can produce shorter writes. Version 1 requires synchronous device copying before
acknowledgment. A busy reply consumes no bytes and preserves the descriptor for
retry. A fault, stale session, interruption, timeout or unavailable device aborts
the DMA stream; it does not resend data through FIFO. Unmapping and buffer
release are serialized with transfer access, including daemon teardown.

The final padded word uses the selected transport. For DMA it must be accepted
before boot-mode close is published; legacy FIFO/USB ordering is retained.
Existing BFB parsing, image validation, boot ownership and readiness checks are
unchanged.

Successful activation logs `vmctl-dma enabled max_chunk=<bytes>`. Closing the
stream reports:

```text
vmctl-dma boot-close mode=dma chunks=<count> bytes=<count> error=0
```

`mode=fifo` has zero DMA counters. `mode=failed` records the negative error code.
Byte totals include final alignment padding and any configuration bytes appended
by the installer. These counters establish transport use, not successful OS
installation or readiness.

## Tests

```sh
bash guest/tests/run.sh
RSHIM_SOURCE_ARCHIVE=/path/to/pinned-source.tar.gz bash guest/tests/run.sh
```

Portable C tests cover discovery, range boundaries, retry descriptors, ordering,
session changes, errors and fallback. On Linux the same command also exercises
the actual VFIO setup/teardown code with mocked syscalls, including failed and
partial unmaps. With the pinned archive, it applies the patch and compiles the
actual upstream boot-write/release functions against fake device callbacks to
check irregular input sizes, final padding, cancellation and timeout behavior.
All C tests use AddressSanitizer and UndefinedBehaviorSanitizer. Full Linux daemon
compilation and a device-backed upload remain separate integration checks.
