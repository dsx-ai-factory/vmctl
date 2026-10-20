<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Server Clusters and VNI flow

The ordered implementation is [tenant-flow.py](tenant-flow.py), invoked with
`run-demo.py --tenant-flow PLAN.json`. It creates two empty Server Clusters,
reads their Netris VPC VNIs, and requests those exact VNIs from NICo. It then
installs separate import/export route targets by SSH to ToR2 and waits for the
Netris agent to apply them before provisioning either host. Only afterward does
it add the storage server to the first cluster. See [tenant flow](tenant-flow.md).

The VPC ID selects the Netris EOS VRF (`Vrf_<id>`); it is not necessarily the VNI.
The route target uses the configured NICo datacenter ASN and the returned VNI
(`<nicoRtAsn>:<vni>`). ToR2 imports compute prefixes and exports its storage
prefix using that target. The second VPC uses a different target and has no
storage membership. Matching VNIs alone does not configure route import policy.

The empty-first flow passed live two-VPC NFS acceptance on Spark4 with Netris
4.18 and matching NICo VNIs 3 and 8. Positive/negative/positive probes ran with
the tested host's admin link disabled. Runtime boot and routing workarounds
remain; this is not yet an unattended deployment. The entries below are
historical investigation notes; see [live deployment notes](live-deployment-notes.md)
for the final result and remaining workarounds.

## Fabric-wide integration: shared sessions, per-VPC policy

The proposed extension distributes the existing tenant route-target snippet to
all switches participating in each VPC, rather than assigning integration to a
particular ToR. It exchanges NICo and Netris routes within the same VPC; it does
not merge routing tables across VPCs. NICo continues to own the DPUs.

BGP EVPN sessions are established per topology adjacency and carry routes for
multiple VPCs. A new VPC does not need a new BGP session. Each VPC does need its
own matching L3 VNI and compatible route-target import/export policy in each
participating VRF. The current snippet imports and exports
`<nicoRtAsn>:<vni>` in the corresponding Netris `Vrf_<id>`; this is the existing
integration mechanism, applied more broadly in the proposed design.

Reconcile that policy when a VPC is created, changed, deleted, or extended to
another switch. Ordinary prefix changes propagate through BGP without rewriting
the snippet. A single synced file can hold multiple per-VPC blocks; file count
and BGP session count do not determine the number of isolated VPCs. Never import
another VPC's route target just to make all fabric routes visible. Transit-only
switches do not need a local tenant VRF merely to forward encapsulated traffic.

The current `tenant-flow.py` still targets `tor2Address` and generates separate
per-VPC snippets. Fabric-wide participant discovery and policy distribution are
proposed work, not implemented or live-qualified by this documentation change.
The boot-network snippet is separate infrastructure policy, not a replacement
for these per-VPC tenant policies.

## Latest spark5 qualification state

Both NICo-owned DPUs completed OS installation and reboot, joined the DPU
Kubernetes cluster, and report node Ready. Both DPF resources now report
**Ready=True, Operational=True, phase Ready**. Tenant forwarding remains
unqualified.

The bootstrap repairs include:

- Use the Netris management address to `192.168.50.2`, inside the reserved
  addresses below the DHCP allocation range. The old `.10` collided with DPU1.
  Netris uses this same address for Kubernetes, DNS, and switch enrollment.
- Create `/dev/mst` before the MST service's cleanup command on a fresh boot.
  The regression test fails without this ordering fix and passes with it.
- Use `10.0.2.3` as the controller's upstream DNS and forward NICo Unbound to it.
- Cache public DPU images in the controller registry on spark5. Both DPUs use
  containerd registry-host configuration pointing to
  `http://192.168.50.250:32000/v2/mirror/<upstream-registry>` with
  `override_path = true`. Pinned images retain their original manifest digests;
  public registry pulls do not require a DPU default route.

The first cache pass copied 13 references. Flannel, Multus, IPAM, OVS CNI,
SR-IOV device plugins, DNS, and telemetry subsequently ran on both nodes.
HBN, DHCP, and metadata pods initially remained behind DPF's `invalid-network` gate.
SFC needed a sync retry after Multus installed its network-attachment API;
the service-chain controller also needed the cached `dpu-networking` chart,
selected through `spec.serviceSetController.helmChart` on DPFOperatorConfig.
Native DPF reconciliation subsequently cleared the gate. The second image-cache
pass copied 14 references, including `dpf-system:v26.4.0`; SFC is running on both
DPUs and the service-chain controller is running in the control plane.

