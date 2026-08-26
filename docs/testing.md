<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Testing contract

The repository uses several test layers because no single layer can establish
the behavior of a local-first lab infrastructure tool. Statement coverage is
supporting evidence, not the acceptance target. Full acceptance must cover
host-local machine orchestration and the guest-transparent network boundary
between independently managed lab hosts.

## Test levels at a glance

The internal and host-safe integration suites are both Go suites. They do not
mean literally zero system calls: these tests may use temporary files, local
SQLite databases, loopback or Unix sockets, and child test processes. They do
not invoke QEMU, Packer, `ip`, `wg`, `systemctl`, AppArmor, Docker, or a remote
registry; they do not mutate the host network, service manager, security
policy, or ambient VM state.

| Level | Purpose | Real effects | Local command | Automation |
| --- | --- | --- | --- | --- |
| Internal | Package, state, service, CLI, adapter-construction, and simulated workflow behavior in the normal production build | Temporary per-test files, SQLite, local sockets, and controlled child helpers only | `just test` | Every pull request and `main` push |
| Host-safe integration | The internal suite plus fail-before, fail-after, cleanup recursion, and clean-retry convergence using the test-only action controller | Same host-safe boundary as internal tests | `just test-integration` | Every pull request and `main` push |
| Race and static | Concurrency diagnostics, gosec, vet, Staticcheck, and compilation of every command | Host-safe analysis and build output | `just test-race`, `just gosec`, `just vet`, `just staticcheck`, `just build` | Every pull request and `main` push |
| Opt-in host integration | One explicitly selected real host or remote boundary | Only the named test's documented host mutation or remote access | Test-specific environment variable or Just target | Manual |
| Full nested-L1 acceptance | Real QEMU, Packer, namespaces, systemd, AppArmor, WireGuard/VXLAN, PXE, guest boot, registry transfer, and the two-host lab network boundary inside disposable L1 hosts | Dedicated amd64 worker using KVM when available and TCG otherwise, plus disposable L1/L2 machines | `just test-full` | Every `main` push, daily from `main`, and manual dispatch |
| Focused Kubernetes L1 acceptance | MicroK8s, Multus, the systemd-free runtime container, guest boot, pod replacement, and runtime reconciliation inside one disposable Ubuntu L1 | Dedicated amd64 worker with nested KVM plus disposable L1/L2 machines | `VM_INTEGRATION_BASES=ubuntu-24.04 VM_INTEGRATION_TESTS=k8s-vm-runtime just test-full` | Manual before Kubernetes or runtime-supervision contract changes |
| Reusable-library nested acceptance | Both Ubuntu 26.04 root architectures and every shared DHCP/DPU/NAT/PXE image, including layer ancestry and live service behavior | Six NVCR-published image builds followed by one combined Ubuntu 26.04 L1 topology | `VM_INTEGRATION_BASES=ubuntu-26.04 VM_INTEGRATION_TESTS=library-images just test-full` | Parallel build pipeline plus L1 acceptance on every `main` push, daily from `main`, and manual dispatch |

The three canonical suite entrypoints are:

```sh
just test
just test-integration
just test-full
```

Each step increases scope. `test` exercises the normal production build,
`test-integration` recompiles the host-safe suite with recovery instrumentation,
and `test-full` exercises the real product through nested L1 and L2 machines.

Reusable images have an additional full-system selection:

```sh
VM_INTEGRATION_BASES=ubuntu-26.04 \
VM_INTEGRATION_TESTS=library-images \
just test-full
```

The selection is separate from the default test list because the ARM root and
DPU child are built and booted under TCG and are materially slower than the
amd64 images. CI builds both roots in
parallel, then builds the DHCP, DPU, NAT, and PXE children in four parallel
jobs. The combined `library-images` L1 case starts only after every publication
succeeds, pulls the six revision-tagged images from NVCR, and exercises them
together. The ordinary `simple-pxe` case also uses the shared DHCP, NAT, and
PXE recipes, so the default suite continues to cover their build composition
in a real PXE install.

After publication, the workflow creates one default L1 job for each of Debian
13, Ubuntu 22.04, Ubuntu 24.04, Ubuntu 26.04, and Rocky 10.2, plus the combined
Ubuntu 26.04 library job. At most three of these six jobs run concurrently.
Tests remain sequential inside each OS job so its L1 setup and image pull are
shared without expanding the workflow into a per-test matrix.

The pull-request gate is equivalent to:

```sh
just install-check-tools
just check-ci
```

