# Native BMC power requests through vmd

Status: in progress; the local user-service and command transport are
implemented, while the guest request protocol and durable BMC binding remain
to be designed and accepted

Priority: HIGH

## Motivation

`vm setup`, `vm daemon`, and the owner-only local command transport now give
VM operations a user-service lifetime independent of the foreground CLI and
of a NICo power-controller process. The NICo launcher registers that service,
so its existing lifecycle subprocesses already cross the daemon boundary.

That closes process ownership but not the full product boundary. The adjacent
controller still resolves BMC vsock CIDs only at startup, maps them to mutable
target names, and decomposes restart into separate kill and start commands. A
recreated BMC needs controller restart, a failure between operations can leave
the host off, and no VM-owned durable record explains which BMC is authorized
to control which target. Vmd should absorb this narrow live request path while
remaining rootless and without becoming a general guest-accessible VM API.

## Scope

- Keep one per-user `vm-daemon.service`, installed and started without root by
  `vm setup`, as the runtime request owner for all of that user's state
  directories.
- Keep stateful foreground CLI commands on the accepted owner-only Unix socket
  transport and preserve their working directory, environment, standard
  streams, terminal behavior, and exit status.
- Add a versioned host AF_VSOCK listener for authenticated semantic BMC power
  requests. A guest request identifies an operation, never an arbitrary target.
- Persist a VM-owned BMC-machine UUID to target-machine UUID relationship.
  Resolve the caller's current vsock CID from observed VM runtime on every
  request; names and startup-only maps are not authority.
- Support power on, graceful shutdown, force off, graceful restart, forced
  restart/reset, and power cycle as single semantic operations with explicit
  result and timeout behavior.
- Add first-class `vm restart` semantics so forced restart is not represented
  as two public commands with a failure gap.
- Reconcile SQLite state and the direct-QEMU runtime before and after each
  request. Preserve the original classified cause and an explicit incomplete
  operation when observation cannot prove the final state.
- Ensure guest power requests remain serviceable while unrelated long-running
  CLI requests such as builds, shells, log following, or readiness waits are
  active. Concurrency must retain per-machine lifecycle exclusion.
- Move each detached VM and long-lived network anchor into an independently
  supervised user unit or scope, or prove an equivalent cgroup contract. A vmd
  restart must not stop guests; an explicit user-service teardown must have a
  documented effect.
- Replace the adjacent transient NICo power controller after protocol parity.
  Keep a bounded compatibility phase in which its CLI calls use vmd.
- Extend setup, doctor, diagnostics, documentation, backup, and acceptance for
  the daemon socket, user service manager, vsock listener, bindings, protocol,
  and per-runtime supervision.

## Non-goals

- Replacing direct QEMU/QMP with libvirt as part of this project.
- Exposing the local Unix command socket, SQLite database, QMP sockets, target
  identifiers, state-directory paths, or general CLI arguments to guests.
- Running vmd as root or granting it host `CAP_NET_ADMIN`. Network export and
  unexport retain their explicit privileged provisioning boundary.
- Turning vmd into a multi-user host daemon, remote scheduler, HA manager,
  arbitrary guest agent, or network API.
- Trusting a caller-supplied vsock CID, machine name, or target UUID without
  matching it to an observed VM-owned runtime and durable binding.
- Automatically enabling user lingering or changing login policy without an
  explicit host-operations decision.
- Preserving the adjacent controller indefinitely after native request parity.

## Proposed CLI and data model

The accepted service entrypoints remain:

```sh
vm setup
vm setup --uninstall
vm daemon
systemctl --user status vm-daemon.service
```

Lifecycle parity adds:

```sh
vm restart <machine>
vm restart --force <machine>
```

Declarative stacks should express the relationship by local VM key rather than
CID or mutable runtime name. The proposed field name is intentionally pending
schema review:

```yaml
vms:
  host:
    image: nico-local/host
  host-bmc:
    image: nico-local/bmc
    power_target: host
```

An imperative binding command is only needed if non-stack machines must be a
first delivery. If approved, it should bind resolved UUIDs and make replacement
explicit rather than accepting a CID:

```sh
vm power bind <bmc-machine> <target-machine>
vm power unbind <bmc-machine>
vm power list
```

The durable model should be equivalent to:

```go
type PowerBinding struct {
    ID              string
    StateIdentity   string
    BMCMachineID    string
    TargetMachineID string
    Generation      uint64
    CreatedAt       time.Time
    UpdatedAt       time.Time
}

type PowerOperation struct {
    ID              string
    BindingID       string
    TargetMachineID string
    RequestedAction string
    RequestID       string
    Phase           string
    StartedAt       time.Time
    FinishedAt      *time.Time
}
```

Both machine references use immutable UUID foreign keys. Binding deletion and
machine teardown must have restrictive or explicit cascading behavior; a stale
relationship cannot silently retarget a new machine with the same name.

The vsock protocol should carry a version, request ID, semantic action, and
bounded deadline. The server derives caller identity from the accepted socket,
finds the running BMC with that CID, resolves its binding, and executes against
the bound target UUID. Duplicate request IDs return the recorded result or
continue the same operation; they never repeat a completed destructive effect.
Responses carry protocol status and bounded non-secret diagnostics.

Authority is divided as follows:

| Resource | Authority |
| --- | --- |
| Machine intent, stack ownership, BMC binding, operation phase | VM SQLite |
| Current BMC CID, target process state, QMP availability | Reconciled runtime observation |
| Local CLI caller | Unix peer UID plus owner-only socket |
| Guest power caller | Accepted AF_VSOCK peer CID matched to one running bound BMC |
| Power target | Durable target machine UUID; never request payload |

## Implementation phases