HBN now reports **2/2 Ready on both DPUs**. DHCP and metadata services also
report Ready on both. DHCP initially failed because the local runtime image
lacked the chart's `/busybox/sh` and `/var/support/forge-dhcp/bin/forge-dhcp-server`
paths. `build-dhcp-server.sh` now uses the unchanged upstream DHCP Dockerfile,
staging the existing ARM64 binary at its expected build path. Its regression
test covers successful and failed builds and temporary-context cleanup.
The corrected image was built inside the controller guest on spark5 as
`nico/forge-dhcp-server:nico-runtime-fix`, digest
`sha256:7366d202ad5e9d00630812c21f46638bd629039a072e27a75e7c21b938bf2861`.
Both DHCP service templates selected it; shell, binary path, and executable
checks passed before rollout.

DPU-agent registration exposed an asymmetric API return path: the API pod's
connected OOB network bypassed the controller's load-balancer connection state.
A temporary `externalTrafficPolicy: Cluster` experiment restored connectivity
but hid the source address NICo needs for registration; it was reverted to
`Local`. Temporary per-DPU routes proved the cause. The persistent fix in
`library/nico/lab-arm64/build/attach-nico.sh` now retains only the API's fabric attachment
in DPF mode, routing admin/OOB replies through its primary CNI and the
controller. PXE-mode attachments and the BMC proxy's OOB attachment are unchanged.
The corrected script was installed in the live controller and the API pod was
replaced. The replacement returned HTTP 200 to a DPU without temporary routes;
both DPU agents then reported successful configuration fetch/status updates,
and both DPF resources remained Ready and Operational. Three attachment tests
pass, and the example suite now passes 112 tests.

A fresh BGP inspection revealed that the initially established DPU sessions
were with each other through ToR1's default VLAN, not with the ToRs. At that
point Netris had zero registered links and both ToRs had zero BGP neighbors.
The new `fabric-topology.py` reconciles the root stack's ToR1 Ethernet5 to ToR2
Ethernet1 link through `/api/v2/link`, resolving live port IDs and refusing
conflicting reservations. The runner executes it after switch enrollment.
Live link 270 is enabled for underlay and reports both ends Link Up. Both ToRs
subsequently established IPv4-unicast and EVPN BGP with each other (ASNs
4200000311 and 4200000312). DPU-to-ToR peering, VNI/route-target coordination,
and tenant forwarding still require qualification; DPU-to-DPU adjacency does
not satisfy that test.

The external-endpoint probe found another boundary: Netris rejects a generic
server carrying NICo's observed ASNs (`4268060458`, `4268060462`) because its
configured ASN allocation range is `4200000000–4209999999`. The failed request
was followed by a fresh inventory read. Generic compute records were then
created without ASN allocation: IDs 6 and 7, named `nico-netris-demo-host-1`
and `nico-netris-demo-host-2`, tagged `managed-by=nico-netris-example`, with
no Netris-managed DPU entries. Their NICs are `eth1`/`eth2` (port IDs 35–38).
No endpoint agent was installed and NICo's ASNs were not changed.

A single test link from ToR1 Ethernet1 (port 1) to host 1 `eth1` (port 35),
with `underlay: enabled`, was accepted as link 701. It did **not** create a
DPU-to-ToR BGP neighbor; both ToRs still showed only their inter-switch session.
That link is a failed qualification probe, not a valid peering design. It is
removed after the check; the generic inventory records remain for subsequent
onboarding. An explicit external-peering policy for NICo-owned ASNs is still
needed before adding the four DPU-facing links or claiming tenant connectivity.

These are live qualification results, including runtime cache configuration.
They do not establish that a fresh image rebuild contains every repair.
The focused example suite passed 108 tests; controller-input and MST suites
passed two tests each. EVPN route-target alignment and tenant traffic remain
unqualified. The following investigation notes retain earlier observations.

## External EVPN capability probe (spark5, 2026-10-15 UTC)

The installed Netris 4.6 controller was tested through `/api/v2/ebgp` before
attempting an active DPU-facing peer. NICo retained ownership of HBN and both
DPU ASNs throughout this probe. No ASN allocation range was changed.

The running backend's `components/ebgp/ebgpValidation.js` accepts only `ipv4`
and `ipv6` for an external peer's IP family. Its bundled `swagger-api-v2.json`
has no separate EVPN address-family selector. A disabled request using
`ipFamily: evpn` and NICo ASN `4268060458` returned HTTP 400 with
`Invalid IP version`. Peer IDs and the topology link inventory were unchanged.
The existing ToR-to-ToR IPv4-unicast and L2VPN-EVPN session remained established.

