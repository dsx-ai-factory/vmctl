<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Upstream DPF test configurations

These profiles document the configuration required to exercise DPF 26.4 against
native ARM64 KVM VMs, the mock mlx5 device, and the repository DPU OS. They
supplement the base topology and its provisioning workflow. See
[results](RESULTS.md) for coverage and [validation](../VALIDATION.md) for the
build and provisioning checks.

## Baseline and inputs

Run Kubernetes and Helm commands inside the management VM. Set
`MGMT_KUBECONFIG` and `DPU_KUBECONFIG` to the management and target DPU cluster
admin kubeconfigs. Use the DPF version pinned in [versions.env](../versions.env)
for the source checkout, runner, charts, and fixtures. Supply a Ready BFB built
from the repository DPU OS, a DPUFlavor, reachable service images and charts,
and the Redfish reboot handler described below. Credentials and generated
kubeconfigs are deployment inputs, not checked-in artifacts.

The base topology provides two host/DPU pairs and one DPU control plane.
Multi-cluster tests require a second control plane. Configure management with
8 vCPUs and 8 GiB RAM for the operator and observability components.

| Test family | Required configuration | Coverage constraint |
|---|---|---|
| Core API and metrics | Application fixtures, NodeSRIOV controller, kube-state-metrics | Admission coverage does not establish host device-plugin management |
| OVS/DPDK and SFC | SF resources, OVS CNI, SFC controller, IPAM, exclusive RDMA namespace mode, physical uplink | Ethernet/DPDK coverage does not establish RDMA traffic support |
| Logging | Loki, OTel collection on management and host nodes, host Multus | Ephemeral log storage; no Prometheus remote-write coverage |
| VPC | 16 VFs, matching flavor, available OVN NodePorts | Functional tests exclude hardware throughput |
| Provisioning and lifecycle | Repository BFB, Redfish proxy, cluster registration, reachable registry, reboot handler, board controller | Same-payload reprovisioning is not an OS version upgrade |
| Multi-cluster IPAM | Two control planes, one DPU per cluster, per-cluster pools, aggregate Flannel CIDR | Additional topology beyond the base stack |
| HostAgent and host drain | RShim/HostAgent provisioning | Not supported by the Redfish profile |
| RDMA traffic and hardware throughput | Corresponding device data path and performance capability | Outside current mock-device coverage |

Run groups sequentially because upstream cleanup labels overlap. Use normal
controller cleanup between profiles and retain per-run reports outside the
source tree. A profile requirement is not evidence of a passing test.

## Build the upstream runner

On the ARM64 host, with Go in `PATH`, provide a new output directory:

```sh
examples/dpf/test-configs/build-runner.sh /var/tmp/dpf-e2e
```

The directory contains the unmodified pinned DPF source, a static ARM64
`e2e.test` binary, version information, and checksums. Copy it to the management
VM for execution. Configuration files, cluster credentials, and reports belong
in deployment-owned directories outside the source tree. Select the fixtures
and prerequisite services described by each profile before running its tests.

Build the dummy-service and network-test images from the same source:

```sh
examples/dpf/test-configs/build-images.sh /var/tmp/dpf-e2e /var/tmp/dpf-test-images
```

This requires Docker on the ARM64 build host. The output contains a container
image archive, image references, and checksums; the script does not publish
images. The default namespace is `nvcr.io/0494871591892252/devtech-core`.
Make these images available in the deployment's registry and configure the
test fixtures to use those reachable references before provisioning DPUs.

## Admission smoke tests

After base provisioning completes, run:

```sh
examples/dpf/test-configs/run-core-smoke.sh /var/tmp/dpf-e2e
```

This selects the upstream invalid-IPAM admission test and the two NodeSRIOV
configuration admission tests. The optional NodeSRIOV controller is enabled
by the base operator configuration. The runner preserves suite-owned
infrastructure and writes `/var/lib/dpf/reports/core-smoke.json` in management.
These checks do not establish device-plugin pod management or data-path coverage.

The upstream cross-cluster chain tests require the provisioning setup that
initializes their DPU-cluster clients. Selecting those tests with `!Provisioning`
without that setup causes an uninitialized-client panic; they are not part of
the admission-only runner.

## Core API and metrics profile

Run against an already provisioned cluster with label filter
`DPFSystem && !RequiresNodes && !Provisioning && !SDN && !SNAP && !DPFVPCOVN`.
The explicit exclusions matter: upstream BeforeSuite otherwise enters additional
provisioning/service setup even when the focus selects only API checks.
Use the application fixtures for `dpuDeployment`, `dpuServiceConfiguration`, and
`dpuServiceTemplate`, rather than the upgrade fixtures, for core tests.

The NodeSRIOV admission tests require the optional controller:

```sh
kubectl --kubeconfig="$MGMT_KUBECONFIG" -n dpf-operator-system \
  patch dpfoperatorconfig dpfoperatorconfig --type=merge \
  -p '{"spec":{"nodeSRIOVDevicePluginController":{"disable":false}}}'
```

