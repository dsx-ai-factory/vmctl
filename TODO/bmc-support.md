# BMC-managed virtual machines

Status: design exploration

An executable five-host precursor lives in `bmc-redfish-examples/`. It proves
the PXE inventory-to-install workflow and client-facing Redfish reset contract
without exposing QMP. Until the native binding and private external-BMC
transport in this plan exist, its temporary inventory environment relays the
recorded reset request in-band; it is not the final power-control mechanism.

## Feasibility

Yes: `vm` can launch a VM that acts as the BMC for one or more other VMs.
QEMU supports both an internal simulated BMC and an external BMC connection.
The external form can give a separate BMC appliance control over target power,
reset, NMI, watchdog, FRU, sensor, and in-band IPMI behavior.

This is virtual hardware management, not physical server management. It can
faithfully model useful IPMI/Redfish workflows, failure boundaries, and a
separate management network, but it cannot reproduce electrical behavior,
vendor silicon, or every platform-specific sensor without explicit models.

## Motivation

The toolkit already models DHCP, PXE, NAT, and workload roles as ordinary VMs.
A BMC role extends that idea to out-of-band lifecycle and platform-management
testing. It enables realistic bare-metal provisioning labs, Kubernetes node
recovery tests, Redfish/IPMI automation development, and failure injection
without requiring physical servers.

## Product goal

Launch a BMC appliance as an ordinary managed VM on an `admin` network, bind
one or more target machines to it, and let management clients use the BMC's
network APIs without exposing target QMP sockets.

The first supported relationship is one BMC appliance to one target. The data
model should permit one-to-many later, but v1 should avoid inventing chassis
semantics prematurely.

## Scope

- Define a durable BMC-to-target relationship by UUID.
- Add a BMC hardware/profile contract.
- Connect target QEMU to an external BMC simulator using a private transport.
- Present an in-band IPMI KCS device to a supported x86 target.
- Expose the BMC appliance's management API only on an explicit admin network.
- Support power on, graceful power off, hard power off, reset, status, and
  optional NMI through the BMC path.
- Preserve daemonless `vm` operation and private QMP Unix sockets.
- Include a minimal BMC appliance example and client-side verification.

## Non-goals for the first implementation

- Controlling physical machines.
- Full vendor-specific OpenBMC platform emulation.
- Shared chassis, blades, redundant BMCs, or multi-node sled semantics.
- Automatically exposing Redfish/IPMI to the host or physical LAN.
- Giving the BMC VM direct filesystem access to QMP sockets.
- Treating QMP itself as a network protocol.
- Live migration of a coupled BMC/target pair.

## Security boundary

QMP is equivalent to machine-owner access and must remain a local Unix socket
owned by `vm`. It must never be bridged directly onto the admin L2 network.

QEMU documents that an external BMC can reset, NMI, and power off a guest and
recommends a secure local connection. The BMC transport therefore needs:

- loopback-only or inherited-socket connectivity on the host side;
- per-relationship credentials or unguessable runtime endpoints where the
  selected protocol supports them;
- validation that the connecting BMC UUID matches the bound target UUID;
- no wildcard host listener;
- cleanup and reconciliation when either side exits; and
- explicit opt-in before exposing the BMC's client-facing API outside a managed
  admin network.

## Proposed CLI

Two ordinary machine records are linked by a relationship:

```sh
vm run --name rack1-bmc \
  --profile bmc \
  --network admin \
  lab/bmc

vm run --name rack1-node \
  --bmc rack1-bmc \
  --network admin \
  --network dataplane \
  lab/node
```

The exact `--bmc` syntax depends on multi-NIC support and is intentionally not
implemented before that plan. Binding errors if the BMC is missing, is not a
BMC-capable profile, is already exclusively bound, or does not share the
required admin/control topology.

Possible inspection commands:

```sh
vm bmc list
vm bmc status rack1-bmc
vm bmc targets rack1-bmc
```

Power actions should normally be exercised with a standard Redfish or IPMI
client against the BMC appliance. A later `vm bmc power ...` convenience
command may call that API, but must not silently bypass it through QMP.

