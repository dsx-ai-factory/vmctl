<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo example HBN chart

The main lab now selects stock `doca-hbn` 3.4.0 from NVIDIA at build and boot
time. This custom chart is retained for explicit compatibility experiments. Native HBN templates/images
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

Build and first boot select stock HBN through NICo's `[dpf.services.doca_hbn]`
fields. To restore that selection on a retained control plane:

```sh
bash examples/nico-local-dpf/src/hbn-chart/tools/configure-site.sh
```

Restart NICo afterward to load the startup-only site configuration. DPF may
require its external maintenance acknowledgment before moving nodes to the new
service version. Do not install a second HBN workload alongside the owned one.

For explicit custom-chart experiments, publish with `tools/publish.sh` and use
`tools/select-chart.py site-config --repository OCI_REPOSITORY` to transform a
saved site ConfigMap. First boot restores the stock selection.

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
