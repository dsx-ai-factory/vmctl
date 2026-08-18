# Code organization

File length is a review signal, not a limit. A Go file should be reviewed when
it grows beyond roughly 500 lines, and a file above 1,000 lines needs either a
clear responsibility-based split or a recorded reason to remain whole. Package
ownership and change boundaries matter more than reaching a particular count.

## Accepted boundaries

The 2026-08-17 CLI harness migration established a separate command boundary:

- `internal/cli/harness.go` owns the declarative urfave/cli command tree,
  aliases, typed public options, generated help, project/global option setup,
  and conversion of parser failures into structured diagnostics.
- `internal/cli/cli.go` owns dependency assembly, shared operation helpers,
  diagnostic rendering, and lightweight machine/network command adaptation
  that has not yet earned a family file. Raw user options do not reach these
  operations; the harness passes positional arguments and typed option values
  after urfave/cli parsing and validation, without serializing and reparsing
  flags.
- Command-family files are protocol adapters: they retain syntax validation,
  typed request construction, rendering, and exit-code mapping. Resource
  lookup, validation, filesystem preparation, state/runtime mutation,
  compensation, and reconciliation belong to resource services. Remaining
  command-owned workflows are migration gaps, not accepted ownership.
- `internal/lifecycle` owns the `MachineService` and direct machine creation,
  clone, power-transition, publication, and destruction operations plus their
  validation, compensation, and recovery ordering. `internal/cli/machine.go` still
  resolves imperative create/run inputs, while clone and lifecycle adapters
  pass already-parsed requests to the service.
- `internal/network` owns direct network creation and destruction in addition
  to export and observation services. Linux runtime policy is
  split across `AttachmentService`, `ExportRuntime`, and `PairRuntime`; there
  is no all-purpose Linux manager. A small unexported namespace coordinator
  shares persistence and consumer checks without implementing a public runtime
  interface. These services delegate namespace and link effects to
  `internal/tool/ip` and peer effects to `internal/tool/wireguard`.
  The observation service owns runtime reconciliation, default-network
  materialization, catalog/export joins, resource lookup, bounded runtime
  observation, and diagnostic classification for network list, inspect, and
  reconcile. Direct CLI and stack workflows pass explicit ownership policy
  through the mutation boundaries; adapters retain rendering and stack-specific
  error guidance.
- `internal/pairing` owns pair exchange, runtime repair,
  removal, and fresh status observation. `PairingService` joins saved pairs to
  bounded runtime observations for list and inspect, and reconcile returns the
  post-reconcile status. It also classifies presentation-neutral repair hints from
  exchange, schema, runtime, and handshake state. Pair command adapters retain
  fingerprint confirmation, token rendering, warnings, tables, command hints,
  and JSON output.
- `internal/image` owns typed image build, local import/export, deletion, and
  pruning capabilities. Build owns managed SSH identity preparation, builder
  invocation, and immutable publication. Transfer
  owns path/stream selection, envelope verification, temporary storage,
  identity allocation, atomic file export, imported catalog publication, and
  cleanup; registry pull composes the same artifact-import method. Deletion owns
  dependent cleanup through `MachineService`, transactional stale-catalog
  checks, shared-artifact retention, filesystem safety validation, and orphan
  diagnostics. Image command adapters retain only syntax and rendering.
- `internal/ociregistry` owns both the low-level OCI Distribution client and a
  typed transfer service. The transfer service composes `ImageService`, owns
  operation timeouts, credential-backed transport construction, owner-only
  workspaces, push/pull ordering, cleanup, and remote error classification, and
  emits presentation-neutral progress phases for CLI rendering. Its credential
  service owns bounded secret ingestion plus credential-store save/delete and
  diagnostic classification; the CLI retains credential option validation.
- `internal/host` owns host dependency/setup effects and readiness inspection.
  Its typed readiness service produces checks, classifies required-component
  failures, and returns the product diagnostic; the doctor adapter only renders
  the returned checks and exit status.
- `internal/state` exposes read-only machine-registration preflight for
  knowable catalog conflicts and repeats the same constraints inside `Add`'s
  write transaction to close races.
- `internal/machinespec` owns canonical desired-machine precedence,
  provenance, copying, cross-field validation, and comparison with durable
  machine registrations. It has no dependency on CLI, stack, lifecycle, or
  state packages; adapters resolve references before
  calling it.
- `internal/tool/qemu` is the semantic third-party boundary for QEMU launch,
  QMP control, process observation, and port forwarding. It alone constructs
  QEMU arguments or speaks QMP. Its deterministic `dryrun` implementation
  maintains runtime state, records typed actions, and injects failures for
  integration tests. `internal/backend/qemu` maps VM domain values into that
  contract and maps typed tool failures into product diagnostics.
- `internal/tool/ip` is the semantic third-party boundary for Linux namespace
  anchors, bridge and TAP lifecycle, TAP descriptor passing, and network-export
  veth state. It alone constructs `ip`, `nsenter`, and `unshare` arguments or
  inspects process namespace identity. Its deterministic `dryrun`
  implementation maintains namespaces and links, records typed actions, and
  injects before-effect and after-effect failures. `internal/network` maps
  those effects into persisted ownership, cleanup, and product diagnostics.
