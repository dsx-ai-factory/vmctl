<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Boot inserted BMC media once

A BMC can select one exact inserted, read-only virtual-media volume for its
target's next boot. It sends the selection over AF_VSOCK to host CID 2, port
4051, then sends a separate power-on or reset request. The daemon identifies
the BMC from the kernel-reported peer CID and its existing `power_target`
binding. The request accepts an opaque media ID, never a target ID, host path,
guest device name, or media-slot serial.

This is a runtime operation. It adds no stack YAML fields and does not change
the target's persistent boot policy. Media creation, insertion, and ejection
continue to use the virtual-media protocol on port 4052. Selecting media does
not make data-only media bootable: the uploaded block image must contain a
bootloader compatible with the target's architecture and firmware. A primary
disk is required.

Installer media should have filesystem labels and UUIDs distinct from the
primary OS. Duplicate identifiers can make a guest bootloader or root-device
lookup choose the wrong filesystem even when firmware selects the correct disk.

## BMC guest commands

The BMC image's `vm-bmc-virsh` shim provides explicit extensions for this
operation:

```sh
vm-bmc-virsh boot-once-media power-target MEDIA_ID
vm-bmc-virsh boot-selection power-target
vm-bmc-virsh reset power-target
```

For a powered-off target, use `start` instead of `reset`. To cancel the pending
selection without resetting, ejecting media, or changing a reserved restart:

```sh
vm-bmc-virsh boot-default power-target
```

The shim checks the response version and the exact selected media ID. An older
daemon rejects the new operation; an absent or mismatched acknowledgement is
an error. Existing `dumpxml`/`define` disk/network behavior remains available.
An older shim cannot represent a pending media selection as domain XML and
fails explicitly.

These extensions are BMC vsock operations. They do not change bmc-mock's
Redfish routes. Its existing `Cd`, `Hdd`, and `UefiTarget` overrides do not
identify this attachment. The modeled medium is a read-only virtio block
device; its opaque media ID is neither a CD drive identifier nor a UEFI device
path. A Redfish adapter must carry that identity explicitly, for example in
an OEM action, before it can expose this capability. The DPF proxy and
installer integration remain a separate follow-up.

## Vsock wire protocol

Each connection carries one JSON request, terminated by a newline, and one
JSON response. Select an already-inserted media ID:

```json
{"version":1,"operation":"set_boot_media","media_id":"MEDIA_ID"}
```

The successful response acknowledges the exact pending selection:

```json
{"version":1,"selection":{"pending":{"boot_device":"media","media_id":"MEDIA_ID"}}}
```

Query pending intent, a restart reservation, and the last media attempt:

```json
{"version":1,"operation":"boot_selection"}
```

An example response during a restart, with an independent network request
queued for a later boot:

```json
{"version":1,"selection":{"pending":{"boot_device":"network"},"reserved":{"boot_device":"media","media_id":"MEDIA_ID"}}}
```

`pending` and `reserved` report intent, not the device currently executing
firmware. `reserved` is present only while a restart is in progress. The
`disk` value means no positive override, preserving the older protocol's
meaning. After the media boot starts, the response also includes:

```json
{"attempt":{"media_id":"MEDIA_ID","state":"started"}}
```

Use the existing protocol to cancel pending intent or issue power operations:

```json
{"operation":"set_boot_device","boot_device":"disk"}
{"operation":"apply","action":"ForceRestart"}
```

Do not include `version` or `media_id` with legacy operations. Unsupported
versions, fields, and values fail explicitly. Errors use the existing
`{"error":"summary"}` response and disclose no host paths or ownership IDs.

## Reservation, replacement, and recovery

- Repeating the same pending media selection is idempotent. A conflicting
  pending media or network selection is rejected; cancel it explicitly with
  `set_boot_device: disk` before replacing it.
- Restart acceptance atomically moves pending intent into its own reservation.
  A later independent request remains pending for the following boot. Canceling
  pending intent does not cancel the reserved selection.
- Canceling an unstarted restart restores its selection if no newer pending
  selection exists. A newer pending media or network selection takes precedence.
- The daemon validates the exact ID, stored content digest, read-only access,
  and BMC/target ownership again at launch and at the execution gate. Ejection
  or replacement leaves stale intent visible and causes launch to fail. It does
  not silently choose another attachment.
- QEMU starts with CPUs paused and the selected volume at boot index 0. The
  daemon removes that volume's runtime boot index before resuming. Existing
  primary-disk priority, firmware settings, and other device priorities remain
  intact. Later guest resets regenerate the normal boot order while the media
  stays attached for configuration access.
- Immediately before sending QMP `cont`, the daemon atomically removes the
  selected pending/reserved intent and records an `uncertain` attempt tied to
  the runtime generation. A successful start acknowledgement changes it to
  `started`. Earlier failures retain the selection; a paused replacement that
  never crossed this gate can be removed and retried during recovery.
- A crash or failed acknowledgement at this boundary leaves the outcome
  `uncertain`, since storage and guest execution cannot commit atomically.
  Recovery preserves the locator and attempt for inspection and does not
  resume or replay it automatically. Inspect the target console, then use BMC
  `ForceOff` before explicitly selecting the same media again if another attempt
  is required. The uncertainty record survives cleanup and daemon restart.
- Successful consumption does not eject media. Re-arming the same media ID
  after consumption is an explicit new installation attempt. Application-level
  provisioning replay protection remains the BMC/installer's responsibility.

State schema 35 stores pending, reserved, and attempted media selections in a
separate table. Migration leaves existing disk/network state unchanged; older
clients/daemons must not open the upgraded store.

Background media cleanup respects the target's operation claim while an upload
is active and rechecks its state before removal. This prevents an in-progress
upload from being mistaken for an abandoned creation record.

## Validation status

Command, protocol, persistence, lifecycle, and recovery behavior have automated
regression coverage. The implementation follows the existing network-once
firmware snapshot approach; QEMU documents per-device priorities in its
[bootindex documentation](https://www.qemu.org/docs/master/system/bootindex.html).

On 2026-09-11 the live x86_64 BIOS test passed inside the required disposable
outer VM with nested KVM, QEMU 10.2.1, and SeaBIOS 1.17.0. A 4 GiB Ubuntu 24.04
marker medium was built and exported through `vm`, uploaded from the BMC over
vsock, and inserted read-only beside an Ubuntu 26.04 primary OS. The guest shim
selected its exact media ID and issued power operations over port 4051.

| Check | Observed result |
| --- | --- |
| Pending selection across daemon restart | Same media ID retained |
| Cold start | One installer marker, then the primary OS kernel and root disk |
| Two guest-initiated reboots | Marker count stayed at one |
| Explicit re-arm and BMC reset | Same medium emitted one new marker |
| Separate network-once request and reset | Request consumed, primary OS resumed, no installer marker |
| Attachment after every check | Same medium remained inserted and read-only |

The primary root was verified as `/dev/vda1`. The fixture still shared auxiliary
boot-partition labels with the primary OS, so guest mounts of `/boot` and
`/boot/efi` were ambiguous; this run establishes BIOS boot selection and primary
root recovery, not UEFI or auxiliary-filesystem behavior. The temporary test
VMs were removed after collecting console evidence.

Build, vet, feature tests, and recovery-instrumented tests passed.

Native ARM UEFI remains unvalidated and requires a suitable KVM environment.
Repeat the checks above there with unique filesystem identifiers before
considering the DPF installation
blocker resolved. Redfish/DPF integration remains separate.
