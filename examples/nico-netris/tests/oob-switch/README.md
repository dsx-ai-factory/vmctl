<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# OOB switch forwarding acceptance

On the ARM64 image host, run:

```sh
python3 examples/nico-netris/tests/oob-switch/run.py
```

Uses the installed daemon-matching `vm` client and existing `nico-netris/veos64-lab`
and `nico-netris/nfs-storage` images. Starts one emulated switch and two native
Linux probes on separate switch ports; the NFS image supplies ordinary Linux
probes, not BMC emulation. No Netris controller or license is needed.

The test bootstraps eight VLAN 1 access ports and management `192.168.50.13/24`
on Vlan1, then checks bidirectional ICMP forwarding and management reachability.
Force-stopping the disposable switch with `vm kill` must break client connectivity.
This simulates power loss without depending on EOS graceful ACPI shutdown. A guest-shell failure cannot
count as a successful negative test. All three VMs and their networks are removed
in a finally block, including after failed startup. Existing test VMs are never
adopted. Allow up to 35 minutes for emulated switch console initialization.

This does not prove Redfish, DHCP/PXE, Netris enrollment, or preservation of the
bootstrap VLAN after a controller pushes configuration.
