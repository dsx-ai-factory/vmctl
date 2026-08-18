# Three-node Kubernetes cluster example

Status: in progress

## Motivation

The toolkit's first substantial workload should be a reproducible Kubernetes
cluster. A three-node example exercises image building, detached lifecycle,
stable machine identity, multi-NIC networking, MTU propagation, host-routed
egress through a gateway VM, guest bootstrap, storage persistence, and
cross-node overlay traffic.

The initial topology is one K3s server and two K3s agents. This is a useful
development cluster but not a highly available control plane. A genuine HA
topology requires multiple server nodes and stable datastore/API behavior; it
should be added as a separate variant rather than implied by the words
“three-node cluster.”

## Scope

- Build one reusable Ubuntu-based Kubernetes node image.
- Launch one control-plane VM and two worker VMs.
- Use K3s to package Kubernetes, containerd, and Flannel behind a small
  server/agent installation contract.
- Keep Flannel VXLAN as the default pod network.
- Separate admin/control traffic from pod dataplane traffic when multi-NIC
  support is available.
- Route outbound image/package traffic through a gateway VM.
- Bootstrap and verify through `vm shell`; do not require host-visible guest
  addresses or host-installed kubectl.
- Provide both an explicit imperative walkthrough and a YAML stack definition
  after stack support lands.
- Pin and checksum all downloaded build and cluster artifacts.
- Verify cluster recovery after node VM restart.

## Non-goals for the first implementation

- A highly available Kubernetes API server or etcd cluster.
- Production security hardening or conformance certification.
- A cloud-controller manager or cloud-provider integration.
- Dynamic `LoadBalancer` services.
- A default ingress controller, storage class, metrics stack, or service mesh.
- Kubernetes upgrades across minor versions.
- DPU-mediated networking in the baseline example.
- Building Kubernetes binaries from source.
- Depending on the host's current interface names, routes, DNS addresses, or
  installed kubectl configuration.

## Proposed topology

```text
                                  host-routed egress
                                         │
                               ┌─────────┴─────────┐
                               │    gateway VM     │
                               └─────────┬─────────┘
                                         │ admin
                  ┌──────────────────────┼──────────────────────┐
                  │                      │                      │
          control-plane-1             worker-1               worker-2
                  │                      │                      │
                  └──────────────────────┼──────────────────────┘
                                      dataplane
                              Flannel VXLAN overlay
```

Example intent:

```text
admin network:     10.80.0.0/24, MTU 1500
dataplane network: 10.81.0.0/24, MTU 1450
pod CIDR:          10.244.0.0/16
service CIDR:      10.96.0.0/12
```

These ranges are documentation examples only. They must be configurable and
must not appear as workstation-dependent fixtures in core unit tests.

The Kubernetes node address and API advertise address use the admin NIC.
Flannel interface selection is explicit and uses the implemented ordered
dataplane NIC rather than relying on automatic interface selection.

The checked-in first phase runs K3s and Flannel VXLAN traffic over one managed
L2 network and combines DHCP, DNS, and NAT in one gateway VM. The accepted
final example moves those roles onto the implemented separate planes.

## Proposed CLI

The primary finished example uses YAML orchestration:

```sh
cd examples/kubernetes-3-node
vm stack validate
vm stack build
vm stack up
./verify.sh
```

An imperative `run.sh` or README must show the equivalent core operations so
the example does not hide toolkit behavior:

```sh
vm network create admin
vm network create --mtu 1450 dataplane
vm build -t examples/kubernetes-node build/node

vm run --name kube-gateway --network admin --allow-egress examples/gateway
vm run --name kube-control-1 \
  --network admin --ip admin:10.80.0.11/24 \
  --network dataplane --ip dataplane:10.81.0.11/24 \
  examples/kubernetes-node
vm run --name kube-worker-1 \
  --network admin --ip admin:10.80.0.12/24 \
  --network dataplane --ip dataplane:10.81.0.12/24 \
  examples/kubernetes-node
vm run --name kube-worker-2 \
  --network admin --ip admin:10.80.0.13/24 \
  --network dataplane --ip dataplane:10.81.0.13/24 \
  examples/kubernetes-node
```

The exact guest address application depends on the generic guest-network
configuration mechanism. Persisting `--ip` intent alone is not sufficient.

Cluster operations run through the control-plane shell:

```sh
vm shell kube-control-1 -- kubectl get nodes -o wide
vm shell kube-control-1 -- kubectl get pods -A
```

## YAML stack shape

The finished `examples/kubernetes-3-node/vm.yaml` should resemble:

