<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Running `vm` in Kubernetes without host networking

This document defines a node-local deployment pattern for running one `vm`
runtime pod, with several QEMU guests, beside NICo in a MicroK8s cluster. The
pod keeps its ordinary cluster-network interface and joins the same admin and
fabric Ethernet segments as the NICo DHCP, PXE, and API pods through Multus.

`vmctl` is used here only as the example Kubernetes workload name. The product
command remains `vm`.

The design composes the accepted [`vm` runtime daemon](runtime-daemon.md) and
[network export](network-exports.md) contracts with operator-owned Kubernetes
and CNI plumbing. The repository does not currently ship a `vm` container
image, Kubernetes controller, supervisor, or ready-to-apply manifests. The YAML
and lifecycle below specify what that integration must provide; they do not add
Kubernetes behavior to `vm` or change the stack YAML schema.

## Result

Yes, ten or more guests in one pod can share NICo's L2 network through one
Multus interface. Each guest retains its own MAC address. The pod-local bridge
forwards all of those MACs through one CNI veth, and the node bridge learns them
behind that port exactly as a physical switch learns several machines behind
one uplink.

The complete path is:

```text
vmctl pod network namespace                         node network namespace

 guest TAPs                                             NICo pod veths
     |                                                        |
 vm managed bridge                                           |
     |                                                        |
 exported veth -- podbr-admin -- admin-uplink ==== nico-vm-admin
                                                       Linux bridge

 guest TAPs
     |
 vm managed bridge
     |
 exported veth -- podbr-fabric -- fabric-uplink == nico-vm-fabric
                                                       Linux bridge

 pod eth0 ----------------------------------------- primary cluster CNI
```

`====` represents the veth created by the bridge CNI plugin. NICo keeps its
existing Multus attachments to the node bridges. The `vmctl` pod gets two new,
unnumbered transit attachments to those same bridges. No VM TAP or `vm` export
needs to live in the node network namespace; only the CNI-created peer of each
transit veth lives there.

Private networks such as `host-link-1` remain entirely inside the `vmctl` pod.
Only networks that NICo must reach, such as `bmc-admin` and `fabric`, receive a
Multus transit attachment.

## Why this does not require `hostNetwork`

A pod network namespace is not limited to its primary `eth0`. Multus can add a
secondary veth whose node end is a port on an existing Linux bridge and whose
pod end is named explicitly. A bridge created inside the pod can then join that
secondary interface to the host-facing side of a `vm network export`.

This arrangement keeps the boundaries separate:

- `eth0` remains the pod's cluster-management and default-route interface;
- `admin-uplink` carries only the NICo admin, DHCP, and PXE broadcast domain;
- `fabric-uplink` carries only the NICo fabric broadcast domain;
- `podbr-admin` and `podbr-fabric` are unnumbered L2 switches; and
- the VM-managed bridges and TAPs remain owned by `vm`.

The stock Multus `host-device` pattern is not suitable for these two pod
uplinks. CNI creates all pod interfaces before the container starts, while the
`vm` export is created later by a process inside the pod. A bridge-CNI transit
veth exists early enough for pod startup and gives the later export a stable
place to attach.

## Node and scheduling contract

The selected node must provide KVM, TUN/TAP, vhost-vsock, Multus, and the bridge
CNI plugin. `nico-vm-admin` and `nico-vm-fabric` are operator-owned,
unnumbered node bridges. Create and bring them up before any example helper
that validates their presence; neither bridge should own an IP address,
default route, or NAT policy.

The Linux bridges named by bridge CNI are node-local. The runtime pod and every
NICo pod that needs the corresponding L2 segment must therefore run on the same
node. For a single-node MicroK8s cluster this follows naturally. In a multi-node
cluster, label one virtualization node and apply matching node affinity to both
the runtime and relevant NICo workloads.

Two namespaced NetworkAttachmentDefinitions can refer to the same node bridge.
For example, NICo's `vm-bmc-admin` attachment can remain in `nico-system` while
the runtime transit attachment lives in `vm-system`; both name
`nico-vm-admin` as their underlying bridge.