- `internal/tool/wireguard` is the semantic boundary for peer configuration,
  peer-stat parsing, and paired VXLAN runtime operations. Its live adapter
  composes typed IP link methods instead of constructing IP commands above the
  tool layer. Its stateful `dryrun` implementation records typed actions and
  supports before-effect and after-effect failures for pair-runtime tests.
- `internal/tool/qemuimg` owns overlay and conversion command construction;
  `internal/disk` owns machine storage paths and product diagnostics.
  `internal/tool/packer` owns initialization, build execution, variable
  encoding, and manifest semantics; `internal/build` validates build inputs and
  maps typed artifacts into VM image state. `internal/tool/ssh` owns the shared
  OpenSSH/vsock argument and exit contract used by interactive shell and SSH
  command probes.
- `internal/tool/apt`, `apparmor`, `udev`, `module`, and `acl` expose distinct
  host-administration effects instead of a generic command runner.
  `internal/tool/hostcheck` owns the executable readiness inventory consumed by
  doctor. Their dry implementations let host workflows run without changing
  the host.
- New production shell-outs belong under `internal/tool`. An acceptance source
  test rejects `os/exec` and `internal/subprocess` imports elsewhere, with only
  `internal/subprocess` itself exempt as the shared managed-command mechanism.

Earlier responsibility-based splits moved command dispatch, command families,
image operations, and image persistence out of the original general CLI and
store files. Test helpers remain package-local so family tests can share one
fixture without introducing a second public abstraction.

## Current large-file review

The source inventory was refreshed on 2026-08-18. Every Go file above the
advisory 500-line signal has an explicit decision; generated output, `.state`,
vendored dependencies, and build artifacts are excluded.

| File | Lines | Decision |
| --- | ---: | --- |
| `internal/state/store_test.go` | 1,171 | Retain the store-wide security, schema, sequential migration, machine/network constraint, and transaction fixtures together. Resource-specific image tests remain separate; new resource families should not grow this file. |
| `internal/cli/cli_test.go` | 1,055 | Retain shared CLI dependencies/fakes plus general dispatch, project state, core machine, health, completion, and diagnostic cases. Substantial command families continue to use dedicated test files. |
| `internal/stack/service.go` | 831 | Keep target resolution, change planning, snapshot revalidation, and ordered up/stop/down effects in one stack ownership state machine. Rendering and CLI syntax remain outside this package. |
| `internal/state/images.go` | 703 | Keep image publication, integrity, resolution, deletion, pruning, artifact references, and their transactional invariants in one resource persistence file. |
| `internal/state/store.go` | 650 | Keep shared machine/network transactions and store-wide constraints together; image persistence and new resource domains belong in dedicated files. |
| `internal/state/codec.go` | 553 | Keep SQLite row hydration/insertion codecs centralized so schema-to-domain mappings can be audited in one place. |
| `internal/cli/image_test.go` | 529 | Keep image build, registry credential, push/pull, catalog, deletion, and local transfer CLI scenarios with their shared image fixture. |
| `internal/stack/config.go` | 519 | Keep strict YAML decoding, normalization, environment/probe handling, reference validation, dependency validation, and normalized marshaling visible as one schema contract. |
| `internal/network/linux.go` | 518 | Keep attachment preparation/release and their shared namespace-consumer coordination together; export and pair runtimes remain separate services. |
| `internal/acceptance/nico_e2e_examples_test.go` | 515 | Keep the single NICo example's topology and workflow source-contract acceptance together so the pinned multi-file scenario is reviewed as one unit. |
| `internal/network/linux_test.go` | 512 | Keep attachment, cleanup/retry, namespace isolation, export, and observation tests with the shared dry IP fixture used by that runtime boundary. |
| `internal/cli/stack_test.go` | 505 | Keep stack CLI integration for idempotency, external networks, teardown dependencies, environment resolution, and non-mutating validation in one family suite. |
| `internal/cli/machine.go` | 505 | Keep imperative run/create input resolution, shell, health, inspection, and lifecycle adaptation together; multi-effect lifecycle operations remain in `internal/lifecycle`. |

The two test harnesses above 1,000 lines have recorded cohesion reasons rather
than an automatic exception. Their next additions should prefer an existing
behavior-specific test file or introduce one when a new command/resource
vocabulary appears.

## Future review guidance

Prefer a same-package file split when a command family or persisted resource
has its own vocabulary, invariants, and focused tests. Introduce a package or
interface only when dependency direction or independently testable ownership
requires it. Do not split strict codecs, transactional workflows, or kernel
adapters merely to shorten them.

When reviewing a large file:

1. Record its responsibilities and mutation boundary.
2. Identify a behavior-owned extraction that can compile and test independently.
3. Move one responsibility without changing exported APIs or runtime behavior.
4. Run focused tests after each move and full repository verification at the end.
5. Update this document if the accepted ownership boundary changes.

The 500- and 1,000-line signals remain advisory; there is no automated line
count gate.
