<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Dual-plane BMC/Redfish PXE example

This six-VM lab creates isolated `admin` and `dataplane` L2 networks. BMC and
provisioning services live on admin, target hosts live on the dataplane, and a
gateway routes and relays PXE traffic between them:

| VM | Network | Address | Role |
| --- | --- | --- | --- |
| `bmc-nat` | dataplane / admin | `10.91.0.1` / `10.90.0.1` | Inter-plane router, DHCP relay, DNS forwarder, and outbound NAT |
| `bmc-pxe` | admin | `10.90.0.2` | DHCP, TFTP, HTTP, inventory collector, and provisioning controller |
| `bmc-bmc-1` | admin | `10.90.0.11` | HTTPS Redfish service for node 1 |
| `bmc-bmc-2` | admin | `10.90.0.12` | HTTPS Redfish service for node 2 |
| `bmc-node-1` | dataplane | `10.91.0.21` | Blank target disk, first booted into inventory |
| `bmc-node-2` | dataplane | `10.91.0.22` | Blank target disk, first booted into inventory |

The PXE server owns both DHCP scopes. Direct admin clients are served locally;
dataplane broadcasts are relayed by `bmc-nat`. DHCP supplies the gateway for
each subnet, so nodes can download PXE artifacts and reach their BMCs without
placing either service directly on the dataplane.

The target build directly reuses `examples/simple-pxe/workload/`. The PXE VM
uses the same pinned Ubuntu 26.04 live-server ISO, kernel, initrd, and checksum
as `library/network/pxe/build/`; there is no separate inventory OS image. Each blank
node boots that Ubuntu live environment with an inventory-only autoinstall
seed. The environment sends CPU, memory, disk, and NIC data to `bmc-pxe` and
waits for its assigned BMC's reset generation to change. The PXE controller
records the inventory, selects an install seed for the same Ubuntu image, and
invokes the standard Redfish `ComputerSystem.Reset` action on the corresponding
BMC. The node observes that reset request and reboots. Because its disk is
still blank, QEMU falls back to PXE and installs `ubuntu-server-minimal`; the
following reboot selects the now-bootable disk.

Only `bmc-nat` receives `--allow-egress`. The targets use its dataplane address
as their default gateway and DNS server, while BMC and PXE services use its
admin address. The gateway forwards DNS to the DHCP-provided egress resolver and
masquerades package traffic needed by the Ubuntu installer.

Run it from the repository root:

```sh
export VM_BIN=vm
command -v vm
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
./examples/bmc-redfish/run.sh
./examples/bmc-redfish/verify.sh
```

Before running the wrappers, confirm that the installed client path matches
the daemon executable. Keep `VM_BIN=vm` exported: the legacy wrapper otherwise
defaults to a checkout-local executable. The wrappers use the default user state
directory; set `VM_STATE_DIR` to select another catalog.

The builds, two networks, deterministic service/target MAC addresses,
dependencies, and six VMs are declared in `vm.yaml`. The wrapper retains only
guest service and Redfish probes that are specific to this demonstration.

`verify.sh` waits up to one hour for both Ubuntu installations, checks both
inventory reports, verifies DNS forwarding, and reads both Redfish ComputerSystem resources. The demo
credentials are `admin:redfish`. The BMC uses a deliberately self-signed TLS
certificate, so example clients pass `curl -k`.

The declarative stack waits for node 1 to finish before starting node 2 and
overrides each target to 10 GiB, which keeps the memory-intensive live
installers deterministic on development hosts. The completed six-VM lab
reserves about 25 GiB of guest memory.

## Boundary of the example

`vm` does not couple machine lifecycle to BMC objects. This example models the
reset signal with a node-side relay in the temporary inventory environment:
the Redfish appliance records the reset action and the inventory environment
performs the reboot when it observes that action. It does not expose QMP, and
a BMC cannot power on an absent QEMU process. External BMC transport and true
off-to-on behavior are outside this example's contract.