1. Finish the local daemon baseline: exact-output CLI tests, service setup and
   restart tests, Unix transport integration, owner/permission rejection,
   interruption behavior, process supervision, full repository checks, and a
   repository-built user-service smoke test.
2. Add first-class restart/reset/power-cycle lifecycle service methods with
   per-machine exclusion, operation IDs, post-operation observation, recovery
   phases, and deterministic diagnostics. Preserve existing start/stop/kill,
   stack, and reconciliation behavior.
3. Add the durable power-binding migration and stack schema. Define restrictive
   machine lifecycle behavior, drift comparison, inspection, backup inclusion,
   and exact diagnostics. Decide whether imperative binding ships initially.
4. Add a narrow `internal/clients/vsock` listener adapter and a vmd power broker
   outside `internal/clients`. Verify peer-CID acquisition, request framing,
   bounds, deadlines, idempotency, disconnects, malformed input, and shutdown.
5. Isolate long-running CLI traffic from the live power lane while serializing
   lifecycle effects per target. Put QEMU and network anchors in independent
   user scopes/units and prove daemon restart, worker cancellation, logout, and
   host reboot behavior for the selected session-lifetime policy.
6. Update the NICo Redfish overlay to use the native protocol, remove the
   startup-only CID/name controller, and run the full host/DPU BMC matrix.
   Remove compatibility code only after parity acceptance.

## Verification strategy

- Unit-test command routing, user-unit rendering, systemd argument construction,
  runtime directory validation, socket/lock permissions, peer UID checks,
  protocol versioning, request bounds, environment replacement, and structured
  diagnostics.
- Exercise the real Unix packet transport with descriptor-backed stdin,
  stdout, and stderr; caller working directories and environments; nonzero
  exits; interruption; malformed packets; descriptor cleanup; duplicate
  daemon refusal; and clean service shutdown.
- Test SQLite power-binding migrations, UUID identity, restrictive deletion,
  stack drift, operation phase recovery, duplicate request IDs, and concurrent
  lifecycle requests with real temporary databases.
- Use dry QEMU, IP, and vsock clients to assert semantic action order,
  compensation, observation, per-machine exclusion, and that unrelated
  long-running requests do not block BMC power actions.
- Through repository-built `build/bin/vm --state-dir .state`, install the user
  unit, start a guest, restart vmd, prove the guest survives, and perform a
  later lifecycle operation through the new daemon instance.
- In NICo live acceptance, recreate a BMC without restarting vmd, power on an
  off target, graceful-restart and force-restart running host and DPU targets,
  retry a duplicate request, interrupt one request at each durable phase, and
  prove an unbound or wrong-CID guest cannot control any machine.

## Acceptance criteria

- `vm setup` is idempotent, refuses root, installs an owner-controlled user
  unit for the exact current executable, reloads and enables the unit, and
  restarts it so an active service cannot retain an older executable.
- `vm setup --uninstall` is idempotent, refuses root, removes only a recognized
  VM-managed unit, disables and stops it before removal, reloads the user
  manager, and preserves VM state, storage, and detached runtime processes.
- Stateful CLI commands require the daemon, retain existing stream and exit
  behavior, and produce one actionable structured diagnostic when it is down.
- Daemon restart does not stop running VMs or discard managed network runtime;
  the next request reconciles and controls them successfully.
- A stopped target remains power-on capable because the binding and request
  path do not depend on a live target QMP socket.
- Every guest request is authorized by observed source CID plus a durable
  BMC-machine UUID binding. No guest selects its target.
- Restart/reset/power-cycle are single idempotent semantic requests. Failure
  and retry at every phase converge or leave explicit inspectable state.
- Long builds, shells, health waits, and log followers cannot starve BMC power
  requests; conflicting requests for one target have deterministic ordering.
- The complete NICo host and DPU Redfish action matrix passes after BMC
  recreation and vmd restart without the adjacent power controller.
- Documentation and tests no longer claim daemonless operation or require a
  startup-only BMC CID/name map.

## Risks

- `KillMode=process` is a useful migration boundary but can leave worker or
  runtime processes in a service cgroup after abnormal exit. Independent
  scopes/units need live proof before being treated as durable supervision.
- Passing the caller environment preserves current CLI behavior but expands
  which plaintext values enter a daemon worker. The transport must never log
  or persist them and must retain current secret-handling rules.
- Whole-command workers do not inherently provide fair scheduling or
  per-machine locking. A blocked interactive request could starve live power
  unless the broker has a separate bounded lane.
- AF_VSOCK peer CID is runtime identity, not durable identity. Reconciliation
  must reject ambiguity, stopped/recreated callers, and stale observations.
- Direct-QEMU restart has unavoidable process-observation races. Operation
  phases and idempotency must not claim success solely from SQLite state.
- User-manager lifetime varies with login and lingering policy. Guest survival
  across logout or host reboot cannot be promised until that deployment
  boundary is selected and accepted.
- A daemon protocol and durable state shape become release compatibility
  surfaces. Version skew between CLI, service, and guest overlay must fail
  closed with a clear upgrade/restart action.

## Unresolved decisions

- Final stack field and whether an imperative `vm power bind` command ships in
  the first native BMC delivery.
- Exact power protocol action names, response schema, maximum frame size,
  deadline, replay window, and request-result retention.
- Whether source CID plus VM-owned binding is sufficient for the local lab or
  whether each BMC also needs a per-machine challenge/key provisioned through
  its config drive.
- Per-machine transient service versus scope layout for QEMU and per-network
  anchors, including names, cleanup, reconciliation, and user-manager restart.
- Fairness and exclusion implementation between general CLI workers and the
  live BMC lane.
- Whether `vm setup` should check, recommend, or optionally configure user
  lingering, and what authorization that would require.
- Compatibility duration and exact removal point for
  `nico-vm-power-controller`.
