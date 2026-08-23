<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Ubuntu worker image

This example builds `ubuntu/worker`, a minimal reusable lab workload image with
a `vm` user, two CPUs, 2 GiB of memory, and SSH access over the host-to-guest
vsock transport.

Build the repository commands and image with repository-local state:

```sh
just build
vm --state-dir .state build \
  -t ubuntu/worker examples/ubuntu-worker
```

Run a worker on an existing network:

```sh
vm --state-dir .state run \
  --name ubuntu-worker --network default ubuntu/worker
```
