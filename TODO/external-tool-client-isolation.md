# External-tool client isolation and simulated integration

Status: in progress; design and shell-out guard complete; QEMU/QMP/process,
Linux IP/namespace, WireGuard/VXLAN, `qemu-img`, Packer, SSH, host
administration, and executable-readiness behavior are extracted behind live
and deterministic dry implementations; the getting-started success and
failure matrices are complete, while broader command integration and live
acceptance remain

Priority: HIGH

## Motivation

VM currently mixes application orchestration with command construction,
third-party output parsing, process inspection, kernel mutation, and
tool-specific failure handling. The largest examples are QEMU/QMP lifecycle,
Linux network namespaces and `ip`, WireGuard pairing, `qemu-img`, Packer, SSH,
and host setup tools.

VM needs thin, semantic packages around every third-party executable and
protocol. Deterministic dry implementations of those packages should let the
real application workflow run against real SQLite and temporary files without
requiring QEMU, privileges, host-network mutation, or Packer. Scriptable client
failures can then drive integration tests for compensation, partial effects,
retry, and reconciliation.

## Scope

- Establish the rule that production packages outside dedicated tool adapters
  do not import `os/exec`, invoke `internal/subprocess`, construct third-party
  arguments, parse third-party output, or interpret tool-specific exit
  behavior.
- Add an architectural test that records current exceptions and rejects new
  shell-out sites while the inventory is migrated.
- Isolate these initial tool boundaries:
  - QEMU launch, QMP lifecycle control, process observation, and port
    forwarding;
  - Linux `ip` operations, including namespace targeting implemented with
    `nsenter` and namespace anchors implemented with `unshare`;
  - WireGuard device, peer, and runtime-stat operations;
  - `qemu-img` overlay creation and conversion;
  - Packer initialization, build execution, and manifest decoding;
  - SSH interactive and command execution; and
  - host administration through apt, AppArmor, udev, module-loading, and ACL
    adapters.
- Give each tool package typed request, result, and error values with methods
  that describe intent rather than command-line arguments.
- Provide explicit, deterministic dry implementations for dependency injection
  in tests. Dry implementations maintain enough simulated state for subsequent
  observation and reconciliation calls to agree with prior mutations.
- Record typed, deterministic action traces without secrets or host-specific
  noise.
- Support scripted failures before an effect, after an ambiguous or partial
  effect, during observation, and during cleanup.
- Run application and CLI integration tests against real temporary SQLite
  state and temporary filesystem roots plus dry tool implementations.
- Preserve preflight validation, transaction-local race checks,
  compensation, retry, and reconciliation guarantees through direct resource
  service methods.

## Non-goals

- Adding a public `vm --dry-run` mode or defining how a user-facing dry run
  would isolate the user's state directory.
- Creating a generic universal client, command runner, lifecycle executor, or
  mock framework shared by unrelated tools.
- Mocking SQLite or replacing temporary filesystem integration with an
  in-memory filesystem.
- Making simulated QEMU, networking, WireGuard, Packer, or SSH behavior a
  substitute for focused live acceptance.
- Exposing raw command arguments as a public tool-package API.
- Removing validation, concurrent-state detection, compensation, or
  reconciliation while changing orchestration boundaries.
- Moving example scripts or guest-side commands into host tool packages.

## Proposed CLI and data model

The public CLI remains unchanged. Dry implementations are selected only by
explicit dependency injection in tests.

Application code invokes semantic tool contracts:

```text
CLI -> resource service -> typed tool interface -> live implementation
                                            \----> dry implementation
                                                     |-- simulated state
                                                     |-- action trace
                                                     `-- failure script
