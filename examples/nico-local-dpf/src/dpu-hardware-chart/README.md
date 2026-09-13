# Native DPF hardware consumers on modeled DPUs

This lab chart carries only the SFC-controller and SR-IOV-device-plugin
subcharts from pinned `dpu-networking:v26.4.0`. The upstream repository and
archive digest are recorded in `Chart.yaml`. It is example-owned packaging,
not a change to DPF source or either native container image.

Each native DaemonSet receives the DPU
host's `/sys`, read-only with `HostToContainer` propagation. Real hardware
appears in every sysfs mount; the example's bind-mounted hardware attributes
do not. This exposes those attributes to native hardware discovery, including
later SF/VF changes. Host `/sys` must be shared, and the hardware shims must
already have prepared it. No forwarding, resource inventory, device-plugin
selectors or readiness is synthesized by this chart.

SFC additionally mounts the OS-owned adapter's `/run/nico-local-ovs` at its
hard-coded `/var/run/openvswitch`, and the native host OVS directory read-only
at `/run/nico-native-ovs`. The DPU OS supplies
`nico-local-ovsdb-proxy.service` and the [Go adapter](../ovsdb-proxy/README.md).
Only modeled VF insertions change provider from `dpdk` to `system`. Native
OpenFlow remains directly connected through a pathname symlink; no flows,
MTU, status or port lifecycle are implemented by the adapter. The chart adds
no container, image, initializer or repair loop. Directory mounts and the
OS unit's preserved runtime directory allow socket replacement on restart.
Install the OS support **before** selecting chart 0.2.0; a retained old BFB
does not contain it simply because the chart has changed.

Both components default to disabled, as in the native networking chart.
DPF enables the component belonging to each DPUService and supplies native
images, network values and pull-secret references. Other DPF components keep
their existing chart. `global.labHardware.enabled=false` is only for native
render comparisons; it does not expose the modeled hardware.

Publish using the shared chart publisher on the management control plane:

```sh
CHART_DIRECTORY=examples/nico-local-dpf/src/dpu-hardware-chart \
  bash examples/nico-local-dpf/src/hbn-chart/tools/publish.sh \
  oci://192.168.49.250:32000/nico --plain-http
bash examples/nico-local-dpf/src/dpu-hardware-chart/tools/configure.sh \
  oci://192.168.49.250:32443/nico
```

The second command changes only `spec.sfcController.helmChart` and
`spec.sriovDevicePlugin.helmChart` on the sole DPFOperatorConfig, with a
resource-version guard. DPF and Argo own the resulting DaemonSet rollout.
Do this between tests, never as assistance during an upstream run. Published
versions are immutable; bump the version before publishing changed content.

The example image build and first boot select this same source-owned chart.
Rebuild changed image parents explicitly before their children. A source
change outside the image build directory still requires a manual rebuild;
do not change the core cache or planner to compensate.

Run `python3 examples/nico-local-dpf/tests/dpu-hardware-chart/test.py` with Helm
3, Python/PyYAML and jq available. Set `HELM` for an alternate Helm executable
and optionally `DPF_UPSTREAM_CHART` to the pinned original chart archive for
an exact rendered-resource comparison.
