<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Publish a port

Port publishing makes a TCP service inside a VM reachable from the same host
at `127.0.0.1`. The machine must be running with `allow_egress: true`, and its
service must listen on a wildcard address or its egress interface.

## Publish an additional host port

Start [Your first VM](first-vm.md) and leave it running. Its nginx service
already listens on guest port 80. Add a second host listener on port 8889:

```sh
vm publish 8889:publish-nginx:80
vm publish list publish-nginx
curl --fail http://127.0.0.1:8889/
```

The argument order is **host port : machine name : guest port**. You should see
the same `vm port publishing reached nginx` page as on port 8888.

The listener is available only on host loopback. This does not expose the
service to other computers or add routing to the VM's private lab network.
Only TCP is supported.

## Remove the added listener

```sh
vm unpublish 8889/tcp
```

The original stack-managed listener on port 8888 remains. When finished with
the entire tutorial:

```sh
vm stack down -f examples/port-publish/vm.yaml
```

A publication is remembered across machine stops and starts. Removing the
stack removes its machine-owned publications.

For services that should be published every time a stack is created, declare
`publish` in the stack file. The complete syntax is in the
[port publishing reference](../port-publishing.md).
