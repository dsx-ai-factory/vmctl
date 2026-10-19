<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Trusted-host feasibility investigation

Investigated September 18, 2026 against the local example and its running
control plane. DPF supports trusted-host provisioning, including hosts that
are not Kubernetes workers. The existing NICo lab needs both NICo integration
work and additional virtual hardware behavior to exercise that path. This is
not currently a configuration-only change.

The most promising starting point for NICo's bare-metal lifecycle is DPF's
[non-Kubernetes host installation](https://networking-docs.nvidia.com/dpf/26.4.0/host-installation-for-non-kubernetes-environments).
It runs host-agent and DMS through systemd/containerd, with RShim and a
bootstrap kubeconfig. Joining every tenant host to the management Kubernetes
cluster is therefore an option, not a prerequisite for all trusted-host
deployments. This recommendation is an architectural inference, not a tested
NICo integration.

## Observed baseline

The installed client and daemon both resolve to `/usr/local/bin/vm`. Read-only
queries against `nico-local-dpf-nico` established:

| Item | Observed value |
|---|---|
| NICo image source version and revision | `cefabca687c50384d52161eea744349b947fb7ba` |
| DPF operator image | `nvcr.io/nvidia/doca/dpf-system:v26.4.0` |
| Install interface | `installViaRedfish: {skipDPUNodeDiscovery: true}` |
| DPU flavor | `carbide-dpu-flavor-98050349e02eda9d`, `dpuMode: zero-trust` |
| Management Kubernetes Nodes | One: `nico-control-plane`, Kubernetes v1.34.9 |
| DPU resources | Both reported phase `Ready` |

`Ready` here is a point-in-time observation of the existing zero-trust lab;
it does not establish complete example acceptance or trusted-host support.
Direct inspection of host 1 over `vm shell` failed because its vsock SSH
connection timed out. Host-side gaps below are established from image and
stack definitions, not a successful inventory of that running host.

No VMs were created or changed, no Kubernetes resources were mutated, and
no Git operations or hardware-gated secret access were performed. This
investigation did not run a trusted-host installation or functional tests.

## Required changes

| Area | Existing example | Trusted-host work |
|---|---|---|
| Host runtime | Empty host disks boot through NICo; the tenant OS recipe installs networking utilities and FRR | Supply a provisioning-capable host OS with host-agent, DMS, RShim, containerd, and authenticated management API access before DPU installation is required |
| Provisioning ownership | NICo creates DPUDevice/DPUNode resources and tracks names derived from machine identifiers | Reconcile NICo identities with resources discovered by the native host agent; choose one owner for registration and preserve NICo lifecycle tracking |
| DPF configuration | Redfish installation and zero-trust BF3 flavor | Host-agent installation and a trusted DPU flavor, with matching firmware, networking, and reboot behavior |
| Host hardware | Virtio networking; hardware accommodations primarily live in the DPU image | Host-visible BlueField PCI identity/VPD, PF/VF relationships, RShim behavior, DMS operations, and real connectivity to the paired DPU |
| Installation media | Custom lab BFB containing a raw-disk archive, consumed by the example installer | Establish a supported host-driven installation path; the custom archive cannot be assumed compatible with native DMS/RShim BFB installation |
| Management networking | DPU management and kubelet address use `oob_net0`; NICo intercept inventory includes VF0 | Reserve VF0 for DPF communication, supply host `br-dpu` and DPU `br-comm-ch`, and reconcile addressing, routing, HBN, service chains, and tenant VF allocation |
| Lifecycle validation | Redfish/media/power and existing tenant workflows | Test native host-agent discovery, install, reboot, reinstallation, NICo adoption, host reprovisioning, and tenant traffic |

### NICo integration is a separate dependency

The pinned NICo source inside `/opt/nico` was inspected directly:

- [BF3 flavor generation](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/crates/dpf/src/flavor.rs#L703)
  sets `DpuFlavorDpuMode::ZeroTrust`. The initialization configuration exposes
  a flavor naming base, but its SDK generates the flavor spec and hash-derived
  name; a different name does not select a trusted flavor.
- [SDK registration](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/crates/dpf/src/sdk.rs#L454)
  uses `node-{node_id}` and `device-{device_id}`. DPF v26.4.0's
  [native host agent](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/nodemanager/nodemanager.go)
  instead uses the Kubernetes Node name or hostname, and lowercased device
  serial numbers. It also writes installation-interface and device status.
  Simply starting that agent would not make NICo adopt its differently named
  resources.
- NICo's [machine handler](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/crates/machine-controller/src/handler/dpf.rs#L171)
  explicitly creates and registers devices and their host node. Integration
  must cover this flow, subsequent status lookup, deletion, and reprovisioning.
  External reboot is already represented in NICo, so it is a candidate for
  reuse after verifying the host-agent reboot/acknowledgment contract.

The [example contract](README.md#ownership-and-boot-flow) runs unchanged NICo
and DPF source, with only the listed BMC patches. Full NICo trusted-host
support therefore needs an upstream implementation or an explicit revision
of that contract. Hardware shims must not synthesize successful controller
status or conceal the identity mismatch.

### Configuration alone is insufficient

For the installed DPF **v26.4.0**, the relevant existing DPF API fields are:

```yaml
# DPFOperatorConfig.spec fragment, not a complete deployment
provisioningController:
  installInterface:
    installViaHostAgent: {}
```

```yaml
# DPUFlavor.spec fragment, not a complete flavor
dpuMode: dpu
```

`host-trusted` is not the DPUFlavor mode value. DPF v26.4.0 also does not
have the newer `DPFOperatorConfig.spec.deploymentMode` field. Use the API for
the installed version; do not copy a newer deployment-mode example blindly.
The [pinned NICo operator template](https://github.com/NVIDIA/infra-controller/blob/cefabca687c50384d52161eea744349b947fb7ba/helm-prereqs/operators/dpf/dpfoperatorconfig.yaml.tmpl)
explicitly documents this version distinction.

For the non-Kubernetes path, `dpuDetector.disable: true` can remain. The
Kubernetes-worker variant needs native node detection and host-agent pod
deployment. The local [flavor preparation](../../library/nico/lab/build/configure-static-dpf.sh)
currently selects only zero-trust BF3 flavors; it also needs deliberate
adaptation. These are DPF resource considerations, not proposed changes to
the vm stack schema.

### The hardware and network boundary

The native host agent
[discovers PCI devices and reads VPD serial numbers](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/util/pci.go),
queries firmware mode through DMS, and inspects `/dev/rshim*/misc`. Its
[installer](https://github.com/NVIDIA/doca-platform/blob/v26.4.0/internal/provisioning/hostagent/phase/install/install.go)
downloads the BFB and generated configuration, calls `dmsc os install` and
`dmsc os activate`, then waits for the actual DPF DPU agent to start. Existing
DPU-side `mlxconfig`/`mlxprivhost` shims do not provide these host interfaces.
The [custom lab BFB](../../internal/installermedia/bfb.go) follows a separate
raw-disk installation contract.

A virtual solution needs either a compatible hardware emulator or a scoped
hardware model that preserves these native interfaces and makes installation
and reset operations affect the paired DPU. Feasibility of running unchanged
DMS against such a model is still unproven. Replacing DMS or faking its success
would change what the test demonstrates.

The historical SimX experiment (formerly documented in `simx/README.md`, which
is no longer in this checkout) was relevant, but its runtime integration and
functional compatibility remained unverified. PCI enumeration
alone would not establish RShim, BFB installation, reset, or VF connectivity.
Any vm runtime integration must use the disposable outer-VM workflow; all
launches remain through `vm`. A required stack schema change would need a
separate exact proposal before implementation.

DPF's [host-trusted HBN guide](https://networking-docs.nvidia.com/dpf/26.4.0/host-based-networking)
reserves VF0 for provisioning. The current
[NICo intercept inventory](../../library/nico/control-plane/build/prepare-core-values.py)
includes VF0 among fourteen tenant-side VF endpoints. The trusted profile
must remove that ownership conflict and supply the management connection
before HBN or tenant networking becomes a bootstrap dependency. The
[kubelet address helper](dpu/build/configure-kubelet-node-ip.sh) currently defaults
to `oob_net0`; its selection and all related readiness checks need review.

Host boot ordering also needs an explicit design: the host must run its
provisioning agent before the DPU is provisioned. Installing that agent only
in the final tenant image may create a lifecycle dependency cycle. A
provisioning OS, subsequent tenant handoff, and management-agent availability
during DPU upgrades must be accounted for. Real hardware removes the virtual
device problem but does not resolve these NICo lifecycle questions.

## Recommended implementation gates

1. **Prove one standalone trusted-host pair.** Use a fresh DPF fixture and
   the non-Kubernetes host-agent path. First establish native discovery,
   RShim/DMS access, and paired-host/DPU identity. Real BlueField hardware is
   the clearest baseline; a virtual run needs the hardware contract above.
2. **Prove installation and management connectivity.** Have the unchanged
   host agent install the selected image/configuration, observe the actual
   DPU agent start and join, and verify communication through the reserved
   management VF. Require failure to remain visible if installation fails.
3. **Add NICo support.** Resolve resource ownership/names, flavor generation,
   provisioning-OS boot order, external reboot acknowledgment, deletion, and
   reprovisioning. Add regression coverage in the owning NICo components.
4. **Integrate HBN and the example.** Reconcile VF numbering, retain native
   service-chain ownership, then test two-host tenant traffic and isolation,
   host/DPU restart, DPU reinstallation, and host release/reallocation.

The first go/no-go decision is whether unchanged host-agent/DMS can discover
and install a DPU through the chosen hardware backend. Resolve that before
investing in a full trusted-host variant of the ten-VM example. No reliable
implementation estimate is available until that boundary is proven.
