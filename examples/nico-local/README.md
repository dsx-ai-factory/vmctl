# Local NICo 12-VM PXE lab

This example connects a local vmctl stack to the NICo control plane already
running on the host. It creates exactly 12 VMs: three systems, each represented
by a host, a DPU, a host BMC, and a DPU BMC.

There are three managed L2 networks:

- `bmc-admin` carries Redfish, BMC DHCP, DPU admin DHCP, and DPU PXE traffic;
- `fabric` connects the three DPU fabric ports to the NICo API;
- `host` connects the three host VMs to their DPU host-facing ports.

All three networks are exported to host Linux bridges. NICo joins `bmc-admin`
and `fabric` through Multus. The `host` bridge is deliberately host-visible but
has no NICo pod attachment: NICo controls that path through each DPU rather
than terminating it in a control-plane pod.

The topology is compact, so all three host/DPU links share one L2 segment. It
models NIC order and attachment, not pair-isolated physical cables or a full
tenant VPC.

## What really runs, and what is fake

The BMC VMs run NICo's real `bmc-mock` Redfish simulator. The DPU VMs run the
real `dpu-agent` container built from the pinned NICo Core and runtime images.
The fake boundary is the hardware below that agent:

- an HTTPS Python adapter implements the NVUE calls the agent expects;
- Open vSwitch stands in for HBN and an ASIC dataplane;
- a stable synthetic hardware-discovery document supplies the DPU inventory;
- VM-provided NoCloud values supply the serial numbers, MACs, NICo endpoints,
  and disposable lab bootstrap credentials.

The adapter does not invent a NICo machine identity. On first boot it obtains
the Core root CA and PXE cloud-init material, enrolls with NICo using the DPU's
admin lease and interface identity, writes the returned mTLS configuration,
and starts the real agent under Podman. From that point, registration and agent
reconciliation cross the real NICo API boundary; only NVUE, hardware, and
dataplane effects are simulated.

The image treats the explicit registry in `NICO_DPU_AGENT_IMAGE` as an insecure
Podman registry, which is appropriate only for this host-local HTTP registry.
The real agent reaches NICo's TLS gRPC listener at
`https://carbide-api.forge:1079`. The bootstrap adapter keeps that on-link
`10.120.0.176` destination on `fabric0`; only off-fabric bootstrap destinations
are routed through the admin gateway.

## How the PXE trick works

Yes, the behavioral DPU qcow can be provisioned through NICo PXE, but a qcow is
not itself a UEFI network-boot program. The example builds a small artifact
chain:

1. vmctl builds a blank 12 GiB DPU target with OVMF, the packaged 256 KiB
   UEFI iPXE virtio option ROM, and one-shot network boot.
2. vmctl separately builds the behavioral DPU qcow.
3. `build-pxe-artifacts.sh` builds NICo's embedded `ipxe.efi` and a qcow-imager
   UKI whose installer is pinned to that qcow URL and SHA-256 digest.
4. The artifact container publishes the UKI as both `qcow-imager.efi` and
   `scout.efi`. NICo therefore follows its ordinary x86 DPU state transition,
   while this lab's `scout.efi` verifies the remote qcow as a stream and then
   uses HTTP byte ranges to convert it directly onto `/dev/vda`. The two-pass
   flow preserves the pinned digest without storing the 3 GiB qcow in the
   installer's RAM-backed root filesystem. The UKI explicitly includes
   Ubuntu's `qemu-block-extra` package, which provides the HTTP block driver.
5. The installer reboots. QEMU's one-shot network boot then falls through to
   disk, where the behavioral image consumes the still-attached NoCloud seed
   and starts its adapter and real agent.

`attach-nico.sh` injects the artifacts into the existing `nico-pxe` deployment
under `/forge-boot-artifacts/blobs/internal/x86_64` and directly attaches that
pod to the isolated admin L2 at `192.168.49.202`. It sets
`CARBIDE_STATIC_PXE_URL=http://192.168.49.202:8080`, so NICo-generated iPXE
scripts fetch `scout.efi` from the direct address. It also places these
top-level values into both site-config compatibility copies and restarts the
NICo API:

```toml
x86_pxe_boot_url_override = "http://192.168.49.202:8080/public/blobs/internal/x86_64/ipxe.efi"
initial_dpu_agent_upgrade_policy = "off"
```

The site override remains useful to ordinary NICo clients. Blank DPU targets
need an extra bootstrap because NICo correctly assumes a factory agent already
exists: the DHCP relay fills only a missing bootfile with the direct
`.202/api/v0/pxe/boot?buildarch=x86_64` URL. The UEFI iPXE option ROM executes
that script, and NICo selects this lab's `scout.efi`. Disabling initial agent
upgrade prevents NICo from replacing the deliberately pinned lab agent image.
The qcow-imager waits for `network-online.target`; with the current generic
UKI this takes about two minutes before the streamed verification begins.
The direct `.202` address is intentionally distinct from the chart's `.201`
LoadBalancer address: MetalLB advertises `.201` with the host bridge MAC, which
cannot hairpin back into this isolated VM L2. Secure Boot is not enabled in
this example. The host must provide
`/usr/lib/ipxe/qemu/compat-256k-efi-virtio.rom` (Ubuntu package `ipxe-qemu`).

