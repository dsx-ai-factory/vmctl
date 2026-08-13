# BMC stack bindings

Status: planned

## Motivation

The BMC example declares appliances and nodes as VMs, but has no durable
relationship allowing Redfish power actions to control target QEMU lifecycle.

## Scope

- Declare BMC-to-target relationships in stack YAML.
- Persist bindings by canonical UUID and expose them for inspection.
- Mediate supported reset/power actions without exposing arbitrary QMP.
- Order binding and endpoint lifecycle safely during stack up/down.

## Non-goals

- General remote datacenter BMC discovery.
- Raw QMP or host shell access from a guest.
- Every Redfish resource or vendor extension.

## Proposed CLI

Add a VM field such as `bmc: <vm-key>`. Inspection appears in normalized stack
config and a read-only stack view.

## Data model

Add `BMCBinding {ID, BMCID, TargetID, Transport, CredentialRef}`; credentials
use secret references.

## Implementation phases

1. Specify the least-privilege transport and threat model.
2. Add binding state, validation, and dependency rules.
3. Implement power/reset mediation and reconciliation.
4. Replace the example's node-side relay with native verification.

## Verification strategy

Use authorization and malformed-request tests, stale UUID reconciliation, and
an end-to-end Redfish reset/power-off/power-on flow.

## Acceptance criteria

- A stack declares both BMC bindings without a node-side relay.
- A BMC can power-cycle only its bound target.
- Bindings survive CLI restarts and fail safely with absent endpoints.
- Stack down removes bindings first and leaks no credentials.

## Risks

Guest-to-host control expands the security boundary; reset races can conflict
with ordinary lifecycle commands.

## Unresolved decisions

- Vsock versus a constrained host proxy.
- Credential provider and rotation.
- First-version Redfish power actions.
