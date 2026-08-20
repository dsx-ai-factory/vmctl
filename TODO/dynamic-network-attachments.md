# Dynamic machine network attachments

Status: in progress

Priority: HIGH

Progress: the imperative v1 is implemented with persisted capacity and stable
slots, Q35 root-port topology, QMP descriptor passing and live attach,
guest-recycling detach, migration, dry-client integration, and durable docs.
Stack-managed machines reject imperative attachment changes. Explicit
device-level reconciliation, stack NIC deltas, and live guest acceptance
remain.

## Motivation

Machines currently receive their complete managed-network topology when QEMU
starts. Adding or removing a network requires replacing the machine definition
or stopping and recreating the VM, even though each managed NIC already has an
independent TAP and QEMU supports network-device hotplug.

Dynamic attachment is useful for network appliances, DPU simulations, staged
cluster provisioning, failover testing, and labs whose data-plane membership
changes independently from machine lifecycle. The operation must preserve the
repository's daemonless and rootless model and must make interrupted QMP,
SQLite, and namespace effects recoverable.

## Scope

- Add and remove managed flat-L2 network attachments on stopped and running
  machines.
- Persist `max_nic_slots` as machine configuration, defaulting to 8 when the
  caller omits it.
- Accept `max_nic_slots` from YAML stack VM configuration and a
  `vm run --max-nic-slots` override.
- Reserve a hotplug-capable QEMU slot for each possible managed NIC and reject
  attachment when the machine's capacity is exhausted.
- Keep the host-provided egress NIC outside `max_nic_slots`; the capacity
  counts only ordinary managed network attachments.
- Give desired and runtime attachments stable identities independent from
  their current slice ordinal.
- Pass prepared TAP descriptors to a running QEMU over QMP and add the netdev
  and guest-visible NIC without restarting the VM.
- Remove a desired NIC from a running machine by stopping and restarting the
  guest VM through the existing lifecycle, without requiring live PCI
  hot-unplug support from the guest.
- Persist explicit in-progress phases so a later command can inspect and
  reconcile an interrupted live attach operation.
- Make network dependency checks consider both desired NICs and live or
  in-progress runtime NICs.
- Produce structured, exact diagnostics for unsupported topology, exhausted
  capacity, declined restart, stop/start failure, concurrent change, and
  saved/runtime disagreement.
- Define attach success as confirmed QEMU device presence, without claiming
  that an arbitrary guest OS discovered, named, configured, or brought up the
  interface.
- Reuse the same single-NIC preparation and release primitives from whole-VM
  start and stop.
- Add dry and live acceptance coverage through the repository-built `vm` CLI.

## Non-goals

- Configuring IP addresses, routes, DHCP clients, bonds, or interface names
  inside arbitrary guests. `ip` remains persisted intent metadata.
- Dynamically adding or removing the QEMU userspace egress NIC.
- Attaching administrator-owned bridges, physical NICs, SR-IOV VFs, VFIO
  devices, macvtap, or other host interfaces.
- Network bandwidth, queue-count, offload, or traffic-shaping policy.
- Live migration or moving an attachment between running machines.
- Live NIC hot-unplug that preserves the current guest boot and in-memory
  workload state.
- Rebooting the physical host as part of any machine attachment operation.
- Silently reordering existing guest NICs to match a changed YAML sequence.
- Claiming support for a machine type, architecture, firmware, or NIC model
  without focused live acceptance evidence.

## Proposed CLI and configuration

Imperative runtime operations:

```sh
vm network attach lab node --ip 10.80.0.12/24
vm network attach dataplane node --mac 02:00:00:80:00:12
vm network detach dataplane node
vm network detach --force dataplane node
```

Machine creation with an explicit capacity:

```sh
vm run --name node --max-nic-slots 8 --network lab cluster/node
```

YAML stack configuration:

```yaml
vms:
  node:
    image: cluster/node
    max_nic_slots: 8
    nics:
      - network: lab
```

Rules:

- Omitted `max_nic_slots` resolves to 8 and is persisted as 8; defaulting is
  part of canonical machine-spec resolution rather than a QEMU-only default.
