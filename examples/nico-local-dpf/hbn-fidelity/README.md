<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Real-HBN fidelity slice

This runs two real HBN instances in a separate disposable ARM64 VM, with real
NVUE, ifupdown2, FRR, Linux VRFs and EVPN/VXLAN forwarding. The optional `--tor`
mode connects their independent uplinks through a second VM running the main
example's stock-FRR fabric image. The main 14-VM
deployment now integrates the same hardware-discovery adapter with DPF and a
separate FRR ToR. This smaller harness grows configuration coverage without a
full NICo/DPF rebuild; its success alone does not prove main-deployment wiring.

The HBN image is `3.4.0-doca3.4.0`, pinned by digest in `guest.sh`. No HBN,
NVUE or FRR source code is patched. The native NVUE revision mechanism uses
Git inside the containers; the harness does not invoke workspace Git.

## Run

Run from a checkout on Spark or another ARM64 Linux host with accessible KVM
and the installed `vm` client matching its user daemon:

```sh
command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
bash examples/nico-local-dpf/hbn-fidelity/run.sh
```

If the daemon uses a launcher, inspect it to confirm the actual client path.
Do not use a checkout-built `vm` for these host operations. The host needs Go,
`jq`, `tar`, and the existing `library/ubuntu-26.04-arm64:latest` image. A
prebuilt Linux ARM64 discovery adapter can be supplied with `HBN_IP_BINARY`.
No NICo/DPF image rebuild is needed.

After the direct slice, test the FRR node with:

```sh
vm image build -t library/tor-arm64:latest library/network/tor/arm64/build
PKR_VAR_nico_fabric_arch=aarch64 vm image build \
  -t nico-local-dpf/fabric:latest examples/nico-local-dpf/fabric
bash examples/nico-local-dpf/hbn-fidelity/run.sh --tor
```

The image command reuses matching cached inputs. If the Ubuntu parent source
changes, rebuild that parent explicitly first; a child build does not rebuild
its parent. These commands explicitly build the reusable FRR library parent
and then its site-configured fabric child, not DPU/BMC/control-plane images.
Both modes use the same current discovery adapter and native HBN image.

The runner creates a unique VM and network through `vm stack`, waits for guest
readiness, transfers the payload, installs guest prerequisites, and runs the
checks. It removes its VM and network on both success and failure. Logs and
the exact generated stack file remain in the printed temporary directory.
With `--tor`, it owns two VMs and three disjoint uplink networks. The third ToR
port is deliberately unpeered; it is not counted as an established session or
evidence of three-DPU isolation. Name-collision checks cover both VMs and every
network, including the unused third link.
If cleanup fails, it prints the exact `vm stack ... down --force` retry command.
No networks or VMs belonging to the main example are reused or modified.

The VM has 4 CPUs and 8 GiB RAM, explicit KVM acceleration, and host CPU
passthrough. This workflow requires network access to Ubuntu package mirrors
and the public NVIDIA container registry. Guest containers are privileged;
never run `guest.sh` directly on the development host.

## Configuration coverage

[`topology.json`](topology.json) owns port inventory and tenant attachment;
[`config.jq`](config.jq) renders native NVUE patches from it.

| Tenant | Left HBN ports | Right HBN port | VRF / VNI |
|---|---|---|---|
| A | `pf0hpf_if`, `pf0vf0_if` | `pf0hpf_if` | `vpc_100` / `100001` |
| B | `pf1hpf_if`, `pf1vf0_if` | `pf1hpf_if` | `vpc_200` / `100002` |

Both tenants deliberately reuse `10.10.0.0/31`, `10.10.0.2/31` on the left
and `10.10.1.0/31` on the right. Each HBN has a separate network namespace and
an unnumbered `p0_if` BGP uplink to its peer. The HBNs use different ASNs and
VTEP loopbacks. The default topology is a direct fabric adjacency. With `--tor`,
each HBN instead peers with AS 65000 over its own wire. Addressless guest
bridges connect the modeled SF veths to their respective VM NICs; they neither
route tenant traffic nor connect the two uplinks. Stock FRR and the ToR's kernel
provide the only path between those uplinks. This is not an ECMP fabric.

The acceptance checks require:

- native NVUE interface discovery, real BGP establishment, and BGP-learned
  routes in both VRFs;
- local and bidirectional cross-HBN traffic in both overlapping address spaces;
- bidirectional full 1500-byte IPv4 packets without fragmentation and HTTP
  responses identifying the correct endpoint in each overlapping tenant;
