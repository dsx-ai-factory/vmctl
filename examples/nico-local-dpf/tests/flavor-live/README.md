<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# DPU flavor acceptance

The contract is the `spec` of the NICo-generated DPUFlavor. The reference is
`../../flavors/zero-trust.yaml`; tests must consume the deployed spec when checking
a cluster. The reviewed upstream implementation is NVIDIA doca-platform v26.4.0,
particularly `internal/provisioning/dpuagent/operations/{nvconfig,staticfiles,grub,ovsscript}`.

Run `devices/mlx5/standalone/flavor-guest-test.py SPEC.json` as root on a disposable
DPU with both native PFs. It deliberately changes privilege, saved configuration,
and switch mode. It uses the installed vendor MFT and Linux tools.

Run `guest-test.py SPEC.json` as root in a provisioned DPU. This suite is read-only.
It fails if provisioning has not yet applied the configuration. An OVS database
row alone is insufficient: native uplinks must have no attachment error and a
positive OpenFlow port number.

| Feature | Check |
| --- | --- |
| Embedded CPU and zero-trust mode | Real mlxprivhost restrict/query; MFT internal CPU queries |
| All sixteen NVConfig parameters | Separate MFT query cases, exact DPF reset-all/set-each order, all saved values read back on both PFs |
| Persistent NVConfig | Repeat the saved-value case after stopping/starting the guest, without resetting settings |
| PF/SF resource profile | Actual PCI MSI-X count 228 and driver-reported capacity 63 SFs per PF; existing sf-guest.py exercises SF allocation/activation/traffic |
| Native topology and switchdev | Both PF drivers, mlx5_ib absence, switchdev and PCI devlink discovery |
| Multiport | Set esw_multiport and require true readback; cross-port traffic remains a separate required dataplane check |
| Every flavor config file | Generated cases compare bytes and permissions, including multiport, OVS_DOCA, ACL and LLDP requests |
| Verbs / DEVX | `devices/mlx5/standalone/verbs-context-test.py`: both PFs register, ordinary and DEVX contexts open, firmware capability query and UMEM register/deregister succeed |
| DOCA initialization | OVS version, live service, dpdk_initialized and real hugepage allocation |
| DOCA ports | type=dpdk, MTU, physical labels, no attachment error, positive ofport |
| Bridge/OVN configuration | Bridge datapath/fail modes and actual OOB encapsulation address |
| GRUB arguments | Each requested argument present in /proc/cmdline after DPF reboot |
| BFCfg update flags | Installer request preservation tests; deployed image installation must separately pass verify-installer-media.sh and verify-firmware.sh |

`static-dpf-flavor/test.sh` checks immutable-flavor replacement, restart idempotence,
reference agreement, DOCA request preservation and the first-boot hugepage allocation.
The 512 two-MiB hugepages reserve 1 GiB in the example's 8 GiB DPU guest. The OVS
script also allocates them for its first execution, before GRUB changes take effect.

Do not treat successful configuration tests as proof of cross-uplink packet
forwarding, DOCA offload, enforcement of each privilege flag, or firmware flashing.
Those require their own behavior tests; the present emulator does not implement all
of those behaviors. Keep failures visible rather than weakening the flavor.

The current image disables `mlx5_ib`. DEVX tests on the disposable guest explicitly
load it with `modprobe --ignore-install mlx5_ib` after switching both PFs to
switchdev. This is an experimental live repair, not yet a persistent image policy.
With owned PD/UAR/TD/TIS and UMEM support, DOCA opens the devices and registers
queue memory. DPDK then fails at DEVX completion-queue creation. Passing the
context/memory tests does not establish queue, HWS rule, or packet-forwarding support.
