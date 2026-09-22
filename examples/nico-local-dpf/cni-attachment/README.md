<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Native SF CNI checks

Exercises stock versus adapted ADD, CHECK, traffic, DEL, reattachment and
missing-device rejection. The adapter recognizes existing native SFs;
it does not allocate replacement devices, inject routes or hide CHECK errors.
This fixture does not prove Multus reconciliation or NICo/HBN networking.

## Local regressions

```sh
bash examples/nico-local-dpf/tests/cni-attachment/test.sh
```

These do not launch VMs. They cover translation, hardware recognition,
delegate integrity, error propagation and runner ownership/cleanup.

## Retained DPU diagnostic

This mutates a temporarily reserved SF on `nico-local-dpf-dpu-1`, not the
installed CNI binary. Run only between tests, using the matching installed
`vm` and a separately built ARM64 diagnostic adapter:

```sh
bash examples/nico-local-dpf/cni-attachment/run.sh /absolute/path/to/ovs-adapter
```

The native device plugin reserves the SF through a resource-only pod.
Ownership checks reject attached or foreign devices; cleanup returns the SF
before releasing its reservation. Unrelated OVS errors still fail CHECK.
If recovery fails, the reservation remains held until its endpoint is recovered.
Logs remain in the printed artifact directories.
