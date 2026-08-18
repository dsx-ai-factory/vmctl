# Four-VM PXE demonstration

`vm.yaml` declares four image builds and four detached VM runs; `run.sh`
applies that stack. The
implicit `default` network is a pure L2 bridge. The gateway is its only member
with host-provided egress; DHCP, DNS forwarding, TFTP, HTTP, and autoinstall are
provided by ordinary VMs.

The DHCP image is configured at first boot rather than baking its DHCP network
into the image. `vm.yaml` supplies `DHCP_CIDR` through the VM's `env` map; the
runtime NoCloud seed writes `/etc/vm/environment`, and the image's
`/usr/local/libexec/vm-first-boot` hook renders and validates the dnsmasq
configuration before readiness succeeds.

The infrastructure images are based on the official Ubuntu 26.04 Resolute
amd64 cloud image. The PXE server verifies and stores the official Ubuntu 26.04
live-server ISO, then serves its kernel, initrd, ISO, and NoCloud autoinstall
data. The workload image is only a blank 12 GiB qcow2 and requests network boot
once. Autoinstall selects `ubuntu-server-minimal`, installs the managed SSH key
and guest vsock bridge, reboots to disk, and becomes visible to `--wait-ready`.

On Debian or Ubuntu, `just install-host` installs the host packages and `vm`.
Prerequisites are reported by `vm doctor`. Bridges, TAPs, QEMU, and egress
processes remain unprivileged inside a per-user network namespace.

```sh
./examples/simple-pxe/run.sh
build/bin/vm --state-dir .state shell workload
```

The Ubuntu checksums are pinned to the released artifacts visible on
2026-08-13. If Canonical changes a release alias, the build intentionally fails
checksum verification until the URL and checksum are reviewed together.
