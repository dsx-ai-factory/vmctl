# NICo end-to-end lab

Detailed stage documentation is organized in [`docs/`](docs/README.md):
architecture, control-plane bring-up, tower deployment, DPU discovery, VPC
lifecycle, and troubleshooting.

The accepted lab boots three dedicated K3s site-controller VMs, a separate
`nico-tower` deployment VM, and two workload/real-agent DPU pairs with distinct
host- and DPU-BMC guests for NVIDIA Infra Controller (NICo).
The controllers do not overlap with the managed dataplane VMs.

The stack has five isolated L2 networks:

- `site-controller` (`10.120.0.0/24`) carries the Kubernetes API, K3s Flannel,
  externally addressed NICo services, and the DPU VXLAN underlay;
- `oob` (`10.121.0.0/24`) carries NICo DHCP, DNS, PXE, NTP, BMC, and machine
  discovery traffic;
- `admin` (`10.124.0.0/24`) carries each DPU's NICo DHCP/PXE bootstrap identity;
- `workload-1` and `workload-2` are private two-endpoint links. Their only
  path to one another is through OVS inside the two DPU guests and a VXLAN on
  the site-controller underlay.

`nico-gateway` provides controller DNS, NAT, and an
optional TCP proxy from `10.120.0.1:5000` to a registry listening on the host
at `127.0.0.1:5000`. `nico-tower` also has a direct userspace egress NIC for
chart and package access. Each site controller has a stable address and MAC on
both lab networks. K3s uses only `enp0s3` on the site-controller plane; the
accepted NICo service VIPs use that plane while OOB discovery remains
separate.

## Execution and fidelity contract

NICo setup, lifecycle mutations, and application-level verification belong in
`nico-tower`. The host may build images, start or stop the declarative stack
through `vm`, invoke checked-in stage wrappers, and observe published results;
it must not use `vm shell` to manufacture guest state or directly program the
dataplane.

Tower automation must also remain feasible against a production NICo
deployment. It may call supported NICo, Kubernetes, Redfish, DPU-agent, or other
documented service interfaces, but it must not edit NICo's database, force
controller state transitions, extract internal state and program the dataplane
directly, or replace an unavailable production component above its documented
boundary. A simulated hardware component is acceptable only behind the same
interface and lifecycle contract used in production, and the example must name
that simulated boundary.

The current real-agent tier satisfies this ownership contract. NICo Core
generates managed-host network intent, the unmodified agent binary from the
pinned Core build consumes and acknowledges it, and tower never submits a VNI
or other network intent to a DPU. Generic QEMU cannot reproduce BlueField
representors or production HBN, so each DPU exposes an NVUE-compatible HTTPS
service that projects agent-submitted bridge/VLAN/VNI configuration onto real
OVS. That NVUE/HBN hardware boundary is the only simulated dataplane component.
Machine inventory is not synthesized by `machine-a-tron`. Tower declares
Expected Machines through NICo REST, each BMC obtains its address through the
OOB DHCP relay, and the real Site Explorer consumes the pinned NICo `bmc-mock`
Redfish implementation. DPU guests self-register through Core's production
`DiscoverMachine` flow. The upstream Redfish simulator is the explicit BMC
hardware boundary; it does not create Core rows or host/DPU associations.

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
network configuration is replaced for the NICo multi-plane topology. All state
remains repository-local in `.state/`.

The gateway and controllers configure themselves during first boot. A shared
lab-only K3s token is resolved from `NICO_E2E_TOWER_TOKEN`; controller 1 forms
the server and controllers 2 and 3 join it before tower is allowed to start.
No host-side guest shell orchestration is part of bring-up.

Rerun verification independently with:

```sh
./examples/nico-e2e/verify-control-plane.sh
```

## NICo Core, REST, and real-agent VPC deployment

