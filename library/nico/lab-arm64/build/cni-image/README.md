<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Stock OVS CNI image

This example mirrors the pinned ARM64 vendor OVS CNI image unchanged. There is
no linked adapter, DPDK-to-system translation, or downstream CNI source patch.

```sh
output=$(mktemp -d /tmp/nico-stock-cni.XXXXXXXX)
bash library/nico/lab-arm64/build/cni-image/export-stock.sh "$output"
export NICO_LOCAL_OVS_CNI_ARTIFACTS="$output"
bash examples/nico-local/run.sh
```

`export-stock.sh` verifies the architecture and exports the image archive,
config digest and reference. Image construction publishes that archive into
the lab registry and selects it through `DPFOperatorConfig.spec.ovsCNI.cni.image`.
`verify-dpf.sh` checks the selected image on every DPU. Port readiness and
host-to-host traffic remain separate acceptance checks.
