# NICo example HBN chart

One source-owned chart for the normal NICo DPF example and the upstream HBN
fixture. This is **lab packaging**, not an upstream HBN or DPF source patch.
It retains the native `doca-hbn` 3.4.0 templates and values, with the explicit
virtual-hardware additions below. The original chart repository and archive
SHA256 are recorded in `Chart.yaml`. The separate chart name/version is
`nico-local-hbn:0.1.0`; `appVersion` still selects native HBN
`3.4.0-doca3.4.0`. Bump the chart version when publishing changed contents;
do not overwrite a published version.

## Hardware boundary

- `hostPID`, **not** `hostNetwork`.
- Read-only `hbn-ip`, `platform-detect`, and the modeled SF inventory directory
  in native HBN initialization and its main container. Missing host files
  fail the mount; the chart does not manufacture substitute binaries.
- A native-image init container after `hbn-init` and before `hbn-sidecar`
  prepares Supervisor configuration: real NVUE runs in the foreground and
  the unsupported `nl2doca` hardware offload daemon remains stopped.
- That initializer sets the modeled physical OVS uplinks to MTU 9216
  (`labHardware.uplinkMTU`), leaving tenant/SF MTUs to the supplied configuration.
- Startup/readiness probes contact the real NVUE unix socket. Native sidecar
  behavior and its VXLAN startup probe are unchanged.

The preparation script is carried by a release-scoped ConfigMap and its hash
is part of the Pod template. Pod recreation needs no post-deployment patch or
repair watcher. The chart does not own tenant routes, VRFs, VNIs, BGP policy,
IPAM annotations/readiness gates, SF counts or passwords. Those remain the
normal NICo or upstream test inputs. `labHardware.enabled=false` is available
for native-render comparison, not as a working virtual-hardware deployment.

## Shared deployment artifact

The example control-plane image uploads this source directory, packages and
publishes it to its existing lab registry, and selects it through NICo's
supported `[dpf.services.doca_hbn]` chart fields. First boot restores only that
selection after the topology Helm writer, before starting NICo. Argo retains
ownership of the full rendered DaemonSet and ConfigMaps.

For a retained example, publish the same source explicitly on its management
control plane, with `helm` in PATH:

```sh
bash examples/nico-local-dpf/src/hbn-chart/tools/publish.sh \
  oci://localhost:32000/nico --plain-http
bash examples/nico-local-dpf/src/hbn-chart/tools/configure-site.sh \
  oci://192.168.49.250:32443/nico
```

Use the deployed registry's reachable TLS address (the example's
`NICO_DPF_HELM_REPOSITORY` supplies it when the second command has no argument).
The selector changes only the three chart fields and preserves the ConfigMap
resource version. It does **not** restart NICo: coordinate its restart so it
reads the new startup-only service configuration. Do not `helm install` a
second HBN workload alongside the NICo/DPF-owned one.

For the upstream fixture, prepare a separate DPUService input before the run:

```sh
python3 examples/nico-local-dpf/src/hbn-chart/tools/select-chart.py \
  dpu-service --repository oci://192.168.49.250:32443/nico \
  < UPSTREAM_DPU_SERVICE_HBN.yaml > FIXTURE_DPU_SERVICE_HBN.json
```

Set `dpuServiceHBN` in the fixture configuration to the absolute path of that
JSON file. JSON is accepted as Kubernetes YAML. Only its chart reference
changes; the native HBN image, four-SF layout and entire networking
configuration are retained. Both deployments use the **same chart version**;
no variant chart or upstream test source edits are required. The management
cluster must have the OCI repository configured for Argo before running.

This chart does not solve the separate PF/VF wire-isolation issue or automate
SFC/device-plugin hardware mounts. Those remain prerequisites for an
unassisted HBN test. No throughput or network success follows from rendering
this chart.

## Local checks

Requires Helm 3, Python 3.11+ with PyYAML, and jq; no cluster or Git access:

```sh
python3 examples/nico-local-dpf/tests/hbn-chart/test.py
bash examples/nico-local-dpf/tests/hbn-reconciliation/test.sh
```

Set `HELM` to an alternate installed Helm executable if needed. Optionally set
`HBN_UPSTREAM_CHART` to the pinned original chart archive for a complete
native-render comparison. Tests check both SF layouts, unchanged native
configuration, rejection without hardware accommodations, input-only chart
selection and self-contained packaged rendering.

Changed parent images require explicit `vm image build` commands before their
children. In particular, force-rebuild the example control-plane image when
changing this out-of-build-directory chart source; do not change the core
cache or CI planner to make its parent rebuild automatically.
