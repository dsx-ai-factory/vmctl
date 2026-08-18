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
- `internal/lifecycle` owns the `MachineService` and typed machine creation,
  clone, power-transition, publication, and destruction plans plus their
  application and compensation ordering. `internal/cli/machine.go` still
  resolves imperative create/run inputs, while clone and lifecycle adapters
  pass already-parsed requests to the service.
- `internal/network` owns the `NetworkService` creation and destruction plans
  in addition to its export and observation services. Linux runtime policy is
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
- `internal/pairing` owns pair exchange, mutation planning, runtime repair,
  removal, and fresh status observation. `PairingService` joins saved pairs to
  bounded runtime observations for list and inspect, and reconcile returns the
  post-apply status. It also classifies presentation-neutral repair hints from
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

The 2026-08-15 review made these structural changes without changing package
APIs or user-visible behavior:

- `internal/cli/cli.go` fell from about 1,810 to 797 lines and later to about
  640 lines after command dispatch moved to `harness.go`. It retains dependency
  assembly, shared operation helpers, and rendering. Machine, image, and
  image-transfer implementations live in `machine.go`, `image.go`, and
  `image_transfer.go` in the same package.
- `internal/state/store.go` fell from about 887 to 535 lines. It retains the
  shared store and machine/network transactions; image catalog transactions
  now live beside artifact publication in `images.go`.
- `internal/cli/cli_test.go` fell from 1,490 to 896 lines. Image and stack
  scenarios now live in `image_test.go` and `stack_test.go`.
- `internal/state/store_test.go` fell from more than 1,100 to 796 lines. Image
  persistence, integrity, deletion, and concurrency scenarios now live in
  `images_test.go`.

Test helpers remain package-local and may be shared across test files. Keeping
the fakes near the general CLI harness avoids a second abstraction layer while
the test names and behavior-specific files remain directly navigable.

## Reviewed files retained as cohesive

Every file above 500 lines after the review has an explicit decision:

| File | Decision |
| --- | --- |
| `internal/cli/cli_test.go` | Keep the general CLI, machine, health, completion, and diagnostic harness together; command families with substantial scenarios have dedicated test files. |
| `internal/cli/cli.go` | Keep dependency defaults, shared operation helpers, and output rendering together. Public parsing and dispatch belong in `harness.go`; command implementations belong in family files. |
| `internal/state/store_test.go` | Keep generic store lifecycle, schema, migration, machine, network, and transaction tests together; resource-specific image tests are separate. |
| `internal/cli/stack.go` | Keep stack orchestration together because validation, dependency ordering, reconciliation, rollback, and down are one ownership transaction. |
| `internal/cli/machine.go` | Keep imperative machine input resolution, inspection, health, shell, and lifecycle command adaptation together; multi-effect creation, cloning, runtime application, and destruction belong to `internal/lifecycle`. Port-publication syntax and rendering remain in `internal/cli/publish.go`, while publication lookup, typed planning, QMP/state coordination, and compensation belong to the machine service. Direct CLI destruction, forced image-dependent cleanup, and stack teardown pass explicit policy to the same machine service. |
| `internal/stack/config.go` | Keep strict YAML decoding, normalization, reference validation, and dependency validation visible as one configuration contract. |
| `internal/state/images.go` | Keep image catalog transactions and immutable artifact publication together so identity and deletion invariants remain reviewable in one resource domain. |
| `internal/image/service.go` | Keep shared image service dependencies plus deletion/prune planning and cross-boundary application together; image build planning lives in `internal/image/build.go`, local artifact transfer lives in `internal/image/transfer.go`, catalog transactions remain in `internal/state`, and machine destruction remains in `internal/lifecycle`. |
| `internal/state/codec.go` | Keep persisted row codecs centralized so the SQLite schema-to-domain mapping can be audited without crossing resource files. |
| `internal/state/store.go` | Keep shared machine/network transaction behavior and store-wide constraints together; new resource-specific persistence should use a resource file. |

No large shell script or other non-generated source file crossed the 500-line
review signal. Generated output, `.state`, vendored dependencies, and build
artifacts are excluded from the inventory.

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
