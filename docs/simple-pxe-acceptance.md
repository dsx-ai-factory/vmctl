# Simple PXE acceptance

The simple-PXE example is accepted when the checked-in declarative stack can build and start four
detached VMs on the implicit `default` flat L2 network.

```sh
vm stack validate -f examples/simple-pxe/vm.yaml
vm stack up -f examples/simple-pxe/vm.yaml
```

The infrastructure images contain static build-time configuration. DHCP uses
the canonical pool `10.77.0.96/28` (usable addresses `.97` through `.110`). The
workload begins with an empty qcow2 disk, PXE boots from the infrastructure
VMs, unattended-installs `ubuntu-server-minimal` from official Ubuntu 26.04
amd64 netboot artifacts, and reboots from disk. QEMU's one-shot boot order is
network first, disk thereafter.

After `stack up`, this acceptance probe must succeed:

```sh
vm shell workload
```

Stack `wait_ready` waits without attaching. The demo script must not invoke QEMU,
image tools, bridge tools, firewall tools, download tools, sleeps, or polling
loops directly.