## Data model

Keep capability and relationship separate:

```go
type BMCCapability struct {
    Protocol string `json:"protocol"` // initially "ipmi-external"
}

type BMCBinding struct {
    ID        string `json:"id"`
    BMCID     string `json:"bmc_id"`
    TargetID  string `json:"target_id"`
    CreatedAt string `json:"created_at"`
}
```

Machine profiles declare BMC capability; ordinary machine records reference
bindings by UUID rather than embedding mutable names. Runtime state records
only disposable endpoint/socket information.

Bindings survive stop/start. Destroying either endpoint fails while a binding
exists unless the caller explicitly removes the relationship. Clone does not
copy a live BMC binding by default.

## QEMU integration options

### Preferred first path: external IPMI BMC

For supported target machine types, add an external BMC backend and KCS
interface equivalent to:

```text
-chardev socket,...,reconnect-ms=...
-device ipmi-bmc-extern,id=bmc0,chardev=bmcchar
-device isa-ipmi-kcs,bmc=bmc0
```

The transport connects target QEMU to a simulator/controller owned by the BMC
appliance. It must be local/private even though the appliance's Redfish/IPMI
client API lives on the admin L2 network.

This path makes the target guest see an in-band IPMI device and lets the BMC
request QEMU-level power/reset operations without translating network requests
to exposed QMP.

### Bootstrap path: QEMU internal BMC simulation

QEMU's `ipmi-bmc-sim` is valuable for validating guest IPMI drivers, watchdog,
FRU, and sensor behavior, but it is not a separate BMC VM. Use it for early
backend tests, not as the final deliverable.

### Later interoperability: OpenBMC

A full OpenBMC image may become a BMC appliance profile when an appropriate
emulated board and external-host control adapter are stable. The first example
should prefer a small purpose-built appliance using an external BMC simulator
and a minimal Redfish/IPMI facade. This keeps the control relationship testable
without claiming broad OpenBMC board compatibility.

## Daemonless transport design

The transport must live as long as the two detached QEMUs without adding a
general host daemon. Candidate designs, in preferred investigation order:

1. Pass a connected Unix socket pair to the target QEMU and BMC QEMU as
   inherited file descriptors, with a small guest-facing virtio-serial adapter
   in the BMC appliance.
2. Use a loopback-only QEMU userspace-network host forward allocated from
   canonical runtime state, with the external BMC endpoint authenticated and
   bound to exactly one target.
3. Use a per-binding relay process only if QEMU cannot connect the endpoints
   directly. Such a relay is disposable runtime state, not a central daemon,
   and must be lifecycle-owned and reconciled like QEMU.

A proof of concept must choose one only after testing the external-BMC framing
and reconnect behavior shipped by the minimum supported QEMU version.

## Power semantics

Define observable state transitions precisely:

- `On`: target QEMU exists and reports a running or paused state.
- `GracefulOff`: BMC requests an orderly powerdown and waits for target exit.
- `ForceOff`: BMC causes immediate target termination after an explicit policy
  or timeout.
- `Reset`: QEMU resets the target without replacing its machine record.
- `PowerOn`: starts a stopped bound target through a pre-authorized runtime
  bootstrap mechanism.

Power-on is the hardest daemonless operation because no target QEMU exists to
receive a BMC command. The proof of concept must resolve this before claiming
complete BMC support. Options include a narrowly scoped per-binding launcher
owned by the BMC lifecycle, or defining v1 as power control only while the
target QEMU exists with `-no-shutdown`. The latter is simpler but less faithful
and must be clearly surfaced to users.

## Sensors, FRU, and console

Start with static inventory derived from canonical machine state:

- target UUID and name;
- CPU and memory configuration;
- image/profile identity;
- power state; and
- synthetic temperature/fan/voltage readings marked as simulated.

Do not present synthetic readings as real host hardware telemetry.

Serial-over-LAN can be added after power control. Target serial output should
flow through a dedicated QEMU chardev, not through QMP. Console authorization
must be independent from power authorization.

## Dependency on multi-NIC support

BMC support should follow `TODO/multi-nic-support.md` because the intended
topology separates:

