# NICo end-to-end lab

This example is being built in acceptance tiers. The first runnable tier boots
three dedicated K3s site-controller VMs, a separate `nico-tower` deployment
VM, and two workload/behavioral-DPU pairs for NVIDIA Infra Controller (NICo).
The controllers do not overlap with the managed dataplane VMs.

The stack has two isolated L2 planes:

- `site-controller` (`10.120.0.0/24`) carries the Kubernetes API, K3s Flannel,
  and externally addressed NICo services;
- `oob` (`10.121.0.0/24`) will carry NICo DHCP, DNS, PXE, NTP, BMC, and machine
  discovery traffic.
- `workload-1` and `workload-2` are private two-endpoint links. Their only
  path to one another is through OVS inside the two DPU guests and a VXLAN on
  the site-controller underlay.

`nico-gateway` provides controller DNS, NAT, and an
optional TCP proxy from `10.120.0.1:5000` to a registry listening on the host
at `127.0.0.1:5000`. `nico-tower` also has a direct userspace egress NIC for
chart and package access. Each site controller has a stable address and MAC on
both lab networks. K3s uses only `enp0s3` on the site-controller plane; NICo
service VIPs can later advertise over either plane.

## Execution and fidelity contract

The finished example must execute every NICo setup, lifecycle demonstration,
and application-level verification from `nico-tower`. The host may build images,
start or stop the declarative stack through `vm`, and observe published results;
it must not use `vm shell` to manufacture guest state or drive a demonstration.

Tower automation must also remain feasible against a production NICo
deployment. It may call supported NICo, Kubernetes, Redfish, DPU-agent, or other
documented service interfaces, but it must not edit NICo's database, force
controller state transitions, extract internal state and program the dataplane
directly, or replace an unavailable production component above its documented
boundary. A simulated hardware component is acceptable only behind the same
interface and lifecycle contract used in production, and the example must name
that simulated boundary.

The current behavioral VPC tier does not yet satisfy this final contract: tower
extracts NICo's allocated VNI and submits desired state directly to the custom
DPU adapters, while control-plane bootstrap and several verification steps use
host-side `vm shell`. These are accepted incremental proofs, not the intended
end state. The planned real-agent tier must make NICo Core generate managed-host
network intent, have the upstream DPU agent consume and acknowledge it, and
leave only the HBN/BlueField boundary explicitly simulated.

## Control-plane bring-up

Requirements are Linux/KVM, QEMU, Packer 1.14 or newer, at least 40 GiB of
available RAM, and enough host storage for three sparse 40 GiB controller
disks. Build the repository-local CLI and run:

```sh
just build
export NICO_E2E_TOWER_TOKEN="$(openssl rand -hex 32)"
export NICO_E2E_DPU_TOKEN="$(openssl rand -hex 32)"
./examples/nico-e2e/run-control-plane.sh
```

On Ubuntu hosts enforcing AppArmor user-namespace mediation, install the
repository host policy with `just install-system` and select that exact binary
path with `VM_BIN=/usr/local/bin/vm ./examples/nico-e2e/run-control-plane.sh`.

The example reuses the immutable, pinned gateway template from
`examples/kubernetes-3-node` and carries a dedicated site-controller template
with the same pinned Ubuntu and K3s inputs. Its 40 GiB disk is required to
unpack the NICo runtime image alongside K3s, Vault, and Postgres. Runtime
network configuration is replaced for the NICo dual-plane topology. All state
remains repository-local in `.state/`.

Success means shell access works on all three site controllers, both lab
planes are reachable from every controller, DNS and egress work through the
gateway, and this command shows exactly three Ready nodes:

```sh
build/bin/vm --state-dir .state shell site-controller-1 -- \
  sudo k3s kubectl get nodes -o wide
```

Rerun verification independently with:

```sh
./examples/nico-e2e/verify-control-plane.sh
```

## NICo Core, REST, and behavioral VPC deployment

The deployment installs NICo API and BMC proxy, NICo REST and its development
Keycloak, plus the upstream Postgres, Temporal, Vault, cert-manager,
external-secrets, and MetalLB prerequisites. It intentionally skips the real
DPF operator, Flow, DHCP/PXE, and machine simulation.

The `nico-tower` image clones the exact `infra-controller` revision recorded in
`versions.env` while the image is built. It also contains the checksum-pinned
Helm, Helmfile, kubectl, lab values, and deployment scripts. The host neither
stages a source checkout nor runs Helm through `vm shell`.

