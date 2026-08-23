<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Port publishing

This focused single-machine lab builds one Ubuntu VM with nginx installed by
cloud-init and publishes guest TCP port 80 as `127.0.0.1:8888` on the host. The
VM uses the ordinary default flat L2 network; publishing is provided by its
separate QEMU egress NIC and does not assign or discover an address on that L2
network.

From the repository root:

```sh
just build
examples/port-publish/run.sh
```

The verification script curls the loopback listener and requires the exact
custom page body, `vm port publishing reached nginx`.

To inspect or remove the publication:

```sh
vm --state-dir .state publish list publish-nginx
vm --state-dir .state unpublish 8888/tcp
```

To remove the example stack, including its persistent publication:

```sh
vm --state-dir .state stack down -f examples/port-publish/vm.yaml
```
