<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# BMC guest shims

`vm-bmc-virsh` implements only the virsh command subset that `bmc-mock` uses
for target power state, lifecycle, and boot-source override. It translates
those commands to the vm daemon BMC protocol on host AF_VSOCK CID 2, port
4051.

For the NICo DPF hardware model, the shim also accepts bmc-mock's single
bounded `firmware-update` callback for the DPU OS inventory target. It validates
the configured BFB registry, downloads only the existing DPF `bf.cfg`, builds a
checksummed `NICO_DPF` FAT medium locally, and uses the authenticated vm daemon
media protocol on port 4052 to replace and insert media for the same bound
target. It then selects disk boot and restarts that target through port 4051.
No target identity or host media path crosses either protocol.

The domain argument is the fixed placeholder `power-target`. It is never sent
to the host. The vm daemon authenticates the calling guest by its kernel-
reported CID and resolves the only permitted target from the stack's durable
`power_target` binding.

Build the image payload with:

```sh
./library/bmc/shims/build-amd64.sh
./library/bmc/shims/build-arm64.sh
```

The image-owned `library/bmc/build-inputs.sh` hook runs the selected cross-compilation
on the host before shared orchestration starts the integration launcher.
Packer consumes the resulting binary as an input and does not require a Go
toolchain inside the launcher.

The shim accepts `dumpxml --inactive` and `define` only for bmc-mock's bounded
disk/network boot-order sequence. A network-first definition arms durable
one-shot state on the bound target; a disk-first definition disarms it. The
daemon consumes the pending override only after a successful target launch.
The shim also exposes `boot-once-media power-target MEDIA_ID`,
`boot-selection power-target`, and `boot-default power-target` as explicit
BMC extensions. They select one exact inserted medium, query pending and
reserved intent, and cancel pending selection over the authenticated power
vsock connection. See [BMC media boot once](../../../docs/bmc-media-boot-once.md)
for the protocol, recovery semantics, and firmware validation status.

The shim still rejects general libvirt inventory, direct virsh virtual-media commands,
suspend, resume, and NMI commands and never reports success for effects it
cannot apply. The media extensions do not map Redfish `Cd` or `UefiTarget`
to an arbitrary attachment.
