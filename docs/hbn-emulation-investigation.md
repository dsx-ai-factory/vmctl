<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Real HBN on an emulated DPU: investigation

Investigated on 2026-09-09 (Pacific), on Spark, in a separate disposable ARM
VM. The existing NICo/DPF deployment was not modified.

## Conclusion

Keep real HBN's NVUE, ifupdown2, and FRR for configuration-fidelity work.
Real HBN successfully configured multiple VRFs, established unnumbered BGP,
exchanged EVPN type-5 routes, and forwarded tenant packets using ordinary
Linux VRF/VXLAN networking. This did not require the example's NVUE projection,
static tunnel-peer flooding, custom OVS routing rules, or working DOCA offload.

The useful emulation boundary is below HBN's configuration model:

- Actual Linux interfaces and packet forwarding.
- A modeled SF identity/inventory surface for hardware-facing queries.
- A software-mode acceleration-control/statistics contract.
- A stage-aware ACL backend, which remains unfinished.

This is evidence for software routing fidelity, not a claim that an unchanged
HBN container fully reproduces BlueField behavior on generic hardware. In
particular, a native HBN ACL was accepted but did not enforce its deny rule.

## Environment and topology

- VM: `hbn-fidelity-0909`, 4 vCPUs, 8 GiB RAM, ARM KVM/host CPU.
- Base: `library/ubuntu-26.04-arm64:latest`, kernel `7.0.0-30-generic`.
- HBN: `nvcr.io/nvidia/doca/doca_hbn:3.4.0-doca3.4.0`.
- Image digest:
  `sha256:9c2008c9ad1ad776fd1263072a78bd3dedaee2b9f315b99071d3e1495f7b1b4f`.
- Two HBN containers, each with its own network namespace, ran inside that VM.
- A veth pair named `p0_if` at each end represented their fabric connection.
- Additional veth pairs connected tenant network namespaces to HBN SF ports.
- No connections were made to the running lab's admin, OOB, or fabric networks.

| Configuration | Left HBN | Right HBN |
| --- | --- | --- |
| BGP ASN | 65101 | 65201 |
| VTEP loopback | 192.0.2.101/32 | 192.0.2.102/32 |
| Fabric peer | Unnumbered `p0_if` | Unnumbered `p0_if` |
| `vpc_100` | VNI 100001; tenant links 10.10.0.0/31 and 10.10.0.2/31 | VNI 100001; tenant link 10.10.1.0/31 |
| `vpc_200` | VNI 100002; the same tenant address ranges | VNI 100002; the same tenant address range |