- admin-plane Redfish/IPMI traffic;
- target dataplane traffic; and
- private BMC-to-target control transport.

The control transport is not an ordinary guest LAN merely because both VMs
also share an admin plane.

`TODO/dpu-emulation.md` extends this relationship to a composed node with two
independent BMCs: one for the host VM and one for the DPU VM. The BMC model must
therefore avoid assuming that one BMC implicitly owns every component in a
system or chassis.

## Implementation phases

1. Build a host-only proof of concept using QEMU's internal BMC simulator and
   verify in-band IPMI, reset, powerdown, watchdog, FRU, and sensor behavior.
2. Prototype `ipmi-bmc-extern` against a minimal external simulator and test
   reconnect and failure behavior on the minimum QEMU version.
3. Select and threat-model the daemonless BMC-to-target transport.
4. Add BMC capability and binding domain models with atomic-state tests.
5. Add target QEMU device generation and disposable runtime reconciliation.
6. Build the minimal BMC appliance image and admin-plane API example.
7. Implement and test the chosen power-on lifecycle mechanism.
8. Add serial console and richer inventory only after power semantics pass.
9. Update durable design documentation and remove this TODO file after
   acceptance.

## Verification strategy

- QEMU capability probe for `ipmi-bmc-sim`, `ipmi-bmc-extern`, and the selected
  KCS/BT interface on supported architectures.
- Command-generation tests with no real host port, interface, or address.
- Binding-state tests for names, UUID prefixes, deletion, clone, and stale
  runtime cleanup.
- Protocol integration tests for external-BMC reconnect and malformed peers.
- In-band target test using `ipmitool` to read device/FRU/sensor information.
- Out-of-band client tests over the admin network for status, reset, graceful
  off, force off, and power on.
- Failure tests for BMC crash, target crash, stale sockets, duplicated
  bindings, and control timeout.
- Security test proving the admin client cannot reach QMP or another target's
  control transport.
- Full race tests, vet, and live rootless integration.

## Acceptance criteria

- `vm` launches a BMC appliance and a separately managed target with a durable
  UUID relationship.
- The target guest detects an in-band IPMI device.
- A standard management client on the admin plane reads target identity and
  power state from the BMC appliance.
- Reset, graceful off, force off, and power on work through the BMC path and
  produce correct canonical target state.
- Restarting either endpoint reconciles or reconnects the private control
  transport without rebinding by hand.
- QMP remains a local private Unix socket and is unreachable from the admin
  plane.
- One BMC cannot control an unbound target.
- The solution remains rootless and does not require a central daemon.

## Risks

- Power-on may force a small lifecycle helper, challenging the daemonless
  model.
- QEMU external-BMC protocol support may differ by machine type or distro
  build.
- Full OpenBMC images are board-specific and expensive to build and boot.
- Redfish/IPMI authentication and secret storage broaden the security surface.
- A BMC/target circular lifecycle dependency can strand stale runtime state.
- QEMU power state and canonical `vm` state can diverge after out-of-band
  actions unless events are reconciled carefully.
- IPMI is legacy and security-sensitive; Redfish should be preferred for the
  client-facing example while retaining IPMI for hardware emulation.

## Unresolved decisions

- Whether v1 requires true power-on from a fully absent target process or
  accepts a persistent `-no-shutdown` target QEMU.
- Which minimal BMC simulator/appliance implementation to adopt.
- Whether Redfish is mandatory in the first deliverable or follows IPMI power
  control.
- Whether one-to-many bindings should be prohibited initially in the persisted
  schema as well as the CLI.
- How BMC credentials are generated, displayed, rotated, and stored.
- Which architectures and QEMU machine types receive in-band IPMI support.
- Whether serial-over-LAN is required for v1 acceptance.

## Primary references

- [QEMU invocation: IPMI BMC devices](https://www.qemu.org/docs/master/system/qemu-manpage.html)
- [QEMU QMP reference](https://www.qemu.org/docs/master/interop/qemu-qmp-ref.html)
- [OpenBMC documentation](https://github.com/openbmc/docs)
