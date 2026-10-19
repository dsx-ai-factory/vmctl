<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# BMC image with preloaded application

This native ARM64 child of `nico-netris/bmc` reuses the pinned mock application
already bundled by the shared BMC parent. It records that application's ID and
adds the demo's local alias; it does not import an archive or replace the parent
launcher. Missing application images fail startup, and Podman uses `--pull=never`.

Build the shared `library/bmc-arm64:latest` parent first, then run:

```sh
bash examples/nico-netris/build-arm64.sh
```

To rebuild only this child after its `nico-netris/bmc` parent is available:

```sh
bash examples/nico-netris/build-image.sh nico-netris/bmc-cached \
  examples/nico-netris/bmc-cached/build
```

`NICO_NETRIS_BMC_ARCHIVE` and `NICO_NETRIS_BMC_ARCHIVE_SHA256` are no longer
required. The deployment retains its existing `nico-netris/bmc-cached` tag and
local `BMC_MOCK_IMAGE` alias. The container ID is recorded at
`/etc/vm/bmc-cached-image-id` for acceptance.
Hardware profile, host/DPU role, identity, account state, and authorized power
target remain runtime configuration.

Run the isolated acceptance test on spark2:

```sh
python3 examples/nico-netris/tests/bmc-cached/run.py
```

It boots fresh host and DPU BMCs plus two blank targets on an isolated L2 network,
with no registry, NICo controller, DHCP server, or external egress. It checks the
cached container ID, authenticated localhost Redfish, and isolated ForceOff/On
transitions against actual VM states. All four VMs and their network are removed
on success or failure. DHCP and remote Redfish remain covered by the extended
demo's BMC OOB check.
