<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Standalone DPF lab

This example defines the ARM64 hardware and Kubernetes foundation for testing
DPF against vmctl's mock mlx5 device and the repository DPU OS. It has one
[stack file](vm.yaml), a [role image recipe](images/node/Image.pkr.hcl), and
explicit build references for the existing DPU and BMC images. No VM image is
captured from a running cluster. The topology does not reference another stack,
an operator's home directory, or a development-host registry route.

The checked-in workflow builds role images and bootstraps Kubernetes and the
DPF operator. DPU provisioning and upstream test execution require additional
integration described below. The [test results](test-configs/RESULTS.md)
cover a separately configured environment, not a fresh deployment of this stack.

## Topology

All twelve VMs run with native ARM64 KVM and host CPU passthrough. The
management and DPU Kubernetes clusters are separate. The DPU control plane
runs static pods without registering itself as a DPU worker.

| VM | Admin address | vCPU | RAM MiB | Image |
|---|---|---:|---:|---|
| dpf-infrastructure | 192.168.50.250 | 2 | 2048 | dpf/infrastructure |
| dpf-management | 192.168.50.10 | 8 | 8192 | dpf/management |
| dpf-dpu-cp | 192.168.50.11 | 2 | 2048 | dpf/control-plane |
| dpf-probe | 192.168.50.14 | 1 | 1024 | dpf/probe |
| dpf-host-1 / dpf-host-2 | .31 / .32 | 2 each | 2048 each | dpf/host |
| dpf-dpu-1 / dpf-dpu-2 | .21 / .22 | 4 each | 8192 each | dpf/dpu-os |
| dpf-dpu-bmc-1 / dpf-dpu-bmc-2 | .41 / .42 | 1 each | 768 each | dpf/bmc |
| dpf-host-bmc-1 / dpf-host-bmc-2 | .51 / .52 | 1 each | 768 each | dpf/bmc |

Total: 29 vCPUs and 36 GiB of configured guest RAM. Allow additional host RAM,
CPU, and disk space for image builds and the management services. Do not run a
second full copy beside an existing lab without checking available resources.

```mermaid
flowchart TB
  M[DPF management] --- A[Admin L2: 192.168.50.0/24]
  C[DPU control plane] --- A
  I[Infrastructure: DHCP / egress] --- A
  P[Network probe] --- A
  A --- B[Four BMC VMs]
  A --- H[Two host VMs]
  A --- D[Two repository DPU OS VMs]
  H --- N[One shared mock mlx5 per pair]
  N --- D
  D --- F[Two fabric L2 networks: MTU 9216]
  H -. observes host start/reset .-> W[One board power controller per pair]
  W -. ensures DPU power on .-> D
```

Each host's mlx5 PF is at `0000:08:00.0`. Its paired DPU has the primary and
secondary functions at `0000:03:00.0` and `.1`. Three isolated auxiliary NICs
per DPU preserve the existing repository OS boot-interface layout. The
`board_power` bindings use the existing `observe` and `ensure_on` grants.
Each BMC controls only its declared `power_target`.

The admin network uses MTU 1500. Management pods use `10.240.0.0/16` and
services use `10.97.0.0/16`; DPU pods use `10.244.0.0/16` and services use
`10.96.0.0/16`. Provisioning endpoints use the admin subnet.

## Image ownership

| Output | Packer recipe | Build inputs |
|---|---|---|
| dpf/infrastructure | images/node/Image.pkr.hcl | dpf_role=infrastructure |
| dpf/management | images/node/Image.pkr.hcl | dpf_role=management |
| dpf/control-plane | images/node/Image.pkr.hcl | dpf_role=control-plane |
| dpf/host | images/node/Image.pkr.hcl | dpf_role=host |
| dpf/probe | images/node/Image.pkr.hcl | dpf_role=probe |
| dpf/bmc | ../nico-local-dpf/bmc/Image.pkr.hcl | native library/bmc-arm64 parent |
| dpf/dpu-os | ../nico-local-dpf/dpu/Image.pkr.hcl | library/dpu, Scout, repository firmware helpers |

