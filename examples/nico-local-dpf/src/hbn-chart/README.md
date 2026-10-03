<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo example HBN chart

Shared by the main lab and upstream HBN fixture. Native HBN templates/images
remain intact except for example-owned hardware packaging; provenance is in
[Chart.yaml](Chart.yaml). Published versions are immutable: bump the chart
version when contents change.

Adds read-only discovery adapters/SF inventory, native-image Supervisor
preparation, physical uplink MTU 9100 (including room for a 9000-byte tenant packet and DOCA overhead) and real NVUE probes. Keeps native
container-local PID namespaces and NVUE startup; neither `hostPID` nor
`hostNetwork` is enabled. Software-mode nodes keep `nl2doca` stopped. Nodes with
`/etc/nico-local-doca-on` retain the vendor daemon and reload helper. A ConfigMap hash triggers rollout;
pod recreation needs no repair patch. Native inputs still own tenant networks,
SF layout, credentials and HBN sidecar behavior.

Supervisor retries a failed native `nvued-startup` helper when ARM emulation
outlasts its socket wait. Successful application is not repeated; the native
startup validator and its deadline remain enabled.

`hbnSidecar.vxlanStartupProbe.timeoutSeconds` defaults to 10 so the five-second
OVS query can complete under ARM emulation without weakening its readiness check.

Fresh image builds publish/select this chart through NICo's
`[dpf.services.doca_hbn]` fields; first boot restores selection.
For a retained lab, publish/select on its management control plane between tests:

```sh
bash examples/nico-local-dpf/src/hbn-chart/tools/publish.sh \
  oci://localhost:32000/nico --plain-http
bash examples/nico-local-dpf/src/hbn-chart/tools/configure-site.sh \
  oci://192.168.49.250:32443/nico
```

Coordinate a NICo restart afterward to load the startup-only site configuration.
Do not install a second HBN workload alongside the NICo/DPF-owned one.

For the upstream fixture, select the same chart in a separate input:

```sh
python3 examples/nico-local-dpf/src/hbn-chart/tools/select-chart.py \
  dpu-service --repository oci://192.168.49.250:32443/nico \
  < UPSTREAM_DPU_SERVICE_HBN.yaml > FIXTURE_DPU_SERVICE_HBN.json
```

Set fixture `dpuServiceHBN` to that file's absolute path and configure the OCI
repository in Argo. The selector changes only the chart reference.
SFC/device-plugin mounts belong to the [hardware chart](../dpu-hardware-chart/README.md).

Local checks require Helm 3, Python/PyYAML and jq:

```sh
python3 examples/nico-local-dpf/tests/hbn-chart/test.py
bash examples/nico-local-dpf/tests/hbn-reconciliation/test.sh
```

`HELM` selects an alternate executable; `HBN_UPSTREAM_CHART` optionally supplies
the pinned original archive for native-render comparison.