The stack receives one disposable lab administrator token through
`valueFrom.env`. Controller 1 configures the K3s API to recognize that token,
and the tower uses it only over the isolated site-controller network. The
resolved token is plaintext test configuration in SQLite and both VMs' config
drives; it is not suitable for production credentials.

Make the matching Core and REST images available to every controller, bring up
the control plane with both tokens still exported, and wait for the tower:

```sh
./examples/nico-e2e/deploy-nico.sh
```

The tower waits until exactly three Kubernetes nodes are Ready, applies the
lab-only Vault resource and Postgres volume overrides, invokes the pinned
upstream `helm-prereqs/setup.sh`, creates a real FNN VPC and prefix through
NICo REST, and reports health over a machine-private vsock endpoint. It then
submits the allocated VNI and resource IDs to authenticated adapters inside
both DPU VMs. Before that submission, both adapters are required to be
fail-closed. REST components use one replica in this workstation lab; Core
Postgres and Vault retain three replicas.

For a host-local unauthenticated registry, publish it on port 5000, tag the
Core and REST images below `localhost:5000/nico`, and use
`NICO_IMAGE_REGISTRY=10.120.0.1:5000/nico`. The gateway proxies that address to
the host-side registry, and K3s is configured to use its HTTP endpoint.

The example includes an amd64-only local build path for this x86 VM lab. It
starts a loopback-only Docker Registry container named `nico-e2e-registry` when
needed and checksum/revision-gates the source before building Core and the six
REST images required by the lab:

```sh
NICO_CORE_IMAGE_TAG=nico-e2e \
  ./examples/nico-e2e/build-nico-core.sh /path/to/infra-controller
./examples/nico-e2e/deploy-nico.sh
```

After deployment, rerun the durable NICo acceptance checks with:

```sh
./examples/nico-e2e/verify-nico.sh
```

Run the destructive create/delete/recreate proof independently with:

```sh
./examples/nico-e2e/verify-vpc-lifecycle.sh
```

The VPC proof uses NICo's real REST/Core resource lifecycle and allocated VNI,
but its DPU endpoint is explicitly a behavioral FNN adapter. It is not the
upstream DPU agent, NVUE, HBN, the DPF operator, or BlueField emulation. The
adapter reconciles real OVS VXLAN state and persists its last version so a
service restart restores the same dataplane.

Tower health requires Core and REST deployments available, the three-replica
Postgres and Vault clusters healthy, every PVC bound, and the NICo API assigned
the expected `10.120.0.176` MetalLB VIP. It also requires the VPC/prefix and
both DPU adapters to reconcile successfully. The lab shortens REST's inventory
reconciliation schedule to ten seconds so lifecycle acceptance does not wait
on the production-oriented three-minute default. The stack publishes the NICo
API and debug UI through `nico-gateway` on host loopback. Open:

```text
https://127.0.0.1:8443/admin/
```

The pinned NICo revision uses HTTP Basic authentication with username `admin`.
For diagnostics, read its generated password from the Kubernetes secret on the
tower with:

```sh
build/bin/vm --state-dir .state shell nico-tower -- \
  sudo env KUBECONFIG=/etc/nico-tower/kubeconfig.yaml \
  kubectl -n nico-system get secret nico-api-web-basic-auth \
  -o 'jsonpath={.data.password}' | base64 -d; echo
```

The browser may warn about the lab TLS certificate because its hostname does
not match `127.0.0.1`. The gateway proxy is installed during control-plane
bootstrap and persists across VM restarts; the stack's declarative port
publication is replayed when `nico-gateway` starts.

This deliberately differs from upstream `make images-core`, which also builds
and publishes arm64 variants. Full DPU tiers will need the upstream multi-arch
path; the reduced control-plane tier runs only on amd64 site controllers.

Remove the disposable control plane while retaining built images with:

```sh
build/bin/vm --state-dir .state stack down --force \
  -f examples/nico-e2e/vm.yaml
```

If the local image build created its loopback-only registry, remove that
separate host-side container after the lab no longer needs its images:

```sh
docker rm -f nico-e2e-registry
```

The next acceptance tier adds the 12 managed host, DPU, host-BMC, and DPU-BMC
VMs and then enables only the NICo services needed for their lifecycle tests.

Artifact and upstream provenance is recorded in [SOURCES.md](SOURCES.md).
