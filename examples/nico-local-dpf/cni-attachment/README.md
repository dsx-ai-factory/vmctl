<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Modeled-SF CNI checks

Exercises stock versus adapted ADD, CHECK, traffic, DEL, reattachment and
missing-device rejection. The adapter recognizes existing modeled hardware;
it does not allocate replacement devices, inject routes or hide CHECK errors.
This fixture does not prove Multus reconciliation or NICo/HBN networking.

## Local regressions

```sh
bash examples/nico-local-dpf/tests/cni-attachment/test.sh
```

These do not launch VMs. They cover translation, hardware recognition,
delegate integrity, error propagation and runner ownership/cleanup.

## Disposable ARM64 VM

Use the matching installed `vm` on Spark or another ARM64 KVM host, with
jq, tar and cached `library/ubuntu-26.04-arm64:latest`. Verify no earlier test
is active. Prepare a directory containing:

- ARM64 `ovs` and `hardware-init` built from this example, plus the real
  vendor `mlnx-sf` binary from the `mlnx-tools` package installed by
  [install-mlx5-driver.sh](../../../library/dpu/build/install-mlx5-driver.sh)
  (e.g. copied out of a built `library/dpu` image).
- Pinned, unchanged `ovs-upstream` from the [CNI base image](../cni-image/Containerfile).
- Static IPAM binary `static` (SHA-256
  `895ef6c5457b5061f4f8c7cb5549062d18ffef01a20d7ea312352e55f4673453`).
- [install-doca-openvswitch.sh](../dpu/install-doca-openvswitch.sh).

Use `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -buildvcs=false -trimpath`
for example binaries. To test the [packaged image](../cni-image/README.md),
also include its four image/checksum files and `ovs-stock-rebuilt`; the
payload's `ovs` must be the linked binary from that build.

```sh
bash examples/nico-local-dpf/cni-attachment/disposable.sh /absolute/path/to/payload
```

The guest installs DOCA OVS, creates a modeled SF and checks native CNI
lifecycle/packets, including a deliberately broken owned port that must fail
CHECK. Modeled uplinks also exercise the 1500-to-1550 MTU allowance.
The runner removes its VM/network on success or failure and retains logs in
the printed directory. Cleanup failure prints the exact retry command.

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
If recovery fails, the reservation remains held: do not delete its namespace
or move its representor to isolate CHECK, since that can destroy the veth pair.
Logs remain in the printed artifact directories.
