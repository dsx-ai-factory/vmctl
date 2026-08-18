# QEMU software-emulation mode without KVM

Status: proposed; not implemented

Priority: MEDIUM

## Motivation

Some development, CI, nested-virtualization, and backup hosts cannot create KVM
VMs even when QEMU itself is available. The current backend always selects
`accel=kvm`, so those hosts cannot run `vm` workloads or acceptance tests.

`vm` should offer an explicit QEMU TCG mode that trades performance for
portability without silently changing a stack's execution characteristics.

## Scope

- Add an explicit software-emulation accelerator selection for QEMU-backed
  machines and stacks.
- Support x86_64 guests on x86_64 hosts first, with a clear path to supported
  cross-architecture emulation later.
- Select a TCG-compatible CPU model and machine configuration instead of
  emitting KVM-only options.
- Report the effective accelerator in machine inspection, stack output, and
  diagnostics.
- Make readiness timeouts and recommended resource presets account for slower
  software emulation.
- Extend host readiness output to distinguish QEMU availability from KVM
  availability.

## Non-goals

- Automatically falling back from KVM to TCG after a failed launch.
- Claiming production performance or timing equivalence with hardware
  virtualization.
- Emulating arbitrary architectures in the first delivery.
- Hiding missing KVM when a machine explicitly requires it.
- Replacing host dependency checks or fixing broken device permissions.

## Proposed CLI and data model

One-shot execution:

```sh
vm run --accelerator tcg <image>
```

Stack configuration:

```yaml
vms:
  node:
    image: example/node
    accelerator: tcg
```

Supported values initially are `kvm` and `tcg`; the default remains `kvm`.
The selected accelerator is persisted on the machine record and treated as an
immutable runtime-defining property for stack drift checks. Image metadata may
provide a default, but an explicit VM or stack value wins.

## Implementation phases

1. Add accelerator validation, domain persistence, migration, inspection, and
   stack drift handling.
2. Teach the QEMU backend to emit KVM or TCG machine/CPU arguments without
   silently retrying another accelerator.
3. Add CLI flags, YAML, completion, help, and structured diagnostics.
4. Adjust probe and stack readiness guidance for expected TCG slowness.
5. Run KVM-disabled acceptance, document the durable contract, update
   implementation status, and remove this TODO.

## Verification strategy

- Backend argument tests prove `kvm` emits KVM acceleration and `tcg` emits no
  KVM-only machine or CPU options.
- Parser and stack tests reject unknown accelerators and detect immutable
  accelerator drift.
- Exact-output tests distinguish unavailable KVM from unavailable QEMU and
  recommend explicit TCG only when the workload supports it.
- Acceptance launches and reaches readiness with `/dev/kvm` unavailable while
  using only `vm` lifecycle commands.
- Negative acceptance proves the default KVM launch fails clearly and never
  changes to TCG on its own.

## Acceptance criteria

- A supported host with QEMU but no usable KVM can boot an x86_64 VM through
  explicit TCG configuration.
- Inspection shows the requested and effective accelerator.
- Default behavior remains KVM and never silently degrades performance.
- Stack reconciliation detects an accelerator change before replacing runtime.
- KVM and TCG machines retain the same disk, network, environment, probe, and
  lifecycle contracts where QEMU supports them.

## Risks

- TCG can be dramatically slower and may trigger misleading readiness or
  health failures.
- CPU feature differences can change guest behavior and invalidate images that
  assume host CPU passthrough.
- Cross-architecture support broadens firmware, machine type, and image
  compatibility requirements.
- Users may select TCG accidentally and mistake poor performance for a product
  regression.

## Unresolved decisions

- Should the CLI call the value `tcg`, `software`, or expose both with one
  canonical persisted value?
- Should accelerator defaults live in image metadata, a stack-level default,
  or only per VM?
- Which CPU model should x86_64 TCG use by default?
- Should explicit TCG automatically extend readiness timeouts, or only print
  recommended settings?
- When should cross-architecture TCG become supported, and how are firmware
  artifacts selected?
