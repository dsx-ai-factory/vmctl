<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# Power targets

A power target is the VM that a baseboard management controller (BMC) VM is
authorized to control. Both the controller and its target are ordinary
[VMs](vms.md).
The stack YAML file establishes this relationship by binding the controller to
its target.

![A BMC controller VM sends requests through the Vmctl daemon, which enforces its binding to one target VM. Permitted actions are power control, one-time boot selection, and virtual-media operations.](diagrams/power-targets.svg)

## A management relationship

The controller can manage its target's power and select a one-time boot source.
Virtual-media operations use the same relationship to identify the target.
This models a machine with a separate management controller.

## Scoped control

The relationship grants control over one specific VM. The
[daemon](runtime.md) enforces that boundary; the controller does not gain
general access to other machines or host operations.

See [power-control configuration](../../stack-file-specification.md#dependencies-and-power-control)
for startup and binding rules, and [virtual media](../../virtual-media.md) for
media behavior.

## InfraSim EquipmentBridge

To let a local InfraSim EquipmentBridge client control one existing VM, run
the following command as the VM owner. Use a vmctl client and daemon built
with this command. The directory must belong to that user and have mode
`0700`.

```sh
mkdir -m 700 "$XDG_RUNTIME_DIR/lab-bridge"
vm machine equipment-bridge --socket "$XDG_RUNTIME_DIR/lab-bridge/host.sock" web
```

Point the bridge client at the same absolute socket path. The default device
name is `dpu0`. Use `--device <name>` before the machine name if the client
selects a different device. For compatibility with InfraSim's BF4 path
schema, start the name with an ASCII letter or underscore and use only
ASCII letters, digits and underscores after it. vmctl accepts up to 128
characters. Use a separate socket for each machine.

The command resolves an exact name or full ID once. A new VM with the same
name cannot take over the binding. Only local processes running as the same
user can connect. Keep the command running while the client is active.
Stopping a client session leaves the listener available for the next session.
Cancel the command to close the listener. The normal daemon action timeout
applies (12 hours by default).
vmctl locks the private directory briefly when binding or closing a socket.
Keep the directory in place and let vmctl manage the socket names.

The socket supports EquipmentBridge's version 1 power messages. It answers
card ID and power status reads and handles on, forced off, graceful shutdown,
forced restart and power cycle. It checks the VM state after each change.
A reset also requires a new boot. It cannot select boot media or emulate
firmware. Existing stack power targets continue to work independently.

Use a distinct source for each session. Reusing a request ID with that
source returns the original reply, including errors, across reconnects.
Use a new ID for a new attempt after a busy reply. If a restart could
not be verified, check the VM's boot and power state before requesting
another restart.

The listener retains all replies until the command ends. To limit memory
growth, it allows bursts of 32 new requests and queues sustained traffic
above 16 new requests per second. Replays do not consume a new slot.
Request lines are limited to 4,096 bytes including the newline, and
sources to 256 bytes.

### Using an older host daemon

If the host daemon predates EquipmentBridge, use a newer `vm` for the listener
and give it the absolute path to the installed `vm` that matches the daemon.
Use an explicit state directory. For example, if the newer executable is
first on your path and the matching client is in `/opt/vm/bin`, run

```sh
vm --state-dir "$HOME/my-lab/state" machine equipment-bridge \
  --power-client /opt/vm/bin/vm --socket "$XDG_RUNTIME_DIR/lab-bridge/host.sock" web
```

This mode runs the listener in the foreground client for up to 12 hours.
Only the matching client reads the host's project configuration and
contacts its daemon.
The new listener keeps the executable open and checks the running VM's
process identity before reporting power. Use the same user as the installed
daemon. The installed client must report the PID, PID file, process start
time and host boot ID for running VMs so the listener can verify them.

Redirect stdout to a private file to retain the JSON power events.
If the listener cannot record a power request, it stops that request before
changing the VM. If logging fails after a verified change or status read,
the listener warns and still returns the verified result.
The normal host command timeouts still apply to individual operations.
