# NICo end-to-end lab

This example is being built in acceptance tiers. The first runnable tier boots
three dedicated K3s site-controller VMs for NVIDIA Infra Controller (NICo).
The controllers do not overlap with the managed host, DPU, or BMC VMs that the
later tiers add.

The stack has two isolated L2 planes:

- `site-controller` (`10.120.0.0/24`) carries the Kubernetes API, K3s Flannel,
  and externally addressed NICo services;
- `oob` (`10.121.0.0/24`) will carry NICo DHCP, DNS, PXE, NTP, BMC, and machine
  discovery traffic.

`nico-gateway` is the only VM with host egress. It provides DNS, NAT, and an
optional TCP proxy from `10.120.0.1:5000` to a registry listening on the host
at `127.0.0.1:5000`. Each site controller has a stable address and MAC on both
lab networks. K3s uses only `enp0s3` on the site-controller plane; NICo service
VIPs can later advertise over either plane.

## Control-plane bring-up

Requirements are Linux/KVM, QEMU, Packer 1.14 or newer, at least 28 GiB of
available RAM, and enough host storage for three sparse 40 GiB controller
disks. Build the repository-local CLI and run:

```sh
just build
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

## NICo Core deployment

The reduced Core milestone deploys NICo API and BMC proxy plus the upstream
Postgres, Vault, cert-manager, external-secrets, and MetalLB prerequisites. It
intentionally skips DPF, REST, Flow, DHCP/PXE, and machine simulation.

Use an `infra-controller` checkout at the revision in `versions.env` and make
the matching `nvmetal-carbide` image available to every controller. The
registry/repository prefix and tag are mandatory inputs:

```sh
git clone https://github.com/NVIDIA/infra-controller.git /path/to/infra-controller
git -C /path/to/infra-controller checkout \
  0838a985c3c4bcd2c38471ff85812f36882968ce

NICO_IMAGE_REGISTRY=registry.example/nico \
NICO_CORE_IMAGE_TAG=your-tag \
  ./examples/nico-e2e/deploy-nico.sh /path/to/infra-controller
```

The deployment runner verifies the source revision, stages that checkout into
`site-controller-1`, installs checksum-pinned Helm and Helmfile binaries there,
applies lab-only Vault resource and Postgres volume overrides, and invokes the
pinned upstream `helm-prereqs/setup.sh`. Vault and Postgres retain three
replicas, while Vault requests 512 MiB per replica and their PVCs are reduced to
1 GiB and 2 GiB respectively. The runner does not accept or place registry
credentials yet; the first milestone therefore requires a public, preloaded,
or unauthenticated lab registry.

For a host-local unauthenticated registry, publish it on port 5000, tag the
Core image as `localhost:5000/nico/nvmetal-carbide:<tag>`, and use
`NICO_IMAGE_REGISTRY=10.120.0.1:5000/nico`. The gateway proxies that address to
the host-side registry, and K3s is configured to use its HTTP endpoint.

The example includes an amd64-only local build path for this x86 VM lab. It
starts a loopback-only Docker Registry container named `nico-e2e-registry` when
needed and checksum/revision-gates the source before building:

```sh
NICO_CORE_IMAGE_TAG=nico-e2e \
  ./examples/nico-e2e/build-nico-core.sh /path/to/infra-controller
NICO_IMAGE_REGISTRY=10.120.0.1:5000/nico \
NICO_CORE_IMAGE_TAG=nico-e2e \
  ./examples/nico-e2e/deploy-nico.sh /path/to/infra-controller
```

After deployment, rerun the durable NICo acceptance checks with:

```sh
./examples/nico-e2e/verify-nico.sh
```

Success requires both NICo deployments available, the three-replica Postgres
and Vault clusters healthy, every PVC bound, and the NICo API assigned the
expected `10.120.0.176` MetalLB VIP. The stack also publishes the NICo API and
debug UI through `nico-gateway` on host loopback. Open:

```text
https://127.0.0.1:8443/admin/
```

The pinned NICo revision uses HTTP Basic authentication with username `admin`.
Read its generated password from the Kubernetes secret with:

```sh
build/bin/vm --state-dir .state shell site-controller-1 -- \
  sudo k3s kubectl -n nico-system get secret nico-api-web-basic-auth \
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
build/bin/vm --state-dir .state stack down -force \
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
