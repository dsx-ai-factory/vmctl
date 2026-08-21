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
and it does not request that detached VM or network runtime processes stop.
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
the existing `sudo vm network export`, unexport, and privileged network-pair
repair boundary; ordinary lifecycle commands must run without `sudo`.

Each request carries its original arguments, absolute working directory, and
process environment. Standard input, output, and error are passed as file
descriptors rather than buffered through a text protocol. Interactive shells,
confirmations, binary image streams, exit status, project configuration, and
relative paths therefore retain the foreground CLI's behavior. Request values
are neither written to daemon logs nor persisted by the transport.

The daemon re-executes its own binary for each accepted command. Workers are
bounded by the daemon request and remain in the daemon's user-service cgroup;
detached QEMU and network-anchor processes survive a daemon restart because the
unit uses `KillMode=process`. The next command reconciles durable SQLite intent
against the surviving runtime before mutation. Stopping the whole user service
manager or user slice can still stop those runtime processes; unattended hosts
must configure the login/session lifetime appropriate for their deployment.

One daemon serves all of the user's state directories. `--state-dir`, nearest
`.vm.cfg`, `VM_STATE_DIR`, and the default user state directory are resolved by
the worker in the caller's working-directory and environment context.

## Local security boundary

The runtime directory must be absolute, owned by the effective user, and
inaccessible to group and other users. The daemon creates its subdirectory as
`0700`, holds an exclusive owner-only lock, and exposes the socket as `0600`.
It also verifies the peer UID with `SO_PEERCRED`. Only the same local user can
submit requests; the socket is not a cross-user privilege boundary and does
not grant root capabilities.

The current accepted transport is local Unix only. Guest-originated BMC power
requests, durable BMC-to-target identities, request authorization, and restart
semantics are active roadmap work. A guest is not given the Unix socket, an
arbitrary target selector, QMP, or a general daemon command channel.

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

Only one daemon can hold a user's runtime lock. A second foreground instance
fails without replacing the active socket.
