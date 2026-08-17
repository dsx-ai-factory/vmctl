# vm

`vm` is a small, local-first virtual machine toolkit for direct QEMU hosts.
It aims to make VM lifecycle, flat L2 lab networks, PXE booting, and reusable
Go-based profiles feel as approachable as a container CLI without hiding the
machine model.

Start with [`GETTING_STARTED.md`](GETTING_STARTED.md) to build a two-VM Ubuntu
lab, exercise `vm start` and `vm stop`, create networks, and connect a network
across two hosts.

The project is under active construction. The simple-PXE demonstration builds
and runs four machines: a NAT gateway, a PXE server, a DHCP server, and a workload
machine that installs minimal Ubuntu 26.04 over PXE.

`examples/bmc-redfish/` adds a six-VM, dual-plane provisioning demonstration
with two target nodes, one Redfish BMC appliance per target, a PXE controller,
and a routing/NAT gateway between isolated admin and dataplane networks.

`examples/kubernetes-3-node/` builds a private DHCP/NAT network, one K3s server,
and two agents, then verifies the cluster through `vm shell`.

Both demonstrations are declared as strict YAML stacks. For example:

```sh
vm stack validate -f examples/simple-pxe/vm.yaml
vm stack up -f examples/simple-pxe/vm.yaml
```

## Development

On Debian or Ubuntu, install the x86 v0 host dependencies and production CLI
with:

```sh
just install-host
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
build/bin/vm --state-dir .state doctor
```

On Ubuntu 24.04 and newer, live VM operations from the checkout additionally
need an executable-specific AppArmor opt-in:

```sh
just setup-dev
```

This builds `build/bin/vm` and authorizes that exact checkout-local path. See
[`docs/development-apparmor.md`](docs/development-apparmor.md) for the security
contract and relocation behavior.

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

Runtime networking is daemonless and rootless. Detached QEMU processes share a
per-user network namespace containing the managed bridges and TAPs. The first
QEMU holds a newly created namespace; later launches join it, and the kernel
removes its network objects when the last QEMU exits.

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

## Go VM profile suites

Profile suites are ordinary Go executables that embed YAML VM defaults and
complete Packer build directories. One `vm-profile-<suite>` executable can
provide several qualified profiles without Go's fragile same-toolchain `.so`
plugin constraint. Image builds remain explicit and publish normal versioned
images.

```sh
go install ./examples/vm-profile-network-services
vm profile list
vm profile inspect network-services/dhcp-server
vm profile build network-services/dhcp-server
vm run --name dhcp --profile network-services/dhcp-server
```

See [docs/vm-profiles.md](docs/vm-profiles.md) and
[examples/vm-profile-network-services](examples/vm-profile-network-services)
for the complete suite layout. The
[behavioral DPU example](examples/behavioral-dpu) composes its endpoint and OVS
DPU profiles across separate host-facing and fabric networks.
