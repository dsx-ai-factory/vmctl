<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Arista vEOS switch alternative

The current alternative to Dell SONiC is the user-supplied vEOS64-lab 4.34.7M
QCOW2 disk. Package it with [veos-disk](../veos-disk/README.md) and use the same
local image, `nico-netris/veos64-lab`, for both ToRs. The third OOB switch is
tabled; the default demo uses a shared OOB bridge. Its independent switch probe
is retained under `tests/oob-switch` for future work.

## Qualification before integration

Start with the [single-switch probe](../tests/veos-emulation/vm.yaml), using
x86_64 TCG on spark2, four vCPUs, 8 GiB RAM, and e1000 NICs. This is an initial
boot configuration, not measured final sizing. The probe intentionally tests
the vendor disk alone; it does not attach Aboot or install a Netris agent.
The supplied disk contains Aboot 8.0.2 and starts EOS without a separate ISO;
The 64-bit image accepted an admin console login and exposed Management1
and Ethernet interfaces. See the probe README for the measured NIC ordering
and initialization caveat; full switch readiness remains a separate check.

After EOS boots, record its actual version, management/data port mapping,
and baseline health. Then enroll one switch through the Netris controller's
Arista agent path. Require successful agent startup, inventory registration,
and a real configuration change before deploying a second switch.

Netris lists EOS 4.34.1F; 4.34.7M and vEOS-lab are an unqualified combination.
Keep that distinction in the results even if enrollment succeeds. Forwarding
must be demonstrated independently of agent health.

## Intended fabric

Retain the two-ToR topology: both DPU-backed compute hosts attach to ToR-1;
plain NFS storage attaches to ToR-2; the switches have a dedicated interconnect.
Netris owns switch configuration and tenant fabric membership. NICo/DPF own
host provisioning and DPU services. Management paths must not carry test NFS
traffic or conceal missing tenant routes.

The next acceptance stages are inter-switch connectivity, EVPN/VXLAN forwarding,
provisioning-service reachability, and the NICo-to-Netris VPC mapping described
in the [demo README](../README.md). Hardware offload and physical-switch
performance are outside the scope of this emulated lab.