Management metrics checks expect the upstream test kube-state-metrics service,
in addition to DPF's own in-cluster metrics service. Run Helm inside management,
with the DPF 26.4 source checkout as the working directory:

```sh
helm --kubeconfig="$MGMT_KUBECONFIG" upgrade --install kube-state-metrics \
  kube-state-metrics --repo https://prometheus-community.github.io/helm-charts \
  --version 5.25.1 --namespace dpf-operator-system \
  -f deploy/helmfiles/values/kube-state-metrics.yaml \
  --set prometheus.monitor.enabled=false --wait --timeout 5m
```

Enabling admission validation does not satisfy the separate managed-pod test's
`HostNetworkReady` prerequisite. DPF 26.4 HostAgent skips Redfish-provisioned DPUs, so that test is classified
as requiring RShim/HostAgent provisioning.

## Logging and host CNI

Logging tests require Loki and file-log collection on every management-cluster
node, including host workers. Use DPF's `monitoring.yaml` chart versions:
Loki 6.53.0 and OpenTelemetry Collector 0.146.0. Apply upstream values first,
then the overlays in [logging/](logging/). The Loki overlay uses an explicit
writable emptyDir at `/var/loki`; disabling persistence without this mount
causes a read-only-filesystem crash. These test logs are ephemeral. The OTel
overlay retains upstream log export to Loki, reduces memory for this lab, and
uses debug export for metrics because no Prometheus remote-write backend is
installed. This is log-delivery coverage, not Prometheus integration coverage.

Use `helm --kubeconfig="$MGMT_KUBECONFIG"` inside management. Apply the upstream values and overlay together so all management nodes collect
logs. Set DPF's
`spec.monitoring.openTelemetryCollector.logging.endpoint` to the management
collector's reachable OTLP HTTP endpoint for this deployment.

Host workers require Multus configured for the management cluster. Install the upstream NetworkAttachmentDefinition CRD and the DPF
26.4 `deploy/charts/dpu-networking/charts/multus` chart as `host-multus` in
`kube-system`, with `--set-json global.serviceDaemonSet={}`. If the CRD was
installed separately, assign its Helm ownership to this release before chart
installation. Verify all Multus pods are ready and its generated kubeconfig uses
the current cluster; do not print tokens or copy credentials between clusters.

## SFC physical uplink profile

The SFC MTU test requires the `p0` physical port on `br-sfc`. DPF can recreate
that port without `options:dpdk-devargs` after a previous test deletes it. With
the native DOCA/DPDK OVS this yields `ofport=-1` and `Invalid argument`; local
SF-to-SF traffic can work while cross-DPU traffic cannot.

Run
[sfc/configure-uplink.sh](sfc/configure-uplink.sh) as root inside **both** DPUs
between batches, after the preceding test's cleanup completes. It restores the
repository initializer's PCI/probe options and waits for a valid OpenFlow port.
It changes no OS files, packages, global OVS settings, or device implementation.
Do not run a background repair loop during a test. Verify the configured starting state before running the tests.

Test groups sharing upstream cleanup labels must run sequentially. They can
delete each other's resources even when their Ginkgo focus expressions differ.

## Core deployment fixture

The upstream API-only deployment fixture references `bf-bundle`. Copy it to a
profile-owned fixture and set `spec.dpus.bfb` to the Ready repository-OS BFB
for this deployment; point `dpuDeployment` in the e2e configuration at that copy. Keep its deliberately nonmatching node selector, so API tests do not
provision the active hosts. The runner already overrides the flavor from the
configured `dpuFlavor` fixture. Do not substitute a different OS payload.

With suite cleanup disabled to preserve the lab, suite-scoped template and
configuration objects can survive interrupted runs. Check ownership and active
references before removing only those stale fixture objects for a clean rerun.

## VPC functional tests

See [VPC setup](vpc/README.md) for the functional selector and required OVN
NodePorts. The profile retains isolation, addressing, metrics, and same-node/cross-node
connectivity assertions.

## RDMA namespace mode across provisioning

Lifecycle tests using the upstream `mybrsfc` NAD require exclusive RDMA
namespaces, even when their workload uses Ethernet/DPDK. Add the entry in
[rdma-netns/flavor-fragment.yaml](rdma-netns/flavor-fragment.yaml) to the test
DPUFlavor's existing `spec.configFiles` list, preserving its other entries.
Create a new flavor name because DPUFlavor specs are immutable, and select it
in the test configuration before provisioning.

The drop-in runs `rdma system set netns exclusive` before kubelet starts. It
changes the provisioned DPU's OS configuration without rebuilding the image.
After provisioning, verify `rdma system show` reports `netns exclusive` on both
DPUs and check kubelet and service readiness. This setting does not provide
RDMA data-path support or make RDMA performance tests applicable.

## Redfish lifecycle reboot ordering

