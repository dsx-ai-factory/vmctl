<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# vm

`vm` is a local-first lab infrastructure tool for building reproducible
multi-machine environments directly on QEMU. Virtual machines are the
execution primitive; the operator-facing goal is the lab: images, machines,
flat L2 networks, services, readiness, and explicit cross-host connections
composed into one environment.

A lab can stay on one host or connect two hosts. In a heterogeneous lab, run
aarch64 guests on arm64 hardware and x86_64 guests on amd64 hardware, then pair
selected managed networks so the guests share one flat Ethernet segment.
Pairing is explicit to operators and transparent to guests: DHCP, ARP,
broadcast, and non-IP traffic cross the host boundary without guest
configuration for the tunnel.

`lab` is the product concept, not a new CLI object or stack field. Each host
keeps its own state, stacks, and placement decisions; `vm` does not add a
global scheduler or migrate machines between hosts. The durable
[lab model](docs/lab-model.md) defines that boundary.

Start with [`GETTING_STARTED.md`](GETTING_STARTED.md) to build a three-VM
Ubuntu lab from reusable images, exercise its lifecycle, and extend its
guest-visible network across two hosts.

Checkout builds identify the CLI as `1.0.0-dev`; no supported public release
has been cut yet. Release builds replace that marker with the exact tag version.
The core compatibility policy, reproducible release archives, and provenance
workflow are now defined; final qualification remains tracked in project
issues.

The project is licensed under the [Apache License 2.0](LICENSE). First-party
source and documentation carry SPDX identifiers, enforced by
`just check-license` and the required GitHub workflow.
The [version 1 compatibility policy](docs/compatibility.md) defines the core
support boundary. NICo and all other examples build on `vm`; they are not core
product surfaces or release gates.
Security reports follow the private process in [SECURITY.md](SECURITY.md).

The simple-PXE demonstration builds and runs four machines: a NAT gateway, a
PXE server, a DHCP server, and a workload machine that installs minimal Ubuntu
26.04 over PXE.

[`examples/bmc-redfish`](examples/bmc-redfish) adds a six-VM, dual-plane
provisioning demonstration with two target nodes, one Redfish BMC appliance per
target, a PXE controller, and a routing/NAT gateway between isolated admin and
dataplane networks.

The demonstrations are declared as strict YAML stacks. For example:

```sh
vm stack validate -f examples/simple-pxe/vm.yaml
./examples/simple-pxe/run.sh
```

## Documentation

Start with [`GETTING_STARTED.md`](GETTING_STARTED.md) for the runnable CLI
journey. [`docs/README.md`](docs/README.md) indexes the durable product,
operations, testing, and acceptance contracts. Active planning is tracked in
project issues.

Reusable images and source-level components live in [`library/`](library).
Examples reference their checked-in recipes by path; parent images never build
or pull implicitly. See the [reusable-library
contract](docs/reusable-library.md) and [image-layering
contract](docs/image-layering.md).

## Examples

| Example | Purpose |
| --- | --- |
| [`getting-started`](examples/getting-started) | Three-VM lab using the reusable NAT, DHCP, and Ubuntu library images. |
| [`ubuntu-worker`](examples/ubuntu-worker) | Minimal reusable Ubuntu worker image. |
| [`simple-pxe`](examples/simple-pxe) | Four-VM DHCP, PXE, autoinstall, and vsock demonstration. |
| [`port-publish`](examples/port-publish) | Host-loopback TCP publication to nginx in a guest. |
| [`stack-pairing`](examples/stack-pairing) | Guest-transparent L2 pairing between two architecture-native lab hosts. |
| [`stack-network-link`](examples/stack-network-link) | Format 0.3 stack-owned link to an existing Ethernet interface. |
| [`stack-volume`](examples/stack-volume) | Format 0.4 persistent raw block volume attached to a guest. |
| [`bmc-redfish`](examples/bmc-redfish) | Dual-plane PXE and Redfish provisioning demonstration. |
| [`network-services`](examples/network-services) | Reusable DHCP, PXE, endpoint, and behavioral-DPU images. |
| [`nico-local`](examples/nico-local) | 13-VM NICo development lab with explicit simulation boundaries. |
| [`nico-local-dpf`](examples/nico-local-dpf) | Parallel NICo lab using DPF for DPU provisioning and service scheduling. |

## Release installation

Published releases provide checksummed Linux amd64 and arm64 archives. After
downloading the archive and `SHA256SUMS` from one release, verify both its bytes
and build provenance before installing it:

```sh
grep 'vm-1.0.0-linux-amd64.tar.gz' SHA256SUMS | sha256sum --check
gh attestation verify vm-1.0.0-linux-amd64.tar.gz -R nvidia-dev/vmctl
tar -xzf vm-1.0.0-linux-amd64.tar.gz
sudo install -m 0755 vm-1.0.0-linux-amd64/vm /usr/local/bin/vm
vm host deps
vm host setup
sudo vm host setup --apply
vm setup
vm doctor
```