- native counters increasing with packets and NVUE MTU matching the kernel;
- disabling one tenant's EVPN export removes its learned route and connectivity
  while the other tenant and the fabric BGP session remain working;
- an actual uplink failure changes native carrier/BGP state, withdraws learned
  routes, and breaks cross-HBN traffic while local VRF forwarding survives;
- recovery of forwarding as well as BGP after link restoration.

The ToR mode additionally requires two established IPv4/EVPN peers, native
BGP-learned VTEP routes, preserved EVPN next hops, and no tenant VRFs or VXLAN
termination on the ToR. On one HBN uplink failure, the other HBN's carrier and
ToR session must remain up. Route withdrawal may take the native BGP hold time;
the verifier allows that time without shortening protocol timers.

Only endpoint addresses/default routes and physical link connectivity are
created by the harness. HBN/FRR create the tenant VRFs, bridges, VXLAN devices,
learned routes and forwarding entries. There are no fixture-inserted overlay
routes, static peer FDBs, or synthetic BGP responses.

## The emulation boundary

[`hbn-ip`](../src/hbn-ip/main.go) is an iproute2 discovery adapter, not an NVUE
server. It delegates to `/usr/sbin/ip` and annotates actual, inventory-backed
SF veths with the auxiliary-device identity HBN expects. It preserves existing
hardware metadata, addresses, carrier, MTU, unknown fields and full-width
counters. It cannot synthesize a missing interface from inventory.

It consumes the same `sfs.json` format as the example's hardware owner. SF
identity is attached before the endpoint moves/renames, rather than inferred
from a hard-coded `p0_if`/`pf0hpf_if` name list. Mount the inventory **directory**
read-only so atomic inventory replacements remain visible. Discovery rereads
it on every query. This is an iproute2-output boundary, not PCI emulation or
support for arbitrary clients talking directly to Netlink.

The marker uses an alternative interface name derived from the inventory key.
Do not put it in `ifalias`: native HBN clears/replaces that field on apply.
Existing SFs created by older images must be recreated during a disposable
deployment rebuild before using this adapter; running allocations are not
renamed or retagged by a hardware-owner restart.

Guest prerequisites are explicit: VRF/VXLAN and legacy firewall modules are
loaded before apply. Ubuntu's `bgpd`, `staticd`, and `bfdd` AppArmor profiles
are unloaded only in this disposable guest if present; their signal restrictions
otherwise break container-driven FRR restarts. The main DPU image uses scoped
local signal permissions instead of adopting this test accommodation.

The `nl2doca` supervisor process is stopped explicitly: its waiting wrapper is
not evidence of working BlueField acceleration. This slice does not create
fake offload readiness or hardware-statistics synchronization files.

## Not yet supported

Routed ACL/security-group enforcement is **not validated or supported**. The
investigation found that HBN's generated `physdev` ingress match did not match
routed veth traffic, even though native apply accepted it. Replacing it with
`-i` also failed at the FORWARD hook because the kernel reported the VRF device.
Do not rely on native apply success as proof of isolation, and do not use this
slice for an ACL enforcement claim. Moving every rule to PREROUTING is not a
general solution: direction, routing/bridging stage, ordering, NAT and counter
semantics require a dedicated backend and tests.

Also outside this slice: DOCA offload, DPDK/DOCA OVS fidelity, real PF/VF/PCI
lifecycle, DPF service-port attachment/chaining, NICo-rendered configuration,
IPv6 tenant routing, subinterfaces, NAT, route-target policy changes, multiple
uplinks/ECMP, and PMTU behavior. Port names model service endpoints; they do not
claim that this VM has two real physical PFs.

The main example's source now integrates DPF-owned SF ports and the native
backend with real fabric peering. Its migration requires rebuilt images and
fresh VMs; repeat the full NICo tenant-provisioning acceptance workflow before
claiming end-to-end success. See the [main deployment guide](../README.md).

## Fast regressions

These do not launch VMs:

```sh
bash examples/nico-local-dpf/tests/hbn-fidelity/test.sh
```

They cover configuration rendering, cold-boot readiness, cleanup after partial
launch/transfer/verification failures, collision handling, SF identity after
renaming, live inventory replacement, and preservation of kernel data.

See the [investigation report](../../../docs/hbn-emulation-investigation.md),
[HBN deployment documentation](https://networking-docs.nvidia.com/doca/archive/3-4-0/hbn-service-deployment)
and [configuration documentation](https://networking-docs.nvidia.com/doca/archive/3-4-0/hbn-service-configuration)
for upstream context and the measured limitations.
