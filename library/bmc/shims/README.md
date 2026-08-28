<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# BMC guest shims

`vm-bmc-virsh` implements only the virsh command subset that `bmc-mock` uses
for target power state and lifecycle. It translates those commands to the
existing vm daemon BMC power protocol on host AF_VSOCK CID 2, port 4051.

The domain argument is the fixed placeholder `power-target`. It is never sent
to the host. The vm daemon authenticates the calling guest by its kernel-
reported CID and resolves the only permitted target from the stack's durable
`power_target` binding.

Build the image payload with:

```sh
./library/bmc/shims/build-amd64.sh
```

The image-owned `library/bmc/build-inputs.sh` hook runs this cross-compilation
on the host before shared orchestration starts the integration launcher.
Packer consumes the resulting binary as an input and does not require a Go
toolchain inside the launcher.

The shim deliberately rejects libvirt inventory, boot-order, virtual-media,
suspend, resume, and NMI commands. The current vm daemon guest protocol is a
power-only boundary and the shim must not report success for effects it cannot
apply.