That gate begins with `just check-license`'s Apache-2.0 header contract, then
runs the internal, recovery, race, vet, and build checks. The GitHub workflow
expands the same operations into separately named steps.
The gosec gate requires every inline suppression to name the suppressed rule
and explain why the flagged operation is safe. The one-time installer writes
the pinned gosec and Staticcheck binaries under the ignored `build/tools/`
directory; both required GitHub workflows install those versions before
running the gate.

The required GitHub status is **Build and unit tests** in the **Required CI**
workflow. Repository administrators must add that status to the `main` branch
ruleset; a workflow file creates a check but cannot by itself prevent a merge.
The scheduled L1 workflow is deliberately not a merge gate because it is slow,
depends on a clean amd64 CI runner with enough memory and storage, and validates
the integrated system rather than deterministic pull-request behavior. KVM
improves its speed, while TCG remains an accepted execution mode. The five
default OS jobs and combined library job also run for every commit pushed to
`main`, but only after the reusable-library build pipeline succeeds. Changes to
the L1 image definitions or build harness first rebuild and publish the rolling
NVCR L1 image set; all six acceptance jobs wait for that publication job as
well.
Scheduled runs and manual runs consume the configured L1 tag while publishing
library images under the exact source revision.

## Required layers

### Pure unit tests

Deterministic parsing, encoding, identity, validation, and formatting belong in
small package-local tests. These tests should cover valid round trips,
boundaries, malformed input, and stable user-facing errors. Examples include
MAC derivation, probe durations, image manifests, pairing tokens, project
configuration, and diagnostic rendering.

### State and migration tests

SQLite behavior is tested through real temporary databases, not mocked SQL.
Tests cover fresh state, round trips, restrictive references, transactional
rollback, concurrency, deletion, corruption, and upgrades from the preceding
accepted migration. A new migration must update the fresh-schema assertion and
add an upgrade fixture before production readers depend on the new shape.

### Orchestration tests

Lifecycle and CLI tests use narrow fakes at external boundaries while retaining
real domain and state behavior. They assert mutation order, rollback,
idempotency, dependency closure, standard streams, exit status, and structured
diagnostics. A fake should model an external boundary, not reimplement the
production algorithm under test.

Operation tests exercise direct resource-service methods and inject failures
at external and durable-state boundaries. For every workflow, tests prove:

- resolution and validation failures leave SQLite, files, runtime, and
  remote systems unchanged;
- race-sensitive prerequisites are rechecked at the mutation transaction;
- every ordered external effect either converges on retry, is compensated in
  reverse order, or leaves durable incomplete state for reconciliation;
- the primary classified cause survives compensation failure, with cleanup
  failures retained as related causes;
- a post-mutation observation failure preserves the successful mutation and
  reports the required inspect or reconcile action; and
- reconciliation cannot overwrite declared configuration from stale runtime
  observations.

The cross-resource operation and recovery contract is recorded in
[operations.md](operations.md).

### Tool-adapter and simulated integration tests

Every production third-party executable or protocol is isolated behind a thin
semantic package. Code above that boundary passes typed intent and does not
construct arguments or parse tool output. A source test rejects imports of
`internal/subprocess` and construction of `os/exec` commands outside dedicated
tool packages and the shared `internal/subprocess` implementation. Internal
discovery code may use `exec.LookPath`, which locates an executable without
invoking a third-party process.

Stateful dry tool implementations run the real application and CLI workflows
against real temporary SQLite and filesystem state. They record deterministic
typed actions and support failures before an effect, after a partial or
ambiguous effect, during observation, and during cleanup. Tests assert durable
state, action order, diagnostics, retry, and reconciliation instead of treating
the simulator's internal implementation as the behavior under test. Dry tool
implementations are test infrastructure and do not define a public CLI dry-run
mode.

The daemon transport tests exercise owner-only Unix sockets, peer identity,
working-directory and environment forwarding, descriptor-backed standard
streams, exit status, service-unit rendering, and clean shutdown. The QEMU dry
client drives machine lifecycle integration. The IP dry client
drives namespace, bridge, TAP, and network-export lifecycle integration,
including rollback after injected pre-effect publication failure. Both suites
use real temporary SQLite state; live adapter tests retain exact command and
descriptor-boundary construction inside the owning tool package.
The WireGuard dry client drives pair reconciliation, observation, and removal
against real pair and network records, while its live-package tests own exact
`wg` construction, typed peer-stat parsing, and IP-link composition.
The combined external-tool CLI fixture builds an image with dry Packer, creates
its overlay with dry `qemu-img`, starts it with dry IP/QEMU clients, and opens a
dry SSH session while using real temporary SQLite and filesystem state. It also
proves retry convergence after an ambiguous Packer result and a pre-effect
overlay failure. Host setup tests compose the APT, APT-repository, AppArmor,
udev, module, and ACL dry clients and assert typed effects and stop boundaries.

