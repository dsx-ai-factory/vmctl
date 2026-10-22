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
not wait for guest readiness. This power-on capability alone does not permit
stop or restart; RShim declares the additional capabilities described below.
Neither interface permits creating or selecting an arbitrary VM.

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
limited to 4 GiB per upload and 32 device-owned entries. Device and BMC media
share a 32 GiB catalog budget; BMC owner limits remain unchanged. Failed uploads
are removed, interrupted reservations are reconciled, and target destruction
removes its media. Successful execution consumes the one-time selection; it
does not assert guest readiness or installation success. Device code receives
no host pathname or hypervisor control channel.

## RShim architecture

The RShim PCI model runs as native code inside the host VM's QEMU process.
The stock `rshim` daemon runs inside that VM and accesses the emulated PCI
registers and FIFOs. The DPU is a separate VM. Its `chip` attachment is a catalog
binding, with no RShim PCI function or native worker inside the DPU VM.

```mermaid
flowchart TB
    subgraph host["Host VM's QEMU process"]
        guest["Guest: HostAgent / DMS and stock rshim daemon"]
        rshim["Native RShim PCI model and BFB adapter"]
        guest <-->|"PCI registers and FIFOs"| rshim
    end

    catalog[("Catalog: host/chip bindings and device capabilities")]
    vmd["vmd: check authority and run managed lifecycle operations"]
    bmc["BMC guest: virtual-media upload / insert / boot"]
    bmcapi["BMC adapter: authenticate power binding"]
    boot["Shared media service: import, verify, resolve read-only attachment"]
    intent["One media boot selection and managed execution / recovery"]
    media["Verified managed boot image on disk"]
    ownership[("Existing volumes catalog + immutable media metadata")]

    subgraph target["DPU VM's QEMU process"]
        runtime["QEMU runtime and ARM64 firmware"]
        uart["Serial UART"]
        os["Guest: installer or installed DPU OS"]
        disk[("Existing root disk")]
        runtime -->|"Boot"| os
        uart <-->|"ttyAMA0 / login"| os
        os -->|"Install"| disk
    end

    rshim <-->|"Scoped Chip handle over local IPC"| vmd
    catalog -.->|"Resolve and authorize target"| vmd
    vmd -->|"Power, reset and state"| runtime
    bmc --> bmcapi
    bmcapi --> boot
    vmd -->|"Authorized RShim upload"| boot
    boot --> intent
    intent -->|"Validate owner, reserve, boot once"| runtime
    vmd <-->|"Exclusive serial relay"| uart
    boot -->|"Verify and store uploaded image"| media
    boot -->|"Reserve and track media"| ownership
    media -->|"Read-only boot media"| runtime
```

The diagram shows the current control, boot and console implementation. TMFIFO
Ethernet uses the device packet service and a NIC on the DPU's matching network;
mlx5 carries the separate service-network traffic. Neither packet path mediates
power control or serial access.

### How the target is selected and controlled

1. The stack binds the same logical RShim device's `host` port to the host VM
   and its `chip` port to the DPU VM. The package declares `ControlPower()` and
   `ControlConsole()` on the chip port before `AttachChip()`; these declarations
   require no additional stack YAML fields or lifecycle grant strings.
2. The host attachment calls `d.VMD().Chip(ctx, "chip")`. The daemon resolves
   that local port through the catalog. Device code supplies a port name, not
   a VM name, host pathname or QMP connection.
3. For each operation, the daemon checks the installed capabilities, active
   stack, source runtime generation, exact target binding and revocation epoch.
   Power and boot operations acquire the normal stack and target operation
   claims, so they serialize with other managed lifecycle operations.
4. The normal machine lifecycle performs power-off, restart and boot. The
   handle remains usable while the target is off because it belongs to the
   catalog attachment, rather than a service running in the target guest.
   Stack stop/down revokes it; a later stack up does not revive an old handle.

This is the scope enforced by the managed device API. Native device libraries
remain trusted code running in QEMU's process.

On a boot upload, the RShim adapter checks BFB framing and CRCs, and packages its
ARM64 kernel, initramfs and configuration into an EFI boot image. After powering the
target off, it streams that image through `ChipBootController.BootMedia`. The
daemon checks the exact length and SHA-256, records ownership, and boots it
once through the shared boot-intent machinery. The guest installer writes the
existing root disk. A subsequent disk boot runs the installed DPU OS; accepting
the boot operation does not itself mean installation succeeded.