`build.sh` builds both Ubuntu parents, all five role images, the BMC parent
and child, the DPU parent and child, the ARM UEFI ROM, and both native device
packages. Shared DPU/BMC recipes stay in their owning directories rather than
being copied into a second OS implementation. Kubernetes and Helm are installed
in image recipes; cluster membership and certificates are generated after boot.
Helm runs inside the management VM, not on the development host.

The repository DPU OS includes its existing host OVS and provisioning helpers.
This example does not replace those packages, edit the DPU OS, or claim DPF
supplies every OVS component in a pod.

## Build and boot

Use an ARM64 Linux host with KVM, the installed `vm` matching the running user
daemon, Go, the repository's image-build dependencies, Python with PyYAML,
and the Rust/toolchain dependencies required by `library/nico/build-scout.sh`.
The entrypoints reject emulation and a client/daemon executable mismatch.

First provide a registry-accessible patched BMC container built with the
repository's BMC recipe. For example, publishing to the default namespace:

```sh
library/bmc/bmc-mock/build.sh \
  nvcr.io/0494871591892252/devtech-core/bmc-mock:dpf-lab
export BMC_MOCK_IMAGE=nvcr.io/0494871591892252/devtech-core/bmc-mock:dpf-lab
```

The BMC guests must be able to pull that reference. Provision private-registry
credentials through your normal credential workflow; no credentials are stored
in the topology. The build script above publishes an OCI artifact, so run it
only when you intend to publish. An existing compatible published image may
be used instead.

From the repository root:

```sh
examples/dpf/build.sh
examples/dpf/up.sh
examples/dpf/bootstrap.sh
```

`build.sh` invokes Packer through `vm build`. It never launches the underlying
hypervisor or disk tools directly. `up.sh` starts hardware; `bootstrap.sh`
configures DHCP/egress, initializes the two control planes, joins the two hosts,
and installs the pinned DPF operator and its prerequisites. DPU readiness is
owned by DPF, so VM-level DPU SSH readiness is deliberately not a stack-up gate.
This does not skip upstream DPF readiness assertions.

Bootstrap joins are reusable, and existing initialized clusters are not reset.
Re-run failed bootstrap steps after diagnosing the failure. Keep the explicit
`BMC_MOCK_IMAGE` environment setting for later stack operations.

## Provisioning integration

The bootstrap workflow does not yet provide the following components required
for DPU provisioning and upstream test execution:

- Build/package the repository DPU BFB and installer virtual-media template.
- Run the existing BMC proxy and registry/chart services on infrastructure,
  with locally generated TLS material and the correct DHCP neighbor identities.
- Register the static DPU cluster kubeconfig, configure the DPFOperatorConfig,
  and provision the BFB storage, BMC credentials, DPUDevices, DPUNodes,
  DPUFlavors, and DPUDeployments.
- Publish the mock-device-compatible DPU service chart and required CNI assets.
- Package the upstream e2e binary/configuration and the host BMC reboot handler.
- Validate fresh provisioning, service readiness, and the supported upstream
  tests before reporting test coverage for this topology.

## Validate a built role image

```sh
examples/dpf/tests/image-smoke.sh probe
examples/dpf/tests/image-smoke.sh management
```

Each check boots a separate native-KVM VM, checks guest tools and services, and
removes its temporary stack on success or failure. It does not touch the lab.

## Inspect and remove

```sh
vm stack -f examples/dpf/vm.yaml ps
vm shell dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf get nodes
vm shell dpf-management -- sudo kubectl --kubeconfig=/etc/kubernetes/admin.conf -n dpf-operator-system get pods
examples/dpf/down.sh --force
```

Cleanup targets only the `dpf` stack. Image build failures and guest bootstrap
logs are available through `vm` diagnostics and the guest journal.

See [validation](VALIDATION.md) for the verified scope of the build workflow,
[upstream test configurations](test-configs/README.md) for environment
requirements, and [test results](test-configs/RESULTS.md) for coverage and
limitations.
