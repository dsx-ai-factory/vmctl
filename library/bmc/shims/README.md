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

## Optional graceful restart escalation

By default `reboot` sends `GracefulRestart` and returns once the daemon accepts
it. The daemon never escalates a graceful operation: a guest that ignores the
ACPI power button, such as a host waiting at its UEFI shell after a failed
network boot, can wait indefinitely, as it can on some physical BMCs.

A BMC can opt in to escalating its own restarts by setting
`VM_BMC_GRACEFUL_RESTART_FORCE_AFTER` to a duration of at most `1h` (for
example `5m`). Empty or `0` disables it, and an invalid value fails every shim
command. When it is set, an accepted `reboot` starts a detached watcher for
that operation, so bmc-mock's call still returns at once. The watcher sends
`ForceRestart` when the daemon fails the operation with
`graceful_shutdown_timeout` (the guest did not shut down in time) or
recommends `ForceRestart`, or when the operation is still accepted or running
after the configured delay, whichever comes first; a `ForceRestart` sent while
the graceful operation is active supersedes it. The daemon leaves out its
`ForceRestart` recommendation while the failed operation still owns the
target's boot intent, as it does for a guest that never shut down, so the
timeout code alone triggers escalation.
It does nothing when the operation succeeds, is canceled or superseded, or
fails for another reason. A repeated `reboot` that the daemon coalesces into the
same active operation does not start a second watcher: each watcher holds a
per-operation lock, so an operation is escalated at most once. `shutdown` is
never escalated. Watcher messages go
to the BMC container's log. `library/bmc/run-bmc-mock.sh` passes the variable
from `/etc/vm/environment` into the bmc-mock container.

Build the image payload with:

```sh
./library/bmc/shims/build-amd64.sh
./library/bmc/shims/build-arm64.sh
```

These commands are standalone developer builds. Library image builds use
`library/bmc/build-inputs.sh` to stage sources and pinned toolchain inputs inside
`build/inputs`. The image recipe compiles the shim with the pinned Go toolchain
inside the guest after cache lookup; it does not require host Go compilation.

The shim accepts `dumpxml [--inactive]` and `define` only for bmc-mock's bounded
disk/network/CD boot-order sequence. The vm daemon keeps one definition, so the
live and saved definitions are the same. Both list bmc-mock's CD-ROM drives as
empty `<disk>` devices, `Cd` at `sdb` and `ConfigCd` at `sdc` (aliases
`ua-bmc-mock-vmedia-Cd` and `ua-bmc-mock-vmedia-ConfigCd`), so bmc-mock finds
them at startup and does not attach them; `domblklist` reports which media are
inserted. A DPU BMC configures only `ConfigCd`. A CD-first definition selects a one-time
boot of the inserted `Cd` medium, or of the `ConfigCd` medium when only that
one is inserted, replacing any pending selection. A network-first definition arms durable
one-shot state on the bound target; a disk-first definition disarms it. The
daemon consumes the pending override only after a successful target launch.
The shim also exposes `boot-once-media power-target MEDIA_ID`,
`boot-once-network power-target`, `boot-selection power-target`, and
`boot-default power-target` as explicit BMC extensions. They select one exact
inserted medium, arm a one-shot network boot without a domain XML file, query
pending and reserved intent, and cancel pending selection over the
authenticated power vsock connection. See [BMC media boot once](../../../docs/bmc-media-boot-once.md)
for the protocol, recovery semantics, and firmware validation status.

`vm-bmc-virsh tpm-clear-on-reset power-target` stages a TPM clear for the
calling BMC's bound host. A successful reply acknowledges a pending request;
the next cold start re-enables TPM clearing with platform authorization and
clears the TPM before guest execution. A failed clear blocks startup and remains
pending for retry. Checkpoint restore preserves and defers the request.
See [BMC TPM clear](../../../docs/bmc-tpm-clear.md) for effects and recovery.

## Board power commands

A BMC guest that has the vmctl-library board power controller
(`devices/board_power_controller`) can power cycle every machine of its board,
not only its bound target. The shim drives that device directly and does not
use the daemon's BMC protocol for it:

- `vm-bmc-virsh board-full-power-cycle power-target` submits a full cycle
  (register command 5) and returns when the device reports the board on.
- `vm-bmc-virsh board-prepare-host-reset power-target` asks the device to turn
  on the machines the bound target depends on (command 6) and returns when the
  device reports them ready. A BMC adapter sends it before a host reset or
  power-on.

