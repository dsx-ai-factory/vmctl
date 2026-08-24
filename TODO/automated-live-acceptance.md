<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Automated live acceptance

Status: in progress

Priority: HIGH

## Motivation

The repository now has a non-root launcher container, five disposable L1 host
images, seven default acceptance cases, a separate reusable-library case,
`just test-full` and `just test-library-full` entrypoints, and a scheduled
GitHub workflow. That baseline exercises real QEMU, Packer, PXE, systemd,
AppArmor, power control, host-network export, WireGuard/VXLAN, and OCI registry
transfer without sharing the developer's ordinary vm state.

The existing multi-L1 pairing case proves guest-transparent Ethernet between
independently managed amd64 hosts. It does not yet prove the preferred
heterogeneous lab topology: native aarch64 guests on an arm64 host paired with
native x86_64 guests on an amd64 host. Cross-ISA TCG remains valuable portable
coverage, but it is not a substitute for that architecture-native evidence.

The harness now publishes owner-only versioned per-cell records and one atomic
run summary. Scheduled runs tie those records to the exact source revision,
complete `vm version` output, immutable L1 reference and verified imported
image identity, topology, nested-KVM claim, phase result, timing, and cleanup
outcome, then retain the result directory for 30 days even after failure.

The reusable-library case now supplies maintained aarch64 TCG behavior: both
roots build and boot, their guest ISAs are checked live, and all capability
contracts pass. Its result record still describes the outer L1 as nested KVM;
the manifest does not yet encode mixed L2 acceleration or observed guest
capabilities. The remaining problem also includes bounded live evidence: there
is no redacted failure bundle, phase deadline/cancellation contract, explicit
cross-ISA result cell, or OCI manifest digest separate from the imported vm
image identity. These are quality and example-maintenance gaps, not core vm
1.0 release blockers.

## Scope

- Define a versioned, owner-only result manifest for every selected base and
  test case.
- Record the exact source revision supplied by the caller, binary version and
  build identity, L1 artifact digest, relevant host/L1 capabilities, scenario
  outcome, timing, cleanup outcome, and retained artifact paths.
- Add bounded setup, validation, destruction, and outer-L1 deadlines with one
  deterministic cancellation and cleanup path.
- Retain bounded redacted diagnostics for failures without copying Docker
  credentials, guest secrets, private keys, process environments, or complete
  state directories.
- Make native KVM and cross-ISA TCG coverage explicit matrix entries instead of
  inferring them from installed packages.
- Add a separately owned heterogeneous-host cell that runs each guest on its
  matching native ISA and proves DHCP, ARP/broadcast-dependent service, and
  bidirectional traffic across one paired managed network.
- Add release-relevant migration, interrupted-command, daemon-restart,
  stale-runtime, and cleanup-failure cases.
- Select the immutable subset of L1 bases and scenarios retained as scheduled
  example evidence.
- Upload retained manifests and allowed failure artifacts from scheduled and
  release-qualification workflows.
- Add NICo or other capacity-heavy example suites only on a runner class that
  owns their external dependencies and cleanup boundary; they never gate the
  core vm release.

## Non-goals

- Running every expensive guest installation on every pull request.
- Making `go test ./...` depend on KVM, root privileges, Docker, external
  downloads, NVCR, or files under `integration/`.
- Invoking QEMU, Packer, `qemu-img`, `ip`, or registry tools directly to bypass
  the repository-built `vm` CLI at either virtualization level.
- Treating the privileged launcher container as a faithful test of its shared
  physical-host kernel, systemd, or AppArmor policy.
- Storing NVCR passwords, Docker configuration, private SSH keys, or resolved
  guest environment values in manifests or artifacts.
- Claiming that one hosted or development workstation represents the complete
  support matrix.
- Running cases concurrently until their port, network, state, capacity, and
  cleanup ownership contracts are proven independent.

## Proposed CLI and data model

Keep the accepted repository entrypoints:

```sh
just check-l1
just test-full
just --justfile integration/Justfile build-push
just --justfile integration/Justfile run
```

Selection continues through explicit environment inputs such as
`VM_INTEGRATION_BASES`, `VM_INTEGRATION_TESTS`, `VM_INTEGRATION_TAG`, and an
externally supplied immutable run ID. A named scheduled-evidence mode or
separate Just recipe is warranted only if it changes required capabilities,
evidence, or skip policy; it must not be a loosely documented collection of
environment overrides.

Each run publishes one summary plus one case record beneath the owner-only
`integration/.work/<run-id>/results/` directory. The accepted v1 record is:

```go
type Record struct {
    Schema         string // vm.integration.result/v1
    RunID          string
    SourceRevision string
    VM             json.RawMessage
    Base           Base // name, immutable reference, imported image identity
    Test           string
    Topology       string
    Acceleration   string
    StartedAt      time.Time
    FinishedAt     time.Time
    Result         string
    FailedPhase    string
    CleanupResult  string
}
```

`Result` is currently `passed` or `failed`; a failed case must name its phase.
The run summary uses schema `vm.integration.run/v1`, records the requested base
and test selections, and embeds sorted case results. Artifact references and a
skip result remain future schema additions; artifact references will contain
semantic type, relative path, size, digest, truncation, and redaction status,
never an arbitrary host path.

