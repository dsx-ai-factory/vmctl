<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# BMC guest shims

`vm-bmc-virsh` implements only the virsh command subset that `bmc-mock` uses
for target power state, lifecycle, boot-source override, and DPU configuration
media. It translates power commands to the vm daemon BMC protocol on host
AF_VSOCK CID 2, port 4051, and configuration-media commands to the daemon's
target-scoped media protocol on port 4052.

The domain argument is the fixed placeholder `power-target`. It is never sent
to the host. The vm daemon authenticates the calling guest by its kernel-
reported CID and resolves the only permitted target from the stack's durable
`power_target` binding.

Build the image payload with:

```sh
./library/bmc/shims/build-amd64.sh
./library/bmc/shims/build-arm64.sh
```

These commands are standalone developer builds. Library image builds use
`library/bmc/build-inputs.sh` to stage sources and pinned toolchain inputs inside
`build/inputs`. The image recipe compiles the shim with the pinned Go toolchain
inside the guest after cache lookup; it does not require host Go compilation.

The shim accepts `dumpxml --inactive` and `define` only for bmc-mock's bounded
disk/network boot-order sequence. A network-first definition arms durable
one-shot state on the bound target; a disk-first definition disarms it. The
daemon consumes the pending override only after a successful target launch.
The shim also exposes `boot-once-media power-target MEDIA_ID`,
`boot-once-network power-target`, `boot-selection power-target`, and
`boot-default power-target` as explicit BMC extensions. They select one exact
inserted medium, arm a one-shot network boot without a domain XML file, query
pending and reserved intent, and cancel pending selection over the
authenticated power vsock connection. See [BMC media boot once](../../../docs/bmc-media-boot-once.md)
for the protocol, recovery semantics, and firmware validation status.

For DPU configuration media, the shim accepts only bmc-mock's
`domblklist --details`, `attach-device`, and `detach-disk` forms for the fixed
`power-target`. It validates a read-only raw `ConfigCd` device at `sdc`, fetches
its HTTP(S) block image into a bounded temporary file, and composes daemon
`list`, `create`, `insert`, `eject`, and `destroy` operations. It still rejects
general libvirt inventory, other device forms, arbitrary disks, suspend,
resume, and NMI commands and never reports success for effects it cannot apply.
The media boot extensions do not map Redfish `Cd` or `UefiTarget` to an
arbitrary attachment.

`domblklist --details` reports the opaque identity as `vm-media://MEDIA_ID`.
Reinserting identical content (digest and size) retains the inserted volume and
its identity. Downloads finish before existing media is removed, so a failed
download cannot discard the attached provisioning medium.
