<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# User runtime daemon

Stateful `vm` commands run through one per-user runtime daemon. The daemon is
the same executable as the CLI and runs in the foreground as `vm daemon`.
`vm setup` installs and starts its user-owned systemd service:

```sh
vm setup
systemctl --user status vm-daemon.service
```

Run `vm setup` without `sudo`. It writes
`$XDG_CONFIG_HOME/systemd/user/vm-daemon.service` (or the platform user-config
equivalent), reloads the user service manager, and enables and starts the unit.
The unit records the absolute path of the executable used for setup. Rerun
`vm setup` after moving a checkout-local binary or switching to a different
installation.

Host dependency and security-policy installation remains a separate
administrator boundary under `vm host deps` and `vm host setup`. User daemon
setup never installs packages, writes system policy, or elevates itself.

Unregister the user service with:

```sh
vm setup --uninstall
```

Uninstall validates that `vm-daemon.service` is a regular VM-managed unit,
disables and stops it, removes that exact unit file, and reloads the user
service manager. It is idempotent when the unit is absent and refuses to
remove a conflicting or customized unit at the expected path. Run it without
`sudo`.

This operation unregisters the daemon; it is not VM teardown. It does not
delete state databases, images, disks, runtime directories, or network intent,
and it does not request that direct VM or network runtime processes stop.
Stopping the daemon can cancel a command currently in flight. Run `vm setup`
again before ordinary lifecycle operations; the next command reconciles saved
state with any surviving runtime.

## Command boundary

Machine, image, network, and stack commands are sent to
`$XDG_RUNTIME_DIR/vm/daemon.sock`. Administrative commands (`setup`, `daemon`,
`host`, and `doctor`), help, version, completion, and hidden helper processes
stay in the invoking process so recovery remains available when the daemon is
down. An explicitly root-run stateful command also stays local: the
unprivileged user daemon cannot inherit or proxy root capabilities. This keeps
the existing `sudo vm network export`, unexport, managed-link mutation, and
privileged network-pair repair boundary; ordinary lifecycle commands must run
without `sudo`.

`vm state list`, `vm state default <id|path|name>`, and `vm state rm <id>` use
bounded control requests on the same owner-only socket without starting a
command worker. List and default do not open a state database. Removal opens
only the selected database to enforce its machine-runtime precondition before
deleting it and updating the registry owned by the running daemon itself.

Each request carries its original arguments, absolute working directory, and
process environment. Standard input, output, and error are passed as file
descriptors rather than buffered through a text protocol. Interactive shells,
confirmations, binary image streams, exit status, project configuration, and
relative paths therefore retain the foreground CLI's behavior. Request values
are neither written to daemon logs nor persisted by the transport.

The daemon dispatches each accepted command independently and re-executes its
own binary for the request. Workers can therefore overlap while they perform
builds, wait for readiness, follow logs, or run interactive sessions. Each
SQLite read or write transaction holds the state directory's `state.lock`, so
database access is serialized across worker processes without holding the lock
for the worker's entire lifetime. Requests using different state directories
remain independent.

Machine mutations add a narrower cross-process claim keyed by canonical
machine UUID. It spans the selected machine's external effects and catalog
update, preventing overlapping CLI workers from controlling the same QEMU
runtime while allowing operations on different machines to proceed. The claim
uses an owner-only file in the selected state directory and is released by the
kernel if a worker exits. Runtime reconciliation uses the same claim, resolves
the saved runtime again after acquiring it, and retains it through process
observation, cleanup, and the catalog update. A reconciliation pass therefore
cannot inspect one runtime generation while a lifecycle worker replaces it
with another.

