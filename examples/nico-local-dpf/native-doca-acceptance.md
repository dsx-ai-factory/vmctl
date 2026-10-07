<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Native DOCA acceptance checkpoint

On 2026-10-03, the Spark canary ran official OVS 3.4.0040, DPDK
26.03.0-doca4, DOCA 3.4.0112 and HBN `3.4.0-doca3.4.0` against the modeled
mlx5 device. At that historical checkpoint, the separate transport OVS remained in place. Native SF ports
were not replaced with software system ports.

| Check | Observed result |
| --- | --- |
| Ports | 36 DPDK ports, positive ofports, no errors, MTU 9000 |
| HBN | 2/2 Running, real nl2doca running |
| IPv6 | 5/5 replies on each uplink |
| BGP | Both uplinks Established for IPv4, IPv6 and EVPN |
| Agent | Healthy, zero alerts |
| Routed IPv4 | 20/20 delivered, correct MAC rewrite and TTL 64 to 63 |
| Negative control | 0/3 delivered after temporary route/address removal |
| Offload | Normal SF-to-uplink HBN flows reported `offloaded:yes, dp:doca` with packet counters |
| Provisioning | Canary host reached NICo Ready through Scout discovery, validation and reboot completion |
| DPF | All three DPUs Ready and Operational |

Packet and control checks were repeated after the provisioning reboots. Only
DPU1 was converted to the native experiment; DPF readiness on the other two
DPUs does not claim their conversion to native DOCA. Host readiness was verified
from the controller's persisted state and logs. The admin API rejected the
available workload identity with HTTP 403, so a separate authenticated admin
API read was not part of this checkpoint.

The important receive fix is the explicit FDB RX jump (`0x87`). SF-origin
control replies otherwise retain TX lookup direction at generic jumps and miss
the vendor's RX-only tables. Packet-local direction changes retain source-port
and register metadata. Other fixes include bounded resource allocation,
registered-memory ownership, counter ASO reads, ARG/header editing, queue
completion behavior, and the selectors needed by the vendor's generated flows.
Regression tests include captured command fixtures and packet/DMA completion
checks. Unsupported operations continue to fail explicitly.

## Limits and follow-up

- Cross-uplink p0-to-p1 forwarding is software. Separate e-switch managers need
  genuine multiport/shared-FDB support; rewriting manager IDs is not a fix.
- Capacity settings are experimental (CT offload disabled, flow limit 128,
  512 hugepages), not a production capacity claim.
- The old Scout completion marker predated the controller's initialization
  state. Rerunning the normal helper with a fresh state directory completed
  actual discovery. No database status/timestamp was edited.
- A stale CNI port belonging to a deleted pod required an atomic,
  ownership-verified removal. Unattended reboot recovery is not established.
- The CNI cleanup candidate committed alongside this checkpoint was tested
  against a private real OVS database but was not deployed to the canary. It
  does not solve every stale-helper timeout or change legacy DEL ownership.
- The draft source removes temporary experiment tracing and reconciles newer
  mainline UEFI fixes. Live results apply to the experiment candidate; the
  reconciled source is verified by the listed local tests, not a second rollout.

Local integration checks:

```sh
python3 examples/nico-local-dpf/tests/native-doca/test-native-network.py
python3 examples/nico-local-dpf/tests/native-doca/test-native-ovs.py
python3 examples/nico-local-dpf/tests/hbn-chart/test.py
sh library/nico/lab/test-restore-ready.sh
```

The current example is native-only. Flavor v1 moves vendor startup and native
socket binding into the image. The custom chart, CNI adapter and software
forwarding fallback have been removed. The historical checkpoint above does
not validate the new cleanup images; fresh E2E and reboot testing are required.