Use the upstream ZeroTrust hold fixture for Redfish lifecycle tests; DPF 26.4
rejects `nodeEffect.drain` with the Redfish install interface. When the DPU
agent requests `SystemLevelReset`, the external host-reboot hook must wait for
the associated DPU BMC to report `PowerState: Off` before resetting the host.
The board power controller ensures the DPU is on at the host power event; an
event during DPU shutdown can arrive too early. Bound this wait and report a
failure rather than proceeding on timeout. Verify a changed host boot ID and
SSH connectivity before acknowledging the reboot request.

Before a fresh lifecycle run, let the previous deployment become ready and
its maintenance objects clear, then perform the suite's normal cleanup.
Already-released holds left by an interrupted run are not fresh test holds.

## In-cluster service upgrade

The in-cluster DPUService upgrade case requires two host Kubernetes nodes and
DPUNode `status.kubeNodeRef` links to those nodes. Use the application fixtures,
with `spec.dpus.nodeEffect: {noEffect: true}` in the DPUDeployment for the
Redfish profile. Keep the persistent RDMA namespace flavor described above.
Select the in-cluster upgrade by focus with labels
`DPFSystem && !ZeroTrust && !Provisioning && !SDN && !SNAP && !DPFVPCOVN`.
ZeroTrust setup omits the in-cluster service, so it cannot be used for this case.

This selection does not invoke the runner's host-reboot hook during setup.
Provide an external handler for controller-requested reboots using the Redfish
ordering above, and acknowledge requests only after verifying the resets.
Keep all upstream maintenance, revision, pod-replacement, and readiness
assertions. A pass with `noEffect` does not establish host-drain coverage.

## Provisioning sequence

Run the four ordered provisioning cases with label filter
`Provisioning && !SDN && !SNAP && !DPFVPCOVN`. They require no existing DPUs,
DPUSets, BFBs, or DPUClusters. Back up and remove the active test deployment
through normal controllers first. Ensure old cluster applications and managed
credentials are cleaned up while their target cluster is still registered.
The operator must become Ready without a DPUCluster before starting the suite.

Point the DPUSet fixture at the repository BFB and persistent RDMA flavor, with
`spec.dpuTemplate.spec.nodeEffect: {noEffect: true}` for Redfish. Provide the
external reboot handler described above. Keep general `e2e.skip-cleanup` false
so the deletion test runs; `e2e.skip-cleanup.suite` may preserve the operator.
Restore the saved deployment afterward and verify readiness. Upstream currently
excludes DPUCluster deletion from its deprovisioning test.

## Multiple DPU clusters

Use two static DPU control planes and one DPU per cluster. Register each
control plane with its own kubeconfig Secret, and list both DPUCluster fixtures
in `dpuClusters`. Select `MultiDPUCluster && !SDN && !SNAP && !DPFVPCOVN`.
Start with no existing DPUDeployment or registered DPUClusters: the first setup
case checks the operator's baseline services before creating both clusters.
Back up the existing deployment and remove it through normal controllers first.

Use the repository BFB, persistent RDMA namespace flavor, and
`spec.dpus.nodeEffect: {noEffect: true}`. Provide the external Redfish reboot
handler described above. The upstream tests assign each DPU to a separate
cluster and create cluster-specific L2 and L3 IPAM pools themselves. Keep these
pool selectors and address assertions intact. Restore the saved deployment
and verify readiness after the cluster-deletion case.

The DPFOperatorConfig `spec.flannel.podCIDR` must contain both control planes'
allocated PodCIDRs. For cluster ranges `10.244.0.0/16` and `10.245.0.0/16`, use
`10.244.0.0/15`. Configure the operator-owned setting rather than editing its
rendered Flannel ConfigMap.

## Upgrade setup cases on DPF 26.4

The three creation cases under `DPF Upgrade tests` prepare an environment;
they do not themselves upgrade DPF. Use the upstream upgrade service template
and configuration fixtures, which name the services `example` and `example-2`.
Start from the clean operator baseline described above and provide two real
host Kubernetes nodes with the worker label.

For the current CRDs, add `spec.dpus.dpuSetStrategy: {type: OnDelete}` to a copy
of the older upgrade DPUDeployment fixture. Select the repository BFB and
persistent RDMA flavor, with `nodeEffect: {noEffect: true}` for Redfish. The
unmodified test supplies each host's node selector and creates one deployment
per host. Follow creation with the upstream cluster-client and provisioning
readiness cases. These results establish setup compatibility on the installed
version, not a cross-version upgrade or host-drain result.

## Optional non-RDMA attachment

[non-rdma/network.yaml](non-rdma/network.yaml) defines a separately owned
`mock-brsfc` attachment with OVS, DPDK and nv-ipam, without the RDMA chained
plugin. The JSON patches in that directory select it for the upgrade fixtures
`example/net1` and `example-2/net2`. Apply the network, then patch each matching
DPUServiceConfiguration with `kubectl patch --type=json --patch-file=...`.
Other fixtures must explicitly select the attachment themselves.

This profile is limited to tests that permit a custom attachment. Tests of the
upstream `mybrsfc` configuration require exclusive RDMA namespaces instead.
Do not edit the operator-owned default NAD: reconciliation restores it.
To remove this profile, restore the service network selections, wait for their
rollout, and delete the separately owned network resource.