Each worker leads its own process group and is bounded by the daemon request.
Orderly daemon shutdown cancels active requests and waits for their workers.
The service uses `KillMode=process`, so systemd never owns worker cleanup and
never kills a successfully detached runtime as a daemon descendant. An
owner-only ledger records each worker's PID, process group, procfs start time,
host boot ID, executable, and daemon generation. Before publishing a record,
the daemon validates its authored launch environment and brackets the captured
process-group and executable metadata with identity checks. If the daemon
itself is killed, the next generation brackets its ownership inspection with
process identity checks. A missing or replaced process makes the record stale;
a live process whose executable, process group, or private environment markers
repeatedly differ is foreign; and a repeated observation failure is
indeterminate. Only a stably owned worker is stopped, first through an
identity-bound pidfd and then as its verified process group. Foreign,
indeterminate, invalid, and unsuccessfully stopped records are never ignored:
they prevent the new daemon from accepting commands until the worker inventory
can be reconciled safely.

QEMU processes and network namespace anchors are detached direct processes;
they do not run in per-resource systemd units. SQLite records each runtime's
PID, procfs start time, and host boot ID. Runtime observation and teardown
require that complete identity to match, preventing an old record from
controlling a recycled PID. An unexpected QEMU or anchor exit is observed and
reconciled, never automatically restarted. Restarting or uninstalling the
daemon does not stop a successfully launched runtime. Explicit VM or network
teardown signals only the exact observed owned process.

Before launching QEMU, a worker saves the owner-controlled PID-file, QMP, log,
and network-attachment locators as an incomplete runtime on the stopped
machine. A successful launch atomically replaces that preparation with the
complete process identity and running state. If the worker exits between those
steps, its kernel operation claim is released while the incomplete runtime
remains durable. Reconciliation claims that machine, observes the exact process
behind the saved PID file, records its complete identity, force-stops it,
releases its networking, and clears the incomplete runtime. It never promotes
or adopts an ordinary start whose owning worker disappeared. Restart is the
exception: a durable restart intent is written before shutdown, and a live
replacement matching that intent is promoted instead of stopped.

When the daemon starts, it reads its owner-only state-directory registry and
reconciles the machines and network anchors in every registered SQLite store.
It clears identities for processes proven absent, cleans incomplete launches,
backfills a complete identity for a live legacy record, and reports an identity
conflict without adopting or signaling a different live process. A corrupt or
unavailable state directory is reported as a recoverable warning and does not
block unrelated directories. Startup reconciliation inventories saved
resources and owner-controlled runtime generations for registered machines.

If a stopped machine has no saved runtime but its owner-controlled runtime
directory contains exactly one matching live QEMU process with a complete
process identity and runtime locator, reconciliation atomically adopts it as
the running runtime. This preserves a replacement QEMU that survived a worker
failure before its final database commit. An incomplete identity or multiple
discovered runtimes remains a conflict that requires inspection rather than an
arbitrary process selection. Reconciliation never uses forced shutdown to
resolve this case.

The direct processes still belong to the user's systemd slice. Stopping the
user manager or user slice therefore stops them, and a host reboot also ends
them even when lingering is enabled. They are deliberately not recreated at
boot. The next daemon start reconciles saved intent against the absent process
instead of silently starting a VM. To keep the daemon, direct runtimes, and BMC
control available across an ordinary logout, and to start the daemon
automatically at boot, the host administrator must explicitly enable lingering
for the VM owner:

```sh
sudo loginctl enable-linger <username>
loginctl show-user <username> -p Linger
sudo loginctl disable-linger <username>
```

The last command is the explicit rollback. `vm setup` reports the current
`Linger` value and these commands when it is disabled, but never changes login
policy. `vm setup --uninstall` likewise leaves lingering and active runtime
processes unchanged.

The generated user unit declares `StateDirectory=vm` with mode `0700`.
Systemd therefore recreates the daemon's persistent `$XDG_STATE_HOME/vm`
directory before it opens configured output streams or starts the daemon. This
keeps an out-of-band removal from preventing service startup.

One daemon serves all of the user's state directories. The foreground CLI
resolves `--state-dir`, nearest `.vm.cfg`, `VM_STATE_DIR`, a saved registry
default, or the default user state directory to an absolute path and sends it
with the request. Before the worker starts, the daemon records that path in an
owner-only registry. `vm state list` prints each registration's stable
path-derived ID, directory basename, default marker, and absolute path. The
basename is a convenience selector; when two paths have the same basename,
the default command requires an ID prefix or complete path. `vm state default`
changes only fallback selection and never overrides an explicit option,
project configuration, or `VM_STATE_DIR`.

