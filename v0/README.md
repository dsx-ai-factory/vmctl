# Four-VM PXE demonstration

`run.sh` contains exactly four image builds and four detached VM runs. The
implicit `default` network is a pure L2 bridge. The gateway is its only member
with host-provided egress; DHCP, DNS forwarding, TFTP, HTTP, and autoinstall are
provided by ordinary VMs.

The infrastructure images are based on the official Ubuntu 26.04 Resolute
amd64 cloud image. The PXE server verifies and stores the official Ubuntu 26.04
live-server ISO, then serves its kernel, initrd, ISO, and NoCloud autoinstall
data. The workload image is only a blank 12 GiB qcow2 and requests network boot
once. Autoinstall selects `ubuntu-server-minimal`, installs the managed SSH key
and guest vsock bridge, reboots to disk, and becomes visible to `--wait-ready`.

On Debian or Ubuntu, `just install-host` installs the host packages and the two
Go binaries. Prerequisites are reported by `vm doctor`. `vm` invokes the
separately installed `vm-netd` through `sudo` for the narrowly scoped
bridge/TAP operations; VM and egress processes remain unprivileged.

```sh
./v0/run.sh
vm shell workload
```

The Ubuntu checksums are pinned to the released artifacts visible on
2026-08-13. If Canonical changes a release alias, the build intentionally fails
checksum verification until the URL and checksum are reviewed together.
