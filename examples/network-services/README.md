<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Network-service images

This image-only stack groups four reusable lab-service build directories:
`dhcp-server`, `pxe-server`, `endpoint`, and `dpu`. Build all four into the
ordinary versioned image catalog with repository-local state:

```sh
just build
vm --state-dir .state stack build \
  -f examples/network-services/vm.yaml
```

The behavioral-DPU and NICo examples reference `network-services/endpoint`
and `network-services/dpu` as external images. Their run scripts build this
image stack before building and starting their own stacks.

Image metadata supplies architecture, CPU, memory, SSH, and probe defaults.
Network attachments and guest environment values remain explicit in each
consuming host-local stack. In a cross-host lab, each host needs the images it
runs; pairing a network does not merge or populate the local image catalogs.
