<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Pinned NICo `bmc-mock`

NICo's Apache-2.0 `bmc-mock` lives in the public
[`NVIDIA/infra-controller`](https://github.com/NVIDIA/infra-controller) workspace.
This directory owns the exact source revision and the small downstream change
used by the reusable BMC image:

- [`source.env`](source.env) pins the full `infra-controller` commit SHA, its
  immutable GitHub archive URL, the archive SHA-256 digest, and a downstream
  revision used to invalidate patched image tags.
- [`configurable-dpu-firmware.patch`](configurable-dpu-firmware.patch) is the
  complete readable source change. It adds four generated-machine CLI options,
  makes failed libvirt state reconciliation fail the originating Redfish
  mutation, and includes focused regressions for both behaviors.
- [`image-reference.sh`](image-reference.sh) derives the only default example
  tag from the upstream commit and downstream patch revision.
- [`build.sh`](build.sh) downloads only the pinned archive, verifies its digest,
  applies the patch with fuzz disabled, and builds the OCI image from that
  exact workspace.
- [`test.sh`](test.sh) performs the same archive and zero-fuzz patch checks and
  runs the focused Rust firmware-inventory and state-reconciliation
  regressions.

The pinned upstream source can be read directly at
[`cefabca687c50384d52161eea744349b947fb7ba`](https://github.com/NVIDIA/infra-controller/tree/cefabca687c50384d52161eea744349b947fb7ba/crates/bmc-mock).
The patch uses `DpuFirmwareVersions`, which already exists in upstream
`bmc-mock`; it does not replace the simulator. The downstream libvirt change
only makes an unapplied state mutation observable to its Redfish caller so the
controller can retry it.

The added options are:

```text
--dpu-bmc-firmware VERSION
--dpu-uefi-firmware VERSION
--dpu-cec-firmware VERSION
--dpu-nic-firmware VERSION
```

The NICo lab invokes the builder inside its `vm image build`; the derived image
reference for its embedded registry is:

```sh
./library/bmc/bmc-mock/image-reference.sh localhost:32000/nico
```

Run the source-level regression without building a VM or OCI image with
`./library/bmc/bmc-mock/test.sh`.

Updating the pin requires an intentional change to the commit, URL, and digest
in `source.env`, rebasing the patch onto that snapshot, and running the patched
Rust regression tests. Changing the patch without changing the pin requires a
downstream revision bump. An archive or source mismatch fails instead of
silently building a different `bmc-mock`.

Run the source regressions with:

```sh
just test-bmc-mock-source
```