- The resolved value must be at least the number of declared managed NICs and
  within the supported QEMU topology limit.
- `--ip` and `--mac` apply to the one newly attached managed network, use the
  same normalization and conflict validation as creation, and do not configure
  the guest.
- Attaching an already desired, attached, or in-progress network is a
  deterministic conflict. Detaching an attachment already absent at both the
  desired and runtime layers is idempotent.
- Stopped-machine attach and detach update saved intent only. Starting the
  machine realizes the complete desired set in stable slots.
- Running-machine attach requires a hotplug-capable runtime. A runtime started
  before this feature reports that one restart is required before live attach.
- Running-machine detach always recycles the guest VM. After validation and
  before mutation, interactive use confirms the stop/start and its loss of
  guest in-memory state. Non-interactive use requires `--force`.
- Confirmed detach uses the existing graceful stop path, removes the desired
  NIC while the machine is stopped, and starts the machine without that NIC.
- `detach --force` skips confirmation, force-stops the machine through the
  existing kill path, removes the desired NIC, and starts the machine without
  it. The flag authorizes both abrupt guest termination and restart.
- If restart fails after desired intent was changed, the NIC remains detached
  and the machine remains stopped. The diagnostic must state both facts and
  provide a start retry hint.
- Frozen-machine operations initially fail with a hint to unfreeze; detach
  does not silently replace a frozen boot with a newly started running boot.
- Successful attach means QEMU accepted and retained the virtual NIC. It does
  not mean the guest discovered the device or configured an address and route.
- Direct mutation is rejected for stack-managed machines and the diagnostic
  points to the owning stack workflow.

`vm inspect` should expose the desired NIC, assigned slot, QEMU device and
netdev identities, TAP/namespace locators, and any in-progress phase without
presenting an IP intent as guest-observed configuration.

## Data model

The canonical machine specification gains a platform-defaulted resource:

```go
type Machine struct {
    // existing fields...
    MaxNICSlots int `json:"max_nic_slots"`
}
```

`machinespec.ResolvedMachineSpec`, overrides, provenance, comparison, stack
drift, state encoding, clone behavior, inspection, and normalized stack output
must all carry the resolved value. Existing saved machines migrate to 8 unless
their current desired managed-NIC count is greater, in which case migration
must preserve a valid capacity rather than making the row unloadable.

Each desired attachment needs a stable attachment identity. It may be a new
opaque ID or a collision-safe value derived from the machine and immutable
network UUIDs, but it must not depend on ordinal position. Runtime attachment
state should retain at least:

```go
type RuntimeNIC struct {
    AttachmentID string
    NetworkID    string
    Slot         int
    DeviceID     string
    NetdevID     string
    Tap           string
    NamespacePID int
    Phase         NICRuntimePhase
}
```

The imperative implementation persists `prepared` and `attached`; an
ambiguous QMP outcome remains `prepared`. The vocabulary supports these
distinctions:

- desired and absent from QEMU;
- desired and present in QEMU;
- runtime effect uncertain after a transport or persistence failure.

The runtime record also needs a QEMU network-topology version and the number of
hotplug slots created for that boot. Old runtime rows must decode as legacy and
must not be mutated live.

## Runtime protocol

### Start topology

On supported machine types, QEMU startup creates `MaxNICSlots` stable,
hotplug-capable attachment points. Every desired managed NIC uses one of those
slots, including NICs present at boot. QEMU netdev IDs, device IDs, slot IDs,
and bus selection are owned by the QEMU client rather than interpolated by the
CLI or lifecycle service.

The initial supported topology should be x86_64 `q35` with
`virtio-net-pci`. Other architectures, custom machine types, and compound
`nic_model` values remain fail-closed until the provider can normalize their
properties and live acceptance proves their live-attach behavior.

### Attach

1. Resolve the machine and network and validate ownership, machine state,
   capacity, duplicate network, MAC/IP, runtime topology, and free slot.
2. Snapshot the desired and runtime attachment sets and recheck race-sensitive
   state before the first effect.
