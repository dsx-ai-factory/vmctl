# Behavioral DPU and NICo acceptance

The repository supports a behavioral DPU forwarding example and a NICo
end-to-end virtual lab. These examples validate control-plane ownership,
failure behavior, and Ethernet forwarding with ordinary QEMU guests. They do
not claim BlueField hardware emulation.

## Behavioral DPU boundary

[`examples/behavioral-dpu`](../examples/behavioral-dpu) places a compute
endpoint and a fabric endpoint on separate managed L2 networks. The behavioral
DPU is the only guest attached to both networks, and its Open vSwitch bridge is
the only dataplane path between them. Management and readiness use vsock, so
the endpoints have no hidden egress or management-network forwarding bypass.

Acceptance proves initial endpoint traffic, loss of connectivity when the DPU
fabric port is removed from OVS, and recovery after idempotent guest
reconciliation.

## NICo lab boundary

[`examples/nico-e2e`](../examples/nico-e2e) runs the pinned NICo Core and REST
control planes, separate BMC discovery and DPU-agent identities, and two
workload/DPU pairs. Tower drives deployment through supported NICo,
Kubernetes, Redfish, and agent-facing interfaces; it does not edit NICo's
database or directly program VNI state.

The accepted live evidence proves:

- three Ready K3s controller nodes and recovery after gateway and controller
  restarts;
- NICo DHCP, PXE/scout, BMC discovery, and host/DPU association;
- a service-account FNN VPC and prefix with a NICo-allocated VNI;
- two authenticated behavioral DPU adapters projecting NICo intent onto real
  guest OVS VXLAN bridges;
- bidirectional workload traffic, fail-closed traffic after complete
  VPC/prefix/bridge deletion, and restored connectivity after recreation; and
- tower health and authenticated host-published NICo API behavior.

The checked-in `deploy-nico.sh` base workflow ends after DPU enrollment and
host/DPU association. PXE/scout host readiness and the VPC
create/delete/recreate proof were accepted as a separate tower-operated stage;
the base deployment does not automatically rerun that stage. The
`verify-vpc-*` host wrappers are observation helpers, not provisioning or
lifecycle drivers.

The detailed operator workflow and source pins remain with the runnable
example in [`examples/nico-e2e/docs`](../examples/nico-e2e/docs) and
[`examples/nico-e2e/SOURCES.md`](../examples/nico-e2e/SOURCES.md).

## Fidelity limits

The accepted behavior does not emulate PFs, VFs, representors, PCIe, DMA,
BlueField firmware, HBN offload, or production DPF. The NVUE-compatible HTTPS
adapter is a behavioral boundary that applies real NICo agent intent to OVS;
it is not a claim that generic QEMU reproduces DPU hardware.

Pair-local add-on enrollment, data-driven arbitrary inventory, N-node
placement, destructive bare-metal provisioning, and hardware sanitization are
outside this contract. Those extensions require separately scoped work rather
than changing the meaning of the accepted lab.