For debugging, `/dev/rshim0/console` in the host guest reaches the DPU's serial
UART through the emulated FIFO and daemon relay. With the DPU's serial login
service enabled, this provides interactive login without SSH or working guest
networking. The relay shares an exclusive lease with `vm machine console` and
closes when its authority or target runtime changes.

Implementation entry points: [RShim setup](../devices/rshim/main.go),
[daemon authorization](../internal/vmd/device.go),
[power operations](../internal/lifecycle/device_power.go),
[boot handoff](../internal/lifecycle/media_boot.go), and
[console relay](../internal/vmd/device_control.go).

### Networking changes outside this PR

The five requested DPF cases exercise provisioning, SR-IOV, Linux bridges and
service chains. The mlx5 fixes landed separately in
[PR #275](https://github.com/NVIDIA-dev/vmctl/pull/275). This branch inherits that
merge from `main` and adds no changes under `devices/mlx5`. The shared boot path
passed all five requested cases and serial recovery without networking; the
acceptance results are recorded in [the RShim README](../devices/rshim/README.md).

### Shared boot-media storage

Both BMC and RShim uploads use the existing `volumes` catalog for file identity,
path, size and the `creating` / `ready` / `deleting` lifecycle. The database
schema stays at version 50: this feature adds no tables, columns, indexes or
migrations, and it does not rewrite existing migration files.

BMC ownership remains in the existing `media_volumes` table, including its
foreign key to the BMC/target `power_bindings` row. Device ownership is immutable
file metadata in `<state>/volumes/<id>/media.json`: target, content hash, size,
device ID, chip port, binding ID and activation epoch. The volume's recorded
payload path, `<state>/volumes/<id>/media/disk.raw`, identifies this layout.
Missing or invalid metadata is an error; it cannot turn the image into an
ordinary writable data volume. Existing BMC images keep their storage layout.

The state service publishes and syncs metadata before committing the volume
reservation, under the existing state lock. Only then can upload bytes be read.
It enforces one device image per target and prevents removal of a referenced
owner in the same serialized state operations. Current device authority is
rechecked before readiness and immediately before boot. BMC media operations
cannot access device-owned images, and ordinary data-volume attachment and
removal cannot bypass these ownership checks.

The common volume service imports and hashes the bytes, checks exact length,
and records readiness only after durable storage. Device upload EOF is the
explicit commit marker. Shared quota accounting includes both owner types and
reserves capacity before reading content. The common media service reconciles
interrupted uploads and deletions under the target operation claim and removes
owned images before target destruction.

Deletion removes the payload before its catalog row, retaining metadata until
the row is gone. Reconciliation also removes metadata-only directories left by
an interruption before insertion or after deletion. It diagnoses an unexpected
uncatalogued payload rather than deleting unknown data. Consuming a one-time
boot selection leaves the backing image intact while QEMU can still use it.
Replacement requires a powered-off target and removes the previous device image
before accepting another.

Catalogs from earlier, unmerged revisions of this PR are not migrated. Tests of
this revision use schema-50 state; the existing newer-schema guard rejects those
draft catalogs. This compatibility choice does not change existing mainline
BMC data or boot selections.

### Shared media boot model and execution

BMC CD/media boot and RShim boot both use `BootOption{Source: "media"}` with
one `MediaBootSelection`. The selection snapshots the media ID, content hash,
size, and exactly one owner: a BMC identity or a device attachment identity.
There is no separate device boot selection or `internal/deviceboot` service.

The common media service imports bytes, resolves the selected volume, verifies
its content and returns a read-only runtime attachment. The machine lifecycle
uses that attachment for initial launch and paused-launch recovery. Before
execution, the same validation checks the saved content identity and current
owner authority. Both paths share boot-intent reservation, execution gating,
one-time consumption, and recovery of an already-running generation. QEMU
receives one selected volume ID and has no device-specific boot path.

The entry protocols keep their existing behavior. BMC requests authenticate via
their power binding and select inserted media; insert/eject and the stable BMC
slot serial remain unchanged. RShim converts its BFB to an EFI image and sends
a bounded upload through the authorized chip handle. Its media is attached for
that boot only, and current device binding and activation epoch are checked
again immediately before execution. A replacement upload requires the target
to be stopped and leaves BMC-owned media untouched.

Both protocols write the common `media` representation directly into the
existing boot-setting and boot-intent JSON fields. No conversion of earlier PR
drafts is included. Existing BMC, disk and network options remain unchanged.
Runtime volume ordering is preserved for paused-launch recovery. No stack YAML
fields change.