The two unprivileged `vm host` commands show the packages and host changes
before anything is applied. The explicit `sudo` command installs the required
packages, reconciles the host policy and device access, and installs the
currently running executable at `/usr/local/bin/vm`. `vm` never invokes
`sudo` or elevates itself. Run `vm setup` without `sudo` so the runtime daemon
is registered for the current user.

Use the archive matching the host architecture. Automatic dependency and host
setup support Debian and Ubuntu on amd64 and arm64. Linux arm64 remains a
best-effort runtime tier pending clean-host qualification. See the
[compatibility policy](docs/compatibility.md) and [release process](RELEASE.md).

### Operator-managed Debian or Ubuntu packages

Administrators who do not want `vm` to configure repositories or install
packages can reproduce the supported amd64 and arm64 dependency setup entirely
through APT. This recipe uses `curl` only as an operator-facing download command; the
`vm` executable uses its Go HTTP client and does not execute `curl`, `gpg`, or
`apt-key`:

```sh
sudo apt-get update
sudo apt-get install -y ca-certificates curl

. /etc/os-release
suite="${UBUNTU_CODENAME:-${VERSION_CODENAME}}"
architecture="$(dpkg --print-architecture)"
case "$architecture" in
  amd64|arm64) ;;
  *) echo "Unsupported host architecture: $architecture" >&2; exit 1 ;;
esac

key_file="$(mktemp)"
trap 'rm -f "$key_file"' EXIT
curl --fail --location --show-error --silent \
  --output "$key_file" https://apt.releases.hashicorp.com/gpg
sudo install -d -m 0755 /etc/apt/keyrings
sudo install -o root -g root -m 0644 \
  "$key_file" /etc/apt/keyrings/hashicorp.asc

sudo tee /etc/apt/sources.list.d/hashicorp.sources >/dev/null <<EOF
Types: deb
URIs: https://apt.releases.hashicorp.com
Suites: ${suite}
Components: main
Architectures: ${architecture}
Signed-By: /etc/apt/keyrings/hashicorp.asc
EOF
sudo rm -f /etc/apt/sources.list.d/hashicorp.list

sudo apt-get update
sudo apt-get install -y \
  qemu-system-x86 qemu-system-arm qemu-efi-aarch64 qemu-utils ipxe-qemu \
  iproute2 openssh-client acl util-linux wireguard-tools apparmor packer
```

With dependencies under administrator control, apply only `vm`'s host policy
and then register the per-user daemon from the installed release:

```sh
sudo vm host setup --apply --skip-deps
vm setup
vm doctor
```

Checked-in image builds additionally need the build-tool package set:

```sh
sudo apt-get install -y xorriso qemu-user-binfmt gcc-aarch64-linux-gnu
```

The HashiCorp key is scoped to that one deb822 source through `Signed-By`; it is
not added to APT's global trust. See the complete command and ownership
contract in [`docs/host-setup.md`](docs/host-setup.md).

## Development

On Debian or Ubuntu, install the amd64 or arm64 host dependencies and production
CLI with:

```sh
just install-host
vm setup
vm doctor
```

The host recipe installs QEMU, its PXE ROMs and image tools, required Packer,
the ISO authoring support used by the build templates, a root-owned
`/usr/local/bin/vm`, x86_64 and aarch64 QEMU support, and the Ubuntu
AppArmor/device-access policy needed for rootless namespaces and vsock. The
AppArmor user-namespace profile is installed
only when the host provides policy ABI 4.0 (Ubuntu 24.04 and newer); Ubuntu
22.04 remains supported without that profile. The recipe expects Go 1.26 or
newer to already be installed.

For development without changing host packages:

```sh
go install ./cmd/vm
just check-ci
vm setup
vm --state-dir .state doctor
```

On Ubuntu 24.04 and newer, live VM operations from the checkout additionally
need an executable-specific AppArmor opt-in:

```sh
sudo vm host setup --apply --development --skip-deps
```

This authorizes the exact `vm` executable resolved from `PATH`. See
[`docs/development-apparmor.md`](docs/development-apparmor.md) for the security
contract and relocation behavior. The executable-owned dependency and setup
interface is documented in [`docs/host-setup.md`](docs/host-setup.md).

`--state-dir` overrides the persistent state location for one invocation. The
nearest `.vm.cfg` can provide the same default for every command in a project:

```yaml
state-dir: .state
log-level: info
default-registry: registry.example.com
output:
  ps:
    columns: [name, status, cpus, memory, disk-used, disk-capacity, ips]
timeouts:
  database-lock: 30s
  runtime-launch: 10m
```