3. Prepare one bridge/TAP attachment and open its TAP descriptor in the
   network's namespace.
4. Transactionally record desired attachment intent and a recoverable prepared
   runtime record. If this write fails, release the prepared TAP.
5. Open one scoped QMP session, send the TAP descriptor with `SCM_RIGHTS`, and
   execute `getfd`, `netdev_add`, and `device_add` with stable IDs and the
   reserved bus/slot.
6. Transactionally mark the runtime NIC attached after rechecking the saved
   operation identity.
7. Close the parent TAP descriptor after QEMU has accepted its duplicate.

Definite pre-effect failures remove newly recorded intent and release the TAP.
Ambiguous transport or save failures preserve diagnosable operation state for
inspection and retry rather than guessing whether QEMU changed.

### Detach

1. Resolve the desired/runtime attachment and validate state and ownership.
2. If the machine is stopped, transactionally remove desired intent and
   return without creating runtime state.
3. If the machine is running, obtain restart authorization before the first
   saved or external effect. Interactive detach prompts; `--force` is the
   explicit non-interactive or immediate-termination authorization.
4. Without `--force`, stop the machine through its graceful lifecycle. With
   `--force`, kill it through the existing forced lifecycle. Both paths must
   release every runtime NIC and save the stopped state before intent changes.
5. Transactionally remove the selected desired NIC while rechecking that the
   stopped machine definition still matches the operation snapshot.
6. Start the machine through the ordinary lifecycle, which prepares only the
   remaining desired NICs and records a fresh runtime and boot identity.
7. If intent update fails, leave the machine stopped with its original desired
   NIC set. If restart fails, preserve the completed absent intent and stopped
   state and report that detachment succeeded but restart did not.

No QMP `device_del`, guest eject acknowledgement, or detach-specific runtime
phase is required. Network dependency checks remain conservative during the
operation: before intent changes the stopped machine still references the
network; afterward no live runtime remains.

## Host and guest hotplug contract

The host and guest have separate responsibilities:

- The host kernel and QEMU must support the managed TAP, namespace, Unix
  descriptor-passing, PCIe topology, and QMP operations. `vm` validates or
  classifies failures at these provider boundaries.
- The guest firmware/platform and guest OS must support PCI/PCIe hotplug and
  the selected virtual NIC model. The guest must load a driver, enumerate the
  new device, choose an interface name, and apply DHCP or static network
  configuration according to guest policy.
- `vm network attach` completes after QEMU confirms `device_add` and the saved
  runtime state is updated. It does not wait for generic guest discovery,
  carrier, DHCP, or application readiness, because no portable guest contract
  proves those conditions.
- Readiness and health probes remain separate observations. A caller that
  needs guest-level confirmation must use an image-specific probe or guest
  command after attachment.
- Detach does not depend on guest PCI hot-unplug. A running detach stops the
  guest VM and starts a new boot from saved intent without the selected NIC.
  This is a guest power-cycle implemented through machine lifecycle; the
  physical host is never rebooted.
- The confirmation prompt occurs before any mutation and states that guest
  memory, sessions, and current boot state will be lost. `--force` both accepts
  that disruption and selects forced termination instead of graceful stop.

A guest that does not discover a successfully inserted NIC is therefore not a
host attachment failure. Diagnostics and documentation must state the QEMU
runtime result precisely and must not present IP intent as an observed guest
address.

## Reconciliation

Attachment reconciliation should be invoked before new attachment mutations
and integrated into an explicit inspection/reconcile surface. It should use
stable QEMU IDs to distinguish at least:

- prepared state with neither device nor netdev present;
- netdev present without a guest device;
- guest device present and saved phase stale;
- legacy runtime without hotplug topology.

Detach recovery uses ordinary stopped/running lifecycle reconciliation rather
than device-level QMP reconciliation. A failure after the stop leaves a
stopped machine with either its original desired set or the completed absent
intent, depending on which focused SQLite transaction succeeded.

