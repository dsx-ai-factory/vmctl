<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# vEOS disk-only boot probe

Build the [user-supplied disk image](../../veos-disk/README.md) first. Use the
installed `vm` matching the running daemon on spark2. This disposable test
checks the disk's standalone boot behavior under x86 TCG on ARM64. It uses four vCPUs and 8 GiB RAM, one isolated management network,
one isolated data network, and host-mediated egress, with no Netris enrollment
or shared tenant fabric. It deliberately does not attach the separate Aboot ISO.

```sh
vm stack -f examples/nico-netris/tests/veos-emulation/vm.yaml validate
vm stack -f examples/nico-netris/tests/veos-emulation/vm.yaml up
vm logs nico-netris-veos-emulation
vm machine console nico-netris-veos-emulation
```

Wait for EOS initialization to complete without pressing Escape. Record
`show version`, `show interfaces status`, and `show interfaces Management1`.
From privileged EOS CLI, use `bash uname -m` and
`bash rpm --eval '%{_arch}'` to verify kernel and package architecture.
The Netris Arista RPM is x86_64; a boot banner alone does not verify agent
compatibility. Record the version and actual port mapping before
creating any fabric configuration. If firmware reports no bootable device,
record that result; starting the VM alone is not switch readiness. Aboot must
then be supplied through a supported boot-media workflow. Do not pass an ISO
as the stack `firmware` field; that field expects a BIOS/UEFI ROM.

Always remove the disposable VM and its networks after the probe:

```sh
vm stack -f examples/nico-netris/tests/veos-emulation/vm.yaml down --force
```

The input image remains in the local image store. See
[build results](../../build-results.md) for observed results and the remaining
Netris enrollment and forwarding checks.

## Observed interface mapping

On the tested vEOS64 4.34.7M image, declared NIC order matters:

| Attachment | MAC | EOS interface / Linux device |
| --- | --- | --- |
| First declared NIC, `management` | `52:54:00:6e:03:01` | Management1 / ma1 |
| Second declared NIC, `port1` | `52:54:00:6e:03:02` | Ethernet1 / vmnicet1 |
| Automatic egress NIC | `52:54:00:12:34:56` | Ethernet2 / vmnicet2 |

Automatic egress does not become the management NIC. The blank vendor image
runs Zero Touch Provisioning and obtained DHCP on Ethernet2 during the probe;
it attempted CloudVision enrollment and reported failure. Before a persistent
Netris deployment, explicitly configure management and disable vendor ZTP.
Do not reuse this egress attachment as evidence of tenant forwarding.

The 4-vCPU/8-GiB run accepted the admin console login at approximately eight
minutes after startup. The initialization wait was manually skipped at seven
minutes for diagnostics, so uninterrupted boot readiness remains unverified.