The shell harness may remain the scheduler while its ownership and cleanup are
auditable. Move orchestration to a dedicated Go command only when typed
manifest evolution, cancellation, result aggregation, or multi-host scheduling
would otherwise become less reliable in shell. That command must still execute
the public repository-built binary rather than importing internal vm services.

## Implementation phases

1. Completed: publish atomic `vm.integration.result/v1` and
   `vm.integration.run/v1` documents in an owner-only result directory; retain
   scheduled results for 30 days.
2. Add per-phase deadlines, signal handling, and deterministic cancellation to
   the existing single- and multi-L1 harness paths. Cleanup status and phase
   failures are already recorded.
3. Add bounded failure collection and integrate the accepted diagnostic-bundle
   boundary when available.
4. In progress: retain `library-images` as the maintained aarch64 TCG guest
   cell. Its root and capability contracts are accepted; record observed L2
   architecture, acceleration, and capabilities in the result model rather
   than reporting only the outer L1's nested-KVM claim. Add or identify an
   explicit native-arm64 KVM result cell.
5. Add migration, daemon-restart, interrupted mutation, stale runtime, and
   deliberate cleanup-failure scenarios selected from durable product
   contracts and the recovery matrix.
6. The scheduled workflow retains result manifests for 30 days. Define the
   exact long-term example subset, time budget, and no-skip rules.
7. Run from immutable source revisions and immutable L1 digests, then retain
   the result summary independently from core release qualification.
8. Add a separately scheduled arm64-to-amd64 native-host pairing cell after its
   runner ownership, reachability, and cleanup boundary are stable; then
   evaluate NICo and a wider physical multi-host matrix.

## Verification strategy

- Harness checks prove the launcher user is non-root, requested L1 references
  resolve to immutable digests, run paths are unique, and cleanup targets only
  the current run identity.
- Manifest tests cover deterministic encoding, partial setup, validation
  failure, teardown failure, timeout, cancellation, skip, artifact truncation,
  and atomic publication.
- Redaction tests seed distinctive credentials, private keys, environment
  values, and unsafe paths and prove they do not occur in a retained artifact.
- Every required base preflights OS identity, systemd, AppArmor, KVM, TUN,
  vhost-vsock, disk, memory, and the installed vm binary before a case begins.
- Native and cross-ISA cells verify the observed accelerator and guest
  architecture from inside the L2 rather than relying on the stack request.
- Deliberate setup, validation, destroy, outer-L1, daemon, and launcher
  interruption cases prove bounded termination and idempotent cleanup.
- A clean dedicated runner executes the complete release subset twice from the
  same immutable source and L1 references without ambient vm state.
- Repository review periodically proves integration scripts do not invoke
  lower-level virtualization tools and test fixtures do not depend on mutable
  files under `examples/`.

## Acceptance criteria

- Every selected cell emits a valid atomic manifest even when setup,
  validation, teardown, or evidence collection fails.
- The scheduled matrix names exact bases, scenarios, acceleration modes,
  required capabilities, deadlines, and whether a skip is permitted.
- At least one real native-KVM cell and one maintained aarch64 TCG guest cell
  pass on their declared runner classes.
- A separately scheduled heterogeneous-host cell records native acceleration
  on both architectures and proves guest-transparent Ethernet across a paired
  network. It remains non-gating for the core 1.0 release.
- Failed runs retain useful bounded redacted evidence and report cleanup
  separately from the primary scenario result.
- Successful and failed cleanup leave no owned L1/L2 machines, namespaces,
  links, state, Docker configuration, or credentials unless explicit bounded
  failure retention was requested.
- Scheduled workflows retain manifests for an approved period tied to the
  exact source revision and L1 digests.
- A failed, skipped, or unavailable example cell is visible but never blocks
  the core vm release.
- Capacity-heavy NICo and physical multi-host results never silently substitute
  for missing core release cells.

## Risks

- Nested KVM may be unavailable on hosted runners even when `/dev/kvm` is
  visible to the launcher.
- A privileged launcher has substantial control of its dedicated worker despite
  its non-root normal process identity.
- Ubuntu 26.04, Rocky 10, PXE installation, multi-L1 topologies, and TCG can
  exceed practical scheduled budgets.
- Mutable base tags, package mirrors, and image downloads can make results
  irreproducible or flaky.
- Failure artifacts can leak credentials or grow without bound if collection
  and retention are not centralized.
- A shell harness can accumulate cancellation and aggregation edge cases as the
  result model expands.
- A green narrow matrix can create false confidence about other supported
  distributions, kernels, QEMU versions, and hardware.

## Unresolved decisions

- Which Debian, Ubuntu, and Rocky bases and which existing scenarios remain in
  the scheduled evidence matrix.
- How mixed L2 architecture and acceleration observations are represented
  without overloading the outer L1 acceleration field.
- The NVCR organization, repository prefix, immutable tag convention, and base
  retention policy.
- Which self-hosted runner classes own native amd64 KVM, native arm64 KVM, TCG,
  routed pairing endpoints, physical multi-host cleanup, and NICo capacity.
- Artifact size limits, redaction owner, and upload policy for future failure
  bundles. JSON result manifests are retained as workflow artifacts for 30 days.
- Whether scheduled evidence uses a distinct recipe or a checked-in matrix
  consumed by the ordinary harness.
- When scheduling complexity justifies replacing the shell orchestrator. Typed
  manifest construction and atomic publication already live in a Go command.
