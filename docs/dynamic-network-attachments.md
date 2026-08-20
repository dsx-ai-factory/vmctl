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
stack-managed machines; edit and redeploy the stack instead. Stack NIC-delta
reconciliation is not part of the current imperative contract.
