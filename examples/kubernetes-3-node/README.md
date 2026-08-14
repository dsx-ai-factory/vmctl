# Three-node K3s example

This example builds and boots one K3s server and two K3s agent VMs. A fourth,
small gateway VM provides DHCP, DNS forwarding, and NAT for their private
`cluster` L2 network. Only the gateway receives `--allow-egress`; cluster nodes
reach registries through that ordinary VM.

K3s supplies containerd, kubectl, and the default Flannel VXLAN pod network.

This Kubernetes example remains deliberately single-plane: Kubernetes API,
kubelet, and Flannel traffic share the private cluster network. See the
separate `examples/dual-plane` stack for the focused multi-NIC contract.

This is a development cluster with one server, not a highly available
Kubernetes deployment.

## Prerequisites

- Linux with KVM and vhost-vsock access reported healthy by `vm doctor`;
- QEMU, Packer 1.14 or newer, OpenSSH, `curl`, and `sha256sum`;
- at least 14 GiB of available RAM for four VMs; and
- outbound access to Ubuntu, GitHub, and K3s container registries.

Build the repository-local binary and run the complete example with
repository-local state:

```sh
just build
./examples/kubernetes-3-node/run.sh
```

On Ubuntu hosts, `build/bin/vm` needs the repository's AppArmor user-namespace
policy installed for its exact executable path. `just install-system` installs
the current binary as `/usr/local/bin/vm`; select it without changing the
example:

```sh
VM_BIN=/usr/local/bin/vm ./examples/kubernetes-3-node/run.sh
```

`run.sh` brings up the YAML stack, installs K3s server and agent services, and
verifies the nodes. The first run downloads the pinned Ubuntu, K3s, and
container artifacts and can take several minutes.

## Verification

All administration occurs through `vm shell`; neither host-visible guest IPs
nor a host-installed kubectl is required:

```sh
build/bin/vm --state-dir .state shell kube-control-1 -- \
  sudo k3s kubectl get nodes -o wide
./examples/kubernetes-3-node/verify.sh
```

Success means exactly three Ready nodes with the expected names.

To stop the cluster, or remove this disposable example immediately while
retaining built images:

```sh
build/bin/vm --state-dir .state stack stop \
  -f examples/kubernetes-3-node/vm.yaml
build/bin/vm --state-dir .state stack down \
  -force -f examples/kubernetes-3-node/vm.yaml
```

K3s may take longer to drain services than the CLI's graceful shutdown
deadline; `-force` is appropriate for removing this development cluster.

Artifact provenance is recorded in [SOURCES.md](SOURCES.md).
