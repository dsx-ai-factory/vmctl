<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# RMS local switch-emulation stack

This example uses one reusable, source-built StratumSim image to run one
simulated switch appliance per VM. The device profile and identity are explicit
in [`vm.yaml`](vm.yaml); there is deliberately no separate factory manifest.

The initial stack fills the hardware gap that `nico-local` does not already
cover:

| VM | Stratum profile | BMC | NVOS |
| --- | --- | --- | --- |
| `rms-local-gb200-switch` | `gb200-nvl-switch-tray` | `10.90.1.11` | `10.90.2.11` |
| `rms-local-gb300-switch` | `gb300-nvl-switch-tray` | `10.90.1.12` | `10.90.2.12` |
| `rms-local-vr-switch` | `vera-rubin-nvl-switch-tray` | `10.90.1.13` | `10.90.2.13` |

Each VM has a real virtual NIC and configured MAC on both its BMC and NVOS
management networks. Each runs exactly one `stratumsim` process. StratumSim
provides Redfish, NVUE, SSH/SFTP, NMX-C, and gNMI directly; no RMS proxy or
separate NVOS repository is involved. Because both Redfish and NVUE normally
use TCP 443, the appliance uses stable non-privileged listener ports internally
and image-owned nftables rules preserve the hardware-facing ports on each VM
address: BMC 443 for Redfish, plus NVOS 443 for NVUE, 22 for SSH, 9370 for
NMX-C, and 9339 for gNMI.

## Source ownership and binary inventory

[`prepare-sources.sh`](prepare-sources.sh) owns source acquisition by delegating
to the pinned `sim-pods/sources.lock` workflow. It prepares only:

- `stratum`, used by the VM image build; and
- `rms_rebase`, used by the separate RMS container deployment.

Source acquisition is separate because it performs authenticated Git
operations. Packer never acquires the top-level product repositories and
receives no source credentials. [`stratumsim/Image.pkr.hcl`](stratumsim/Image.pkr.hcl)
uploads the already-materialized pinned Stratum tree and compiles both
application executables, `stratumsim` and `stratumsimctl`, with
`cargo build --locked`. Cargo may fetch registry and pinned Git dependencies
named by `Cargo.lock`; the inventory records that lockfile's digest.

Every image contains `/usr/share/rms-local/build-inventory.json`. It records the
source repository and revision, Cargo lock and Rust toolchain hashes, exact
build command, compiler versions, base image digest, installed application and
runtime-script checksums, and an OS package manifest checksum. First boot and
readiness verify that inventory before starting the appliance.

## Device configuration

The `env` section for each VM supplies its profile, hostname, serials, chassis
location, topology, BMC/NVOS addresses, and MACs through the normal vmctl
cloud-init environment. The generic image renders those values into
`/etc/rms-local/device.yaml` on first boot. Adding another switch means adding
another VM entry that reuses `rms-local/stratumsim`; it does not require another
image recipe.

Disposable lab credentials are:

- BMC Redfish: `root` / `0penBmc`
- NVOS: `nvosadmin` / `nvos-password`

## Build and start

After explicitly authorizing any required Git source operations:

```sh
./examples/rms-local/prepare-sources.sh
RMS_LOCAL_BUILD_IMAGE=1 ./examples/rms-local/run.sh
```

Set `RMS_LOCAL_BUILD_IMAGE=1` for the initial build or whenever the image recipe
or pinned Stratum source changes. A normal `run.sh` reuses the registered image
so subsequent factory starts are quick. It starts all three VMs, exports the
BMC and NVOS networks to `rms-vm-bmc` and `rms-vm-nvos`, and checks the
inventory plus every management protocol from inside each VM. Exporting the
networks and creating the host bridges requires `sudo`/`CAP_NET_ADMIN`.

RMS is built from the real `rms_rebase` source and deployed separately into the
local MicroK8s cluster:

```sh
sg microk8s -c './examples/rms-local/deploy-rms.sh'
sg microk8s -c './examples/rms-local/verify-rms.sh'
```

If the exact `127.0.0.1:5000/nico/rms:lab` image is already present in the
local registry, set `RMS_LOCAL_SKIP_BUILD=1` to reconcile Helm and networking
without rebuilding the container.

`deploy-rms.sh` attaches the RMS API Pod to both host-exported networks through
Multus at `10.90.1.200` and `10.90.2.200`. RMS therefore reaches the same BMC
and NVOS addresses a real control plane would; there is no application proxy.
Firmware artifacts use the chart's local `hostPath` storage mode. On a healthy
cluster RMS runs as the Helm-managed Deployment. If a long-lived single-node
MicroK8s has a stalled Deployment controller or scheduler, `attach-rms.sh`
detects that no managed Pod became runnable and creates a directly node-bound
fallback Pod from the Helm-rendered Pod template. The fallback still uses the
real RMS image, kubelet, Multus, ConfigMap, and Service; it only bypasses the two
stalled control-plane reconcilers.

Stop and remove only this stack with:

```sh
./examples/rms-local/down.sh
```
