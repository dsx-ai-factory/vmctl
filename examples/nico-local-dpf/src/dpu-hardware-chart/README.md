<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPF hardware-consumer chart

Packages native v26.4.0 SFC-controller and SR-IOV-device-plugin subcharts;
provenance is in [Chart.yaml](Chart.yaml). It adds read-only host sysfs mounts
with `HostToContainer` propagation so containers see modeled hardware.
The OS must prepare those attributes and make host sysfs shared.

SFC mounts the OS-owned native OVS socket directory. The image binds
`/run/openvswitch` to `/run/nico-local-ovs` without request translation. Install that OS support before
selecting the chart. Neither component's image, device selection, forwarding
policy or readiness is replaced.

Fresh lab images publish/select this chart. For a retained management control
plane, publish/select between tests:

```sh
CHART_DIRECTORY=examples/nico-local-dpf/src/dpu-hardware-chart \
  bash examples/nico-local-dpf/src/dpu-hardware-chart/tools/publish.sh \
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
