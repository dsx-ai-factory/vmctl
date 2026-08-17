# Reproducible stack lockfiles

Status: planned

## Motivation

Stack YAML can refer to mutable image names, profile definitions, build inputs,
and environment-dependent defaults. A lockfile should capture the exact
artifacts and resolved non-secret contracts needed to reproduce or audit a lab
on another compatible host.

## Scope

- Record exact image identities, profile suite and definition digests, build
  digests, architectures, and resolved hardware defaults.
- Record stack schema and minimum compatible VM version.
- Detect stale locks before builds or mutations.
- Support intentional lock refresh with a deterministic diff.
- Preserve portable source references separately from host-resolved paths.
- Integrate with image export/import and future remote image transport.
- Exclude resolved secrets and host-specific runtime observations.

## Non-goals

- Vendoring images or build contexts inside the lockfile.
- Guaranteeing byte-identical guest execution across different QEMU or CPU
  implementations.
- Replacing state ownership, stack plans, or image-content verification.
- Resolving mutable internet sources that image recipes did not themselves pin.
- Automatically updating locks during ordinary `stack up`.

## Proposed CLI and data model

```sh
vm stack lock -f vm.yaml
vm stack lock --check -f vm.yaml
vm stack lock --update -f vm.yaml
vm stack plan -f vm.yaml --locked
```

The default path is `vm.lock.yaml` beside the stack. The versioned document
records the stack source digest, normalized logical resources, immutable image
hashes, profile provenance, build-context digests, resolved machine defaults,
and compatibility requirements. Entries are ordered deterministically.

## Implementation phases

1. Define what is portable, host-specific, mutable, secret, and lockable.
2. Specify the strict versioned schema and deterministic encoder.
3. Generate and check locks without mutation.
4. Make locked build/up/plan resolve exact image and profile identities.
5. Add explicit refresh diffs and missing-artifact guidance.
6. Exercise export/import and reproduction in a second state directory and host.

## Verification strategy

- Reordered-YAML, relative-path, identical-build, profile-change, image-retag,
  missing-artifact, architecture, and future-version fixtures.
- Golden deterministic lockfiles across repeated runs.
- Redaction tests proving environment and secret values never enter the lock.
- Reproduce a stack in an isolated state directory using imported exact images.
- Cross-host acceptance with compatible and deliberately incompatible hosts.

## Acceptance criteria

- `lock --check` detects every mutable identity change before stack mutation.
- A locked stack selects exact artifacts rather than current mutable names.
- Lockfiles are deterministic, reviewable, portable, and safe to commit when
  the source stack is safe to commit.
- Missing artifacts produce precise export/import or build guidance.
- Compatibility failures distinguish unavailable artifact from unsuitable host.

## Risks

- Lockfiles can imply reproducibility beyond CPU, firmware, and QEMU reality.
- Recording resolved paths or defaults can accidentally make locks host-specific.
- Build-context digests do not prove remote dependencies were pinned.
- Lock and state identities can diverge during interrupted updates.

## Unresolved decisions

- Whether one lockfile may describe multiple host architectures.
- Whether the lock includes normalized stack content or only its digest.
- How external networks and paired cross-node segment identities are represented.
- Whether `stack up` automatically requires an existing lock in a future mode.
- How lock refresh interacts with stack planning and recreation approval.
