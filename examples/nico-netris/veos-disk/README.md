<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# User-supplied Arista vEOS disk

Use the 64-bit variant for the x86_64 Netris Arista agent.
Obtain the vEOS64-lab 4.34.7M QCOW2 disk from Arista yourself. The recipe does not
fetch vendor media. Keep the downloaded disk outside the checkout or in ignored
`output/` storage. From the repository root, use the installed `vm` matching its
daemon through the staging wrapper:

```sh
PKR_VAR_source_disk=/absolute/path/to/vEOS64-lab-4.34.7M.qcow2 \
  bash examples/nico-netris/build-image.sh nico-netris/veos64-lab \
    examples/nico-netris/veos-disk/build
```

The wrapper copies the media into the ignored `build/inputs/` directory before
cache lookup. The recipe consumes only that staged copy, so replacing the input
invalidates the normal build cache. Keep space for the input and packaged copy.

Packer's shell-local packaging step logs the checked path, confirms presence,
and reports the source SHA256. Missing input fails the build with a warning,
expected path, and corrective command hint. Empty files, non-QCOW2 content,
backing-file references, and external data-file references also fail. To enforce
an independently recorded checksum, add `--arg source_disk_sha256=HEX_DIGEST`.
Without that argument, the logged digest records provenance, not authenticity.

The output is an unchanged disk artifact. This recipe does not boot EOS,
install Netris, or add a bootloader. Both supplied 4.34.7M disks contain Aboot 8.0.2
and start EOS without a separate ISO on spark2. The vEOS64 variant reports
`Architecture: x86_64`; the original vEOS variant reports `i386`.
Version 4.34.7M and the virtual platform remain unqualified with Netris; image packaging is not an enrollment test.

Run the input checks without vendor media or a VM:

```sh
python3 examples/nico-netris/veos-disk/test-package.py
```
