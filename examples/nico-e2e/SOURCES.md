# NICo lab sources

Versions were reviewed on 2026-08-16. Exact runtime pins are recorded in
`versions.env`, the site values, and the tower image template. Base-image
checksums remain in the Packer templates under `examples/kubernetes-3-node`
and `tower/`.

## NVIDIA Infra Controller

- Repository: `https://github.com/NVIDIA/infra-controller`
- Revision: `0838a985c3c4bcd2c38471ff85812f36882968ce`
- Quick start: `docs/quick-start-guide.md` at the pinned revision
- Deployment mode: NICo Core and REST with DPF and Flow skipped; the exact
  pinned `forge-dpu-agent` runs in both DPU VMs. Expected Machines use REST,
  BMC discovery uses NICo DHCP and Site Explorer, and DPU registration uses
  `DiscoverMachine`.

At this revision, the production VPC path is FNN/HBN. The checked-in
`dev/k8s/dpf-sim-controller` simulates DPF provisioning status transitions; its
own README explicitly says that it does not flash a BFB,
boot an ARM OS, or join a DPU cluster. It does not supply a dataplane. The lab
therefore does not claim DPF or BlueField fidelity. The lab exercises the real
DPU-agent and its NVUE REST contract, while an explicitly behavioral service
implements the unavailable HBN/hardware boundary with OVS. Separate BMC VMs
run the pinned source tree's standalone `crates/bmc-mock` binary in explicit
host and DPU modes; machine-a-tron is neither built nor deployed.

The pinned quick start requires three schedulable Kubernetes nodes, Kubernetes
1.30 or newer, IPv4 forwarding and bridge netfilter, registry/DNS connectivity,
and Helm/Helmfile deployment tooling. Those tools and the exact source revision
are baked into `nico-tower`; they are not used for host-side deployment. The
host-local image helper builds the pinned Core, REST, DPU-agent, and Redfish
BMC simulator images; Helm and NICo API orchestration remain in the tower VM.

## K3s and Ubuntu

The control plane uses dedicated `gateway` and `site-controller` templates with
the same Ubuntu image URL and checksum and the same K3s
`v1.36.3+k3s1` binary checksum, and pinned K3s installer checksum recorded in
`examples/kubernetes-3-node/SOURCES.md`, but provisions a 40 GiB disk for the
NICo runtime and prerequisite images. Guest first-boot services configure the
gateway and form K3s without host-side shell orchestration.

## Deployment tools

- Helm `v3.21.0`, Linux amd64 archive SHA-256
  `0093eb572e3d2380f094df162ddb525e219249de88957afe24cfbb19632acd36`
- Helmfile `v1.7.3`, Linux amd64 archive SHA-256
  `23d7df593f704ab1709b3020c8c8083b1517c9e780b5010e756a7d36bd901552`
- CNCF Distribution Registry 2 manifest-list digest
  `sha256:a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373`
- dockurr/chrony 4.8 multi-platform manifest digest
  `sha256:9ee7c0c9ba91d65c4fe9b9b45577a3c1470a887656cafec0b605b96c7b433d0a`

The binaries are downloaded and checksum-verified by
`tower/Image.pkr.hcl`; they are installed only in the tower image, not in the
generic K3s image or on the host. The tower also uses the pinned K3s binary as
its `kubectl` client. The pinned chrony image supplies the live NTP endpoint
advertised by the lab's NICo DHCP service.
