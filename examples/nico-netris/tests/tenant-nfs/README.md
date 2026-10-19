<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Tenant NFS qualification

The new two-VPC flow uses `isolation.py`, invoked by `run-demo.py --tenant-flow`.
It requires the NFS route to use the assigned tenant prefix and a reachable DPU
gateway. VPC 1 must mount and write/fsync/read a fresh file. VPC 2 must fail both
the TCP 2049 probe and a fresh mount. Connection refusal is not accepted as
isolation, and admin-network routes fail qualification. Temporary mounts and
files are cleaned up. Host 1 is rechecked after the negative probe. The first
positive TCP probe allows forwarding to converge after attachment; subsequent
probes are immediate. A timeout during mount is inconclusive and fails the run.

## Original same-VPC acceptance

The procedure below records the original two-host, shared-VPC qualification.
Do not use its cross-host success expectation for the new isolated Host 2.

Run against the installed tenant OS after the configuration in
[the live deployment notes](../../live-deployment-notes.md). This does not build,
reconfigure switches, or allocate instances. It expects tenant addresses in
10.123.0.0/29, storage at 198.18.250.10, and the existing export /srv/nfs/vpc.
The export's qualification directory must belong to UID/GID 1000 with mode 0770.

From spark5, with the checkout available locally:

```sh
vm shell nico-netris-demo-host-1 -- sudo python3 - 1 write < examples/nico-netris/tests/tenant-nfs/qualify.py
vm shell nico-netris-demo-host-2 -- sudo python3 - 2 write < examples/nico-netris/tests/tenant-nfs/qualify.py
vm shell nico-netris-demo-host-1 -- sudo python3 - 1 read < examples/nico-netris/tests/tenant-nfs/qualify.py
vm shell nico-netris-demo-host-2 -- sudo python3 - 2 read < examples/nico-netris/tests/tenant-nfs/qualify.py
```

Each write replaces only qualification/host-N.dat, fsyncs it, and checks its
contents. The test verifies the tenant source route, TCP 2049, NFSv4.2 mount,
root-squash enforcement, and cross-host content hashes. It leaves the working
mount at /mnt/nico-netris-nfs-qualification. It is a functional check, not a
throughput benchmark. A hard NFS mount can wait if the server disappears.

The live acceptance also disabled each temporary admin interface (enp0s3)
while running write/read checks through vsock, restoring it afterward. Both
passed with admin links down. Admin attachment and metadata-route requirements
are documented in the example README; a normal default route through admin is
not proof of tenant fabric connectivity.