An IPv4 positive control using the same NICo ASN was accepted as external peer
ID 1. Readback reported `ipFamily: ipv4`, `neighborAS: 4268060458`,
`localAsn: switch-local-as`, and `state: disabled`. Thus the external-peer API
can accept this ASN without expanding the internal allocation range. This is
an API acceptance result, not a successful BGP adjacency.
The disabled peer produced no neighbor configuration on the ToR. It was deleted;
peer/link inventories, port readback, and BGP configuration matched the baseline.

A second control (peer ID 2) used `state: enabled` with inbound and outbound
`deny 0.0.0.0/0 le 32` prefix lists and default origination disabled. It was
accepted and read back with the same ASN. Across six switch configuration
readbacks, no neighbor for `192.0.2.1` appeared; only the existing inter-switch
peer was present. Therefore this test did **not** qualify even the IPv4
configuration-generation path on this deployment, and cannot establish that
an accepted IPv4 peer implicitly enables EVPN. Later observations below showed
delayed switch reconciliation, so the early readbacks cannot establish that
generation is unsupported. The switch agent is delivered as executables under
`/opt/netris/bin`; inspecting the backend validator is not equivalent to
inspecting the agent's complete configuration generator.

Peer 2 was deleted. Initial assertions confirmed the original peer IDs and
topology links, identical port 1 readback, and matching ToR BGP and Ethernet1
running configuration. Those checks were insufficient: a subsequent inspection
found `Ethernet1.3599` with `192.0.2.0/31`, and an EVPN advertisement of that
prefix under RD `0:4`, even though the external-peer and VNet API lists were
empty. Checking VLAN 3599 also returned "not found": a routed subinterface
does not require an entry in the VLAN database.

The subinterface disappeared through normal Netris reconciliation on a later
read, without a manual switch edit. This demonstrates asynchronous application
and deletion: an early baseline match can precede delayed probe configuration.
Do not interpret API deletion or a matching parent-interface snapshot as
completed cleanup. Check subinterfaces, addresses, EVPN routes on both ToRs,
and absence of the test peer in addition to parent configuration.
Final readbacks on **both** ToRs confirmed no `192.0.2.0/31` advertisement,
no test address or subinterface, and empty EVPN route tables. Both inter-switch
IPv4-unicast and L2VPN-EVPN sessions remained Established. The external-peer
and VNet API lists were empty. Cleanup completed without direct switch edits.
Neither control changed NICo, installed a DPU agent, or altered an ASN range.

The control used ToR1/port 1, a tagged VLAN 3599, and documentation addresses
`192.0.2.0/31` and `192.0.2.1`; these were temporary test values, not proposed
production addressing or HBN configuration. Its unique peer name was
`nico-evpn-capability-probe`. The probe snapshots peer IDs, topology links,
port 1 readback, and the ToR BGP configuration; its `finally` block deletes
only the newly created peer with that name and checks restoration. Do not
reuse live numeric IDs without rediscovering and verifying their ownership.

Two request-shape errors were resolved before interpreting that result:
omitted string fields caused `Cannot read property 'trim' of undefined`, and
the implementation expects `defaultOriginate`, although its bundled create
schema lists `originate`. Neither error is evidence about EVPN support.
Supply explicit empty strings for the optional description/community/password
and prefix-list fields, and use `defaultOriginate: disabled` in a control probe.

The `/api/v2/ebgp/asnvalidation` endpoint returned `false` for both NICo ASNs.
Source inspection showed that this endpoint only checks whether the neighbor
ASN equals the site's ASN. Its result is **not** general ASN validity or a test
of membership in the system allocation range.