```yaml
name: kubernetes-3-node

images:
  examples/kubernetes-node:
    build: ./build/node
  examples/kubernetes-gateway:
    build: ./build/gateway

networks:
  admin:
    mtu: 1500
  dataplane:
    mtu: 1450

vms:
  gateway:
    image: examples/kubernetes-gateway
    allow_egress: true
    networks:
      admin:
        ip: 10.80.0.1/24

  control-1:
    image: examples/kubernetes-node
    cpus: 2
    memory: 4GiB
    depends_on: [gateway]
    networks:
      admin:
        ip: 10.80.0.11/24
      dataplane:
        ip: 10.81.0.11/24

  worker-1:
    image: examples/kubernetes-node
    cpus: 2
    memory: 4GiB
    depends_on: [control-1]
    networks:
      admin:
        ip: 10.80.0.12/24
      dataplane:
        ip: 10.81.0.12/24

  worker-2:
    image: examples/kubernetes-node
    cpus: 2
    memory: 4GiB
    depends_on: [control-1]
    networks:
      admin:
        ip: 10.80.0.13/24
      dataplane:
        ip: 10.81.0.13/24
```

Stack orchestration starts machines and waits for SSH readiness. Kubernetes
bootstrap remains an explicit, inspectable step until the stack design has a
general provisioner contract.

## Node image

Build one immutable base image used by all three nodes. It contains:

- Ubuntu 26.04 amd64 or the currently accepted project base;
- the managed `vm` SSH identity and vsock SSH bridge;
- a pinned, checksummed K3s binary and pinned official installer;
- kernel modules and sysctls required for container and bridged traffic;
- swap disabled according to the chosen kubelet policy;
- tools needed for diagnostics, including `crictl`; and
- first-boot configuration hooks that consume stable NIC identity without
  hard-coded QEMU enumeration names.

The image must not contain:

- a K3s server or agent token;
- cluster CA private keys;
- generated kubeconfig files;
- node-specific addresses or hostnames; or
- an unpinned “latest” Kubernetes/CNI dependency.

K3s and workload versions are centralized in one
example versions file or build-variable block. Updating them is a reviewable
change with refreshed checksums and compatibility notes.

## Guest network configuration

The example requires actual guest application of declared NIC/address intent.
Acceptable first mechanisms include a generated NoCloud/config drive or a
narrow guest metadata channel. Requirements:

- match NICs by stable MAC or network attachment identity;
- configure admin and dataplane addresses deterministically;
- install the default route through the gateway on the admin plane;
- configure DNS explicitly without inheriting workstation-specific values;
- avoid a default route on the dataplane;
- ensure kubelet uses the admin address; and
- expose the dataplane interface/address to Flannel configuration.

This configuration belongs to a generic guest-network facility or the example
image contract. It must not be embedded as Kubernetes-specific behavior in the
network manager.

## Kubernetes bootstrap

Use the pinned official K3s installer with download disabled around the
checksummed binary already present in the node image. Render only node-specific
values into restrictive K3s configuration files at bootstrap time.

Server sequence:

1. Discover the DHCP address through `vm shell`.
2. Write explicit node IP, advertise address, pod/service CIDRs, and Flannel
   interface configuration.
3. Install and start the K3s server systemd service.
4. Wait for the server node and read its generated agent token.

Agent sequence:

1. Confirm the expected DHCP address.
2. Write the server URL, token, node name/IP, and Flannel interface.
3. Install and start the K3s agent service through `vm shell`.

The server token must not be committed, stored in canonical `vm` state, or
printed by shell tracing.

## Flannel dataplane

Keep K3s's default Flannel VXLAN network for pod networking and select its
underlay interface explicitly. Workload package managers and charts belong in
separate examples built on top of this base cluster.

## Egress and image pulls

Only the gateway VM receives `--allow-egress`. Kubernetes nodes use the admin
network gateway and DNS/control services supplied by the lab topology.

This proves that:

- guest routing through a VM works;
- nodes do not receive hidden host-provided NAT NICs;
- registry traffic and package downloads survive host Wi-Fi/wired/VPN routing
  changes through the gateway's host-routed egress; and
- the pod overlay remains on the private dataplane.

An offline variant may mirror K3s and container artifacts through the PXE
or control-services VM later. It is not required for the first cluster example.

## Storage

The baseline may use each node's boot overlay for K3s and containerd state.
After named volumes land, add an optional resource preset:

- control-plane volume for `/var/lib/etcd`;
- per-node volume for `/var/lib/rancher/k3s`; and
- explicit retention across machine recreation.

The example must not claim persistent application storage until it installs a
real CSI/storage provisioner. Named VM disks and Kubernetes PersistentVolumes
are different layers.

## Data model

No Kubernetes-specific fields belong in core machine state. The example uses
generic resources:

- images/builds;
- machines;
- ordered NIC attachments and IP intent;
- networks and MTUs;
- optional named volumes;
- stack ownership; and
- readiness/lifecycle commands.

Example-specific normalized configuration may define:

```go
type ClusterVersions struct {
    K3s        string
}

type ClusterNetwork struct {
    PodCIDR     string
    ServiceCIDR string
    VXLANPort   uint16
    PodMTU      int
}
```

