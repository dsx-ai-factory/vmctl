<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Power/reset controller

The controller's initial policy ensures that an attached chip VM is powered on
after its host VM starts or undergoes a system reset. An already running or
paused chip is left alone. Startup also reconciles a host that is already
powered on. The chip can shut down and remain off until the next host start or
reset; this is not continuous desired-state enforcement.

This is an ordinary native device with `host` and `chip` PCI ports. The host
attachment runs the policy in an `OnAttach` worker using `VMD.Lifecycle(ctx)`
and cancels/joins it in `OnClose`. The daemon executes authorized power requests;
it does not supervise a separate controller process. See the
[lifecycle interfaces](../../pkg/device/lifecycle.go).

Add a top-level source and a binding to each VM in a format 0.5 stack:

```yaml
devices:
  power:
    build: ./devices/power_reset_controller
vms:
  host:
    image: host-image
    devices:
      board_power: {source: power, port: host, lifecycle: [observe]}
  dpu:
    image: dpu-image
    devices:
      board_power: {source: power, port: chip, lifecycle: [ensure_on]}
```

The build path is relative to the stack file. Use `vm stack build` and
`vm stack up` with that file. Each binding consumes one native PCI slot and
uses the normal native build and package format. The prototype has a minimal
PCI function: BAR reads return zero, writes have no effect, and it raises no
interrupts.

Stack stop/down revoke lifecycle authority. A host stop/start creates a fresh
native attachment and policy worker. Stopping only the chip through an ordinary
machine operation leaves the host policy running. After a terminal worker or
daemon connection failure, restart the host runtime; the failure is reported
once in its QEMU log. A partial stack stop also revokes the stack's sessions,
so restart the host attachment and run stack up afterward.

`model.Controller` receives a host observer and a separate chip ensure-on
capability. Its owner supplies a unique activation identity for initial
reconciliation and cancels it when the native attachment closes. The controller
waits for each accepted operation's completion and returns failures to its owner.

Lifecycle events describe virtual machine hardware behavior. A new guest
kernel, including a kexec transition, does not itself trigger an action. Peer
reconnect, driver reload, PCI function reset, and pause/resume do not count as
host system resets. Replayed events do not reapply old power-on requests.

This initial policy does not model physical supply rails, PERST# timing,
BlueField firmware reset preparation, or chip readiness before host PCI
enumeration. Those remain distinct from starting a stopped chip VM.

Run the policy tests with:

```sh
go test -race ./devices/power_reset_controller/model
```