```

Representative methods include `EnsureBridge`, `CreateTap`,
`ConfigurePeer`, `Start`, `Stop`, `PublishPort`, `CreateOverlay`, `Build`, and
`Run`. Requests and results use tool-owned types. They do not contain CLI flag
sets, `exec.Cmd`, generic argument arrays, application writers, or persisted
state handles.

The initial repository layout should group adapters under `internal/clients/`:

```text
internal/clients/qemu/
internal/clients/ip/
internal/clients/wireguard/
internal/clients/qemuimg/
internal/clients/packer/
internal/clients/ssh/
internal/clients/apt/
internal/clients/apparmor/
internal/clients/udev/
internal/clients/module/
internal/clients/acl/
```

Each stateful tool may expose a `dryrun` subpackage implementing the same
interface. A shared test-only trace value may provide sequence numbers and
redacted structured payloads, but tool behavior and fault vocabulary remain
owned by the tool package.

A failure instruction identifies the typed operation, matching occurrence, and
effect point. It may optionally apply the simulated effect before returning an
error so tests can represent ambiguous external outcomes. Error injection must
be deterministic and must not rely on randomized synthetic response fields.

Services may retain unexported resolved inputs, snapshots, or ordered action
lists when they clarify a multi-resource algorithm. Those values are
implementation details rather than a serialization contract or test target.

## Implementation phases

1. Completed: inventory all production `os/exec`, `internal/subprocess`, raw executable,
   shell-script, and third-party output parsing sites. Add a source-boundary
   test that rejects unreviewed additions.
2. Completed: extract QEMU as the reference slice. Combine launch, QMP, process
   observation, and forwarding behind one semantic interface; add a stateful
   dry implementation, typed trace, fault injection, and contract tests.
3. Completed: extract Linux `ip` and namespace operations. Replace shell
   fragments with typed link and namespace methods while preserving descriptor
   passing, ownership checks, and rollback. The stateful dry implementation
   drives attachment and export workflows against real temporary SQLite state.
4. Completed: extract WireGuard configuration and observation. Remove `sh`,
   `grep`, and `awk` parsing from pair orchestration and make peer/runtime state
   typed. Split the former all-purpose Linux manager into separate attachment,
   export, and pair-runtime services.
5. Completed: extract `qemu-img`, Packer, and SSH. Consolidate interactive shell and SSH
   probe execution on one adapter. Keep Packer manifest semantics in the
   Packer package and map its artifact result to VM image state above the tool
   boundary.
6. Completed: extract apt, AppArmor, udev, module-loading, and ACL operations used by host
   setup. Use small fakes where stateful simulation is unnecessary.
7. In progress: build integration fixtures that use real temporary SQLite and
   filesystem state with the dry tool suite. The complete `GETTING_STARTED.md`
   command journey now covers image build, stack up/stop/down, machine
   lifecycle, publication, imperative networks, the second-node expansion,
   two-host pairing and reconciliation, and guest shell commands. Retain the
   focused machine create/run, network export, retry, and reconciliation
   suites while extending integration coverage to the remaining commands.
8. Completed: add failure matrices for pre-effect failure, partial effect,
   ambiguous success, observation failure, cleanup failure, interrupted retry,
   and multiple simultaneous cleanup failures. The getting-started integration
   suite now proves stack convergence after an ambiguous second image build,
   second-machine overlay, TAP, and QEMU-start failures, readiness-provider
   failure without unnecessary restart, partial stack-down progress, and a
   failed WireGuard apply followed by explicit reconciliation. It also proves
   that a primary QEMU-start failure plus a TAP cleanup failure preserves
   inspectable state, that simultaneous TAP and namespace cleanup failures are
   attempted and retained in deterministic order, and that retry converges
   without changing the saved namespace anchor.
9. Completed: expose direct resource-service methods, keep resolved operation
   state private, and assert durable state, action traces, diagnostics, retry,
   and reconciliation behavior.
10. Update durable organization and testing documentation, record live
    acceptance evidence, and remove this TODO when all acceptance criteria are
    met.

## Verification strategy

- Unit tests for exact command and protocol construction inside each live tool
  package, including deterministic parsing and typed error classification.
- Contract tests that exercise dry implementations on every supported
  semantic operation and, where safe, exercise live implementations in
  disposable environments.
- Architectural source tests proving new shell-outs cannot bypass the tool
  layer.
- Integration tests using real state migrations, transactions, and temporary
  files plus dry tool clients.
- Action-trace assertions for effect order and bounded compensation without
  coupling application tests to executable arguments.
- State assertions before and after every injected failure, followed by retry
  or reconciliation assertions demonstrating convergence or a precise durable
  incomplete state.
- Exact diagnostic tests preserving classification, context, hints, primary
  causes, and related cleanup failures.
- Focused live acceptance through `build/bin/vm --state-dir .state` for QEMU,
  namespace, WireGuard, Packer, and SSH behavior after their adapters change.
- Normal repository verification with `go test ./...`, `go test -race ./...`,
  `go vet ./...`, and `just build`.

## Acceptance criteria

- Only dedicated tool packages and `internal/subprocess` import `os/exec` or
  call `internal/subprocess` in production Go code.
- Resource, application, domain, CLI, and state packages contain no executable
  names, raw third-party argument arrays, shell programs, or third-party output
  parsing.
- Every third-party tool used by production Go code has a thin semantic live
  adapter and an injectable test implementation appropriate to its behavior.
- QEMU/QMP, IP/namespaces, WireGuard, `qemu-img`, Packer, SSH, and host setup
  workflows can be exercised without invoking their host tools.
- Dry implementations are deterministic, stateful where observation depends on
  prior effects, and capable of pre-effect, partial-effect, observation, and
  cleanup failure injection.
- Whole-workflow tests use real temporary SQLite and filesystem state and prove
  mutation order, rollback, retry, reconciliation, exact diagnostics, and exit
  status.
- Application behavior is exposed through direct semantic resource-service
  methods.
- Existing supported commands and live behavior remain unchanged.

## Risks

- Interfaces that mirror command-line syntax will move coupling without
  removing it.
- A dry implementation that simply returns success will hide observation,
  ownership, and retry bugs instead of exposing them.
- Simulators can drift from live tools if their contracts are inferred from
  current orchestration rather than tested at the adapter boundary.
- Moving diagnostics across boundaries can double-render errors or lose wrapped
  causes.
- Eliminating shell programs can change ordering, namespace scope, descriptor
  inheritance, or cleanup behavior.
- A big-bang extraction would make regressions difficult to localize; each tool
  must land as a vertical slice with behavior-preserving tests.
- Public dry-run behavior could be inferred from internal simulators unless
  documentation clearly states that no such CLI contract exists.

## Unresolved decisions

- Whether the small host-administration adapters should each have a package or
  share a narrowly scoped host-tool package without exposing generic command
  execution.
- Whether the trace/fault primitives belong in a shared internal test package
  or are duplicated in the first two clients until common behavior is proven.
- Which QEMU observations belong in the QEMU client versus a general host
  process adapter.
- Whether live client conformance tests should run under an explicit build tag
  or through the existing acceptance environment.