The getting-started simulated integration suite executes the documented CLI
journey against checked-in stack files. It explicitly builds the reusable
Ubuntu root, authorizes the format-0.2 NAT and DHCP child builds, and proves
that plain later `stack up` calls reuse those catalog images. It also covers
host readiness output, validation and normalized configuration, stack and
per-machine lifecycle, guest shell commands, port publication, imperative
networks, adding a second node, two independent host state directories
exchanging pair tokens, explicit pair reconciliation, and the cross-host guest
ping command. The independent state directories model the lab contract:
pairing joins selected Ethernet segments without creating global stack or
placement state. The suite verifies real catalog state and typed Packer,
`qemu-img`, IP, QEMU, SSH, and WireGuard action traces without invoking those
host tools.

The same journey has a recovery matrix at semantic external-effect
boundaries. It proves that an ambiguous second image build creates no stack
resources, partial machine creation retains the completed dependency, retry
does not restart machines after a readiness observation failure, a partially
completed stack teardown resumes safely, and configured pairing converges
after an injected WireGuard failure. Cleanup cases combine a primary QEMU
start failure with a TAP deletion failure, then with simultaneous TAP and
namespace-stop failures. They assert exact CLI diagnostics, every attempted
cleanup action, preserved namespace anchors and runtime state, deterministic
multi-cause retention, and convergence on retry. Each case asserts both
durable catalog state and dry-client actions before and after retry.

### Generated and custom recovery cases

Mutation effects use `action.Do` or `action.DoValue` with a required human
description. Recovery builds discover the ordered plan for the current code,
then inject before and after each occurrence and retry from a fresh client or
process. Descriptions explain traces; they are not stable action IDs, and test
targets are regenerated from each baseline run.

Failure-only cleanup plans are explored recursively to a maximum depth of
three. Any deeper plan is reported as an explicit coverage gap.

The reusable service runner currently covers network create and export,
machine create/start/stop/kill/freeze/unfreeze, port publish/unpublish, image
build/publication, and network-pair reconciliation/removal with canonical
SQLite, managed-file, and dry-runtime oracles. Network and image deletion have
focused ambiguous-catalog-commit cases: once the store confirms that removal
committed, each service completes the already resolved runtime or artifact
cleanup instead of abandoning it.

Machine lifecycle concurrency uses two independently opened state stores to
model separate daemon-child processes. The concurrent-start regression holds
one worker inside the runtime start effect, proves the second worker waits on
the shared machine claim, and then asserts one QEMU start, no compensating
stop, one invalid-state loser, and a running catalog record with the winner's
boot identity. State tests separately prove that claims for different machine
IDs proceed independently.

Generated single-action cases are supplemented by custom cases for mutations
with several possible partial states, concurrency and crash windows,
data-dependent failure branches, filesystem safety failures, and partially
accepted remote protocols. Each custom case states its initial scenario,
trigger, possible partial states, canonical oracle, recovery operation, and
test tier. The maintained design and custom-case template are in
[the mutation recovery TODO](../TODO/mutation-sdk-and-recovery-matrix.md).
QEMU NIC hotplug is one such scripted-protocol case: `device_add` failure must
be followed by `netdev_del`, and the same attachment must then succeed on a
clean retry without retaining a partial backend. Machine-scoped reconciliation
adds structured `query-pci` and QOM netdev observation, owned-TAP observation,
boot-ID rechecks, netdev-only cleanup, and ambiguous-success recovery before
the nested live case proves guest discovery and traffic.

### Process and kernel-bound tests

QEMU, QMP, `qemu-img`, Packer, SSH, host networking, namespaces, WireGuard,
VXLAN, and subprocess capture are tested first through exact command/protocol
construction and injected failures. Disposable namespace tests exercise safe
kernel behavior where possible. Tests must not require a developer's ambient
host network or mutate unrelated host state.

### Live acceptance

Guest boot, DHCP/PXE, SSH/vsock, Kubernetes, Redfish, port publication,
cross-host lab networking, and transferred-image boot require live acceptance.
These flows use `vm --state-dir .state`; they never invoke Packer, QEMU,
`qemu-img`, namespace tools, or hypervisor helpers directly to bypass the CLI.
Live evidence complements unit tests and does not excuse missing tests for
deterministic logic.

