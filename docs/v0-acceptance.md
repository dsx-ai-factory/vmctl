# V0 acceptance

V0 is accepted when an approximately eight-command demonstration can build and
start four detached VMs on the implicit `default` flat L2 network.

```sh
vm build -t v0/nat-gateway -f v0/NatGateway.pkr.hcl v0
vm build -t v0/pxe-server  -f v0/PXEServer.pkr.hcl  v0
vm build -t v0/dhcp-server -f v0/DHCPServer.pkr.hcl v0
vm build -t v0/workload    -f v0/Workload.pkr.hcl   v0

vm run --name nat-gateway --ip 10.77.0.1/24 --allow-egress --wait-ready v0/nat-gateway
vm run --name pxe-server  --ip 10.77.0.2/24 --wait-ready v0/pxe-server
vm run --name dhcp-server --ip 10.77.0.3/24 --wait-ready v0/dhcp-server
vm run --name workload --wait-ready v0/workload
```

The infrastructure images contain static build-time configuration. DHCP uses
the canonical pool `10.77.0.96/28` (usable addresses `.97` through `.110`). The
workload begins with an empty qcow2 disk, PXE boots from the infrastructure
VMs, unattended-installs `ubuntu-server-minimal` from official Ubuntu 26.04
amd64 netboot artifacts, and reboots from disk. QEMU's one-shot boot order is
network first, disk thereafter.

After the eight build/run invocations, this acceptance probe must succeed:

```sh
vm shell workload
```

`--wait-ready` waits without attaching. The demo script must not invoke QEMU,
image tools, bridge tools, firewall tools, download tools, sleeps, or polling
loops directly.
