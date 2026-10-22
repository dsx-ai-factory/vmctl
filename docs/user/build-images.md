<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Build and reuse images

An image is a reusable base for machines. Building it once lets multiple stacks
use the same prepared operating system or service. Each machine has its own
writable disk on top of the image.

Run these commands from the core repository root.

## Build images declared by a stack

```sh
vm stack build -f examples/port-publish/vm.yaml
vm image list
```

The stack owns the build request. Its recipe path is resolved relative to the
stack file. Repeating the build reuses matching cached inputs.

## Build a reusable base image

The multi-machine getting-started lab uses a shared Ubuntu root:

```sh
vm image build \
  -t library/ubuntu-26.04-amd64:latest \
  library/roots/ubuntu-26.04-amd64/build
vm image layers library/ubuntu-26.04-amd64:latest
```

Builds automatically use KVM when the guest architecture matches the host and
`/dev/kvm` can be opened for reading and writing. Otherwise they use QEMU
software emulation (TCG). A failed KVM probe produces a warning and the build
continues with TCG.

The first command builds and tags the root image. The second shows its layers.
NAT and DHCP recipes can then build child layers from that root:

```sh
vm stack up --build -f examples/getting-started/stack.yaml
```

Managed parents must be built or acquired explicitly before their children.
vmctl does not recursively build or pull a missing parent. Follow
[Your first lab](../../GETTING_STARTED.md) for verification and use:

```sh
vm stack down -f examples/getting-started/stack.yaml
```

to remove that lab while retaining its built images.

## Reuse and transfer

Keep the build cache enabled for routine builds. Check the reported input or
missing-parent error before forcing a rebuild. Use the
[image transfer guide](../image-transfer.md) when another host needs the image.
The default OCI storage namespace is `nvcr.io/0494871591892252/devtech-core`.

See [image layering](../image-layering.md) for identity, sizing, retention,
and cache behavior.