`vm state rm <id>` accepts only a unique full ID or ID prefix. It waits for
in-flight CLI and BMC operations, obtains the selected state store's lock, and
refuses removal when any machine is running, frozen, or retains prepared,
launching, cleaning, or orphaned runtime state. Saved network or pair namespace
runtime also blocks removal so a live host process is not orphaned. The command
also refuses filesystem root and its immediate children, an ancestor of the
user's home, the platform-default VM state directory, the daemon's persistent
global state directory, symlinked or non-directory targets, and existing
directories without a regular `state.db`. Once validation succeeds,
the daemon recursively deletes the directory and only then removes its registry
entry; removing the selected default also clears that selection. A registered
path that is already absent can be unregistered unless it names one of the
reserved canonical directories.

The BMC broker reloads this registry after daemon or host restart, so a guest
CID can be resolved without a foreground controller process.

## Local security boundary

The runtime directory must be absolute, owned by the effective user, and
inaccessible to group and other users. The daemon creates its subdirectory as
`0700`, holds an exclusive owner-only lock, and exposes the socket as `0600`.
It also verifies the peer UID with `SO_PEERCRED`. Only the same local user can
submit requests; the socket is not a cross-user privilege boundary and does
not grant root capabilities.

Guest-originated BMC control uses a separate host AF_VSOCK listener on port
`4051`. It accepts the reusable BMC shim's bounded power-state, power-action,
boot-device read, and boot-device write requests. The kernel-reported peer CID
must identify one running BMC with a durable UUID-to-UUID `power_target`
binding. The request contains no target; the broker derives it from that
binding and invokes only the allowlisted operation. A guest is never given the
Unix socket, a state path, an arbitrary target selector, QMP, or a general
daemon command channel.

The BMC listener is independent of the foreground CLI request lane. Its worker
and boot-device operations enter the same per-machine claim as an ordinary CLI
worker, so conflicting operations are serialized across both lanes rather
than only inside the BMC broker. Supported reset actions are `On`, `ForceOn`,
`ForceOff`, `GracefulShutdown`, `GracefulRestart`, `ForceRestart`, `PowerCycle`,
and `ACPowerCycle`. Target state is returned as `on` or `off` after a successful
semantic operation.

The bounded virsh shim also implements the `dumpxml --inactive` and `define`
sequence used by `bmc-mock` for Redfish `Pxe` and `UefiHttp` boot overrides. A
network-first definition durably arms one network boot for the bound target; a
disk-first definition disarms it. The pending override is retained when launch
fails and consumed only after a successful launch. It is independent of the
image's declarative `boot-once-network` setting and is not stack desired state.
General libvirt definitions, persistent network boot, virtual media, and
arbitrary boot devices remain outside this protocol.

Restart is a crash-recoverable multi-phase operation. SQLite stores its force
policy and accelerator intent before QEMU shutdown. That record remains across
the stopped interval and replacement launch, and is removed in the same
transaction that commits the replacement runtime as running. Reconciliation
continues a saved restart after a client disconnect, request timeout, worker
exit, or daemon restart. Durable request IDs for arbitrary replay remain
outside the protocol.

## Recovery

When a stateful command reports that the daemon is unavailable, rerun setup or
inspect the user unit:

```sh
vm setup
systemctl --user status vm-daemon.service
journalctl --user-unit vm-daemon.service
```

The foreground form is useful for service-manager integration and diagnosis:

```sh
vm daemon
```

AF_VSOCK host ports are shared by all processes on one kernel, including
processes in containers. An isolated container runner can serve its own Unix
command socket while an existing host daemon retains the guest BMC power port:

```sh
vm daemon --command-only
```

This mode omits only the host listener on port `4051`. The Unix command socket,
same-UID peer check, worker boundary, and state registry remain active. It is
not used by `vm setup`; the installed user service always starts the full
daemon so BMC power control remains available.

Only one daemon can hold a user's runtime lock. A second foreground instance
fails without replacing the active socket.