The shim maps the controller's BAR0 resource at `/run/vm-board-power`, which
the BMC launcher bind-mounts into the container when the guest has the device,
stores the one 32-bit command and polls every 50 ms for up to three minutes.
While the device reports busy (3) the shim waits; any other status than the
expected one fails the command with that status. It refuses to write while the
device is busy with an earlier operation. A lock file,
`/var/lib/vm-bmc-virsh/board-power.lock`, admits one board command at a time:
a second invocation fails at once with `board power cycle busy`. Only a lock
that another invocation holds reads that way; a lock that cannot be opened,
taken or released is reported with the lock's path and the cause. The device
owns both halves of a cycle, so a shim that exits early does not leave the
board off. Without the device the commands fail because the register is
absent; every other command is unaffected.

## Power generation

`vm-bmc-virsh power-generation power-target` prints the bound target's power
state and the daemon's count of its power transitions as one JSON line:

```json
{"power_state":"on","power_generation":17}
```

`power_state` is `on`, `off`, or `unknown` while a transition is in progress.
`power_generation` only grows, survives daemon restarts, and changes whenever
the target's power changes, whoever asked: this BMC, a native device, a `vm`
command, or a guest that powered itself off. A BMC adapter that remembers the
result of a power operation can keep answering from it for exactly as long as
the number is unchanged. See
[power generation](../../../docs/operations.md#power-generation) for what is
counted. A daemon that predates the count rejects the request, and the command
fails.

`vm-bmc-virsh board-full-power-cycle --power-generation power-target` runs the
board cycle described above and, once the device reports the board on, prints
the same line. The count is read after the cycle ended and before the command
returns, so every later change to the target's power is a change from the
printed value; a change made while the command was still running is concurrent
with the cycle. The cycle's own result is unchanged: a failed cycle fails as
before and prints nothing, and a completed cycle whose count cannot be read
still succeeds, prints nothing, and writes a warning to standard error. The
count covers the bound target only, not the board's other machines. Without
`--power-generation` the command behaves exactly as before.

For virtual media, the shim accepts only bmc-mock's `domblklist --details`,
`update-device`, `attach-device`, and `detach-disk` forms for the fixed
`power-target`. `attach-device power-target FILE --persistent` validates a
read-only raw device at one of bmc-mock's two drives, the operating-system `Cd`
at `sdb` or the configuration `ConfigCd` at `sdc`. `update-device power-target
FILE` with `--config`, `--live`, or `--live --config` changes that drive's medium
in place: a raw CD-ROM with an HTTP(S) network source inserts it, and the empty
drive ejects the drive's medium. `attach-device` with the same flags accepts
only an empty drive, which is always present, and changes nothing. An insert
fetches the HTTP(S) block image into a bounded temporary file, and the shim
composes daemon `list`, `create`, `insert`, `eject`, and `destroy` operations. Each drive holds
one medium; replacing or detaching one drive's medium never touches the other's.
The shim exposes two drives; vmctl itself has no inserted-media count quota. The shim records which medium backs each
drive in `/var/lib/vm-bmc-virsh/media-slots.json`, on the named Podman volume
`vm-bmc-virsh-media` that `run-bmc-mock.sh` mounts into the BMC container, so the
record survives container recreation like the media themselves. The shim creates
the record's directory (owner-only) when it is missing, so a BMC container run
without that volume still records its media; the record then lasts only as long
as the container. Commands that change media hold a lock on the record, so two
concurrent commands cannot overwrite each other's update, and a replacement
records the old medium's removal before it uploads the new one. A medium it has
no record for belongs to `ConfigCd`, the only drive before `Cd` support. It still
rejects general libvirt inventory, other device forms, arbitrary disks,
suspend, resume, and NMI commands and never reports success for effects it
cannot apply. The media boot extensions do not map Redfish `UefiTarget` to an
attachment.

`domblklist --details` reports the opaque identity as `vm-media://MEDIA_ID`.
Reinserting identical content (digest and size) retains the inserted volume and
its identity. Downloads finish before existing media is removed, so a failed
download cannot discard the attached provisioning medium.

Before each insert, through `attach-device` or `update-device`, the shim asks
the daemon for its upload limit and import budget (daemon `describe`) and
spends that budget on the download, upload and insert. A daemon without
`describe` gets 4 GiB and 30 seconds. The shim retries a `describe` that gets
no answer within five seconds once, and applies at most 8 GiB and 30 minutes when the daemon reports
more. `vm-bmc-virsh media-limits power-target` prints the values as JSON.
Existing BMC images keep the shim they were built with; rebuild them to use the
daemon's limits. See [upload limits](../../../docs/virtual-media.md#upload-limits).
