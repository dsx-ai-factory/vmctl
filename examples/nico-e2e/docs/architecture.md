# Architecture and fidelity

The lab contains three site-controller VMs, a gateway, a tower VM, two
workload/real-agent DPU pairs, and host/DPU BMC guests.

Networks:

- `site-controller` (`10.120.0.0/24`) carries Kubernetes and NICo services.
- `oob` (`10.121.0.0/24`) carries DHCP, BMC, PXE, and discovery traffic and is
  modeled in NICo as an underlay segment so Site Explorer scans it.
- `admin` (`10.124.0.0/24`) connects the gateway and both DPU operating-system
  NICs. NICo DHCP owns their addresses, and NICo PXE binds cloud-init identity
  to those request sources.
- `workload-1` and `workload-2` are isolated point-to-point L2 links.

The gateway binds its site, OOB, and admin roles by the MAC addresses declared
in the stack, then assigns stable guest names. It does not depend on QEMU PCI
slot-derived interface names; the optional egress NIC can therefore change
enumeration without moving DHCP relay traffic onto the wrong network.

Tower owns the deployment workflow. NICo Core owns machine intent and the
agent lifecycle; tower does not write NICo databases, distribute interface
UUIDs, or program VNIs directly. Tower stages the external PXE service after
hardware discovery so DPU self-enrollment cannot outrun Site Explorer's
Expected Machine transaction.
The DPU agent is the pinned upstream binary. Generic QEMU cannot reproduce
BlueField representors or HBN offload, so the DPU guest exposes an
NVUE-compatible HTTPS boundary that projects agent configuration onto OVS. The
BMC guest uses the upstream Redfish mock through the interface Site Explorer
consumes in production.

The accepted tier continues through PXE/scout readiness, VPC and prefix
creation, NICo-allocated VNI application to two authenticated behavioral DPU
adapters, bidirectional workload traffic, fail-closed deletion, and successful
recreation. It does not claim BlueField representor, HBN offload, PCIe, or
hardware lifecycle fidelity.
