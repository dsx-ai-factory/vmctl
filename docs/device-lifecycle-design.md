<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Device lifecycle capability and controller integration

Status: implemented through the existing native device runtime and `VMD`.
The author approved the stack shape below. Native devices retain ABI 2 and
their existing attachment lifetime; no standalone device executable is needed.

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

`power_reset_controller` is an ordinary native device. Its host attachment
starts a background policy worker in `OnAttach` and cancels/joins it in
`OnClose`. The chip attachment supplies the ordinary second PCI endpoint and
does not start another policy worker. Both endpoints use the existing native
build and packaging format.

Workers obtain scoped capabilities through `VMD.Lifecycle(ctx)`. Private launch
data selects an owner-only Unix socket for that device; the device model sees
only handles for its declared ports. The daemon serves requests and validates
the calling native attachment's runtime generation before power mutation.
Closing the attachment's connection cancels its queued operations. Native code
is trusted and is not an operating-system sandbox.

Authorized observation uses a dedicated QMP connection. On a new QEMU runtime,
observation connects while guest CPUs are paused, before execution begins.
QMP RESET produces a system-reset event; STOP/RESUME describe pause/resume.
Guest boot IDs and peer connection changes are not reset inputs. An unexpected
QMP disconnection terminates observation rather than inventing a transition.
Normal process exits are reconciled through the existing runtime machinery.

The state database persists grants, event revisions, lifecycle authority, and
power-operation outcomes. Duplicate request IDs return the original outcome.
Interrupted requests receive a terminal failure. A new host attachment starts a
new policy activation and reconciles the current host state once.

Ensure-on uses the existing machine operation claim, checks for conflicting BMC
operations, and revalidates both the source generation and target authority at
the mutation boundary. Stack stop/down revoke lifecycle authority under the
stack claim before stopping machines. Stopping a selected subset also revokes
the stack's lifecycle sessions. Restart the host attachment after such a stop
and run stack up to reactivate the policy. Shutting down only the chip through
an ordinary machine operation leaves the host policy available for its next
system reset. Shutting down the host ends its policy worker; starting the host
creates another attachment and worker.

All lifecycle-controlled ports must be bound in the same stack and state
catalog. The existing peer transport remains available, but cross-catalog peer
pairing does not confer remote power authority. Native OCI packaging retains
its existing format; there is no separate controller package kind.

A terminal policy or daemon connection failure is reported once in the host's
QEMU log. This initial implementation does not independently restart the policy
worker after a daemon restart or connection failure. Restart the host runtime
to create a new attachment. These failures are explicit, never synthesized as
host reset events.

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

The source uses the ordinary ABI 2 native manifest with `host` and `chip` PCI
ports. Each attachment consumes one native PCI slot. The prototype declares a
minimal function without interrupts; its BAR reads return zero and writes have
no effect. Lifecycle calls run in its worker, outside PCI callbacks. The same
VMD services can also be used by a more complete native device model.

Existing format 0.5 stacks and PCI attachments keep their current behavior.
Existing stack files need no migration; the database upgrades to schema 44 with
empty grants and disabled lifecycle authority. Older stack formats retain their
device-field restrictions.

This provides eventual power coordination, not a readiness gate before host
PCI enumeration. Physical supply rails, PERST# timing, and BlueField firmware
reset preparation remain separate device-model work.
