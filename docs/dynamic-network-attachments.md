<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Dynamic network attachments

Managed flat-L2 networks can be attached to and detached from an existing
machine:

```sh
vm network attach lab node
vm network attach --ip 10.80.0.12/24 --mac 02:00:00:80:00:12 dataplane node
vm network detach dataplane node
vm network detach --force dataplane node
```

`ip` remains guest-address intent metadata. Attaching a NIC does not configure
the interface in the guest. A successful live attach means QEMU accepted the
TAP backend and guest-visible PCI device; the guest OS still owns discovery,
naming, and configuration.

## Capacity and slots

Every machine persists `max_nic_slots`. The canonical default is 8, and the
supported creation range is 1 through 16. `vm run --max-nic-slots <count>` and
stack `max_nic_slots` override the default. The value must be at least the
number of declared managed NICs. The host-provided userspace egress NIC does
not consume this capacity.

Managed NICs have a stable attachment identity and slot independent from their
current list position. Attach selects the lowest free slot; detach does not
renumber the remaining NICs. On the supported live configuration—x86_64 Q35
with the default `virtio-net-pci` model—QEMU startup reserves one PCIe root port
per configured slot. A runtime created before this topology was introduced
must be stopped and started once before it can accept a live attachment.

Stopped-machine attach and detach change saved intent only. A subsequent start
realizes all desired attachments in their stable slots. A running attach
prepares one managed TAP, saves a `prepared` runtime phase, passes the TAP
descriptor to QEMU through QMP, adds the netdev and device, and then saves the
`attached` phase. An interrupted or ambiguous QMP result preserves `prepared`
state; stopping and starting the machine reconciles it through the ordinary
whole-machine lifecycle.

Other architectures, machine types, and NIC models can still attach a network
while stopped, but do not claim live-attach support.

## Detach and guest restart

Detaching from a running machine always recycles the guest. The normal command
requires an interactive confirmation, requests a graceful guest shutdown,
removes the desired attachment while stopped, and starts the guest again.
Non-interactive callers must use `--force`; that option skips confirmation and
force-stops QEMU before applying the same intent update and restart. No detach
operation reboots the physical host.

If the restart fails after the saved attachment is removed, the machine stays
stopped with the network absent and the diagnostic directs the caller to run
`vm start`. If saving the removal fails after shutdown, the machine stays
stopped with its original desired NIC set.

Frozen machines must be unfrozen first. Imperative attach and detach reject
stack-managed machines; edit and redeploy the stack instead. `vm stack up`
owns stack NIC membership reconciliation.

## Stack reconciliation

For an existing stack machine, `vm stack up` accepts a deliberately narrow
network change: retained NICs must keep the same network, MAC, IP metadata, and
relative YAML order, while new NICs must be appended after all retained NICs.
Retained NICs keep their attachment IDs and slots. Appended NICs receive the
lowest free slot. Pure reordering, insertion before a retained NIC, and changes
to an existing NIC's MAC or IP metadata remain immutable drift and require
stack teardown and recreation.

An appended NIC is attached live when the running runtime supports it. A
stopped machine receives the complete desired NIC set before normal startup.
Removing any NIC, reconciling a prepared attachment, or adding to a runtime
without live-attach support recycles the guest exactly once with the complete
new desired set.

Interactive `stack up` confirms all required guest restarts once before network
or machine mutation. Non-interactive use must pass `--force`; that option skips
confirmation and force-stops each affected guest before restarting it. A
gracefully confirmed operation uses normal guest shutdown. Successful changes
to earlier machines remain visible if a later machine fails, and a repeated
`stack up` continues from saved intent.