Do not run `examples/nico-local/export-networks.sh` for this topology. That
helper connects exports created by a host-running `vm` process directly to the
node bridges. Here, the only VM-facing node ports are the two bridge-CNI peers;
the exports belong inside the runtime pod. Reusing both paths could connect an
unexpected runtime or create a duplicate L2 path.

Do not schedule two active runtime pods against the same state directory. Use
one replica, a recreate-style update, a single-writer PVC, and node placement
that preserves access to that PVC. The per-user daemon lock is a final
protection against accidental concurrent use, not a replacement for workload
placement. Prefer `ReadWriteOncePod` storage when the cluster's storage class
supports it.

## Transit NetworkAttachmentDefinitions

Create L2-only attachments in the runtime pod's namespace. The following
definitions deliberately contain no address, route, gateway, or default-route
configuration:

```yaml
apiVersion: k8s.cni.cncf.io/v1
kind: NetworkAttachmentDefinition
metadata:
  name: nico-vm-admin-transit
  namespace: vm-system
spec:
  config: |-
    {
      "cniVersion": "0.3.1",
      "name": "nico-vm-admin-transit",
      "type": "bridge",
      "bridge": "nico-vm-admin",
      "mtu": 1500,
      "macspoofchk": false,
      "portIsolation": false,
      "ipam": {}
    }
---
apiVersion: k8s.cni.cncf.io/v1
kind: NetworkAttachmentDefinition
metadata:
  name: nico-vm-fabric-transit
  namespace: vm-system
spec:
  config: |-
    {
      "cniVersion": "0.3.1",
      "name": "nico-vm-fabric-transit",
      "type": "bridge",
      "bridge": "nico-vm-fabric",
      "mtu": 1500,
      "macspoofchk": false,
      "portIsolation": false,
      "ipam": {}
    }
```

`macspoofchk` must remain disabled because each transit port intentionally
emits frames from many guest source MACs. `portIsolation` must remain disabled
so the runtime port can communicate with the NICo pod ports on the same node
bridge. Empty IPAM makes the attachment an L2 transit port rather than a pod
endpoint. The node bridge, pod uplink, pod bridge, export, managed network, and
guest NICs must all use the same MTU.