These types belong to example tooling/templates, not the core `vm` domain.

## Directory deliverable

Add `examples/kubernetes-3-node/` containing:

```text
README.md
vm.yaml
run.sh                    # imperative equivalent or bootstrap wrapper
bootstrap.sh
verify.sh
versions.env              # or equivalent pinned version source
build/
  node/
    Image.pkr.hcl
  gateway/
    Image.pkr.hcl
```

Scripts must be short, strict-shell, idempotent where practical, and explain
which operations mutate the cluster. Backend QEMU/network commands do not
belong in example scripts.

## Implementation phases

1. Pin K3s and build a reusable node image with checksummed binary and
   installer.
2. Bring up one control-plane and two workers on one L2 network to validate
   K3s server/agent and Flannel behavior.
3. Apply generic multi-NIC guest configuration and split admin/dataplane
   traffic.
4. Add the gateway VM and remove direct egress NICs from all Kubernetes nodes.
5. Move Flannel VXLAN to the dedicated dataplane NIC with explicit MTU.
6. Add deterministic bootstrap and verification scripts.
7. Add the YAML stack definition and compare it to the imperative walkthrough.
8. Add optional named storage volumes and reboot/recreation tests.
9. Record acceptance evidence in durable docs and remove this TODO when the
   example is maintained as a normal repository example.

## Verification strategy

- Packer formatting and syntax validation.
- Checksum verification for all downloaded binaries, packages, and manifests.
- Image tests for K3s checksums, swap policy, sysctls, modules, and
  locked/passwordless-sudo user policy.
- YAML stack validation from a caller directory outside the example.
- Network probes proving admin and dataplane paths are distinct.
- `kubectl get nodes` showing exactly three `Ready` nodes.
- All kube-system components reaching healthy state.
- Cross-node pod traffic.
- ClusterIP Service DNS and connectivity from pods on different workers.
- Flannel VXLAN traffic observed on the dataplane NIC and absent from admin.
- Outbound registry access through the gateway VM.
- Sequential worker restart with node returning `Ready`.
- Control-plane restart with API, etcd, DNS, and workloads recovering.
- Stop/failure test proving loss of one worker does not destroy canonical
  machine/network/volume state.
- Full Go tests and example shell/config linting.

## Acceptance criteria

- One command sequence or `vm stack up` launches one control-plane and two
  worker VMs from one reusable node image.
- All three VMs remain detached and accessible with `vm shell`.
- K3s initializes the server and joins both agents without manual console
  interaction.
- `kubectl get nodes` reports three `Ready` nodes with expected roles and admin
  addresses.
- CoreDNS and Flannel become healthy.
- Pods scheduled on different workers communicate over Flannel VXLAN.
- The Kubernetes API and kubelet control traffic use the admin network.
- Nodes pull an external image through the gateway VM, and no node has a
  host-provided egress NIC.
- Restarting each VM preserves or recovers cluster function.
- The example contains no unpinned latest-version downloads, committed
  bootstrap secrets, or workstation-specific network values.
- Documentation clearly states that the initial topology is not an HA control
  plane.

## Risks

- K3s compatibility changes rapidly.
- Registry/package availability can make online acceptance flaky.
- Incorrect MTU propagation can produce subtle pod-network failures.
- Multi-NIC address autodetection can place K3s or Flannel on the wrong
  plane.
- A single control-plane VM remains a cluster availability bottleneck.
- Gateway/DNS failure can look like Kubernetes failure.
- VM restart timing may exceed simplistic readiness deadlines.
- Agent token handling may leak secrets through shell tracing or process
  arguments.
- Twelve-plus GiB of node memory plus infrastructure VMs may strain smaller
  development hosts.

## Unresolved decisions

- Whether the accepted example begins with single-plane support or waits for
  multi-NIC to make the final topology the first topology.
- Whether Ubuntu 26.04 remains the node base or a smaller Kubernetes-focused
  distribution is added later.
- Exact pinned K3s version at implementation time.
- Whether bootstrap is an explicit script, a stack provisioner, or a small
  purpose-built example command.
- Whether the gateway also supplies DHCP/DNS or those remain separate service
  VMs.
- Whether optional named volumes are part of initial acceptance.
- Whether the control-plane node is schedulable in the example.
- Whether a later HA variant uses three combined control-plane/worker nodes or
  three control-plane nodes plus separate workers.
- When to add the DPU-backed variant from `TODO/dpu-emulation.md`.

## Related plans

- `docs/yaml-stacks.md`
- `docs/design.md`
- `TODO/storage-and-bind-mounts.md`
- `TODO/dpu-emulation.md`

## Primary references

- [K3s: quick start](https://docs.k3s.io/quick-start)
- [K3s: network options](https://docs.k3s.io/networking/basic-network-options)