The deployment installs NICo API, BMC proxy, DHCP, DNS, NTP, PXE, and Site
Explorer, NICo REST and its development Keycloak, plus the upstream Postgres,
Temporal, Vault, cert-manager, external-secrets, and MetalLB prerequisites.
DHCP points at the live Unbound resolver (`10.121.0.161`), NTP
(`10.121.0.162`), and PXE (`10.121.0.163`) services rather than chart
placeholders. Unbound serves the legacy `carbide-*.forge` records required by
the unmodified production DPU agent and forwards other queries to cluster DNS;
NICo's authoritative DNS remains cluster-internal. Tower configures the PXE VIP
to preserve source addresses, declares both Expected Machines, and lets Site
Explorer form the predicted host/DPU relationships from the real BMC and agent
discoveries. Tower verifies those relationships through Core's authenticated
operator inventory. The base workflow consumes PXE cloud-init and its CA for
DPU identity, discovers and associates the two managed systems without an
in-cluster machine simulator, and intentionally skips the real DPF operator
and Flow. PXE OS/scout readiness and VPC lifecycle are a separate
tower-operated acceptance stage rather than part of `deploy-nico.sh`.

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
upstream `helm-prereqs/setup.sh`. Each DPU agent self-registers with Core and
receives its machine certificate through `DiscoverMachine`. Its admin NIC uses
the Redfish-discovered DPU OOB MAC, gets a Core-owned address from NICo DHCP,
and fetches the interface ID, generated
agent configuration, and bootstrap CA directly from NICo PXE/cloud-init. Core
authenticates discovery against that request source with insecure discovery
disabled. Tower declares Expected Machines through REST, waits for both host
and DPU BMCs to enter through NICo DHCP and Site Explorer, and observes each
agent self-enroll through PXE. The pre-scout REST machine inventory intentionally
omits predicted hosts, so tower uses Core's authenticated operator inventory to
verify each host's BMC identity and DPU ID plus each DPU's host ID and discovery
serial. The base deployment stops at this association boundary. The separately
accepted PXE/scout and VPC stage is not invoked automatically. REST components
use one replica in this workstation lab; Core Postgres and Vault retain three.

For a host-local unauthenticated registry, publish it on port 5000, tag the
Core and REST images below `localhost:5000/nico`, and use
`NICO_IMAGE_REGISTRY=10.120.0.1:5000/nico`. The gateway proxies that address to
the host-side registry, and K3s is configured to use its HTTP endpoint.

The example includes an amd64-only local build path for this x86 VM lab. It
starts a loopback-only Docker Registry container named `nico-e2e-registry` when
needed and checksum/revision-gates the source before building Core, the six
REST images and the exact pinned DPU-agent package:

```sh
NICO_CORE_IMAGE_TAG=nico-e2e \
  ./examples/nico-e2e/build-nico-core.sh /path/to/infra-controller
./examples/nico-e2e/deploy-nico.sh
```

After deployment, rerun the durable NICo acceptance checks with:

```sh
./examples/nico-e2e/verify-nico.sh
```

## Accepted scope and VPC evidence

The accepted stack contains exactly two composed systems, and tower's
enrollment inventory is explicit for those systems. Arbitrary add-on stacks,
pair-local enrollment, data-driven inventory, attachment-count policy,
multi-peer VXLAN, and EVPN are outside this example's contract. The durable
fidelity boundary is recorded in
[`docs/dpu-and-nico.md`](../../docs/dpu-and-nico.md).

After the tower-operated PXE/scout and VPC stage has completed, check its
published result with:

```sh
./examples/nico-e2e/verify-vpc-lifecycle.sh
```

These host wrappers observe tower health; they do not drive PXE/scout, create
NICo resources, or execute the lifecycle themselves. A healthy base deployment
alone is therefore not a standalone VPC proof. Host verification observes
tower-owned results and the published NICo API only.

The agent is real and its Core/NVUE lifecycle is exercised. HBN and BlueField
remain behavioral: the VM NVUE service translates the agent's submitted host
access VLAN and VNI into an OVS VXLAN between the two DPU guests. This does not
claim PCIe, representor, EVPN control-plane, offload, DPF, or BlueField fidelity.

Tower health requires Core and REST deployments available, the three-replica
Postgres and Vault clusters healthy, every PVC bound, and the NICo API assigned
the expected `10.120.0.176` MetalLB VIP. It also requires two distinct
BMC-discovered host identities whose declared DPU serial relationships match
the two active real agents. The lab shortens REST's inventory
reconciliation schedule to ten seconds so lifecycle acceptance does not wait
on the production-oriented three-minute default. The stack publishes the NICo
API and debug UI through `nico-gateway` on host loopback. Open:

```text
https://127.0.0.1:8443/admin/
```

The pinned NICo revision uses HTTP Basic authentication with username `admin`.
Its generated password remains inside the cluster; routine host acceptance
does not retrieve it or enter tower through `vm shell`.

The browser may warn about the lab TLS certificate because its hostname does
not match `127.0.0.1`. The gateway proxy is installed during control-plane
bootstrap and persists across VM restarts; the stack's declarative port
publication is replayed when `nico-gateway` starts.

This deliberately differs from upstream `make images-core`, which also builds
and publishes arm64 variants. The accepted lab runs only on amd64 site
controllers and does not provide the upstream multi-architecture build path.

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

The automated base workflow ends at host/DPU association. The separately
recorded PXE/scout and instance/VPC create-delete-recreate acceptance requires
its tower-operated prerequisites and is not rerun by `deploy-nico.sh`.

Artifact and upstream provenance is recorded in [SOURCES.md](SOURCES.md).
