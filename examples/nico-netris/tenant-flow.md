<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Empty VPCs, compute, then storage

The flow uses the Server Cluster API for both Netris VPCs. Storage attachment is
a later membership update, not part of VPC creation. NICo owns compute and DPUs;
Netris owns the storage-facing switch attachment. Storage joins the Netris half
of the same tenant network, not a NICo machine or NICo-managed DPU.

| Order | Operation | Result |
| --- | --- | --- |
| 1 | Netris `POST /api/v2/server-cluster` twice, `servers: []`, new VPC | Two empty clusters; read each VPC's `vni` |
| 2 | NICo `POST /vpc` with returned `vni`; `POST /allocation`, `POST /vpc-prefix` | Matching tenant networks and compute address pools |
| 3 | SSH to ToR2 | Per-VPC import/export route-target snippets; wait for agent-applied config |
| 4 | NICo `POST /instance` for each machine, VPC and physical-interface prefix | One compute host in each VPC; wait for both Ready |
| 5 | Netris `PUT /api/v2/server-cluster/{first-id}` with storage membership | Storage joins VPC 1; VPC 2 remains empty in Netris |
| 6 | Tenant NFS tests | VPC 1 writes/reads; VPC 2 cannot connect or mount |

NICo paths in the table are relative to `/v2/org/ncx/nico`.
The templates may create network resources even with an empty membership list;
"empty" means no attached servers, not absence of VNet/VRF definitions.
The implementation does not fall back to the standalone VPC API if the installed
controller rejects empty clusters. Spark4 live acceptance on 2026-10-16 used Netris 4.18 to create empty clusters
with VNIs 3 and 8, created matching NICo VPCs, then attached storage only to the
first cluster. Positive/negative/positive NFS probes passed with the tested
host's admin link disabled. Runtime boot/routing fixes and explicit continuation
after polling failures were needed; this is not yet an unattended one-command
reproduction. Netris omits `servers` on empty-cluster readback; the adapter
normalizes absence to an empty list and still rejects malformed membership.

## Route exchange scope

