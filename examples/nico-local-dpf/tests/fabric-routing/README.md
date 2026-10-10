<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Fabric routing regression

This test launches the example's fabric image and two stock-FRR peers, each
connected through two independent uplinks. The peers advertise loopback /32s
through unnumbered BGP. It checks the ToR's learned **kernel** routes and
bidirectional 1500-byte DF pings before and after both `networkctl reconfigure`
and a `systemd-networkd` restart. FRR's processes must remain unchanged.
The ToR also has its required control-plane uplink on a separate test network;
this fixture does not emulate the control-plane services.
Both peers must learn a default route and reach the ToR's management gateway
from their routed loopbacks. NAT counters confirm traversal, and the test repeats
traffic after reapplying NAT. This needs no external Internet endpoint.

It also checks that all four fabric ports select their dedicated configuration
despite their `enx*` alternative names.

Run on a native ARM64 or AMD64 KVM host with the matching installed `vm` client.
Rebuild the ToR parent, then its fabric child, before testing changes:

```sh
vm image build -t library/tor-arm64:latest library/network/tor/arm64/build
PKR_VAR_nico_fabric_arch=aarch64 vm image build -t nico-local-dpf/fabric:latest examples/nico-local-dpf/fabric
python3 examples/nico-local-dpf/tests/fabric-routing/run.py
```

For AMD64, use `tor-amd64`, the `amd64/build` directory and `x86_64` for
`nico_fabric_arch`. The runner chooses the native peer image and firmware.
Use `--fabric-image` and `--peer-image` to select explicit image references,
and `--output-dir` to retain logs in a chosen empty directory. All three VMs
and their stack resources are removed on success or failure.

The original image passes initial BGP and traffic checks but loses kernel
routes when networkd removes FRR's foreign nexthops. This regression exercises
the virtual underlay; it does not replace tenant VXLAN or full DPF acceptance.

The ToR fixture reserves all 32 DPU-facing ports plus the control-plane port
(`max_nic_slots: 33`). Two FRR peers exercise the first and last port pairs while the remaining
ports have no peers. The regression also checks peer removal and return without
restarting the ToR or its FRR processes. Use the runtime with 33-slot support
and rebuild the generic ToR parent before the DPF fabric child.