The bridge plugin and Multus behavior used here are documented by the
[CNI bridge plugin](https://www.cni.dev/plugins/current/main/bridge/) and the
[Multus network annotation guide](https://github.com/k8snetworkplumbingwg/multus-cni/blob/master/docs/how-to-use.md).

## Runtime workload shape

The runtime workload needs a normal primary interface plus the two Multus
attachments:

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: vmctl
  namespace: vm-system
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: vmctl
  template:
    metadata:
      labels:
        app: vmctl
      annotations:
        k8s.v1.cni.cncf.io/networks: |-
          [
            {"name":"nico-vm-admin-transit","interface":"admin-uplink"},
            {"name":"nico-vm-fabric-transit","interface":"fabric-uplink"}
          ]
    spec:
      automountServiceAccountToken: false
      nodeSelector:
        vm.nvidia.com/nico-lab: "true"
      terminationGracePeriodSeconds: 600
      containers:
        - name: runtime
          image: registry.example.com/vm-runtime:<immutable-tag>
          command: ["/usr/local/bin/vm-k8s-supervisor"]
          env:
            - name: XDG_RUNTIME_DIR
              value: /run/vm-runtime
          securityContext:
            privileged: true
            runAsUser: 0
          volumeMounts:
            - name: state
              mountPath: /var/lib/vm
            - name: runtime
              mountPath: /run/vm-runtime
            - name: kvm
              mountPath: /dev/kvm
            - name: vhost-vsock
              mountPath: /dev/vhost-vsock
            - name: tun
              mountPath: /dev/net/tun
      volumes:
        - name: state
          persistentVolumeClaim:
            claimName: vmctl-state
        - name: runtime
          emptyDir: {}
        - name: kvm
          hostPath:
            path: /dev/kvm
            type: CharDevice
        - name: vhost-vsock
          hostPath:
            path: /dev/vhost-vsock
            type: CharDevice
        - name: tun
          hostPath:
            path: /dev/net/tun
            type: CharDevice
```

This is a workload skeleton, not a ready-to-apply manifest. The operator must
supply the image, PVC, stack configuration, node label, resource requests and
limits, probes, and supervisor. Capacity must include all guest memory, vCPUs,
images, overlays, and QEMU overhead because Kubernetes accounts for the group
as one pod. The image must include `vm`, its runtime dependencies and firmware,
`iproute2`, and the small amount of tooling used by the supervisor.

A privileged container is the practical first implementation because it needs
KVM, TUN/TAP, vhost-vsock, nested network namespaces, and `CAP_NET_ADMIN`. This
does not make `hostNetwork` or `hostPID` necessary. It does make the pod a
trusted, node-sensitive workload that should run in a dedicated namespace and
on a dedicated lab node.

## Process and privilege split

Ordinary lifecycle commands and the daemon must run as one dedicated,
non-root VM owner. Only network export and pod-bridge manipulation run with
`CAP_NET_ADMIN`. In a single-container implementation, a root supervisor can
launch the daemon and lifecycle commands under the VM owner's UID and use a
real `sudo vm network export` transition for the privileged operation. Running
every `vm` command as root would bypass the intended per-user command and state
ownership boundary.

A two-container design is possible, but both containers must mount the runtime
directory, daemon and lifecycle processes must use the same UID, and the pod
must set `shareProcessNamespace: true`. The privileged helper needs to see the
namespace-anchor PIDs created by `vm` as well as share the pod network
namespace. The single-container supervisor is simpler for the first
implementation.

Run the full `vm daemon` when guest BMC power control is required. Its host
AF_VSOCK listener uses port `4051`, which is shared across containers on the
same kernel. The node must not also run another full daemon that owns that
port. `vm daemon --command-only` avoids the collision but deliberately disables
guest-originated BMC power, so it is not sufficient for the NICo behavioral
lab.

## Deterministic startup

The supervisor owns this order:

1. Verify `admin-uplink` and `fabric-uplink` exist, carry no L3 configuration,
   have the expected MTU, and are not the pod's default route.
2. Start the full `vm daemon` as the VM owner and wait for
   `$XDG_RUNTIME_DIR/vm/daemon.sock`.
3. Resolve or create the managed `bmc-admin` and `fabric` networks with the
   expected MTU.
4. Export both managed networks with the privileged boundary and read each
   `.host_interface` from `vm network export --format json`.
5. Idempotently create `podbr-admin` and `podbr-fabric`. Enslave each Multus
   uplink and corresponding export interface to the correct pod bridge, then
   bring all links up.
6. Run `vm stack up -f /etc/vm-lab/vm.yaml` as the VM owner only after both L2
   paths are ready.
7. Report pod readiness only after the requested VM and network checks pass.

In this deployment, the export's `host_interface` name is relative to the
process that runs the privileged command. Because that process is inside the
runtime container, the interface appears in the pod network namespace rather
than the node network namespace.

The essential bridge operation for the admin path is conceptually:

```sh
# Run as the VM owner; sudo supplies only the export's CAP_NET_ADMIN boundary.
export_json=$(sudo vm --state-dir /var/lib/vm \
  network export --format json bmc-admin)
export_interface=$(printf '%s' "$export_json" | jq -r .host_interface)

# Run idempotently with CAP_NET_ADMIN and validate any existing objects first.
ip link add name podbr-admin type bridge
ip link set dev podbr-admin up
ip link set dev admin-uplink mtu 1500 up
ip link set dev "$export_interface" mtu 1500 up
ip link set dev admin-uplink master podbr-admin
ip link set dev "$export_interface" master podbr-admin
```

Production code must treat `File exists` as success only after checking that
the existing object is the expected bridge or attachment. It must also detach
a stale interface from the wrong master before failing with actionable
context; the abbreviated shell above is topology documentation, not an
entrypoint implementation.

For race-free first boot, the two shared networks should be operator-owned
external networks rather than stack-owned networks. This uses the existing
stack format:

```yaml
networks:
  bmc-admin:
    external: true
    name: bmc-admin
  fabric:
    external: true
    name: fabric
```

The supervisor can then create and export them before starting any guest.
Private `host-link-N` networks can remain stack-owned. An unchanged stack that
owns `bmc-admin` and `fabric` must run `stack up` once to create them before
they can be exported, so its first guests may begin DHCP before the L2 path is
complete and rely on client retries. Do not describe that ordering as
deterministic PXE startup.

## Shutdown and recovery

On normal termination, the supervisor must:

1. fail readiness so no automation treats the runtime as healthy;
2. run `vm stack stop -f /etc/vm-lab/vm.yaml` as the VM owner and allow guests
   their configured shutdown window;
3. detach the export interfaces from the pod-local bridges;
4. run `sudo vm --state-dir /var/lib/vm network unexport` for each exported
   shared network; and
5. stop the daemon and exit.

The supervisor must not delete `admin-uplink` or `fabric-uplink`; kubelet and
Multus own those interfaces. Pod-local bridges disappear with the pod network
namespace.

An abrupt pod or node failure kills the QEMU processes and removes the pod
network namespace and CNI veths. The PVC preserves `vm` state, images, and disk
overlays. On restart, the daemon and next command reconcile durable intent with
the missing runtime, the supervisor recreates both exports and pod bridges, and
then `stack up` restores the guests. This is crash recovery, not live
migration: all guests in the pod share one failure and restart domain.

## L2 and NICo constraints

The transport is transparent Ethernet. DHCP discover, offer, request, and ACK
frames, PXE traffic, ARP, and ordinary unicast can cross it without NAT or a
Kubernetes Service. Several conditions still apply:

- Every guest MAC must be unique across the shared L2 domain.
- NICo DHCP or the example relay must recognize any new client MACs. A working
  bridge does not override NICo inventory, relay allowlists, lease policy, or
  PXE classification.
- The pod bridge must never join admin and fabric, attach `eth0`, or connect a
  transit path back to the same L2 twice; any of those creates leakage or a
  switching loop.
- The node bridge receives multiple source MACs from one CNI veth by design.
  Admission policy, CNI hardening, or switch-port security must not reduce that
  port to the pod interface's own MAC.
- Secondary L2 interfaces may not be governed by the primary CNI's Kubernetes
  NetworkPolicy. Treat them like switch ports on the lab networks.
- Node-local Linux bridges do not extend this design across cluster nodes. A
  multi-node L2 overlay or physical attachment is a separate design.

## Acceptance checks

Before relying on the design for PXE, verify all of the following:

1. The runtime pod has primary `eth0`, `admin-uplink`, and `fabric-uplink`, and
   only `eth0` owns the default route.
2. `podbr-admin` contains exactly the admin uplink and `bmc-admin` export;
   `podbr-fabric` contains exactly the fabric uplink and `fabric` export.
3. `vm network inspect` reports both exports present with the expected MTU.
4. After guest traffic, the node bridge forwarding database learns each guest
   MAC behind the runtime pod's CNI veth, not behind the NICo pod port.
5. A guest DHCP exchange is visible at the intended NICo relay or server, and
   its reply reaches that guest.
6. A blank target completes the intended NICo PXE handoff.
7. Guest BMC power requests work through the pod's full daemon with no AF_VSOCK
   port conflict.
8. Deleting the runtime pod stops all guests, and its replacement reconciles
   the PVC state, rebuilds the two L2 paths, and restarts the stack.

These checks prove both forwarding directions. A successful DHCP discover
alone proves only guest-to-NICo broadcast delivery, not the return path or PXE
lifecycle.
