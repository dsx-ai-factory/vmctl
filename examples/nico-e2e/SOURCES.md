# NICo lab sources

Versions were reviewed on 2026-08-14. Exact runtime pins are recorded in
`versions.env` and the tower image template. Base-image checksums remain in the
Packer templates under `examples/kubernetes-3-node` and `tower/`.

## NVIDIA Infra Controller

- Repository: `https://github.com/NVIDIA/infra-controller`
- Revision: `0838a985c3c4bcd2c38471ff85812f36882968ce`
- Quick start: `docs/quick-start-guide.md` at the pinned revision
- Initial deployment mode: NICo Core with DPF skipped until the DPU simulation
  tier is implemented and accepted

The pinned quick start requires three schedulable Kubernetes nodes, Kubernetes
1.30 or newer, IPv4 forwarding and bridge netfilter, registry/DNS connectivity,
and Helm/Helmfile deployment tooling. Those tools and the exact source revision
are baked into `nico-tower`; they are not installed into the generic K3s image
or run from the host.

## K3s and Ubuntu

The control plane reuses `examples/kubernetes-3-node/gateway`. Its dedicated
`site-controller` template uses the same Ubuntu image URL and checksum, K3s
`v1.36.3+k3s1` binary checksum, and pinned K3s installer checksum recorded in
`examples/kubernetes-3-node/SOURCES.md`, but provisions a 40 GiB disk for the
NICo runtime and prerequisite images.

## Deployment tools

- Helm `v3.21.0`, Linux amd64 archive SHA-256
  `0093eb572e3d2380f094df162ddb525e219249de88957afe24cfbb19632acd36`
- Helmfile `v1.7.3`, Linux amd64 archive SHA-256
  `23d7df593f704ab1709b3020c8c8083b1517c9e780b5010e756a7d36bd901552`
- CNCF Distribution Registry 2 manifest-list digest
  `sha256:a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373`

The binaries are downloaded and checksum-verified by
`tower/Image.pkr.hcl`; they are installed only in the tower image, not in the
generic K3s image or on the host. The tower also uses the pinned K3s binary as
its `kubectl` client.
