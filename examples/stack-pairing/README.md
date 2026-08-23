<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Network-pairing stack

This minimal stack creates an ordinary managed network without requiring an
image or a running VM. Use the same file on two hosts when exercising the
offline `vm network pair offer`, `accept`, and `complete` exchange:

```sh
vm stack up -f examples/stack-pairing/vm.yaml
vm network pair offer --advertise HOST_A_IP:51820 fabric
```

The pair retains the selected network's isolated namespace. VMs attached to
`fabric` can be added later without changing the pair identity.
