<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPU flavor acceptance

The contract is the `spec` of the NICo-generated DPUFlavor. The reference is
`../../flavors/doca-on-v1.yaml`; tests must consume the deployed spec when checking
a cluster. The reviewed upstream implementation is NVIDIA doca-platform v26.4.0,
particularly `internal/provisioning/dpuagent/operations/{nvconfig,staticfiles,grub,ovsscript}`.

The existing runners retain legacy assertions and do not currently validate
the native-only deployment: `guest-test.py` expects DOCA/DPDK disabled and
system uplinks, while `flavor-guest-test.py` expects `mlx5_ib` to be absent.
The current image enables native DOCA and loads `mlx5_ib` before switchdev.
Align those assertions with the deployed contract before using either runner
as current acceptance evidence. The table below describes the intended checks,
not a claim that the existing runners implement all of them.

For the legacy fixture, run
`devices/mlx5/standalone/flavor-guest-test.py SPEC.json` as root on a disposable
DPU with both native PFs. It deliberately changes privilege, saved configuration,
and switch mode. It uses the installed vendor MFT and Linux tools.

For that same fixture, run `guest-test.py SPEC.json` as root in a provisioned
DPU. This suite is read-only.
It fails if provisioning has not yet applied the configuration. An OVS database
row alone is insufficient: native uplinks must have no attachment error and a
positive OpenFlow port number.

| Feature | Check |
| --- | --- |
| Embedded CPU and zero-trust mode | Real mlxprivhost restrict/query; MFT internal CPU queries |
| All sixteen NVConfig parameters | Separate MFT query cases, exact DPF reset-all/set-each order, all saved values read back on both PFs |
| Persistent NVConfig | Repeat the saved-value case after stopping/starting the guest, without resetting settings |
| PF/SF resource profile | Actual PCI MSI-X count 228 and driver-reported capacity 63 SFs per PF; existing sf-guest.py exercises SF allocation/activation/traffic |
| Native topology and switchdev | Both PF drivers, mlx5_ib loading before switchdev, and PCI devlink discovery |
| Multiport | Set esw_multiport and require true readback; cross-port traffic remains a separate required dataplane check |
| Every flavor config file | Generated cases compare bytes and permissions, including multiport, OVS_DOCA, ACL and LLDP requests |
| Verbs / DEVX | `devices/mlx5/standalone/verbs-context-test.py`: both PFs register, ordinary and DEVX contexts open, firmware capability query and UMEM register/deregister succeed |
| DOCA initialization | OVS version, live service, dpdk_initialized and real hugepage allocation |
| DOCA ports | type=dpdk, MTU, physical labels, no attachment error, positive ofport |
| Bridge/OVN configuration | Bridge datapath/fail modes and actual OOB encapsulation address |
| GRUB arguments | Each requested argument present in /proc/cmdline after DPF reboot |
| BFCfg update flags | Installer request preservation tests; deployed image installation must reach DPF operational readiness and pass verify-firmware.sh |

`static-dpf-flavor/test.sh` checks immutable-flavor replacement, restart idempotence,
reference agreement, DOCA request preservation and the first-boot hugepage allocation.
The 512 two-MiB hugepages reserve 1 GiB in the example's 12 GiB DPU guest. The OVS
script also allocates them for its first execution, before GRUB changes take effect.

Do not treat successful configuration tests as proof of cross-uplink packet
forwarding, DOCA offload, enforcement of each privilege flag, or firmware flashing.
Those require their own behavior tests; the present emulator does not implement all
of those behaviors. Keep failures visible rather than weakening the flavor.

The current native-network initializer explicitly loads `mlx5_ib` with
`modprobe --ignore-install mlx5_ib` before switching the PFs to switchdev.
Earlier disposable-guest experiments required a manual load and stopped at
DEVX completion-queue creation; that historical limitation is not the current
acceptance result. Passing context/memory tests alone does not establish queue,
HWS rule, or packet-forwarding support. See the dated
[native DOCA checkpoint](../../native-doca-acceptance.md) for later evidence
and the remaining fresh-deployment acceptance boundary.
