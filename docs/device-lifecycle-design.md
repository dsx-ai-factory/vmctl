<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Device lifecycle capability and controller integration

Status: implemented for locally built logical devices. The author approved the
stack shape below. Native PCI devices keep ABI 2 and their existing in-process
callbacks. Lifecycle capabilities are supplied by the separate
`pkg/device/controller` worker SDK.

## Initial policy

Observe a host machine's power-on and system-reset events, regardless of whether
the triggering reset was requested by the guest or management. For each event,
ensure the chip is powered on without restarting it. Reconcile once on
controller activation if the host is already powered on. Do not continuously
undo chip shutdowns. Hardware reset and power remain distinct signals even
though this policy responds to both by requesting ensure-on.

Guest kernel changes such as kexec do not synthesize a system reset. An actual
reset performed by a driver must be modeled at its real scope; resetting a PCI
function does not automatically reset the entire chip or host.

## Capability contract

- `MachineObserver` identifies exactly one immutable attachment and supplies
  an initial snapshot plus lifecycle observation through `LifecycleStream`.
- `PowerControl` grants only ensure-on for one attached machine. Observation
  and control are granted independently. No capability accepts VM names,
  selects arbitrary targets, or creates missing machines.
- `PowerOperation.Wait` distinguishes successful completion from acceptance.
  Powered on includes a paused VM; ensure-on must neither restart nor unpause
  that VM. Guest readiness is separate.
- Event revisions are stable for an attachment across replay, transport
  reconnection, and VM runtime replacement. Providers must expose gaps as
  errors and establish the initial snapshot atomically with observation.
- Request identities are scoped to the controller and target attachment.
  Replaying a completed operation returns its original outcome, including
  after a later deliberate chip shutdown. Each new controller activation has
  a distinct reconciliation identity; reconnecting a stream is not a new
  activation.

The controller runs asynchronously and returns failures without logging them.
Its owning runtime handles each terminal failure once and owns retry policy.
Revocation must unblock observations and cancel pending operations; the machine
lifecycle boundary must reject stale authority before starting a VM.

## Runtime integration

The daemon supervises one controller executable per active logical device,
independently of either guest. It passes scoped capabilities over an inherited
Unix socket. Controller code runs as trusted device code under the daemon's
user; the capability API is not an operating-system sandbox.

Authorized observation uses a dedicated QMP connection. On a new QEMU runtime,
observation connects while guest CPUs are paused, before execution begins.
QMP RESET produces a system-reset event; STOP/RESUME describe pause/resume.
Guest boot IDs and peer connection changes are not reset inputs. An unexpected
QMP disconnection terminates observation rather than inventing a transition.
Normal process exits are reconciled through the existing runtime machinery.

The state database persists grants, event revisions, activation authority, and
power-operation outcomes. Duplicate request IDs return the original outcome.
An interrupted accepted request receives a terminal failure on worker recovery;
a new activation separately reconciles the current host state. Failures stop
the worker and appear in daemon logs. Run `vm stack up` to reactivate it.

Ensure-on uses the existing machine operation claim, checks for conflicting BMC
operations, and revalidates its attachment authority at the mutation boundary.
Stack stop/down revoke controller authority under the stack claim before
stopping machines. Even stopping a selected subset disables the stack's
controllers until the next stack up. Removing an attachment also revokes the
worker's capabilities. Individual machine shutdown leaves the controller
active, so a subsequent host power-on or system reset can power the chip on.

All controller ports must be bound in the same stack and state catalog.
Cross-catalog pairing is rejected. Initial support uses local `build` sources.
Publishing controller executables as OCI device packages is not supported; native PCI OCI packages retain their
current format. Existing native callbacks do not receive lifecycle capabilities.

## Stack shape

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

The only new YAML field is optional `vms.<vm>.devices.<binding>.lifecycle`, a
list of grants. `observe` permits lifecycle observation; `ensure_on` permits
only starting the bound machine. Omission grants neither. Unknown grants and
duplicate grants are rejected. Device code requesting an ungranted
capability receives a permission diagnostic.

A source manifest declares `"controller": true` and two or three named logical
ports with empty interfaces. `source` and `port` select that device and endpoint.
A logical endpoint adds no guest-visible PCI function and consumes no PCI
attachment slot. The controller can coexist with a separate native PCI device
attached to the same host and chip VMs.

Existing format 0.5 stacks and PCI attachments keep their current behavior.
Existing stack files need no migration; the database upgrades to schema 44 with
empty grants and disabled controller authority. Older stack formats retain their
device-field restrictions.

This provides eventual power coordination, not a readiness gate before host
PCI enumeration. Physical supply rails, PERST# timing, and BlueField firmware
reset preparation remain separate device-model work.