## Address plan and NIC order

The checked-in values match the local NICo deployment:

| Plane | CIDR | NICo attachment |
|---|---|---|
| Admin on `bmc-admin` | `192.168.49.0/24` | gateway/relay `192.168.49.1`, DHCP `192.168.49.200`, chart PXE LB `192.168.49.201`, direct lab PXE `192.168.49.202` |
| BMC underlay on `bmc-admin` | `192.168.50.0/24` | gateway/relay `192.168.50.1`, API `192.168.50.176`, DHCP return address `192.168.50.200`, BMC proxy `192.168.50.210` |
| Fabric | `10.120.0.0/24` | DPUs `.21`-`.23`, API `.176` |
| Host-facing | `10.123.0.0/24` | hosts `.11`-`.13` |

Each DPU declares its NICs in the order `bmc-admin`, `fabric`, `host`. The first
NIC is intentional: OVMF PXE boots the admin MAC that NICo later uses for DPU
identity. The local DHCP relay classifies the three DPU admin MACs into the
admin subnet and the six BMC MACs into the BMC-underlay subnet using DHCP
Option 82 link-selection. It proxies DHCP server identifier option 54 through
the stable `.49.1` or `.50.1` relay address so UEFI's unicast DHCPREQUEST
cannot bypass link selection. It also removes Kea's echoed option 82 before
forwarding a reply downstream, as required for firmware clients; each new
client packet gets a fresh link-selection option on the upstream copy.

There is one intentionally lab-only compatibility behavior in that relay.
OVMF's selecting-phase DHCPREQUEST omits the vendor and architecture fields
that this NICo DHCP hook uses while resolving relay link-selection, and adds a
bogus legacy name-server option. The relay removes that option and restores
the exact options 60 and 93 cached from the client's preceding discovery.
NICo then processes the real request and remains the source of the ACK, lease,
and boot configuration.

A real DPU reaches NICo with a factory agent already running. These targets
start with blank disks, so NICo correctly leaves them in `dpunotready.init`
and its ACK has no bootfile. For only the three declared DPU admin MACs, the
relay fills a missing option 67 with the site's direct
`http://192.168.49.202:8080/api/v0/pxe/boot?buildarch=x86_64` endpoint. It never replaces a
bootfile supplied by NICo. The UEFI iPXE option ROM can execute the returned
script directly, avoiding the chart `.201` LoadBalancer address that cannot
hairpin on this host bridge. This one-time bridge gets the behavioral image
onto disk so its real `dpu-agent` can satisfy the normal state machine afterward.

NICo must already have the following site configuration. The example checks
these values but does not invent a replacement site:

```toml
allow_insecure_discovery = true

[networks.admin]
type = "admin"
prefix = "192.168.49.0/24"
gateway = "192.168.49.1"
mtu = 1500
reserve_first = 5

[networks.nico-local-bmc-underlay]
type = "underlay"
prefix = "192.168.50.0/24"
gateway = "192.168.50.1"
mtu = 1500
reserve_first = 5
```

`allow_insecure_discovery` is only for the mock BMC certificates. DPU agent
enrollment still uses NICo's CA and mTLS.

## Requirements

The host needs Linux/KVM, OVMF at `/usr/share/ovmf/OVMF.fd`, Packer 1.14 or
newer, Docker Buildx, a registry on host port 5000, MicroK8s, Multus, `jq`,
`make`, and roughly 20 GiB of available RAM. The NICo source tree is required
for its iPXE, mkosi qcow-imager profile, `bmc-mock`, and agent packaging files.
If that checkout has unpopulated vendor submodules, the artifact builder uses
a populated sibling `infra-controller` checkout, or the path named by
`NICO_LOCAL_PXE_VENDOR_SOURCE`, for the iPXE and mkosi tool trees only.
The qcow-imager is built in a short-lived privileged Docker container, matching
NICo's own documented PXE build model; the container mounts only the two source
trees read-only plus dedicated artifact/cache directories. Its prepared tool
image is cached locally as `nico-local-pxe-builder:nico-local` after the first
run.

Host network export and bridge creation require `sudo`/`CAP_NET_ADMIN`. On this
Ubuntu host, install the repository-built binary at the AppArmor-authorized
path once if needed:

```sh
just install-system
```

## Build, start, export, and attach

The one-command path builds missing simulator/agent containers, builds all VM
images through vmctl, builds the PXE artifact container, starts 12 VMs, exports
three bridges, attaches NICo, and performs the pre-provision checks:

```sh
VM_BIN=/usr/local/bin/vm \
  ./examples/nico-local/run.sh \
  /home/awrenn/Projects/infra-controller-dante-lab
```

The first run is intentionally substantial: it builds an Ubuntu DPU image,
iPXE, a qcow-imager UKI, and several containers. Finished artifacts are reused
where possible. The individual commands are:

