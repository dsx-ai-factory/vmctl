# Upstream HBN tests on modeled hardware

This workflow prepares a standalone DPF test fixture inside the existing NICo
lab. It does not replace the normal NICo enrollment workflow. Native HBN owns
routing/BGP/EVPN; native DPF owns SF allocation and service chains. The upstream
traffic and recovery cases, images, network configuration and assertions remain
unchanged.

An unassisted HBN run requires the hardware checks below, published consumer
charts, updated OS artifacts, and a separately approved fresh fixture reset.
Connectivity alone is not a pass for the hardware model. Runtime-only fixes
will be lost when the native test reprovisions the DPUs.

## Promoting test learnings into the example

Prefer durable hardware accommodations in the DPU OS: Go hardware shims,
kernel/device setup, systemd units and boot ordering. Example-owned Helm
additions are acceptable where container initialization or mount isolation
requires them. Keep HBN-specific packaging in `src/hbn-chart`; SFC and device
plugin packaging belongs in `src/dpu-hardware-chart`, not the HBN chart.
This is promotion into our example artifacts, **not permission to patch
NICo, DPF or HBN core source**. Native components retain network policy,
allocation, lifecycle, reconciliation and readiness ownership.

Record each new workaround's cause, durable owner, source implementation,
validation evidence and remaining integration before moving to the next test.
Distinguish a live experiment, a source fix, a published artifact, and a fix
verified by fresh provisioning; none of those stages implies the next.

| Learning | Durable home | Current evidence / remaining work |
| --- | --- | --- |
| Reload systemd after cloud-init writes hardware dependencies | DPU OS first boot | Source fixed; equivalent flavor override validated on fresh provisioning. Rebuilt OS artifact still needs validation without that override. |
| Serialize VF initialization on its shared wire | DPU OS VF service; shared unit also used on modeled hosts | Both freshly provisioned DPUs started both VF units using the rebuilt OS's lock command, with no compatibility drop-ins. |
| Separate PF packet reception from the VF transport; provide Ethernet headroom | OS `host-link` / `vf-link` shims | Source and hardware-level packet checks validated. This is not an upstream HBN traffic pass. |
| Expose modeled devices to containers and initialize native HBN | HBN chart; hardware-consumer chart for SFC/device plugin mounts | Source-owned shared charts published; native HBN pods became Ready. Traffic and HBN recovery validation remain outstanding. |
| Translate modeled VF providers when native SFC creates OVS ports | OS `ovsdb-proxy` service; SFC chart socket mounts | Go race tests and isolated native-OVS regression passed. Fresh provisioning automatically started both adapters; native SFC created all four VF ports correctly and all four chains became Ready, without intervention. Traffic/recovery validation remains outstanding. |
| Management OVN must reach the OOB network through host routing | Management-cluster installation/configuration | Native local-gateway helper exists and was applied. Durable management-image integration remains separate; this is not a DPU OS or HBN setting. |
| Supply chart selection during image construction, not only runtime | Lab image build configuration | Finalization called the chart selectors without `NICO_DPF_HELM_REPOSITORY`: the build guest does not inherit the runtime stack environment. The build cloud-init now supplies the existing lab repository. A regression executes the selector against that actual build environment; it failed before the fix and passes afterward. The explicit parent rebuild subsequently completed, including chart selection and finalization. |
| Bound remote BFB-copy attempts so a stalled child can actually retry | Installer OS `firmware-installer` | Source bounds copy and verification to five minutes each, reaps canceled children before retrying, logs recoverable failures, and uses one conversion reader. Regression/race tests cover hangs, retry exhaustion, cancellation, and completion marking. The static-installer parent was explicitly rebuilt and its packaged binary verified before template deployment. Both DPUs reached native Ready in each of two fresh runs without installation repair; the traffic run took about 98 seconds to provision. HBN traffic still failed separately. Rebuilding the DPU OS alone does not update the installer. |
| Resume installation after an interrupted write damages completion metadata | Installer OS `firmware-installer` and its example-owned media package | The retained DPU had an invalid FAT directory start cluster. Source reports incomplete metadata separately, logs it, and reinstalls the selected BFB; only verified installation can write a success marker. Regression tests cover damaged GPT/FAT metadata and preserve disk-open/I/O errors. The live retry recovered that disk. The rebuilt static template also passed fresh provisioning, but that run did not deliberately inject metadata corruption. |
| HBN reports Ready while its FRR watcher lacks BGP | HBN container lifecycle; investigate example-owned OS/chart initialization | Both fresh runs reached HBN but initial traffic failed with `Host is unreachable`. Config requested BGP/EVPN, while surviving watchers ran only zebra/staticd/bfdd. Recovery-run logs show Supervisor force-killing the FRR wrapper after a ten-second stop grace, then replacing it while the older watcher still owns `watchfrr.pid`. The replacement fails to start bgpd but reports RUNNING. Why shutdown exceeded the grace period remains unproven; a longer timeout is not yet a validated fix. No restart, route injection or readiness override was applied. |
| BMC endpoint discovery must not depend solely on the ARP cache | Example Redfish proxy and lab network configuration | During fresh recovery provisioning, both proxy lookups failed because their BMC MACs were absent from `/proc/net/arp`, although the BMC still held its DHCP address. DPF received 502 before OS installation. The lookup fails before any upstream request, so retries cannot rebuild the missing entry. Both mappings eventually returned without repair; a passive capture recorded BMC2's ARP reply before DPF resumed after about 16 minutes. Pre-run cache warming is not durable. Endpoint-resolution design and regression coverage remain required. |

