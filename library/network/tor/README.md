<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# ToR capability images

`library/tor-arm64:latest` and `library/tor-amd64:latest` install stock Ubuntu
FRRouting, iproute2 and jq on the corresponding Ubuntu 26.04 library root.
FRR (including bgpd) is enabled, IPv4/IPv6 forwarding is persistent, and strict
reverse-path filtering is disabled for routed fabrics. The defaults are
2 vCPUs, 2 GiB RAM and an 8 GiB disk. Builds use native KVM and host CPU.

The library image has **no site topology**: no BGP ASN, neighbors, interface
names, addresses, tenant VRFs, VNIs, DHCP server or NAT policy. A derived image
owns those choices through normal FRR/network configuration. Root-image
managed SSH identity installation is inherited unchanged. Readiness means the
FRR service is running and responds; it does not claim a fabric peer exists.

On an ARM64 host with the matching installed `vm` client and cached Ubuntu root:

```sh
vm image build -t library/tor-arm64:latest library/network/tor/arm64/build
```

Use `amd64` on an x86-64 build host. Build explicitly in parent-first order.
Changing a parent source does not make a child rebuild that parent: rebuild
the parent manually, then its child. Do not change core/builder cache semantics.

The NICo example derives `nico-local-dpf/fabric:latest` from the appropriate
ToR image and bakes its own BGP configuration and MAC-based uplink setup into
that child. The generic parent installs the packages; the example does not
install FRR again. No upstream source is patched.

Each architecture owns a `tests/boots` acceptance case registered in
`library/catalog.yaml`. It checks the parent-layer count, package/service
availability, persistent forwarding settings, absence of site configuration,
and FRR service restart. Networking acceptance belongs to the consuming example.

The ARM64 parent and the NICo-derived child passed boot and VM stop/start
checks on Spark on September 9, 2026. The AMD64 recipe and acceptance case are
present, but native AMD64 VM acceptance has not been run in this work.
