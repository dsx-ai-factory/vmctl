# Behavioral DPU forwarding

This example is the accepted, deliberately hardware-incomplete DPU tier. A
compute endpoint and a fabric endpoint live on separate ordinary managed L2
networks. The behavioral DPU is the only VM attached to both networks and runs
Open vSwitch to bridge its `host0` and `fabric0` ports.

```text
dpu-host -- host-link -- behavioral-dpu/OVS -- fabric -- fabric-peer
```

The endpoint and DPU images come from ordinary build directories in
`examples/network-services`. Stable stack-provided MAC addresses are
delivered with runtime environment values, and each image's first-boot hook
uses those identities to name and configure its interfaces. SSH and readiness
remain available through vsock rather than an out-of-band dataplane bypass.

Build the repository binaries, then build, boot, and verify the images:

```sh
just build
./examples/behavioral-dpu/run.sh
```

Verification proves the initial OVS topology, host-to-fabric traffic, loss of
connectivity when the DPU fabric port is removed, and recovery after the DPU
configuration is reconciled. This is a transparent forwarding baseline, not a
NICo-created VPC and not PF/VF, representor, PCIe, DMA, or offload emulation.
The durable fidelity boundary is recorded in
[`docs/dpu-and-nico.md`](../../docs/dpu-and-nico.md).

Clean up with:

```sh
build/bin/vm --state-dir .state stack down --force \
  -f examples/behavioral-dpu/vm.yaml
```
