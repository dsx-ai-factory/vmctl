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

This is a runnable logical device with `host` and `chip` ports. The daemon
supervises it independently of both guests using the scoped Go interfaces in
[`pkg/device/lifecycle.go`](../../pkg/device/lifecycle.go) and the
[`controller` worker SDK](../../pkg/device/controller/controller.go).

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
`vm stack up` with that file. Logical bindings consume no PCI slots and can
accompany an independent PCI device connecting the same VMs. Stack stop/down
revoke controller authority; stack up activates it again. A worker failure is
reported in daemon logs and requires another stack up to reactivate.
Controllers currently support local builds, not OCI publication.

`model.Controller` receives a host observation capability and a separate chip
ensure-on capability. Its owner runs `Run` outside either guest's QEMU process,
supplies a unique activation identity for initial reconciliation, and cancels
it on removal or teardown. The controller waits for each accepted operation's
completion and returns failures to its owner for reporting.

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