The maintained nested harness, base images, test cases, runner requirements,
and commands are documented in the
[integration guide](../integration/README.md). The daily workflow is scheduled,
non-gating example evidence from `main`; the core 1.0 release does not depend
on those examples. The `release-install` case is the exception in purpose, not
in scheduling: it automates the core clean-artifact qualification flow, but only
an accepted run from the exact release-candidate revision supplies release
evidence. Every run atomically publishes a versioned JSON summary and
per-cell records containing the source revision, complete `vm version` document,
L1 reference and image identity, topology, timing, phase outcome, acceleration,
and cleanup outcome. The scheduled workflow retains that result directory for
30 days even when the matrix fails. Acceleration identifies the outer L1 mode;
the library case proves the nested amd64 and aarch64 guest ISAs from inside the
guests and does not require per-L2 acceleration telemetry.

Direct runtime process reconciliation was accepted at source revision
`78fab40` by nested-KVM run `direct-runtime-78fab40-20260826-02` on Ubuntu
22.04. Its `release-install` record and cleanup both passed after rebuilding and
verifying the release archives, then exercising daemon restart, abrupt daemon
death and stale-worker pruning, uninstall and reinstall, explicit runtime
teardown, user-manager teardown, and host reboot without automatic VM restart.

## Critical contract map

| Contract | Primary tests | Additional evidence |
| --- | --- | --- |
| State durability and migrations | `internal/state` | CLI restart and live flows |
| Image identity, versions, import, deletion | `internal/imageartifact`, `internal/state`, `internal/cli` | transferred-image live boot |
| Machine specification, creation, lifecycle, and QMP control | `internal/machinespec`, `internal/lifecycle`, `internal/state`, `internal/clients/qemu`, `internal/backend/qemu`, `internal/cli` | rootless QEMU acceptance |
| Network attachment, export, and cleanup | `internal/clients/ip`, `internal/network`, `internal/reconcile`, `internal/cli` | disposable namespaces and live stacks |
| Pair tokens, keys, lifecycle, and cross-host state | `internal/pairing`, `internal/state`, `internal/cli` | two-host guest DHCP acceptance |
| Stack schema and orchestration | `internal/stack`, `internal/cli` | checked-in example acceptance |
| Guest environment and config drives | `internal/guestenv`, `internal/cli` | live cloud-init environment boot |
| Probes, shell, and vsock identity | `internal/probe`, `internal/readiness`, `internal/shell`, `internal/vsock` | live shell and health checks |
| Structured errors and debug artifacts | `internal/diagnostic`, boundary package tests | repository-built CLI error checks |
| Host setup and dependency inspection | `internal/host`, `internal/acceptance` | explicit setup dry runs |
| User daemon, command transport, direct runtime identity, and startup reconciliation | `internal/vmd`, `internal/reconcile`, `internal/clients/qemu`, `internal/clients/ip`, `internal/cli` | repository-built daemon replacement, stale-worker pruning, logout, user-manager teardown, and reboot acceptance |

The Linux AF_VSOCK dial syscall, privileged namespace realization, and actual
hypervisor behavior are intentionally not treated as ordinary unit-test
targets. Their deterministic inputs and failure classification are unit-tested;
their system behavior is accepted live. Packer and QEMU behavior is accepted
through repository-built CLI flows.

## Error tests

User-facing error tests assert the stable classification, summary, ordered
fields, and optional hint. They should use `errors.Is` or `errors.As` to verify
retained causes while ensuring the ordinary rendered message does not expose
raw OS, repository, or subprocess text. Tests may assert an exact complete
message when the CLI contract is intentionally stable; otherwise they should
avoid coupling to irrelevant internal wording.

Every meaningful external boundary should cover the applicable cases:

- missing input or resource;
- permission denial;
- malformed or corrupt data;
- process start, nonzero exit, signal, timeout, and cancellation;
- partial I/O or interrupted mutation;
- rollback and retry;
- concurrent mutation where state ownership can race.

## Coverage review

Write the coverage profile outside tracked source:

```sh
go test -coverprofile=/tmp/vm.cover ./...
go tool cover -func=/tmp/vm.cover
```

Package percentages are diagnostic signals only. Low coverage in a syscall
adapter may be acceptable when its construction and live boundary are covered;
high coverage in a parser does not excuse a missing corruption or rollback
case. The project does not impose a numeric coverage floor.

## Required verification

Normal feature verification is proportional to risk. Before completing a
cross-cutting or persisted-state change, run:

```sh
just check-ci
```

Also check changed text for trailing whitespace and stale local references.
Use Git-based checks only when the current working context explicitly permits
the corresponding Git operation.

Run the smallest relevant live acceptance whenever a change affects external
command construction, privilege boundaries, lifecycle ordering, artifact
compatibility, or guest-visible behavior. Record newly accepted live contracts
in the relevant durable feature document.
