<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Netris controller image

Provide one controller VM for switch inventory, fabric reconciliation, tenant
VPCs, and storage network membership. This is a single-node demonstration;
production HA is outside this image's acceptance scope.

## Contents and construction

Pin the Netris release and vendor installation bundle or supported repository
inputs with checksums. Select the base OS and architecture from that release's
supported single-node VM installation procedure. Do not assume the repository's
Ubuntu 26.04 root is supported. A matching reusable root image may be needed.

Package the controller and its documented runtime dependencies. Preserve the
vendor-supported database and Kubernetes deployment model; do not invent an
alternate container composition. Initial planning allowance: 8 vCPUs, 32 GiB
RAM, 100 GiB disk, subject to the selected release's actual requirements.

## Deployment and persistence

Attach a dedicated management NIC with reachability to both switches and the
integration workflow. Supply a stable hostname/address, TLS identity, license
material through `NETRIS_LICENSE_KEY`, and initial administrator enrollment at
deployment time. The root stack passes that environment reference to the VM;
`netris-license.service` applies and verifies it after bootstrap on each boot.
The image contains the helper and unit, never the license value. The deployment
runner can install those public files into older cached controllers without an
image rebuild; see the example README for the environment persistence contract.
Publish the administration interface only on host loopback for the local lab.
Keep controller database and identity state across stop/start; disposable image
build identities must not become runtime credentials.

Create inventory, site, IPAM, VPC, and storage attachment objects through supported
APIs after controller readiness. The image contains no tenant inventory, API
tokens, or switch enrollment secrets. Do not automatically install Netris agents
on NICo-owned DPUs: resolve networking ownership first.

## Readiness and acceptance

Require the documented controller health endpoint and healthy persistent backing
services. Validate authenticated API access separately after runtime enrollment.
Acceptance must enroll two switches, create/read/delete a disposable VPC through
the supported API, and preserve inventory and intended state after restart.

The disconnected bootstrap test verifies installation and authenticated API
access separately from licensing and switch control. The pinned public installer
is retained for switch enrollment; controller bootstrap installs cached Helm
charts. See [build results](../build-results.md) for earlier qualification results.
Remaining qualification inputs include single-node sizing, health/API contract,
and a supported method to interoperate with NICo-owned EVPN routes and VNIs.

References: [Netris architecture](https://docs.netris.io/en/latest/netris-architecture.html)
and [VPC semantics](https://docs.netris.io/en/latest/vpc.html).

## Build-time software cache

The 4.18 candidate caches K3s v1.31.14+k3s1 and its airgap bundle,
cert-manager v1.19.4, MariaDB Operator 25.10.4, the vendor-selected
`netris-controller-ha-0.15.0-alpha.5` chart, all rendered workload and
operator-created image dependencies, and Arista agent 4.18.0.003.
The chart metadata identifies appVersion `4.18.0-alpha.2`; backend images use
4.18.0 tags. The installer maps 4.18 to this HA chart, while its legacy non-HA
path still selects a 4.6 chart. The build rejects a mismatched chart version.

First boot installs the cached charts with the one-node settings in
`netris-controller/build/lab-values.yaml`, generating database and administrator
credentials inside the guest. This configuration is undergoing qualification;
it does not claim HA or a vendor-qualified single-node deployment.

Container copies resolve registry digests. Downloaded artifact checksums,
source image references, and resolved digests are recorded in
`cache/software-manifest.json`. The installer, controller chart, and Arista RPM
have fixed checksum pins. `cache/release.json` ties switch enrollment to the
cached controller and agent release. MariaDB's `docker-registry1` mirror returned
HTTP 429 on spark5; the cache downloads the matching official `docker.io/library/mariadb`
version and preserves the mirror name inside the archive so the chart can use it
offline. Other registry references are unchanged.

Only first-boot initialization and runtime switch enrollment need the components
running. Neither a live controller nor a live switch is needed to build this
image. The Arista RPM is transferred from the controller cache to the switch over
management SSH during enrollment.

Build on the deployment host (spark5) using an absolute recipe path and an absolute local installer
input path:

```sh
PKR_VAR_netris_installer_file=/path/to/pinned/netris-installer.sh \
  bash examples/nico-netris/build-image.sh nico-netris/netris-controller-4.18-candidate \
    examples/nico-netris/netris-controller/build
```

See the [disconnected first-boot test](../tests/netris-offline/README.md) and
[build results](../build-results.md) for qualification status. Runtime still
creates fresh cluster certificates, database state, and administrator credentials.

## Upgrade boundary

The current [vendor upgrade guide](https://docs.netris.io/en/latest/installation/controller-ha-upgrade.html)
describes an existing HA deployment and a vendor-provided upgrade bundle. It
does not establish a direct migration from this lab's old single-node 4.6 chart
to the 4.18 HA chart. Qualify a fresh candidate before replacing the live
controller; retain the existing controller state for rollback. An offline
bootstrap pass alone does not qualify database migration, license activation,
switch agent upgrades, or NICo EVPN interoperability.
