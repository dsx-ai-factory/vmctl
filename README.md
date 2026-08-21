# vm

`vm` is a small, local-first virtual machine toolkit for direct QEMU hosts.
It aims to make VM lifecycle, flat L2 lab networks, PXE booting, and reusable
images feel as approachable as a container CLI without hiding the machine
model.

Start with [`GETTING_STARTED.md`](GETTING_STARTED.md) to build a two-VM Ubuntu
lab, exercise `vm start` and `vm stop`, create networks, and connect a network
across two hosts.

The project is under active construction. The simple-PXE demonstration builds
and runs four machines: a NAT gateway, a PXE server, a DHCP server, and a workload
machine that installs minimal Ubuntu 26.04 over PXE.

[`examples/bmc-redfish`](examples/bmc-redfish) adds a six-VM, dual-plane
provisioning demonstration with two target nodes, one Redfish BMC appliance per
target, a PXE controller, and a routing/NAT gateway between isolated admin and
dataplane networks.

[`examples/kubernetes-3-node`](examples/kubernetes-3-node) builds a private
DHCP/NAT network, one K3s server, and two agents, then verifies the cluster
through `vm shell`; its supported boundary is recorded in
[docs/kubernetes-3-node-example.md](docs/kubernetes-3-node-example.md).

The demonstrations are declared as strict YAML stacks. For example:

```sh
vm stack validate -f examples/simple-pxe/vm.yaml
vm stack up -f examples/simple-pxe/vm.yaml
```

## Documentation

Start with [`GETTING_STARTED.md`](GETTING_STARTED.md) for the runnable CLI
journey. [`docs/README.md`](docs/README.md) indexes the durable product,
operations, testing, and acceptance contracts. Work that is agreed but not yet
accepted is indexed separately in [`TODO/README.md`](TODO/README.md).

## Development

On Debian or Ubuntu, install the x86 v0 host dependencies and production CLI
with:

```sh
just install-host
vm setup
vm doctor
```

The host recipe installs QEMU, its PXE ROMs and image tools, Packer, the ISO
authoring support used by the build templates, a root-owned
`/usr/local/bin/vm`, and the Ubuntu AppArmor/device-access policy needed for
rootless namespaces and vsock. It expects Go 1.25 or newer to already be
installed. Optional aarch64 QEMU and UEFI firmware are available through
`just install-aarch64`; run `just --list` for individual recipes.

For development without changing host packages:

```sh
just build
just check
build/bin/vm setup
build/bin/vm --state-dir .state doctor
```

On Ubuntu 24.04 and newer, live VM operations from the checkout additionally
need an executable-specific AppArmor opt-in:

```sh
just setup-dev
```

This builds `build/bin/vm` and authorizes that exact checkout-local path. See
[`docs/development-apparmor.md`](docs/development-apparmor.md) for the security
contract and relocation behavior. The executable-owned dependency and setup
interface is documented in [`docs/host-setup.md`](docs/host-setup.md).

`--state-dir` overrides the persistent state location for one invocation. The
nearest `.vm.cfg` can provide the same default for every command in a project:

```yaml
state-dir: .state
```

Relative paths are resolved from the config file's directory. The
`VM_STATE_DIR` environment variable remains available as a process-wide
fallback; repository-local development uses the ignored `.state/` directory.
The directory contains the internal `state.db` SQLite database and other
owned runtime assets; callers should not edit the database directly.

Runtime integration requires Linux/KVM plus QEMU. Packer remains an external
build backend behind an interface. Egress uses QEMU's built-in userspace
network backend and follows the host routing stack.

Stateful commands cross an owner-only local socket to a per-user runtime daemon
installed by `vm setup`; the daemon is the same binary running as `vm daemon`.
The caller's working directory, environment, terminal streams, and exit status
are retained across that boundary. Runtime networking and ordinary lifecycle
remain rootless. Detached QEMU processes share per-user network namespaces and
survive daemon restart; later commands reconcile them with SQLite state. See
[`docs/runtime-daemon.md`](docs/runtime-daemon.md) for the service, security,
recovery, and `vm setup --uninstall` contract.

A managed network can be published as one stable host veth while its VMs are
live. This is an explicit host-network operation:

```sh
sudo vm network export default
vm network inspect default
sudo vm network unexport default
```

Export identity remains in SQLite when runtime links disappear, so a later
`vm stack up` warns and `vm network export default` repairs the same interface
name and MAC. Stock Multus `host-device` can attach it to one node-local pod;
see [docs/network-exports.md](docs/network-exports.md).

Any ordinary managed network—including a stack-owned network—can span exactly
two hosts through a `vm`-managed WireGuard pair and VXLAN segment. Each host
selects its local network by name; pairing metadata does not live in stack
YAML. The offline offer/response workflow needs no control plane, and guests
remain on one flat Ethernet segment without host VLANs or guest-subnet routes. See
[docs/cross-node-networks.md](docs/cross-node-networks.md) and the
[`examples/cross-node-dhcp`](examples/cross-node-dhcp) acceptance stack.

See [docs/design.md](docs/design.md) and
[docs/simple-pxe-acceptance.md](docs/simple-pxe-acceptance.md) for the agreed contract. Images
can opt into SSH, QEMU Guest Agent, AF_VSOCK HTTP, or cloud-init serial
readiness and health checks as described in
[docs/health-probes.md](docs/health-probes.md). See
[docs/yaml-stacks.md](docs/yaml-stacks.md) for declarative stack behavior and
[docs/guest-environment.md](docs/guest-environment.md) for runtime image
configuration through `/etc/vm/environment`. See
[docs/project-config.md](docs/project-config.md) for per-project global defaults.

## Reusable network-service images

Reusable VM roles are ordinary Packer build directories declared as stack
images. Builds remain explicit and publish normal versioned images.

```sh
vm stack build -f examples/network-services/vm.yaml
vm stack up -f examples/behavioral-dpu/vm.yaml
```

See [examples/network-services](examples/network-services) for the image build
directories. The [behavioral DPU example](examples/behavioral-dpu) composes its
endpoint and OVS DPU images across separate host-facing and fabric networks.
The behavioral DPU and NICo lab fidelity boundary is recorded in
[docs/dpu-and-nico.md](docs/dpu-and-nico.md).