The overlapping prefixes intentionally exercised independent VRF state. The
configuration follows the mechanisms in the upstream
[DPF 26.4 HBN reference](https://networking-docs.nvidia.com/dpf/26.4.0/hbn-in-dpf-zero-trust).
This experiment used direct HBN-to-HBN peering; a separate ToR or route server
was not tested.

## Observed results

| Experiment | Result |
| --- | --- |
| Two VRFs with overlapping addresses and four local tenant ports | Both forwarded ICMP independently. |
| Remove a connected address/route from one tenant, then restore it through NVUE | That tenant lost connectivity; the other continued forwarding; restoration recovered it. |
| Change a port MTU through NVUE | Kernel and NVUE reported the new 1400-byte MTU. PMTU behavior was not tested. |
| Real unnumbered BGP plus EVPN | Established; type-5 routes exchanged; both VNIs identified as L3; `proto bgp` routes appeared in the tenant VRFs. |
| Cross-HBN tenant traffic | Passed in both VRFs and both directions. |
| Disable one VRF's IPv4 export to EVPN through NVUE | Its remote route disappeared and its traffic failed; the other VRF and the BGP session remained working. |
| Re-enable that export | Remote route and traffic recovered. |
| Bring down the fabric veth peer | NVUE reported port down and BGP idle; remote routes disappeared; local same-VRF traffic continued. |
| Restore fabric link | BGP and forwarding recovered. One initial packet was lost after BGP became established, demonstrating that session state precedes forwarding convergence. |
| NVUE port listing/detail before identity adapter | Veth SFs were omitted; a per-port detail query returned HTTP 500. |
| Same queries with identity adapter | Returned real link state, MTU, addresses, VRF, and kernel packet counters. |
| Native IPv4 ingress ACL, denying ICMP to the remote tenant | Configuration applied, but packets passed and the deny counter remained zero. |
| Replace only `physdev-in` with `-i` in the generated FORWARD rule | Still did not match. |
| Enforce the same SF-specific deny at an ingress hook | Blocked the selected tenant, counted the drops, and left the other tenant working. This was a controlled probe, not an implemented general ACL backend. |

## Boundaries demonstrated by the experiment

### 1. Interface identity, not invented operational state

The shipped NVUE code classifies an interface as a switch port when the
`ip -j` result identifies an `mlx5_core.sf` parent. A plain veth has no such
parent, although Linux can already route through it correctly.

A small Go prototype delegates all commands to the real `ip`. For JSON
address/link queries only, it adds modeled `parentbus`/`parentdev` identity
to declared, actually present veth SFs. It leaves addresses, MTU, carrier,
counters, interface indices, and existing hardware parent metadata intact.
Two unit tests cover the transformation, including preserving large counters,
not annotating undeclared/non-veth interfaces, and rejecting malformed JSON.

This restored real NVUE observability without changing NVUE source or
implementing any tenant configuration semantics. A reusable adapter should
derive identity from the shared hardware inventory and function lifecycle.
The prototype's five-entry inventory is only an experimental fixture. This
command adapter does not emulate direct kernel Netlink queries or PCI devices.

### 2. Kernel forwarding and real routing protocols

HBN created the VRFs, VLAN-aware bridge, single VXLAN device, and L3-VNI
interfaces itself. Its FRR learned and installed remote routes. The test did
not inject remote routes, FDB peers, or tenant-specific forwarding rules to
make EVPN work.

This matches HBN's documented split between Linux networking state and an
acceleration daemon that mirrors that state into hardware.
[HBN architecture](https://docs.nvidia.com/doca/sdk/doca-hbn-service-guide/index.html)

For the example, supply real service-port connectivity and a configurable
BGP/EVPN fabric peer. Let HBN retain ownership of interface configuration,
route computation, and forwarding state. Integration with DPF's CNI and
service-chain controllers still needs a separate acceptance test.

### 3. Accelerator-control and statistics compatibility

`nl2docad` failed with `sfs_config_get failed, exiting.` Its wrapper remained
RUNNING while waiting for the missing daemon. Wrapper health is therefore not
proof of accelerator availability.

In no-hardware-sync mode, HBN's ACL listing still tries to access
`/cumulus/nl2docad/ctrl/acl/stats/resync`. Providing that completion endpoint
allowed listing to read the existing kernel counters. For this experiment,
completion was immediate because there was no separate offloaded counter
bank. No packet-counter values were fabricated.

A reusable software backend should make this an explicit compatibility
contract, with meaningful errors for unsupported operations. It must not
advertise a working hardware offload engine merely to satisfy readiness.

### 4. ACLs need packet-processing-stage fidelity

The real HBN compiler emitted a FORWARD rule matching
`physdev-in pf0hpf_if`. These routed veth packets had no bridge-port metadata.
Changing that predicate to `-i pf0hpf_if` was also insufficient: at FORWARD,
Linux identified the input as `vpc_100`.

Three test packets produced these counters:

| Hook and input predicate | Matched packets |
| --- | ---: |
| PREROUTING, `pf0hpf_if` | 3 |
| PREROUTING, `vpc_100` | 3 |
| FORWARD, `pf0hpf_if` | 0 |
| FORWARD, `vpc_100` | 3 |

A deny at the original SF ingress hook worked, with three counted drops and
unaffected traffic in the other VRF. This identifies an available enforcement
point; it does not establish that moving every FORWARD ACL to PREROUTING is
semantically equivalent. Local-versus-forwarded traffic, ingress/egress,
ordering, connection tracking, NAT, IPv6, bridging, and counter attribution
must be preserved by a proper backend. Do not implement a blanket string
replacement of `physdev` matches.

Prefer consuming HBN's generated lower-level policy and modeling its packet
processing context over maintaining a second NVUE ACL interpreter. The
upstream [HBN configuration guide](https://networking-docs.nvidia.com/doca/archive/3-4-0/hbn-service-configuration)
documents the native ACL configuration interface used in the experiment.

## Runtime prerequisites found

- The installed `vm run` did not attach ARM firmware. An ordinary stack with
  an explicit `/usr/share/AAVMF/AAVMF_CODE.fd` firmware field booted correctly.
- The installed stack command needed an explicit absolute `-f` path; relying
  on the SSH command's working directory resolved the file at the wrong path.
- HBN's legacy firewall tools needed guest modules including `ip_tables`,
  `iptable_filter`, `iptable_mangle`, the IPv6 equivalents, and ebtables modules.
- Ubuntu's `bgpd`, `staticd`, and `bfdd` AppArmor profiles denied supervisor
  signals from the container runtime. Removing only those runtime profiles
  inside the disposable guest and restarting FRR allowed clean BGP startup.
  A reusable image should provide compatible guest policy for this lifecycle.
- NVUE can report an applied revision after warnings under `--assume-yes`.
  Check apply issues and packet behavior, not just its exit code.
- No NVUE supervisor source/config patch was needed for the API in this run.

## Recommended next implementation

1. Package this as an isolated real-HBN acceptance slice with deterministic
   guest prerequisites, real fabric peering, and multiple tenant ports.
2. Generalize the hardware inventory adapter used by discovery and service
   ports. Keep live state and counters sourced from Linux.
3. Explicitly scope a software acceleration-control interface and implement
   stage-aware ACL enforcement before advertising security-group fidelity.
4. Integrate the slice with DPF-owned service-port attachment and chaining;
   then remove the tenant agent's redirect to the example NVUE shim.
5. Extend the configuration matrix: route-target import/export changes,
   multiple uplinks/ECMP, VF/SF churn, IPv6, subinterfaces, ACL direction and
   ordering, and NAT. These are follow-up tests, not demonstrated capabilities.

Full `nl2docad`/DOCA execution, DOCA OVS behavior, PF/VF hardware lifecycle,
arbitrary service chains, NICo end-to-end integration, and hardware performance
were not validated here.

## Evidence and prototype artifacts

### Packaged local example follow-up

The first implementation stage is now in
[`examples/nico-local-dpf/hbn-fidelity`](../examples/nico-local-dpf/hbn-fidelity/README.md).
Its clean-VM acceptance run passed on Spark on September 9 PDT / September 10
UTC, 2026: two native HBNs, two overlapping VRFs, six tenant endpoints, native
discovery/counters/MTU, bidirectional EVPN forwarding, isolated route-export
withdrawal, and actual carrier/BGP/route loss and recovery. The run used
explicit KVM acceleration and host CPU passthrough. The VM and its dedicated
network were removed automatically.

Packaging exposed two integration details worth retaining:

- `vm stack up` must explicitly wait for readiness before guest payload work.
  The initial cold-boot run raced SSH availability; the stack now requests the
  existing readiness mechanism, with regression coverage.
- `ifalias` is not stable hardware identity: HBN/ifupdown2 clears it on native
  apply. The shared SF owner now tags newly created endpoints with a kernel
  alternative name derived from their inventory key. The discovery adapter
  consumes those identities and the shared `sfs.json` format, rather than a
  static list of HBN interface names. Native apply preserves this identity.

The verifier also checks the native REST carrier representation (`{"up":{}}`
or `{"down":{}}`), which differs from the CLI's displayed scalar. Fast shell
regressions cover configuration, observation shape, startup readiness, resource
collisions and failure cleanup. All example-owned Go packages passed their
tests; the changed Go packages passed `go vet`.

The successful runtime log is
`/home/awrenn/.local/state/codex-tmux/vmctl-hbn-example-spark-matrix.log`;
the generated stack and guest log are retained on Spark in
`/tmp/nico-hbn-fidelity.Y2ReiWMt`. Earlier `vmctl-hbn-example-spark*` logs retain
the failed cold-boot and identity attempts, including their cleanup evidence.

At this checkpoint the slice did **not** complete the main deployment's
migration. The subsequent source integration replaces the main NVUE redirect
with native HBN, adds read-only SF discovery mounts and a three-port FRR ToR,
and requires a fresh-stack rebuild. Full NICo/DPF native-HBN acceptance is still
pending; stage-aware ACL enforcement remains unsupported. The packaged slice stops
the nonfunctional `nl2doca` wrapper explicitly and does not emulate healthy
offload or hardware statistics synchronization.

### Original investigation

Experimental scripts, configuration fixtures, and the Go identity adapter are
in `/tmp/vmctl-hbn-fidelity.lhEb9x` on the development workstation. They record
the investigation sequence, including diagnostic attempts; they are not yet
a turnkey example. The stack definition used on Spark is
`/tmp/vmctl-hbn-fidelity.9fGPvU/vm.yaml`.

Durable logs are in `/home/awrenn/.local/state/codex-tmux/`:

- `vmctl-hbn-setup-0909.log`: guest setup and exact HBN image.
- `vmctl-hbn-vrfs-0909.log`: initial multi-VRF forwarding.
- `vmctl-hbn-withdraw-0909.log`: independent connected-route withdrawal.
- `vmctl-hbn-evpn-0909.log`: initial failed EVPN attempt.
- `vmctl-hbn-frr-recover-0909.log`: working real BGP/EVPN and forwarding.
- `vmctl-hbn-adapter-0909.log`: native port/BGP state and ACL counter listing.
- `vmctl-hbn-evpn-policy-0909.log`: EVPN export withdrawal and restoration.
- `vmctl-hbn-acl-validname-0909.log`: accepted but ineffective native ACL.
- `vmctl-hbn-acl-routed-0909.log`: insufficient routed-match substitution.
- `vmctl-hbn-link-and-ingress-0909.log`: real link failure/recovery and
  ACL hook/counter experiments.

NVUE's internal Git revision store was discovered in its logs; the user
explicitly authorized continuing those operations. No workspace Git operations
were performed.

Cleanup completed: the disposable VM and its dedicated network were removed
through `vm stack down --force`, and completed experiment tmux sessions were
removed while retaining their logs. The original 13-VM deployment remained
running. The prototype's two Go tests and shell syntax checks passed.
