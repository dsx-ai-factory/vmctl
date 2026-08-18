# Three-node Kubernetes example

[`examples/kubernetes-3-node`](../examples/kubernetes-3-node) is the supported
development-cluster example for running Kubernetes guests with `vm`. It
contains one gateway VM, one K3s server, and two K3s agents on one private
managed L2 network.

The gateway is the only VM with host egress. It provides DHCP, DNS forwarding,
and NAT to the three cluster nodes. Kubernetes API, kubelet, and the default
Flannel VXLAN pod network share the private cluster network. Administration
and verification use `vm shell`; the host does not need guest-visible IP
routes or a host-installed `kubectl`.

The checked-in run workflow builds the pinned images, starts the declarative
stack, installs the K3s server and agents, and verifies exactly three Ready
nodes with their expected names. Artifact revisions and checksums are recorded
in [`examples/kubernetes-3-node/SOURCES.md`](../examples/kubernetes-3-node/SOURCES.md).

This is intentionally a disposable, single-server, single-plane development
cluster. It does not claim Kubernetes control-plane high availability,
persistent-volume support, dual-plane networking, automatic node replacement,
or production upgrade behavior. The separate
[`examples/dual-plane`](../examples/dual-plane) example owns the focused
multi-NIC contract, and persistent storage remains independently scoped in the
[roadmap](../TODO/storage-and-bind-mounts.md).

Deterministic acceptance validates the four-VM topology, sole-gateway egress,
dependency ordering, bootstrap roles, and shell-based verification script. A
standalone live run of this example is not separately recorded in
[`implementation-status.md`](implementation-status.md).
