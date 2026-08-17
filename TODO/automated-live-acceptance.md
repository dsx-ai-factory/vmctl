# Automated live acceptance

Status: planned

## Motivation

The repository records substantial live acceptance, but most accepted flows
are manually initiated and their evidence is summarized in documentation.
Kernel namespaces, QEMU, PXE, Redfish, AF_VSOCK, and cross-host networking need
repeatable automation so regressions are found before release.

## Scope

- Define fast, privileged single-host, nightly, and multi-host acceptance tiers.
- Run all VM operations through `build/bin/vm --state-dir .state`.
- Automate disposable state, bounded deadlines, diagnostics, and cleanup.
- Exercise KVM where available and explicit TCG after the software-emulation
  plan is implemented.
- Retain machine-readable results and redacted failure artifacts.
- Add migration, interruption, restart, and stale-runtime scenarios.
- Link implementation-status claims to accepted run identities.

## Non-goals

- Running every expensive guest installation on every commit.
- Making unit tests depend on KVM, root privileges, or external downloads.
- Invoking QEMU, Packer, or networking helpers directly to bypass `vm`.
- Treating one hosted runner configuration as the complete support matrix.

## Proposed CLI and data model

This project initially adds repository test entrypoints rather than public VM
commands:

```sh
just acceptance-fast
just acceptance-host
just acceptance-nightly
just acceptance-multihost
```

Each run writes an owner-only result manifest containing suite, binary version,
source revision, host capabilities, start/end times, result, scenario steps,
and artifact paths. Secret values and resolved credentials are never recorded.

## Implementation phases

1. Define tier membership, prerequisites, time budgets, and cleanup contracts.
2. Build a shared harness around repository-built CLI invocations.
3. Automate rootless lifecycle, image transfer, port publication, and a small
   boot flow on one host.
4. Add PXE, Redfish, behavioral DPU, Kubernetes, and interruption suites.
5. Add scheduled two-host WireGuard/VXLAN acceptance and retained evidence.
6. Integrate accepted run references with release verification.

## Verification strategy

- Harness self-tests for timeout, cancellation, partial failure, redaction, and
  cleanup after simulated command failures.
- Deliberately fail each suite and prove useful artifacts survive.
- Kill the harness and CLI at selected mutation boundaries, then rerun cleanup.
- Run on clean hosts rather than relying only on the development workstation.
- Periodically audit that acceptance scripts contain no lower-level VM bypasses.

## Acceptance criteria

- Every documented live contract maps to a named automated or explicitly manual
  scenario.
- Required release suites produce durable pass/fail manifests.
- Failed runs preserve bounded, redacted diagnostics and leave no owned VMs,
  namespaces, links, or state unless retention was requested.
- At least one KVM and one TCG-capable environment exercise real QEMU startup.
- The cross-host suite detects peer loss, MTU disagreement, and cleanup drift.

## Risks

- Guest builds and upstream downloads can make results slow or flaky.
- Privileged runners can retain unsafe host mutations after harness failure.
- Large artifacts can leak credentials or overwhelm storage.
- A green narrow matrix can create false confidence about other hosts.

## Unresolved decisions

- Which CI or self-hosted runner system owns privileged and multi-host capacity.
- Which flows gate every commit, merge, prerelease, and final release.
- How long result manifests and large logs are retained.
- Whether live examples use prebuilt imported images or rebuild from source.
- How implementation-status documentation references external run evidence.
