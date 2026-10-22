<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Start with a private network lab

This lab connects an Ubuntu VM to a private network with DHCP and NAT. It is a
small way to see vmctl's networking model in action: the network is a layer-2
bridge, while ordinary NAT and DHCP VMs provide the services.

## Run the lab

Follow the [full Getting Started tutorial](../../../GETTING_STARTED.md) from
the Core repository root. It covers host setup, builds the reusable Ubuntu
image and service layers, starts the stack, and walks through validation.

The lab definition is [`examples/getting-started/stack.yaml`](../../../examples/getting-started/stack.yaml).
When you finish, stop the stack from the Core repository root:

```sh
vm stack down -f examples/getting-started/stack.yaml
```

For a smaller first step that does not require a multi-VM network, see [Your
first VM](../first-vm.md).
