<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Device host events and chip power

`vmd` owns VM lifecycle observation and chip power. Native device code owns the
host-to-chip policy. The worker lives with its host attachment; the chip handle
refers to a catalog attachment and works while the chip VM is off.

## Device API

```go
chip, err := vmd.Chip(ctx, "chip")
if err != nil {
    return err
}
return vmd.WatchHost(ctx, func(ctx context.Context, event device.HostEvent) error {
    return chip.EnsureOn(ctx)
})
```

`WatchHost` invokes the callback once with `HostPowerOn` when the host attachment
activates, then with `HostReset` on actual VM system reset. Callbacks run serially
on the caller's worker. The method blocks until cancellation or failure and
returns callback errors. The device starts that worker from `OnAttach` and
cancels and joins it from `OnClose`; PCI callbacks never perform daemon I/O.

`Chip` returns the power capability for the named local port. `EnsureOn(ctx)`
starts a stopped chip using its existing configuration, leaves running and
paused chips unchanged, and returns when the power operation completes. It does
not wait for guest readiness. Devices cannot use this handle to stop, restart,
create, or select an arbitrary VM.

The policy reacts to host activation and system reset. A deliberate chip
shutdown remains in effect until the next such event. Kexec, boot-ID changes,
PCI function/bus reset, peer reconnect and pause/resume do not synthesize host
reset events.

## Ownership and lifetime

The native runtime connects to the daemon's existing authenticated local socket.
Private launch data identifies the catalog, logical device, port and source VM
runtime generation. Device authors see only callbacks, a scoped chip handle,
contexts and errors.

`vmd` connects a dedicated QMP observer before a new host VM starts its CPUs.
It queues RESET notifications to attachment workers. Cold host starts create new
native attachments; normal VM exits use the existing lifecycle machinery. There
is no device discovery loop, additional device listener, event journal, request
journal, or device-author-visible activation/request identity.

A chip port declares `{"chip": true}` in the native manifest, generated with
`Setup.AttachChip()`. It contributes a daemon-owned power endpoint without a PCI
function, peer connection, native library instance, or PCI slot in the chip VM.
The prototype's host port remains a minimal PCI function whose BAR reads return
zero and writes do nothing. Existing native devices can use the same VMD API.

Power requests use the existing stack and machine operation claims. The daemon
rechecks source generation and attachment authority under those claims, and the
lifecycle engine checks target power state and conflicting management operations.
Disconnect cancels pending work. Stack stop/down revoke authority before touching
machines; stale handles remain revoked after a later stack up. The database
persists only grants and this revocation epoch, not observations or operations.

Stopping a selected subset through stack stop also revokes the stack's device
power authority. Restart the host attachment and run stack up to reactivate it.
An ordinary machine shutdown of the chip leaves the host policy available for
the next host system reset.

A callback, QMP, or daemon connection failure ends the policy worker and is
reported once in the host's QEMU log. Event queues are bounded and fail explicitly
on overflow. There is no automatic reconnect or replay: restart the host runtime
to establish a new policy worker after daemon restart or connection failure.
Native code remains trusted, not sandboxed.

## Approved stack shape

```yaml
version: "0.5"
name: board
devices:
  power:
    build: ./devices/power_reset_controller
vms:
  host:
    image: host-image
    devices:
      board_power:
        source: power
        port: host
        lifecycle: [observe]
  dpu:
    image: dpu-image
    devices:
      board_power:
        source: power
        port: chip
        lifecycle: [ensure_on]
```

The optional `vms.<vm>.devices.<binding>.lifecycle` field retains its approved
shape: a list containing unique `observe` and `ensure_on` grants. Omission
grants none. Unknown or duplicate grants are rejected. `observe` grants host
observation; `ensure_on` grants power-on of that attached VM. The installed
RShim package declares its chip's power and console capabilities in device
metadata. Existing packages acquire no new authority. Its chip binding is:

```yaml
devices:
  board:
    source: rshim
    port: chip
```

`ChipPower` remains compatible; handles supporting the new operations implement
`device.ChipControl`. Every operation checks its explicit grant or declared
device capability, as described below. A console lease is
shared with `vm machine console`, ends on cancellation or runtime replacement, and is
revalidated while connected. Reopening never replays input. State polling reports
real runtime observations; a serial disconnect alone is not a power-off event.

All controlled ports
must be bound within the same stack and catalog. Cross-catalog peer pairing does
not confer power authority.

Existing stack files and CLI commands are unchanged. Schema 44 adds empty grants
and disabled authority for existing bindings. This unmerged migration replaces
the earlier PR implementation; no development-host database was migrated.

This is eventual power coordination. PCI enumeration does not wait for the chip
OS. Physical rails, PERST# timing and firmware reset preparation remain separate
device-model work.

## Device-declared power and console ownership

A device that owns its chip's power lifecycle calls `ControlPower()` before
`AttachChip()`. The manifest records `power_control: true` on that chip port.
This exposes managed power-on, power-off, reset and power observation without
adding YAML lifecycle grant strings. `ChipPowerController.PowerOff` removes
power through the normal machine lifecycle; `EnsureOn` and `Reset` use the
same scoped handle. Boot handoff belongs to this power ownership boundary.

`ControlConsole()` independently declares serial access and records
`console_control: true` on the chip port. It grants no power operations.
RShim declares both capabilities. Neither declaration adds stack YAML fields
or lifecycle grant values.

Existing packages that only call `AttachChip()` keep their explicit grants and
receive no new authority. A PCI port cannot declare either capability. The daemon checks the installed descriptor,
live source runtime, exact target binding and stack epoch on each operation;
stack teardown revokes both declared capabilities as well as explicit grants.

`ChipBootController.BootMedia` accepts a bounded reader with an exact size and
SHA-256 declaration after `PowerOff` completes. The daemon owns the uploaded
media, binds it to the device/port/binding/epoch/target, and verifies the content
before selecting one-time boot. The target operation claim covers upload and
boot acceptance; authority is checked again at the execution gate. Media is
limited to 4 GiB per upload, 32 entries and 32 GiB per catalog. Failed uploads
are removed, interrupted reservations are reconciled, and target destruction
removes its media. Successful execution consumes the one-time selection; it
does not assert guest readiness or installation success. Device code receives
no host pathname or hypervisor control channel.
