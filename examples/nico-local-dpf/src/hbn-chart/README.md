<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# NICo example HBN chart

Shared by the main lab and upstream HBN fixture. Native HBN templates/images
remain intact except for example-owned hardware packaging; provenance is in
[Chart.yaml](Chart.yaml). Published versions are immutable: bump the chart
version when contents change.

Uses native SF parent metadata and the board platform adapter, with Supervisor
preparation, physical uplink MTU 9216 and real NVUE probes. Keeps native
container-local PID namespaces and NVUE startup; neither `hostPID` nor
`hostNetwork` is enabled. Unsupported `nl2doca` stays stopped. A ConfigMap hash triggers rollout;
pod recreation needs no repair patch. Native inputs still own tenant networks,
SF layout, credentials and HBN sidecar behavior.

The existing privileged HBN initializer queries representors in the DPU network
namespace through its mounted `/host/proc/1/ns/net`. Endpoint discovery stays in
the pod namespace; changing filesystem roots alone cannot expose the DPU's
devlink ports. Representor lookup and receive-offload setup run in that DPU
namespace; the separate Supervisor preparation container needs no additional
privileges.

The initializer disables kernel GRO on `p0`, `p1`, and the two discovered HBN
uplink representors. The example's OVS userspace datapath does not enable
userspace TSO, so GRO aggregates can exceed its receive buffers and be dropped.
HBN's native SF endpoints keep their offloads. Queue sizes and device offload
capabilities are unchanged.

Supervisor retries a failed native `nvued-startup` helper when ARM emulation
outlasts its socket wait. Successful application is not repeated; the native
startup validator and its deadline remain enabled.

The example supplies NVUE log rotation with `pkill`, which is present in the
pinned HBN image; its stock hook uses the missing `killall` binary. The DPU
image's AppArmor configuration permits the vendor rotation helper under a
confined child profile. Without working rotation, the rsyslog outchannel stops
at 1 MiB and the startup validator can miss NVUE's configuration-applied event.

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
