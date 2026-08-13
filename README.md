# vm

`vm` is a small, local-first virtual machine toolkit for direct QEMU hosts.
It aims to make VM lifecycle, flat L2 lab networks, PXE booting, and reusable
Go-based profiles feel as approachable as a container CLI without hiding the
machine model.

The project is under active construction. The v0 demonstration will build and
run four machines: a NAT gateway, a PXE server, a DHCP server, and a workload
machine that installs minimal Ubuntu 26.04 over PXE.

## Development

On Debian or Ubuntu, install the x86 v0 host dependencies and production CLI
with:

```sh
just install-host
vm doctor
```

The host recipe installs QEMU, its PXE ROMs and image tools, a pinned and
checksum-verified upstream `passt`, Packer, the ISO authoring support used by
the build templates, a root-owned
`/usr/local/bin/vm`, and the Ubuntu AppArmor/device-access policy needed for
rootless namespaces and vsock. It expects Go 1.25 or newer to already be
installed. Optional aarch64 QEMU and UEFI firmware are available through
`just install-aarch64`; run `just --list` for individual recipes.

For development without changing host packages:

```sh
just check
go run ./cmd/vm help
go run ./cmd/vm doctor
```

Runtime integration will eventually require Linux/KVM plus QEMU. Packer and
`passt` are initially external build and egress backends, respectively. They
are intentionally isolated behind interfaces so those dependencies can be
revisited without changing the public CLI.

Runtime networking is daemonless and rootless. Detached QEMU processes share a
per-user network namespace containing the managed bridges and TAPs. The first
QEMU holds a newly created namespace; later launches join it, and the kernel
removes its network objects when the last QEMU exits.

See [docs/design.md](docs/design.md) and
[docs/v0-acceptance.md](docs/v0-acceptance.md) for the agreed contract.

## Go hardware profiles

Profiles may be compiled as ordinary Go executables, avoiding Go's fragile
same-toolchain `.so` plugin constraint. Install an executable named
`vm-profile-<name>` on `PATH`; `vm create --profile <name>` or
`vm run --profile <name>` invokes its read-only `describe` operation.

```sh
go install ./examples/vm-profile-smartnic
vm create --name arm-node --profile smartnic
```

See [examples/vm-profile-smartnic/main.go](examples/vm-profile-smartnic/main.go) for
the complete profile program.