Every convergence step must be idempotent. A runtime state that cannot be
observed safely remains unchanged and returns a structured diagnostic with the
saved phase, observed facts, and one actionable retry or restart hint.

## Stack behavior

The proposed complete behavior is for `vm stack up` to treat an otherwise
identical machine's NIC-only difference as reconcilable:

- validate every attachment delta for all affected machines before mutation;
- preserve the slots and relative order of common attachments;
- live-attach additions when no removal is required;
- when any NIC is removed, authorize and recycle that guest exactly once with
  its complete new desired NIC set rather than restarting once per removal;
- reject pure reordering that would require moving an existing live NIC;
- update a stopped machine's saved intent before starting it; and
- retain visible partial progress if a later machine or attachment fails, so a
  repeated `stack up` converges.

Stack reconciliation follows the imperative release. Its explicit surface for
authorizing disruptive restarts remains unresolved. Existing immutable machine drift
behavior continues for CPU, memory, image, firmware, NIC model, and other
non-attachment differences.

## Implementation phases

Phases 1 through 8 are complete for the imperative boundary. Remaining work is
phase 9 stack reconciliation, explicit device-level convergence from the
reconciliation section, and phase 10 live acceptance and final roadmap cleanup.

1. Approve the remaining v1 scope and record the lasting contract targets.
2. Add `MaxNICSlots` to canonical machine resolution, domain/state encoding,
   migration, clone, stack parsing, run parsing, drift, output, and tests.
3. Add stable desired/runtime attachment identity, slot allocation, operation
   phases, and topology-version persistence.
4. Refactor network preparation and release into single-NIC primitives while
   preserving whole-machine start/stop cleanup behavior.
5. Add typed QMP sessions, JSON arguments and errors, Unix descriptor passing,
   and deterministic attach cleanup to `internal/clients/qemu`.
6. Generate the supported hotplug-capable Q35 topology at start and use stable
   device/netdev identities for boot-time NICs.
7. Add a machine-network attachment service with validation, effect ordering,
   compensation, disagreement diagnostics, and reconciliation.
8. Add imperative attach/detach commands, completion, inspection, and exact
   output tests.
9. Teach stack resolution and `stack up` to apply valid
   NIC-only deltas through the same attachment service.
10. Add live acceptance and durable documentation, then remove this TODO and
    its roadmap row after acceptance.

## Verification strategy

- Canonical resolver tests for the default, CLI/stack overrides, provenance,
  invalid values, insufficient capacity, clone, and stack drift.
- State migration tests for machines below, at, and above the default of 8,
  including running legacy runtime rows.
- Stable attachment identity and slot-allocation tests across detach, attach,
  stop/start, clone, and reordered storage rows.
- QEMU command tests for root-port/slot creation, boot NIC placement, reserved
  device collisions, egress coexistence, and capacity limits.
- Unix-socket tests that verify actual `SCM_RIGHTS` TAP descriptor transfer and
  exact QMP commands without invoking QEMU.
- QMP attach tests for typed protocol errors, disconnects, partial netdev/device
  creation, and cleanup.
- Fault-injection tests before and after every saved, namespace, and QMP effect
  proving that retry or reconciliation converges.
- Detach lifecycle tests proving all runtime TAPs are released during the
  recycle and only desired NICs are recreated afterward.
- CLI exact-output tests for stopped, running, frozen, legacy, full-capacity,
  duplicate, stack-owned, declined confirmation, graceful stop, forced kill,
  restart failure, and successful operations.
- Dry stack tests for add, remove, reorder rejection, partial progress, and
  retry if stack reconciliation is in v1.
- Live rootless x86_64/Q35 acceptance through `build/bin/vm`: boot a Linux
  guest, attach a second network, verify its MAC and Ethernet traffic from the
  guest, confirm a detach-triggered guest restart, and verify that the removed
  NIC is absent while remaining NICs and durable intent are correct.
- Race tests, vet, and whitespace checks.

## Acceptance criteria

- A new machine resolves and persists `max_nic_slots: 8` when the property is
  omitted.
- Stack YAML and `vm run --max-nic-slots` override the default and reject a
  value smaller than the declared managed-NIC count.