```sh
./examples/nico-local/build-bmc-mock.sh /path/to/infra-controller
./examples/nico-local/build-dpu-agent.sh

export NICO_LOCAL_BMC_IMAGE=10.0.2.2:5000/nico/bmc-mock:nico-local
export NICO_LOCAL_DPU_AGENT_IMAGE=10.0.2.2:5000/nico/forge-dpu-agent:nico-local
/usr/local/bin/vm --state-dir .state build -t nico-local/dpu-os \
  examples/network-services/dpu
/usr/local/bin/vm --state-dir .state stack build -f examples/nico-local/vm.yaml

./examples/nico-local/build-pxe-artifacts.sh /path/to/infra-controller
/usr/local/bin/vm --state-dir .state stack up -f examples/nico-local/vm.yaml
VM_BIN=/usr/local/bin/vm ./examples/nico-local/export-networks.sh
sudo microk8s enable multus
./examples/nico-local/attach-nico.sh
VM_BIN=/usr/local/bin/vm ./examples/nico-local/verify.sh
```

The exported bridges are `nico-vm-admin`, `nico-vm-fabric`, and
`nico-vm-host`. Bridge CNI is used because a `host-device` NAD would consume an
exported veth for one pod instead of sharing the L2 with several NICo pods.

## Provision the three systems into NICo

NICo onboarding remains the real supported flow:

1. Authenticate as a provider administrator and select the registered site.
2. Store the site BMC rotation credential and host/DPU UEFI credentials.
3. Register one Expected Machine per host BMC, with its chassis serial and
   fallback DPU serial.
4. Let BMC DHCP and Site Explorer create and associate host/DPU hardware.
5. Recreate blank DPU targets once so OVMF obtains the now-authorized admin
   lease and enters the PXE flow with a fresh disk and one-shot boot state.
6. Wait for the flashed image to enroll and start its real `dpu-agent`.

The example automates steps 2 and 3 with disposable lab credentials. It never
reads a Kubernetes Secret. Put a provider bearer token in a mode-0600 temporary
file using the local Keycloak flow, then port-forward NICo REST:

```sh
chmod 600 /tmp/nico-provider-token
/snap/microk8s/current/kubectl --kubeconfig "$HOME/.kube/config" \
  -n nico-rest port-forward service/nico-rest-api 18388:8388
```

In another terminal:

```sh
NICO_REST_TOKEN_FILE=/tmp/nico-provider-token \
  ./examples/nico-local/provision.sh

VM_BIN=/usr/local/bin/vm \
  ./examples/nico-local/pxe-boot-dpus.sh

VM_BIN=/usr/local/bin/vm \
  ./examples/nico-local/verify-agents.sh
```

Use `NICO_REST_TOKEN_FILE=-` to pipe a bearer token through standard input
without writing it to disk. `provision.sh` is idempotent by BMC MAC. It
registers:

| System | Host BMC MAC | Chassis serial | Fallback DPU serial |
|---:|---|---|---|
| 1 | `02:00:00:01:00:04` | `020000010004` | `MT020000010003` |
| 2 | `02:00:00:02:00:04` | `020000020004` | `MT020000020003` |
| 3 | `02:00:00:03:00:04` | `020000030004` | `MT020000030003` |

`pxe-boot-dpus.sh` waits 90 seconds by default for BMC discovery and skips any
DPU that already finished installation. For only the remaining blank targets,
it uses a scoped stack teardown and the full stack manifest to recreate fresh
disks and re-arm OVMF's one-shot network boot; the other nine VMs, all networks,
and any already-installed DPU remain intact. Keep `NICO_LOCAL_BMC_IMAGE` and
`NICO_LOCAL_DPU_AGENT_IMAGE` exported as shown above. Set
`NICO_LOCAL_DISCOVERY_WAIT_SECONDS=0` when the inventory already exists.
`verify-agents.sh` waits up to 20 minutes and requires all three guests to have
an admin lease, an active adapter, an active real agent, and a machine ID from
the NICo-issued certificate.

Useful observation commands are:

```sh
nicocli expected-machine list
nicocli machine list
/snap/microk8s/current/kubectl --kubeconfig "$HOME/.kube/config" \
  logs -n nico-system deployment/nico-api -f | grep -iE 'explor|bmc|machine|dpu'
/usr/local/bin/vm --state-dir .state logs nico-local-dpu-1
```

If discovery reports missing factory credentials, the NICo installation must
seed the Generic AMI host factory credential (`root`/`factory_password`) and
the DPU factory credential (`root`/`0penBmc`) in its normal Vault paths. Those
are NICo installation prerequisites, not credentials this VM example injects.

## Cleanup

Cleanup removes the PXE artifact init container, restores NICo's ordinary pod
attachments, removes the NADs and all three host bridges, withdraws the three
exports, and destroys the 12 VMs:

```sh
VM_BIN=/usr/local/bin/vm ./examples/nico-local/down.sh
```

Multus and Expected Machines remain because they are cluster-level state. The
top-level PXE override and disabled initial-upgrade policy also remain in the
site ConfigMap so a later lab run is deterministic; remove them manually if
this local NICo installation is repurposed.
