# vm

`vm` is a small, local-first virtual machine toolkit for direct QEMU hosts.
It aims to make VM lifecycle, flat L2 lab networks, PXE booting, and reusable
Go-based profiles feel as approachable as a container CLI without hiding the
machine model.

The project is under active construction. The v0 demonstration will build and
run four machines: a NAT gateway, a PXE server, a DHCP server, and a workload
machine that installs minimal Ubuntu 26.04 over PXE.

## Development

```sh
go test ./...
go run ./cmd/vm help
go run ./cmd/vm doctor
```

Runtime integration will eventually require Linux/KVM plus QEMU. Packer and
`passt` are initially external build and egress backends, respectively. They
are intentionally isolated behind interfaces so those dependencies can be
revisited without changing the public CLI.

See [docs/design.md](docs/design.md) and
[docs/v0-acceptance.md](docs/v0-acceptance.md) for the agreed contract.
