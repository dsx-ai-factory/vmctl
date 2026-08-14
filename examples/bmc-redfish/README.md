# Five-host BMC/Redfish PXE example

This example creates a dedicated `bmc-redfish` L2 network and starts exactly
five VMs on it:

| VM | Address | Role |
| --- | --- | --- |
| `bmc-pxe` | `10.90.0.2` | DHCP, TFTP, HTTP, inventory collector, and provisioning controller |
| `bmc-bmc-1` | `10.90.0.11` | HTTPS Redfish service for node 1 |
| `bmc-bmc-2` | `10.90.0.12` | HTTPS Redfish service for node 2 |
| `bmc-node-1` | `10.90.0.21` | Blank target disk, first booted into inventory |
| `bmc-node-2` | `10.90.0.22` | Blank target disk, first booted into inventory |

The target build directly reuses `examples/simple-pxe/workload/`. The PXE VM
uses the same pinned Ubuntu 26.04 live-server ISO, kernel, initrd, and checksum
as `examples/simple-pxe/pxe-server/`; there is no separate inventory OS image. Each blank
node boots that Ubuntu live environment with an inventory-only autoinstall
seed. The environment sends CPU, memory, disk, and NIC data to `bmc-pxe` and
waits for its assigned BMC's reset generation to change. The PXE controller
records the inventory, selects an install seed for the same Ubuntu image, and
invokes the standard Redfish `ComputerSystem.Reset` action on the corresponding
BMC. The node observes that reset request and reboots. Because its disk is
still blank, QEMU falls back to PXE and installs `ubuntu-server-minimal`; the
following reboot selects the now-bootable disk.

Each target also receives `--allow-egress`, which is a QEMU userspace-network
NIC rather than a sixth VM. Ubuntu uses it to retrieve packages that are not
present in the live ISO; BMC, DHCP, PXE, and inventory traffic remain on the
managed `bmc-redfish` L2 network.

Run it from the repository root:

```sh
./examples/bmc-redfish/run.sh
./examples/bmc-redfish/verify.sh
```

The builds, network, deterministic MAC addresses, dependencies, and five VMs
are declared in `vm.yaml`. The wrapper retains only guest service and Redfish
probes that are specific to this demonstration.

`verify.sh` waits up to one hour for both Ubuntu installations, checks both
inventory reports, and reads both Redfish ComputerSystem resources. The demo
credentials are `admin:redfish`. The BMC uses a deliberately self-signed TLS
certificate, so example clients pass `curl -k`.

The declarative stack waits for node 1 to finish before starting node 2 and
overrides each target to 10 GiB, which keeps the memory-intensive live
installers deterministic on development hosts. The completed five-VM lab
reserves about 24 GiB of guest memory.

## Boundary of the example

The current `vm` runtime has no native BMC binding yet. This example therefore
models the reset signal with a node-side relay in the temporary inventory
environment: the Redfish appliance records the reset action and the inventory
environment performs the reboot when it observes that action. It does not
expose QMP and a BMC cannot power on an absent QEMU process. Native external
BMC transport, durable bindings, and true off-to-on behavior remain tracked in
`TODO/bmc-stack-bindings.md`.