The documented system ASN range became editable in
[Netris 4.6](https://www.netris.io/docs/en/4.8/release-notes/4.6.0.html).
Current [General Settings documentation](https://www.netris.io/docs/en/latest/general-settings.html)
separates that internal allocation pool from external peer ASNs. Do not expand
the pool merely to work around inventory validation: first establish which
supported peer model represents the NICo-owned endpoint.

This result rules out requesting EVPN through this API's `ipFamily` field.
It does not prove that every Netris integration path lacks external EVPN.
The documented [EVPN-on-Host path](https://docs.netris.io/en/latest/evpn-on-host.html)
requires a Netris host agent and the EVPN-VTEP role; it is not a qualified
replacement for NICo-owned HBN. Do not bypass validation with `internal: true`
or install a second networking owner on a DPU.

Before enabling a supported alternative, require switch-side configuration
evidence for both IPv4-unicast and L2VPN-EVPN toward the actual DPU, then verify
the remote ASN on both ends, VTEP loopback reachability, route-target imports,
and isolated tenant traffic. A successful peer POST, matching VNI, or the
existing DPU-to-DPU session is insufficient. Keep Server Cluster API ownership
of tenant membership separate from this unresolved fabric-peering boundary.

<details>
<summary>Exact enabled IPv4 control payload (temporary lab values)</summary>

This is an evidence record, not a deployment recipe. Resolve live object IDs,
check port ownership and VLAN/address availability, snapshot affected state,
and arrange deletion/restoration checks before repeating it. The EVPN negative
probe used `state: disabled` and `ipFamily: evpn` instead.

```json
{
  "name": "nico-evpn-capability-probe",
  "site": {
    "id": 1
  },
  "hardware": {
    "id": 1
  },
  "port": {
    "id": 1
  },
  "vnet": {
    "id": "none"
  },
  "vlan": 3599,
  "untagged": false,
  "ipFamily": "ipv4",
  "localIP": "192.0.2.0",
  "remoteIP": "192.0.2.1",
  "prefixLength": 31,
  "neighborAS": 4268060458,
  "localAsn": "switch-local-as",
  "state": "enabled",
  "removePrivateAs": "disabled",
  "tags": [
    "probe=nico-evpn"
  ],
  "description": "Temporary disabled capability test",
  "bgpPassword": "",
  "bgpCommunity": "",
  "prefixListInbound": "deny 0.0.0.0/0 le 32",
  "prefixListOutbound": "deny 0.0.0.0/0 le 32",
  "prependInbound": 0,
  "prependOutbound": 0,
  "allowAsIn": 0,
  "localPreference": 100,
  "multihop": 0,
  "neighborAddress": "",
  "updateSource": "Unspecified",
  "weight": 0,
  "prefixInboundMax": 100,
  "originate": "disabled",
  "defaultOriginate": "disabled",
  "inboundRouteMap": false,
  "outboundRouteMap": false
}
```

</details>

The next investigation should capture full peer placement readback
(`hardware`, `port`, `vpc`, and `vnet`) and correlate controller/agent apply
status while a bounded control exists. Wait for observed switch application,
not a short polling window, before using this path as an EVPN capability test.
After deletion, wait for route withdrawal and subinterface removal on repeated
readbacks. If the applied peer produces only unicast,
obtain a supported switch-side external EVPN mechanism for Netris 4.6/Arista
before implementing the four DPU uplinks. No active DPU adjacency or tenant
forwarding was claimed by these tests.

## API ownership and identifiers

`run-demo.py:create_netris_cluster` calls `server-cluster.py:reconcile`.
The adapter performs this sequence:

| Operation | API | Purpose |
| --- | --- | --- |
| Resolve template | `GET /api/v2/server-cluster-template` | Select the template and its `serverNics` |
| Resolve topology | `GET /api/v2/hw` and `GET /api/v2/hw/{id}` | Check compute/storage ownership and connected NICs; reject Netris-managed DPU inventory |
| Find cluster | `GET /api/v2/server-cluster` | Resolve the example's cluster ID |
| Create cluster | `POST /api/v2/server-cluster` | Send site, admin, template, and server membership; request a new VPC with `vpc.id: 0` |
| Change membership | `PUT /api/v2/server-cluster/{id}` | Update only `servers` and `tags` on the owned cluster |
| Verify membership | `GET /api/v2/server-cluster/{id}` | Check desired members and allocated VPC ID |

The adapter does not POST independent VNets or configure VXLAN on switches.
Netris derives the fabric resources from the cluster template and membership.
See the [Netris Server Cluster documentation](https://www.netris.io/docs/en/latest/server-cluster.html).

A cluster ID, VPC object ID, VLAN ID, and VXLAN VNI identify different things.
Never use the cluster or VPC object ID as a VNI. A VLAN identifies a local
Ethernet attachment; a VNI identifies an overlay context. An EVPN route target
controls route import/export and is not interchangeable with either identifier.
Matching network names or VNI numbers alone does not establish connectivity.

For Netris allocation evidence, follow the cluster detail's `resources.vnets`
references to `GET /api/v2/vnet/{id}` and record the returned `vxlanID`, VLAN,
VPC, and ports. Compare those values with the actual switch configuration and
EVPN state before claiming forwarding works. These fields are described in the
[Netris API SDK](https://github.com/netrisai/netriswebapi/tree/v4.14.0/v2/types).
Cluster membership readback alone does not check this chain.

NICo allocates its own tenant network identifiers. Its image preparation code
currently configures VNI pools `1024500–1024599` and VPC VNI pool `62000–62099`
in [prepare-core-values.py](../../library/nico/control-plane-dpf-arm64/build/prepare-core-values.py).
These are allocation ranges, not measured VNIs for this deployment. Obtain the
actual tenant VRF/VNI, VTEP, and route targets from the NICo-managed HBN state;
do not choose one from a pool or copy a value from another lab.

## Automating allocation across controllers

NICo's documented `POST /v2/org/{org}/nico/vpc` accepts an optional `vni`;
responses distinguish `requestedVni` from the active `vni`. Thus a coordinating
workflow can request an externally selected VNI and verify the active value
once the VPC becomes Ready. The initial spark5 probe failed because the requested value was not available
in the explicit pool. A subsequent probe succeeded after adding an explicitly
assignable entry, as recorded below. See [Create VPC](https://docs.nvidia.com/infra-controller/rest-api-reference/api-reference/vpc/create-vpc).

For FNN, the VPC VNI identifies an L3 tunnel context and contributes to the
native route target `<datacenter_asn>:<vpc_vni>`. The integration must identify
the corresponding Netris routing context; blindly copying an L2 VNet's
`vxlanID` into the NICo VPC request is insufficient. Compatible route targets,
EVPN sessions, and reachable VTEPs are also required. See
[VPC network virtualization](https://docs.nvidia.com/infra-controller/documentation/operations-day-2/managing-vp-cs/vpc-network-virtualization).

The known stack wiring can drive inventory and link onboarding. A complete
coordinator should create the appropriate Netris template and cluster, resolve
the generated tenant routing context, request the corresponding NICo VPC VNI,
and verify both controllers' installed state. Missing inventory and templates
are automation work, not evidence that the APIs cannot support this design.
The installed Netris VPC GET response exposes `vni` (the Default VPC reports
`4`), although the inspected SDK VPC model omits it. The temporary Server Cluster
probe below verified both VPC readback and the installed switch context.

## Packet path and the missing handoff

On a configured NICo fabric, compute traffic reaches the DPU's tenant routing
context. When HBN sends VXLAN traffic, its outer destination is a remote VTEP
and its VNI selects the overlay context; the tenant IP packet is inside that
encapsulation. The receiving VTEP must have a compatible context and imported
routes. Reverse traffic also needs a valid route and the appropriate destination
VTEP/VNI. Underlay IP reachability alone cannot establish these tenant routes.

On the Netris side, a template selects server NICs and network type. Netris
programs switch attachments and the resulting overlay. Storage in this example
has an ordinary tenant NIC, not a local VXLAN endpoint: its switch performs
any required encapsulation/decapsulation. Dedicated membership uses the
configured access attachment. Shared storage requires explicit tagged guest
networking; the existing untagged NFS endpoint must not silently become shared.

Two possible contracts need different implementations:

- A common EVPN overlay requires agreement on tenant VNIs, route-target policy,
  VTEP reachability, and route exchange between NICo-managed HBN and the
  Netris-managed fabric. The current adapter neither negotiates nor installs it.
- A routed boundary can terminate one overlay and route into the other, allowing
  different VNIs on each side. It requires an explicit per-tenant routing and
  return-path contract; identical VNI numbers are not required by that model.

Neither contract has been qualified here. Keep the DPU uplinks under NICo/DPF
control. Do not map them to ordinary untagged tenant ports just to make a Server
Cluster template validate, and do not install Netris DPU agents.
The working FRR gateway in [nico-local](../nico-local/README.md) discovers NICo
L3VNIs from EVPN and creates Linux VRF/VXLAN contexts; those gateway scripts are
not deployed on these Netris-managed ToRs.

## Evidence required for end-to-end acceptance

Record each NICo tenant's VPC, actual HBN VNI and route targets alongside the
Netris cluster ID, template, generated VPC/VNet IDs, `vxlanID`, VLAN, and member
ports. For a routed boundary, record both contexts and the routing policy that
joins them instead of asserting that their VNIs match.

Then verify the installed switch and HBN state, EVPN routes and next hops,
bidirectional compute-to-storage traffic, and an NFS operation. Remove storage
through cluster membership, observe forwarding withdrawal, and confirm that a
fresh NFS connection fails. Restore membership and verify recovery. Include a
second tenant to test isolation. A successful API response or ping on the OOB
network is not this acceptance test.

## Successful coordinated-VNI experiment on spark5

The existing images were sufficient; no rebuild or image transfer was required.
The temporary probe used the actual storage link on tor2 Ethernet2, without
changing any NICo-owned DPU interface or attaching a machine to the probe's NICo
VPC.

1. Created a generic Netris Server object with one port. Netris assigned inventory
   NIC `eth1` (port ID 34); this is an inventory identifier, not an inferred guest
   Linux interface name. Registered its link to tor2 port ID 18 through the Link
   API. The initial attempt to use a guessed local port name was rejected.
2. Created a Server Cluster template with `serverNics: ["eth1"]`, an untagged
   L2VPN storage network, automatic VLAN allocation, and gateway
   `198.18.250.1/24`. The installed 4.6 controller rejects the newer `ipFamily`
   template field; omitting that field allowed creation.
3. Created the cluster through `POST /api/v2/server-cluster`. Netris allocated
   VPC ID 2 with **VPC VNI 2**, and VNet ID 1 with **L2 VXLAN ID 6**, VLAN 2,
   plus the requested IPAM resources.
4. Read NICo's live resource pools: 99 automatic VPC VNIs, only one in use.
   Added a single explicitly assignable value using the supported admin CLI.
   The CLI's pool-growth input uses a top-level pool name (unlike site-config
   TOML):

   ```toml
   [vpc-vni]
   type = "integer"
   ranges = [{ start = "2", end = "3", auto_assign = false }]
   ```

   The command was `nico-admin-cli resource-pool grow --filename grow.toml`.
   The end is exclusive. The in-cluster admin client connected to
   `nico-api.nico-system.svc.cluster.local:1079`, using a temporary client
   certificate and job; those temporary Kubernetes resources were removed.
5. Created an unattached NICo FNN VPC using `routingProfile: "internal"` and
   `vni: 2`. It reached `Ready`, with `requestedVni: 2` and active `vni: 2`.
   Deleted it and confirmed its absence; the original demo VPC stayed at VNI
   `62052`.
6. Verified tor2's running EOS configuration contained:

   ```text
   vrf instance Vrf_2
   vxlan vlan 2 vni 6
   vxlan vrf Vrf_2 vni 2
   route-target import evpn 0:2
   route-target export evpn 0:2
   ```

The VNet API's explicit `ports` list remained empty even though the controller
computed the correct cluster-derived reservation and EOS installed the VNIs.
A same-membership cluster PUT was also exercised before the final switch check.
Use reservation and switch-state evidence for implicit Server Cluster ports;
`ports: []` alone was not sufficient to diagnose failed programming here.

This proves coordinated VNI allocation and Netris switch programming through the
Server Cluster API on the installed versions. It does **not** prove NICo DPU
forwarding: the temporary NICo VPC had no attached instances and no EVPN route
exchange was exercised. The next concrete policy mismatch is Netris's installed
L3 route target `0:2` versus NICo's native target `4266030000:2`, derived from its
current `datacenter_asn`. Import/export policy and the DPU-to-ToR EVPN sessions
must be configured and tested before claiming tenant connectivity.

The added explicit pool entry for VNI 2 persists as available capacity. It is a
runtime pool addition, not a change baked into the controller image.

Cleanup was verified through both APIs and the switch: the temporary NICo VPC,
Netris cluster, generated VPC/VNet/IPAM resources, template, server, and link
were removed. Tor2 withdrew `Vrf_2` and both temporary VNIs while retaining its
management DNS and BGP baseline. The 13-VM deployment remained running. Probe
logs are retained on the development host under
`~/.local/state/codex-tmux/vm-spark5-vni-*.log`.


## DPU control-plane follow-up on spark5

Live inspection found no DPF DPU objects. The controller's `INTERNAL` FNN
routing profile does contain explicit import/export target lists; its name is
uppercase in the site configuration. Per-VPC target alignment still needs to
be validated against the installed API before changing tenant policy.

Two infrastructure failures were repaired in the running NICo controller:

- The DHCP-provided resolver `10.0.2.2` timed out. Direct queries to the runtime
  network resolver `10.0.2.3` succeeded. The live resolver was changed and a
  guest-local `/etc/netplan/90-nico-netris-dns.yaml` override was generated for
  persistence. Registry resolution through the system resolver then passed.
- Kamaji and the DPU cluster API server used `imagePullPolicy: Always` despite
  having cached image references. Their deployments were changed to
  `IfNotPresent`. Subsequent checks showed Kamaji at 2/2 ready and the DPU
  control-plane deployment at 3/3 ready.

These are live deployment repairs, not changes baked into the example image.
The operator may reconcile deployment settings, so its owning configuration
must be addressed before treating the pull-policy change as persistent.
The Argo CD repository server's full health check succeeded in approximately
four seconds, exceeding its one-second liveness deadline. The example's
`configure-nico-dns.py` now sets that liveness deadline to at least ten seconds,
retaining the full TLS/gRPC self-check and existing failure threshold. Three
consecutive full checks returned HTTP 200; the replacement pod was ready with
zero restarts. The example regression suite passed all 104 tests.

NICo's Expected Machine inventory was also empty. Both topology-defined hosts
were registered through the REST API with `isDpfEnabled: true`, using the same
MAC/serial mapping as the library's `configure-example.sh`. Their registration
was read back successfully. The demonstration runner now registers missing hosts and rejects conflicting
site, chassis, or DPF ownership instead of overwriting existing inventory.
An idempotent run against the live inventory passed; all 107 example tests passed.
No completed DPU provisioning, EVPN exchange, or tenant traffic success is claimed
from these repairs.


Subsequent discovery associated both hosts with their DPUs. Both DPF
`DPUDevice` resources reported Ready, Discovered, Initialized, and NodeAttached;
NICo entered `DPUInitializing / DpfStates / WaitingForReady`.
The next dependency was the `doca-hbn` service template: its chart fetch failed
through CoreDNS, whose pod retained the old upstream resolver. Restarting
CoreDNS after the guest DNS correction restored cluster resolution of
`helm.ngc.nvidia.com`; a guest HTTPS request for the chart index returned 200.
The DPU service controller was restarted to retry reconciliation after this repair.


After DNS recovery, HBN chart retrieval from pods failed with TLS handshake
timeouts while the same Helm command succeeded in the controller guest's host
network. Temporary GRO and pod-MTU experiments did not fix the failure; both
settings were restored. A temporary Go TLS compatibility probe also timed out;
no TLS compatibility override was applied to deployments.

The unchanged `doca-hbn` 3.4.0 chart was downloaded inside the spark5 controller
guest and cached in its existing registry. Both HBN service templates now use
`oci://192.168.49.250:32443/nico`, matching the other NICo DPU service templates.
The chart archive SHA256 is
`5f674fa8a713bf8b6915685a008bdbe36d35c19f5391ffad78ecfea948fe5308`;
the local OCI digest is
`sha256:41ef046df581597e1a12ee9d8e50ddc174a0b2850c9b4939b5ab46b41c1c442d`.
This is a runtime cache/configuration change; future image builds still need
to incorporate this external chart dependency.


Both HBN templates subsequently reported Ready/Reconciled. The remaining
external DPU service dependency was `doca-telemetry` 1.25.5, used by `dts` and
`dts-bf3gb200`; it was cached in the same registry and those templates were
updated without changing chart versions. Its archive SHA256 is
`fb3737727e48a3ccd9f1c57579a105608eba924a392ef044d9e120e2696e790d`, with OCI digest
`sha256:0bd2a4008b4db4a1605aa10eb45b7d5ddb48a5b5d523e6ab2a5c1cc5840b948e`.


Both telemetry templates then became Ready. DPF created both DPU resources,
transferred their BFB payloads, and reported `OSInstalled=True` on both. The
resources remained in `OS Installing` while waiting for DPU agents; serial logs
showed a guest reboot waiting for `dpu-agent.service` to stop. This establishes
OS delivery, not DPU readiness or forwarding.

The `dpu-networking` v26.4.0 chart was also cached locally (OCI digest
`sha256:fa334414c9709ffe5d3b7d0f8f5181089f72942ad9508c5a0ae8c1f4f5c56303`).
Supported `DPFOperatorConfig` chart overrides now point CNI installer, flannel,
multus, NVIPAM, OVS CNI, kube-state-metrics, and node-problem-detector at that
cache. Existing custom SFC and SR-IOV chart references were preserved. Argo CD
reported the NICo DPU service applications, HBN, telemetry, CNI installer, and
flannel Synced; other networking applications were still reconciling.

### DPU baseline recovery during 4.18 preparation (2026-10-15 UTC)

A read-only baseline check found DPU-1 `Ready=True` but `Operational=False`.
Its `DPUServiceChainsReady` condition had failed at 04:25:07 UTC, before the
4.18 rebuild. DPU-2 remained operational. HBN pods, service interfaces, and
node health were passing; those checks alone did not establish a healthy
service chain.

The workload-cluster ServiceChain reported `ovs-ofctl` protocol errors opening
`/var/run/openvswitch/br-sfc.mgmt`. The socket existed, but both OpenFlow queries
and an OVS control query failed to get a response. DPU-1's `ovs-vswitchd` journal
showed DOCA flow creation failures at 04:23:40 UTC, followed by increasing waits
for the `hw_offload3` worker to quiesce. Changing OpenFlow versions in read-only
queries did not resolve the failure.

One restart of the guest's existing `ovs-vswitchd.service` restored its control
socket. No OVS database, NICo configuration, or Netris configuration was changed.
DPF then reconciled the service chain; both DPUs passed three consecutive
`Ready=True` and `OperationalReady=True` checks. This is a verified recovery,
not a root-cause fix for the offload failure. Check operational conditions and
service-chain reconciliation again before claiming end-to-end fabric readiness.

### VPC/NFS prerequisite checks (2026-10-15 UTC)

The VPC/NFS attempt found no tenant machines, instances, or subnets in NICo's
REST inventory, despite both DPUs remaining Ready and Operational across three
checks. Both compute serial consoles showed failed HTTP boot from
`http://192.168.51.201:8080/public/blobs/internal/aarch64/ipxe.efi` and entry into
the EFI shell. The boot-service route is a prerequisite to Scout discovery and
allocation; a Ready VPC alone does not make a usable NFS client.

The controller had its service IP pools but no MetalLB BGPPeer or
BGPAdvertisement, and no IPv4 address on `nico-vm-fabric`. ToR1 Ethernet6 was
unused and had no route to the PXE VIP. The new `service-uplink.py` qualification
helper resolves that port through Netris, rejects link/peer ownership conflicts,
and derives an inbound /32-only filter from the actual service pools. Outbound
routes and default origination are disabled. Netris requires a nonzero VLAN even
for an untagged external peer; service VLAN 3598 is reserved after checking VNet
collisions. Peer ID 3, `nico-netris-metallb`, was accepted with ToR `10.125.0.1/30`,
controller `10.125.0.2`, and remote ASN 64512. API readback is not convergence.

The NICo controller now has the matching transit address and scoped MetalLB
peer/advertisement, plus /32 return routes for `192.168.49.5` and `.6` via ToR1.
Its persistent network drop-in is
`/etc/systemd/network/05-vm-nico-fabric.network.d/50-nico-netris-services.conf`.
Live HBN discovery found admin VNI 61325, admin route target
`4266030000:50400`, and service route target `4266030000:50100`. HBN's established
peers were still the other DPU, so DPU-to-ToR EVPN remains a separate gate.

The root stack's blank, unmounted 32 GiB NFS data volume was initialized as ext4
only after checking its size, absence of partitions/mounts, and absence of disk
signatures. Its filesystem UUID is `fe85be93-bdca-43d2-bfab-3b923450f89f`.
NFS remains inactive until tenant addressing and restricted exports are configured.
Do not rerun formatting on this retained data volume.

The service peer subsequently appeared in Netris-generated `Vrf_1`, with L3
VNI 4 and route target `0:4`, rather than the default VRF. Its IPv4 session to
`10.125.0.2` established and received ten service routes, but accepted zero.
Switch inspection found `peer3_in` referencing `peer3-in-pfxlist`, while the
installed list was `peer3-prefix-list-in` and contained a deny-all rule, despite
the API readback retaining the requested permits. Thus the current 4.6
controller/agent path does not pass service-route acceptance. No manual switch
prefix-policy override was applied. The initial default-VRF convergence probe
was insufficient; subsequent checks must use the resolved Netris VRF.

#### Explicit BGP policy API probe

The installed 4.6 API also exposes `/api/ebgpobjects` and
`/api/ebgproutemaps`. The service peer's plain prefix-list configuration did
not produce an accepting switch policy, so a scoped probe creates an IPv4
object containing the same allowed service /32 ranges, an inbound permit map
matching that object, and an outbound deny-all map. The peer update requires
its complete configuration (including site, hardware, port, and original
settings); a partial update returned HTTP 403. A complete update with only
the inbound map returned HTTP 400: both custom maps must be set together.
The paired-map request was accepted and read back. Switch convergence remains
the required proof; the probe restores the original peer and deletes its
temporary policy objects afterward.

The legacy policy DELETE endpoints require a JSON body with the object ID.
The API helper now supports an explicit `--body` flag, and the runner passes
it when a payload is supplied. Regression tests cover DELETE with and without
a body. This avoids leaving temporary objects behind during probe cleanup.

The paired-map probe did not establish forwarding. After the API accepted
map IDs 3/4 and a 90-second reconciliation interval, ToR1 still referenced
`peer3-in-pfxlist` while defining the deny-all `peer3-prefix-list-in`; its
`Vrf_1` BGP table had no service VIP routes. The probe restored the original
peer configuration and removed both maps and the prefix-list object. This
4.6 result does not establish support in the rebuilt 4.18 agent.

### One-time automatic VNI matching: candidate, not yet qualified

Per-VPC snippets describe the current implementation, not a fundamental EVPN
requirement. A standing policy that derives each VRF's route targets from its
L3 VNI could cover future VPCs without another SSH sync. Arista documents
L3-VRF auto-derived EVPN route targets starting in EOS 4.35.1F:
https://www.arista.com/en/support/toi/tag/l3-vrf
The retained lab uses EOS 4.34.7M. The published `route-target auto l3-vrf`
command describes a two-byte ASN; NICo currently uses the four-byte route-target
ASN 4266030000. Therefore this feature is a candidate, not a verified drop-in
replacement for our snippets. Check RT encoding, bidirectional import/export,
interaction with Netris-generated explicit targets, and new-VPC isolation before
claiming one-time setup works. No switch upgrade or live policy change was made.
