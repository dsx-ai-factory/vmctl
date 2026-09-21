<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPF hardware-consumer chart

Packages native v26.4.0 SFC-controller, SR-IOV-device-plugin and node-problem-detector subcharts;
provenance is in [Chart.yaml](Chart.yaml). It adds read-only host sysfs mounts
with `HostToContainer` propagation so containers see modeled hardware.
The OS must prepare those attributes and make host sysfs shared.
License sidecars identify the vendored node-problem-detector files. Its native
health-check scripts retain their upstream contents.

SFC also mounts the OS-owned [OVSDB adapter](../ovsdb-proxy/README.md) sockets;
native OpenFlow remains directly connected. Install that OS support before
selecting the chart. Neither component's image, device selection, forwarding
policy or readiness is replaced.

SFC's native five-second `ovs-ofctl --bundle add-flows br-sfc` timeout can
expire under ARM emulation. The OS-owned [launcher](../ovs-ofctl/main.go)
raises only that invocation to thirty seconds, then replaces itself with the
native executable. Flow files, other commands, output and exit status remain
native. Install `/usr/local/libexec/nico-local-ovs-ofctl` on retained DPUs before
selecting this chart version.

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
to two CPUs for ARM emulation and selects the same chart through
`spec.monitoring.nodeProblemDetector.helmChart`. The OVS OOM check queries only
the current boot's kernel journal for the same five-minute window, keeping
service log volume outside its three-second deadline. Journal read errors
produce an unknown result instead of falsely reporting health. Native images,
other checks, timeouts and other resources are retained.
Bump the chart version before publishing changed contents.

Run `python3 examples/nico-local-dpf/tests/dpu-hardware-chart/test.py` with
Helm 3, Python/PyYAML and jq. `HELM` selects an alternate executable;
`DPF_UPSTREAM_CHART` optionally supplies the pinned archive for comparison.
