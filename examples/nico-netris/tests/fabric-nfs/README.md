<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Two-ToR NFS acceptance without a Netris license

Prefer `python3 examples/nico-netris/run-demo.py --extended-checks`. With a fresh,
already-running disposable demo topology, the individual command is:

```sh
python3 examples/nico-netris/tests/fabric-nfs/run.py
```

Wait for both ToRs to complete bootstrap, then configure temporary
VLAN 4090 through EOS consoles. The path is:

```text
Linux NFS client -- ToR1 Ethernet1 -- Ethernet5
                                       |
                   ToR2 Ethernet1 -- Ethernet2 -- NFS server
```

The inter-ToR link is a VLAN 4090 trunk. Client and server ports are untagged
access ports. Management1 and the OOB bridge are untouched.
These native Linux probes do not include a DPU or an allocated tenant host.

Reuse the storage acceptance suite to check a 1500-byte IP packet without
fragmentation, real NFSv4 traffic, root squash, rejection of invalid client CIDRs, idempotent configuration, persistence over server restart, and the
server's dependency on its data mount. This test creates two disposable VMs
and one data volume. It restores the data ports to their original VLAN 1 access
mode and removes VLAN 4090 afterward. No temporary configuration is saved to
the switches' startup configuration.

An advisory lock serializes this test with switch enrollment. The parent demo
must remain running until cleanup finishes. Do not run it on a switch that has
already received managed fabric configuration: restoration assumes fresh
bootstrap defaults on the specified ports.

This proves a manually configured vEOS data path, not a Netris-managed VPC,
EVPN/VXLAN interoperability, DPU forwarding, or tenant isolation.