BGP EVPN peer sessions are shared across VPCs. The snippet policy is per VPC:
match its L3 VNI and configure its route-target imports/exports in the matching
VRF. The current implementation installs these blocks on ToR2. The proposed
fabric-wide extension applies the same mechanism to every switch participating
in that VPC, preserving isolation from other VPCs. New prefixes propagate via
BGP; new VPCs or participating switches require policy reconciliation, not new
per-VPC BGP sessions. See [fabric-wide integration](vni-flow.md#fabric-wide-integration-shared-sessions-per-vpc-policy).

## Prerequisites and invocation

Use the retained, onboarded lab. The [numbered demo scripts](scripts/README.md)
capture service-uplink configuration, storage registration and disk/NFS setup. Configure the boot-service/DPU BGP handoff,
register storage's physical NIC links and a Server Cluster template, prepare the
storage IP/disk/NFS export, and wait for both NICo machines to become Ready.
The NFS export must allow the first tenant's eventual allocated address range;
its `qualification` directory must be owned by UID/GID 1000 with mode 0770.
Tenant OS images need NFS client tools and `vm shell` support. Tenant routing
must send storage traffic through the DPU, not an administrative NIC.
The NICo VNI pool must permit the values allocated by Netris.

Create a local runtime plan using IDs from the controllers, without credentials:

```json
{
  "netrisSiteName": "nico-netris-lab",
  "templateName": "nico-netris-nfs",
  "netrisAdminId": 1,
  "tor2Platform": "nvue",
  "tor2Address": "192.168.50.4",
  "tor2Asn": 4200000312,
  "nicoRtAsn": 4266030000,
  "storageServerName": "nico-netris-demo-storage",
  "storageAddress": "198.18.250.10",
  "nfsExport": "/srv/nfs/vpc",
  "tenants": [
    {
      "name": "nico-netris-tenant-1",
      "siteId": "SITE_ID",
      "tenantId": "TENANT_1_ID",
      "machineId": "MACHINE_1_ID",
      "operatingSystemId": "OS_ID",
      "providerIpBlockId": "PROVIDER_BLOCK_ID",
      "prefixLength": 29,
      "hostVm": "nico-netris-demo-host-1"
    },
    {
      "name": "nico-netris-tenant-2",
      "siteId": "SITE_ID",
      "tenantId": "TENANT_2_ID",
      "machineId": "MACHINE_2_ID",
      "operatingSystemId": "OS_ID",
      "providerIpBlockId": "PROVIDER_BLOCK_ID",
      "prefixLength": 29,
      "hostVm": "nico-netris-demo-host-2"
    }
  ]
}
```

The first entry receives storage. The second receives none. Separate VPCs can
also be tested under the same NICo tenant account, but that tests network
isolation rather than distinct customers' API authorization.

```sh
python3 examples/nico-netris/run-demo.py --tenant-flow /path/to/tenant-plan.json
```

The command uses the example's existing controller authentication and the
Netris enrollment guest's SSH key/known-hosts files. It never prints credentials.
It requires fresh cluster/VPC names and unallocated machines; it does not release
existing instances or detach an existing storage cluster. The working spark5
same-VPC deployment is not an automatic migration target. Failure stops later
stages and retains created resources for inspection. Inspect and explicitly
resolve partial resources before retrying; the command does not silently adopt
or delete them. No images are built by this workflow.

## The SSH file

For each Netris VPC, `/mnt/flash/netris-snippets/60-nico-vpc-<id>.conf` contains:

```text
! managed-by=nico-netris-example
router bgp <tor2Asn>
   vrf Vrf_<netris-vpc-id>
      route-target import evpn <nicoRtAsn>:<vni>
      route-target export evpn <nicoRtAsn>:<vni>
!
```

The first rule accepts NICo compute prefixes into the storage-facing VRF. The
second marks its exported prefixes for the matching NICo tenant VRF. Each VPC
gets its own target; neither snippet imports the other tenant's target.
These are per-VPC EVPN policy rules, not new BGP neighbor definitions. The
underlay/DPU peer setup belongs to the earlier fabric setup.

The file is installed by SSH with an atomic rename. On its next run, the Netris
agent merges it with the generated EOS configuration. The flow waits until the
running BGP configuration contains both rules in each expected VRF. That check
proves application of the rules, not packet forwarding; NFS qualification comes
last. The initial positive probe allows up to ten minutes for storage forwarding
to converge. Host 1 is tested again immediately after Host 2’s negative probe so
a storage outage cannot count as isolation. Snippets live on the switches and must be restored after switch recreation.

## Regression checks

```sh
python3 -m unittest discover -s examples/nico-netris/tests/demo -p 'test_tenant_flow.py'
python3 -m unittest discover -s examples/nico-netris/tests/demo -p 'test_server_cluster.py'
python3 -m unittest discover -s examples/nico-netris/tests/demo -p 'test_runner.py'
```

## ARM software-switch variant

For the Ubuntu ARM/NVUE compatibility image, set `tor2Platform` to `"nvue"`
in the tenant-flow plan. The default remains `"eos"`. Supply the ARM switch's
management address; SSH uses `vm` with sudo and the existing switch enrollment
key. Install the corresponding public key and verify the guest host key before
running the flow.

`arm-switch-policy.py` translates the existing NICo integration policy into
Netris NVUE `- set:` snippets under `/opt/netris/etc/nvue/`. The real Netris
agent merges these using `nv config patch`; the native ARM adapter applies
FRR and Linux VRF/VXLAN state. Per-VPC files retain distinct route targets.
The fabric boot policy also retains all four DPU peers and the admin/service
route targets. The ordinary controller intent supplies the numbered NICo
service peer and its prefix filters.

With controller 4.6 and NVUE agent 4.18, generated intent omitted the storage
Server Cluster's implicit port/VLAN/gateway attachment. After attaching the
cluster, the NVUE flow derives `70-nico-storage.yaml` from the verified cluster,
server membership, VNet, and switch-port API resources. It checks membership
and VPC ownership before installing the snippet. Run this synchronization again
when changing that attachment outside this flow; arbitrary controller GUI
changes are not independently synchronized by this compatibility layer.

The ARM qualification on spark5 reused the two existing Ready NICo instances
and VPCs, then reran the same tenant-only NFS positive/negative/positive probe.
It did not recreate the tenant API resources from an empty deployment.
