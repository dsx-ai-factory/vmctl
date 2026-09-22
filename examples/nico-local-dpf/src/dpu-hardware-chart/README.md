<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPF hardware-consumer chart

Packages native v26.4.0 SFC-controller and SR-IOV-device-plugin subcharts;
provenance is in [Chart.yaml](Chart.yaml). It adds read-only host sysfs mounts
with `HostToContainer` propagation so containers see the native auxiliary devices. The SF selector requests
Ethernet resources without RDMA and does not assume a fixed PF interface name.

SFC connects directly to the native OVSDB and OpenFlow sockets. The mlx5
backend attaches device TAPs to intercept bridges; no proxy rewrites SFC
transactions. Neither component's image, forwarding policy
or readiness is replaced.

Fresh lab images publish/select this chart. For a retained management control
plane, publish/select between tests:

```sh
CHART_DIRECTORY=examples/nico-local-dpf/src/dpu-hardware-chart \
  bash examples/nico-local-dpf/src/hbn-chart/tools/publish.sh \
  oci://192.168.49.250:32000/nico --plain-http
bash examples/nico-local-dpf/src/dpu-hardware-chart/tools/configure.sh \
  oci://192.168.49.250:32443/nico
```

The selector changes `spec.sfcController.helmChart` and
`spec.sriovDevicePlugin.helmChart` on DPFOperatorConfig with a resource-version
guard. DPF enables the appropriate component and Argo owns rollout.
It also sets `spec.monitoring.nodeProblemDetector.daemon.resources.limits.cpu`
to two CPUs for ARM emulation, retaining native checks, timeouts and other resources.
Bump the chart version before publishing changed contents.

Run `python3 examples/nico-local-dpf/tests/dpu-hardware-chart/test.py` with
Helm 3, Python/PyYAML and jq. `HELM` selects an alternate executable;
`DPF_UPSTREAM_CHART` optionally supplies the pinned archive for comparison.