The observed installer stall left the remote copy waiting with `CLOSE-WAIT`
sockets for more than 40 minutes. Its QEMU `8.2.2+ds-0ubuntu1.18` contains the
old HTTP completion loop; that Ubuntu patch set lacks the upstream
[concurrent-completion fix](https://github.com/qemu/qemu/commit/6f7b0a23a6ea0cc72ad222ab37936248d99d4256).
This is a strong candidate for the underlying intermittent hang, not a proven
stack-trace diagnosis. Single-reader conversion (`-m 1`) avoids concurrent
conversion reads without patching QEMU or changing the DPF-selected BFB.
The independent process deadline ensures a hang cannot bypass all retries.
Do not treat this mitigation or a successful assisted retry as an unassisted
HBN-suite pass.

Temporary DPUFlavor overrides may validate an OS fix against a retained BFB,
but must not become its only home. Keep genuinely test-specific hardware
selection (for example, which VF indices exist) in fixture inputs. Reject
one-time OVS port precreation: native SFC can delete and recreate those ports.
Do not preserve a disproved workaround merely because it once restored Ready.

Before declaring completion, validate the same source-owned OS and chart
artifacts through fresh provisioning and pod recreation, without test-run
repairs or preparation steps secretly compensating for missing image changes.
Rebuild changed image parents explicitly before their children, and record
which artifact digests were actually tested. Unassisted upstream assertions
remain unchanged; an assisted run is failed, even if its experiment teaches us
the next durable fix.

## Hardware boundary

`src/vf-link` exposes host VFs (`enp8s0f0v3`, `enp8s0f1v3`) and DPU representors
(`pf0vf3`, `pf1vf3`). Each is a connected veth endpoint, not inventory alone.
The two halves transport frames over the existing host–DPU wire using an outer
802.1ad tag, removed before delivery. PF0/PF1 and VF indices select separate
channels; inner tenant VLANs are preserved. Tags 2048–2303 and ingress filter
preferences 32000–32255 are reserved for this example's hardware transport.
The existing wire's MTU must be at least the initial VF MTU. The outer VLAN
tag is Ethernet overhead, not a deduction from the endpoint's L3 MTU. The
shim does not modify the wire's addresses, routes, MTU or OVS policy.
It enables promiscuous receive on the wire so virtio accepts the distinct
VF destination MACs before the channel filters deliver their frames.

`src/host-link` exposes the DPU PF as `hostpf0`, paired with private `pfl0`.
OVS attaches `hostpf0` to the existing `br-vpc`; it never opens the raw `host0`
transport. Ingress tc first delivers active VFs (preferences 32000–32255),
then drops unassigned hardware channels (33000), then delivers ordinary PF
Ethernet (33001). This reserves only outer 802.1ad IDs 2048–2303, not tenant
802.1Q IDs. The PF pair has no DHCP or link-local addresses.
After retiring the raw OVS port, `host-link` reasserts promiscuous receive on
`host0`: OVS restores its saved flags when closing the old port. Setting the
flag only before that handoff fails on virtio, even though a veth-only packet
test passes. The userspace-OVS regression models this migration, and both it
and the cross-VM check assert the final receive flag.

The internal PF veth capacity is wire MTU + 4. Linux's
[AF_PACKET transmit check](https://github.com/torvalds/linux/blob/v6.17/net/packet/af_packet.c#L1782)
allows VLAN overhead for 802.1Q but not 802.1ad. Without those four bytes,
userspace OVS rejects full-size S-tagged PF frames with `EMSGSIZE`. This is
frame headroom on the internal queue, not a tenant MTU change. The actual
wire MTU, VF MTUs and VLAN headers are unchanged. Native HBN and DPF still
own tenant L3 and service-chain policy.

The binary and `nico-local-vf-link@.service` are installed in both OS images.
The service serializes initialization per wire with `flock`: different VFs
share the wire's traffic-control qdisc, so their check/create sequences must
not run concurrently. The fixture now requires the rebuilt OS and removes
the obsolete unit-command drop-in from older inputs. The OS unit preserves
existing filters and does not change
tenant policy. Run `bash examples/nico-local-dpf/tests/vf-link/startup.sh` for
the concurrent-start regression.
No test-specific VF is enabled by the base image. The fixture supplies files
under `/etc/nico-local/vfs/`; for example, the host's `pf0vf3.conf` contains:

```ini
SIDE=host
WIRE=enp0s4
PF=0
VF=3
```

Enable `nico-local-vf-link@pf0vf3.service` and its PF1 equivalent on each of the
two test workers, after confirming their actual wire interface. Use
`vf-flavor.jq` to add the corresponding DPU configuration to the test's
**input** DPUFlavor before provisioning. DPUFlavor specifications are immutable;
do not patch an already-created flavor. The DPU hardware-init service starts
the configured VF units. No routes or service chains are added by this filter.

Native SFC hardcodes `type=dpdk` when it creates a VF
port. The modeled veth needs `type=system` on the existing userspace `netdev`
datapath. A one-time port-type correction permits native chain reconciliation,
but precreating those ports in DPUFlavor is not durable: SFC's stale-port
cleanup deletes VFs before their ServiceInterface objects exist, then creates
them again as DPDK. The fresh upstream run reproduced this failure even though
both HBN pods became Ready. No upstream traffic assertion was reached.
Do not use precreation, a repair loop, fake physical-port ownership, or a
core patch to claim an unassisted pass. The OS now provides a lifecycle-safe
Go hardware adapter at the SFC-to-OVSDB port-creation boundary.
Its Go and isolated native-OVS tests pass. With the rebuilt BFB and no
precreation fragment, fresh native SFC created all four VF ports as `system`
with valid ofports, and all four service chains became Ready without help.
The first fresh upstream attempt then failed on the host test-image pull,
before traffic ran. This validates the hardware boundary, not an HBN traffic
or recovery pass. Do not reuse the failed v16 fixture unchanged.

The DPU artifact/BFB must contain both updated binaries and their image-owned
units/network configuration. Rebuild a changed
parent image explicitly with `vm image build` before rebuilding/exporting its
children; a child build does not rebuild its parents. Do not modify core cache
or CI planner behavior to compensate for a stale parent.

The image's first-boot script reloads systemd before restarting hardware-init:
DPF cloud-init may have just written the VF dependency drop-in. Restarting
without a reload leaves those VF units inactive even though their files exist.
`vf-flavor.jq` applies the same ordering to the standalone fixture's
example-owned first-boot override. Use a new immutable DPUFlavor when changing
that input; never start missing VF units during an upstream test and call it
a pass.

## Validation and remaining integration

Run the Go package tests and `tests/native-hbn/test.sh` and
`tests/hbn-upstream/test.sh` locally. Run `tests/vf-link/guest.sh PATH_TO_BINARY`
as root in a lab guest for real packet, channel isolation, VLAN, MTU and
namespace move/return checks. That check creates and removes only its own
temporary network namespaces. It uses a wire MTU of 1500 by default; pass
`9000` as its second argument to check the jumbo-wire variant. Both checks
send full-size 1500-byte IP packets, including over an inner tenant VLAN.
Cross-VM validation is also required before
claiming the virtual PCI wire works on the actual lab topology.

`tests/vf-link/userspace-ovs.sh VF_BINARY HOST_LINK_BINARY [1500|9000]`
runs a private real userspace OVS instance in test namespaces. It checks
both VF channels, VF-to-PF isolation, unassigned channels, restart identity,
and full-wire-MTU PF traffic with 802.1Q and non-reserved 802.1ad tags, in
both directions. Logs survive; its namespaces and processes do not. The
isolation assertion fails with the old raw-wire `host-link`. Its optional
fourth argument `pf-baseline` runs only PF traffic for comparing old binaries;
that mode is not an isolation check.

`tests/vf-link/cross-vm.sh HOST_VM DPU_VM PF_INDEX` checks bidirectional
1500-byte connectivity and captures the PF OVS bridge to reject any leaked VF
frames on already-present, idle VF3 endpoints. Run it from
the VM host using its matching installed `vm`. It temporarily assigns only
test addresses to those endpoints and removes them on exit. Run PF indices
0 and 1 for both pairs. It tests the virtual PCI hardware, **not** HBN.

The old userspace OVS PF attachment read the shared transport wire directly.
Linux delivers packet-socket copies before ingress traffic control;
redirecting a frame with `tc` cannot retract the copy already delivered to
OVS. This matches the cross-VM capture of the same VF ARP on `pf0vf3` and
`br-vpc`. See the [Linux receive ordering](https://github.com/torvalds/linux/blob/v6.17/net/core/dev.c#L5470)
and [OVS raw receive socket](https://github.com/openvswitch/ovs/blob/v3.3.0/lib/netdev-linux.c#L1097).
The separate PF receive endpoint corrects this at the hardware boundary.
The namespace-only `guest.sh` test lacked an OVS packet socket and could not
detect this leak; retain the userspace-OVS and cross-VM checks. Do not
compensate with tenant routes or service-chain filtering.

The source-owned [HBN chart](../src/hbn-chart/README.md) supplies HBN's hardware
mounts, Supervisor preparation and real NVUE probes at creation, including
after the recovery test recreates a Pod. The normal example uses that same
chart. Publish it and select it in a separate `dpuServiceHBN` fixture input
**before** the run, following the chart README. The input selector changes
only the chart reference, preserving the native image, four-SF layout, IPAM
annotations/readiness gate and networking configuration.

The source-owned [hardware-consumer chart](../src/dpu-hardware-chart/README.md)
adds a read-only, propagated host sysfs mount to the native SFC controller and
SR-IOV device plugin. Select it through the supported `sfcController.helmChart`
and `sriovDevicePlugin.helmChart` DPFOperatorConfig fields before provisioning;
both component images and networking policy remain native. Verify SF resource
advertisement and controller discovery after rollout. PF/VF isolation belongs
to the hardware shims, not either chart. Do not add a repair loop
during a test or fall back to the legacy NVUE mock.

The management cluster must already have native OVN/Multus and two real worker
nodes. This fixture does not migrate Calico, install MicroK8s, join workers or
change the NICo library's CNI default.

The pinned upstream HBN cases hardcode
`mirror.gcr.io/nicolaka/netshoot:v0.13` for their **host** test pods;
`NETUTILS_IMAGE` does not override it. Before a run, ensure both workers can
pull that image or explicitly preload its unchanged ARM64 image under that
exact reference into each worker's Kubernetes containerd cache. Use native
image export/import with `--platform linux/arm64` when distributing a cached
copy. Preserve and record the upstream content digest; do not substitute
netutils or modify the test binary. An image-pull failure is a failed run,
not an HBN traffic result. Cache preparation belongs between runs, not in
the DPU hardware shims or HBN chart.

## Fixture lifecycle

Run these scripts on the management control plane with `kubectl` in PATH and
the intended kubeconfig. NICo API reconciliation must already be paused.

```sh
bash examples/nico-local-dpf/hbn-upstream/fixture.sh snapshot
```

Review the printed root objects and their dependent DPU cluster before
authorizing `fixture.sh reset SNAPSHOT_DIRECTORY`. Reset asks DPF to perform
its complete ordered uninstall through the snapshotted DPFOperatorConfig:
service chains and interfaces first, then deployments/services, then provisioning
resources. It must keep the DPU nodes and their SFC controllers alive until
service-interface finalizers finish; deleting the DPUSet first strands them.
It then
restores that operator configuration and checks the unprovisioned baseline.
Deletion requests have UID preconditions; foreign roots or changed root
identities stop the operation. No individual system services, finalizers,
Kubernetes worker nodes, VMs, or NICo databases are force-removed.

Snapshots are private configuration/resource records, **not disk or database
backups**. Deallocation/reprovisioning discards DPU runtime changes, which is why
validated hardware support must be in the BFB and DPUFlavor first.

`fixture.sh preflight` rejects an already-provisioned cluster, including the
14-service state. Upstream setup requires 11 base services and creates three
more with its DPUCluster. Never delete those three individually to make the
count match.

## Unassisted runs

For this multi-interface lab, configure the standalone management OVN CNI to
use the node's routing table before preparing discovery:

```sh
bash examples/nico-local-dpf/hbn-upstream/configure-management-ovn.sh
```

The pinned NVIDIA chart hardcodes shared gateway mode, which sends pod egress
through the default NAT uplink and bypasses the management VM's directly
connected OOB route. Native `OVN_GATEWAY_MODE=local` on the management node
controller and cluster manager uses host routing instead. The helper backs up
both workloads, refuses an accelerated `dpu-host` deployment, and waits for
Ready nodes advertising local gateway mode. It changes no core/chart source,
controller image, DPU CNI, HBN route or tenant policy. Run it after the initial
management OVN Helm installation and after upgrades that restore chart
defaults; it is not a background repair loop. Verify both BMCs from a
provisioning-controller pod network namespace and cross-worker pod/Service/DNS
connectivity before starting the upstream binary. A host-only BMC probe does
not exercise pod egress.

The current BMC proxy also depends on an existing IPv4 neighbor entry for
each BMC MAC. Before discovery, make a direct management-host Redfish health
request to each BMC address in `DISCOVERY.json`, then verify the proxy path
from the controller pod. This is explicit preparation, not an automatic
refresh during a test. Removing the proxy's dependence on an externally
populated ARP cache remains a shim follow-up; the gateway setting alone does
not fix it.

After each fresh reset, run native Redfish discovery using the lab's explicit
two-BMC JSON input, before allocating DPUs or starting an upstream case:

```sh
bash examples/nico-local-dpf/hbn-upstream/fixture.sh discover DISCOVERY.json
```

The native SDN cases create this object only in ZeroTrust suite mode; the
standalone HBN selection does not. The lab uses real DPF Redfish discovery
because its virtual hosts lack physical PCI discovery. This preparation waits
for two native DPUDevices and DPUNodes; it never invents inventory objects.
The runner rejects a missing/incomplete inventory before launching the binary.

Use an already-built upstream v26.4.0 test binary and its unchanged source
tree. Supply its expected digest in `HBN_E2E_SHA256`, `KUBECONFIG`, and the
upstream artifact/registry environment appropriate for the lab. There are no
Git operations or builds inside this driver.

```sh
bash examples/nico-local-dpf/hbn-upstream/run.sh \
  traffic UPSTREAM_TEST_E2E_DIRECTORY UPSTREAM_BINARY FIXTURE_CONFIG NEW_RESULTS_DIRECTORY
```

Run `recovery` separately after the prior process has exited and its fixture
has been reset. Dispatch and monitor the long-running command with durable
logs. The shared lock prevents concurrent fixture work through these scripts;
do not launch another driver outside the lock or manually intervene during a
run. The upstream recovery case's own HBN pod deletion is part of the test.

Results include the process exit code, input digests, console log, JSON and
JUnit reports. Native forward/reverse traffic assertions require **more than
10 Gbit/s**. Connectivity below that threshold is an upstream failure, not a
pass; any externally assisted attempt is also a failure.