- A stopped machine can add and remove desired managed networks without
  creating runtime state.
- A supported running Q35 machine can attach an available managed network and
  make the expected stable-MAC device present in QEMU without restarting.
- Live acceptance with a supported Linux image separately proves that the
  guest discovers the device and can exchange Ethernet traffic; this is
  evidence for that guest image and supported platform, not a guarantee for
  arbitrary guests.
- Detaching from a running machine requires confirmation, gracefully stops the
  old boot, removes desired intent, and starts a new boot without the NIC.
- `detach --force` performs the same saved-intent transition but skips the
  prompt and uses forced termination before restarting.
- A failed intent update leaves the VM stopped with its original desired NIC;
  a failed restart leaves it stopped with the NIC durably absent and reports
  that exact partial result.
- An operation interrupted after any external effect can be inspected and a
  later retry or reconciliation converges without duplicate devices or leaked
  managed TAPs.
- An old running VM receives a deterministic restart-required diagnostic and
  becomes hotplug-capable after a normal stop/start.
- Managed egress, multiple network namespaces, exports, pairs, port
  publications, probes, and ordinary stop/kill cleanup continue to work.
- No implementation or acceptance path invokes QEMU, TAP, or namespace tools
  outside the repository-built `vm` CLI except isolated client unit tests with
  fakes or Unix sockets.

## Risks

- Q35 requires hotplug-capable PCIe root ports prepared before device attach;
  slot layout can collide with vsock, probe serial, egress, storage, and future
  devices.
- Eight root ports add fixed QEMU topology even when a machine uses fewer
  networks.
- Detach intentionally disrupts the guest and may interrupt applications,
  unflushed guest filesystems, console sessions, and network services.
- A detach-triggered restart reapplies boot policy, port publications,
  networking, and probes; failures can leave the machine stopped after the NIC
  intent was successfully removed.
- Descriptor passing requires a scoped monitor session longer than current
  one-command control for live attach.
- A crash between SQLite, QMP, and namespace effects can create desired/runtime
  disagreement unless every phase is durably distinguishable.
- Existing ordinal NIC assumptions in display, stack drift, command building,
  and migration may hide coupling to guest PCI order.
- Custom `nic_model` strings currently combine a driver and properties; safe
  typed QMP hotplug requires normalizing those parts and reserving vm-owned
  `id`, `netdev`, `bus`, and address properties.
- Stack NIC reconciliation can intentionally leave partial topology changes
  when a later operation fails.
- Other architectures and custom machine types may expose different buses or
  live-attach behavior.

## Unresolved decisions

- Whether a later release also exposes `vm create --max-nic-slots`; the current
  accepted input surfaces are stack YAML and `vm run`.
- Whether the current fixed maximum of 16 becomes provider/topology-specific.
- Whether a later live-attach boundary also includes aarch64 `virt`; the
  current accepted live configuration is x86_64/Q35 with default
  `virtio-net-pci`.
- Which compound `nic_model` properties are supported for live attach and how
  provider-owned properties are rejected.
- How stack reconciliation obtains explicit authorization to restart one or
  more running guests: a prompt, an `--allow-restarts` flag, or another
  non-interactive contract.
- Whether explicit reconciliation extends `vm network reconcile`, gains a
  machine-scoped argument, or uses a separate command.
- Whether inserting a new stack NIC between existing entries is rejected as a
  reorder or accepted while preserving existing stable slots.

## Primary references

- [QEMU QMP reference: netdev, device, and descriptor commands](https://www.qemu.org/docs/master/interop/qemu-qmp-ref.html)
- [QEMU QMP protocol](https://www.qemu.org/docs/master/interop/qmp-spec.html)
- [QEMU Q35 PCIe hotplug example](https://www.qemu.org/docs/master/devel/vfio-mdpy.html)
- [Canonical machine specification](../docs/machine-specification.md)
- [Resource operations and recovery](../docs/operations.md)
- [Runtime process and network boundaries](../docs/design.md#process-boundaries)