Relative paths are resolved from the config file's directory. The
`VM_STATE_DIR` environment variable remains available as a process-wide
fallback. `vm state list` shows every state directory registered with the user
daemon, and `vm state default <id|path|name>` selects the fallback used before
the platform default. `vm state rm <id>` recursively deletes a registered state
directory only when all of its machines are stopped with no pending runtime
recovery, then removes its daemon registration. The platform-default VM state
directory and the daemon's persistent global state directory are reserved and
cannot be removed with this command. Repository-local development
uses the ignored `.state/` directory. When `--state-dir` is explicit, `vm`
searches for `.vm.cfg` from that directory upward instead of from the current
working directory. The option overrides the file's state path while retaining
its other request defaults.
`log-level` selects `debug`, `info`, `warn`, or `error` for daemon requests.
`default-registry` lets image push and pull references omit that registry host;
explicit hosts still win, and an omitted image tag uses `latest`. The strict
`timeouts` map controls named daemon phase ceilings; see
[`docs/project-config.md`](docs/project-config.md) for every setting, default,
and snapshot rule.

`output.ps.columns` selects and orders the human-readable `vm ps` table;
`--columns` overrides it for one invocation, while `vm ps --format json`
returns complete machine snapshots with fresh writable-disk allocation and
virtual-capacity observations.

The directory contains the internal `state.db` SQLite database and other
owned runtime assets; callers should not edit the database directly. Before an
existing database schema is migrated, `vm` creates a consistent owner-only
SQLite rollback point in the same directory. This rollback point does not copy
managed images, machine disks, keys, or other state-directory assets; see
[`docs/state-migrations.md`](docs/state-migrations.md).

Runtime integration requires Linux plus QEMU and vhost-vsock. KVM is used when
it is available for the selected native ISA; otherwise `vm` warns and launches
that guest with QEMU software emulation. Cross-ISA guests always use software
emulation. Packer remains an external build backend behind an interface, but it
is a required host dependency because image construction is a core `vm`
operation.
Egress requires QEMU 8.0 or newer and uses a rootless passt service per VM and follows the host routing stack.
Run `sudo vm host setup --apply` after upgrading to install passt and configure
its AppArmor policy. Existing running VMs retain their SLIRP backend until
restarted; newly started VMs use passt without stack YAML changes.

Adding or removing a published port restarts that VM's passt service. The VM
keeps running, but its active external connections are interrupted and must
reconnect. Restarting the vm daemon does not restart passt. Service logs are
available with `journalctl --user -u 'vm-passt-*'`.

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

For a Multus transit veth that already exists inside a runtime pod, let `vm`
own the export and intermediate bridge as one recoverable resource:

```sh
sudo vm network link create --interface admin-uplink default
vm network link inspect default
sudo vm network link remove default
```

The target must be an up, unnumbered Ethernet interface at the managed
network's MTU. Removal preserves that externally owned interface. See the
[managed network link contract](docs/network-links.md).

Any ordinary managed network—including a stack-owned network—can span exactly
two hosts through a `vm`-managed WireGuard pair and VXLAN segment. This keeps
aarch64 guests on arm64 hosts and x86_64 guests on amd64 hosts for native
acceleration while preserving one guest-visible Ethernet segment. Each host
selects its local network by name; pairing metadata does not live in stack
YAML, and no scheduler moves the machines. The offline offer/response workflow
needs no control plane, host VLANs, or guest-subnet routes. See the
[lab model](docs/lab-model.md),
[cross-host network guide](docs/cross-node-networks.md), and network-only
[`examples/stack-pairing`](examples/stack-pairing) stack.

See [docs/design.md](docs/design.md) and
[docs/simple-pxe-acceptance.md](docs/simple-pxe-acceptance.md) for the agreed contract. Images
can opt into SSH, QEMU Guest Agent, AF_VSOCK HTTP, or cloud-init serial
readiness and health checks as described in
[docs/health-probes.md](docs/health-probes.md). See
[docs/yaml-stacks.md](docs/yaml-stacks.md) for declarative stack behavior and
[docs/guest-environment.md](docs/guest-environment.md) for runtime image
configuration through `/etc/vm/environment`. See
[docs/project-config.md](docs/project-config.md) for per-project global defaults
and [docs/virtual-media.md](docs/virtual-media.md) for the generic BMC
virtual-media block API.

## NICo development lab

The NICo lab combines ordinary managed L2 networks, guest-local Multus
attachments, real NICo BMC/DPU services, and a deliberately small hardware
boundary. It does not export lab networks into the host namespace.

```sh
vm stack validate -f examples/nico-local/vm.yaml
```

The self-contained build and runnable workflow live in
[`examples/nico-local`](examples/nico-local); NICo source and product images are
created inside the guest image builds, not supplied by the host. Its fidelity
and security boundaries are recorded in
[docs/dpu-and-nico.md](docs/dpu-and-nico.md).
