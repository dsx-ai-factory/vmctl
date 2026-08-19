# Implementation status

Updated 2026-08-18.

## Outcome

The daemonless, rootless four-VM flow is accepted on the development
workstation. The NAT gateway, PXE server, DHCP server, and blank-disk workload
remain detached on one namespaced L2 bridge. The workload DHCP/PXE boots,
downloads Ubuntu 26.04, performs an unattended offline minimal installation,
reboots from its qcow2 disk, and is reachable with `vm shell workload`.

## Capability matrix

This matrix summarizes current product boundaries. Detailed implementation and
acceptance evidence remains below; planned work and dependencies are indexed in
[`TODO/README.md`](../TODO/README.md).

| Capability | State | Deterministic evidence | Live boundary | Durable contract |
| --- | --- | --- | --- | --- |
| State, migrations, and catalogs | implemented | `internal/state`, `internal/domain` | Exercised by accepted CLI workflows | [State migrations](state-migrations.md) |
| Image build, identity, transfer, and registry | implemented | `internal/build`, `internal/image`, `internal/imageartifact`, `internal/ociregistry` | Local export/import, OCI registry, and NVCR flows recorded below | [Image transfer](image-transfer.md) |
| Machine specification and lifecycle | implemented | `internal/machinespec`, `internal/lifecycle`, `internal/backend/qemu` | Rootless QEMU, PXE, publication, and imported-image boots recorded below | [Machine specification](machine-specification.md), [design](design.md) |
| Managed networks and exports | implemented | `internal/network`, `internal/tool/ip`, `internal/reconcile` | Namespace, TAP, export, and multi-NIC flows recorded below | [Network exports](network-exports.md), [design](design.md) |
| Two-host network pairing | implemented | `internal/pairing`, `internal/network`, `internal/tool/wireguard` | Two-host DHCP over VXLAN/WireGuard recorded below | [Cross-node networks](cross-node-networks.md) |
| Behavioral DPU and NICo lab | implemented at documented behavioral tier | `internal/acceptance`, checked-in example contracts | DPU failure/recovery and NICo VPC lifecycle recorded below | [DPU and NICo](dpu-and-nico.md) |
| Stack configuration and lifecycle | implemented | `internal/stack`, `internal/cli` | Multiple checked-in stacks accepted below | [YAML stacks](yaml-stacks.md) |
| Three-node Kubernetes example | implemented | `internal/acceptance/kubernetes_3_node_examples_test.go` | Standalone live run not separately recorded | [Three-node Kubernetes example](kubernetes-3-node-example.md) |
| Probes, health, and guest shell | implemented | `internal/probe`, `internal/readiness`, `internal/shell` | SSH, cloud-init, health, and restart flows recorded below | [Health probes](health-probes.md) |
| Host dependency and policy setup | implemented | `internal/host`, `internal/cli`, dry host-tool clients | Clean-host and reboot acceptance not recorded | [Host setup](host-setup.md) |
| External-tool isolation and simulated integration | implemented, acceptance ongoing | `internal/tool`, source-integrity tests, dry-client CLI suites | Focused live adapter acceptance remains indexed | [Code organization](code-organization.md), [testing](testing.md) |
| Structured diagnostics and debug artifacts | implemented | `internal/diagnostic`, boundary exact-output tests | Exercised by accepted failure paths below | [Error handling](error-handling.md), [debug logs](subcommand-debug-logs.md) |

## Implemented

- Direct QEMU process launch and QMP start/stop/kill/freeze/unfreeze lifecycle.
  QEMU launch, QMP, exact-process observation, and port forwarding now share a
  thin semantic tool package; a deterministic stateful implementation supports
  typed action traces plus before-effect, after-effect, and observation failure
  injection. CLI lifecycle integration runs against that implementation with
  real temporary SQLite state.
- Linux namespace anchors, bridge/TAP realization, TAP descriptor passing, and
  network-export veth operations now share a thin semantic IP tool package.
  It alone constructs `ip`, `nsenter`, and `unshare` commands and inspects
  namespace ownership. Its deterministic stateful implementation supports
  typed action traces plus before-effect and after-effect failures; CLI export
  and hide integration runs against it with real temporary SQLite state and
  proves failed publication releases the transient namespace and intent.
- WireGuard peer configuration and observation now use a semantic tool package
  that composes typed IP link operations for the paired VXLAN. Peer dump
  parsing, command construction, and link cleanup no longer live in network
  orchestration. A deterministic stateful implementation supports typed action
  traces and before-effect and after-effect failures. Attachment, export, and
  pair runtime are separate services sharing only an unexported namespace
  coordinator.
- Owner-only SQLite state with WAL, full synchronous durability, embedded
  transactional Goose migrations, concurrent read snapshots, and serialized
  mutations. Existing version-1 state is adopted and upgraded in place.
- Per-invocation persistent state override through `--state-dir`, plus strict
  nearest-ancestor `.vm.cfg` project defaults and the `VM_STATE_DIR` fallback.
- Declarative urfave/cli v3 command routing with typed and repeatable options,
  generated root and nested help, explicit aliases, global options accepted
  before or after subcommands, and centralized conversion of parser failures
  into vm's structured diagnostic and exit-status contract. Command actions
  consume urfave/cli's typed values directly; command-family operations and
  stack orchestration do not reparse or synthesize option strings.
- Explicit `just setup-dev` installation of a development-only AppArmor
  `userns` profile attached to the current checkout's exact `build/bin/vm`
  path, independently of the production `/usr/local/bin/vm` profile.
- First-class `vm host deps` and `vm host setup` inspection and explicit
  root-applied mutation for supported Debian/Ubuntu amd64 hosts. Production and
  development modes own exact AppArmor and udev paths, derive or require the
  device ACL user, load `vhost_vsock` when available, and never invoke `sudo`
  or prompt for credentials.
- Machine, versioned-image, and flat-L2 network catalogs. Image names advance
  through monotonic versions backed by immutable state-owned artifacts and
  Docker-style SHA-256 version identities; listings expose hashes, names,
  versions, timestamps, and the current name target.
- Machine overlays pin the resolved image version while retaining the configured
  name. Rebuilds affect future machines only, start detects missing or changed
  managed backing bytes, and legacy external registrations fail closed before
  builds while referenced.
- Name-wide and hash-specific image deletion with dependent-machine diagnostics,
  restrictive reference integrity, dangling-version pruning, and explicit
  `--force` destruction of dependent runtimes, records, and overlays.
- Content-addressed image artifacts normalized from local name/version history,
  with name-independent identity-v2 hashes, identical-rebuild deduplication,
  preserved legacy identities, and shared-artifact-aware deletion.
- Atomic local `vm image export`/`import` through strict gzip-compressed `.vmi`
  streams, including stdin/stdout operation, source provenance, local import
  timestamps, idempotency, explicit `--replace`, and complete digest and
  metadata verification before publication. Typed `ImageService` transfer
  methods own path/stream handling, temporary storage, identity allocation,
  atomic export, publication, cleanup, and diagnostics; registry pull composes
  the same verified artifact-import boundary.
- Native `vm image login`/`logout` and OCI Distribution `push`/`pull`, using an
  exact `.vmi` stream as one standard OCI gzip-tar layer, explicit mutable-tag
  replacement, digest-pinned pulls, owner-only user-scoped credentials with
  Docker/Podman helper fallback, and layered OCI plus `.vmi` verification before
  atomic local publication. Typed `ociregistry.TransferService` operations own
  the timeout, credential-backed remote client, owner-only workspace,
  image-service composition, cleanup, progress phases, and remote diagnostic
  classification; command adapters only parse references and render progress or
  results. `ociregistry.CredentialService` owns bounded secret ingestion and
  credential-store save/delete with secret-safe diagnostics.
- Exact name/UUID lookup, unique UUID prefix matching, and unique image-hash
  prefix matching, including useful ambiguity output.
- Machine create, list, independent-disk clone, bulk destroy with optional
  forced termination, run, and lifecycle commands.
- Directory-shaped `vm build -t ... <directory>` targets with a conventional
  `Image.pkr.hcl` entrypoint, backed by an isolated Packer client that owns
  command and manifest semantics and has a deterministic dry implementation.
- Raw or qcow2 build artifacts converted into per-machine qcow2 overlays
  through an isolated `qemu-img` client with semantic dry artifacts.
- Rootless, per-network user/network namespaces with one bridge per namespace
  and one TAP per ordered machine NIC, with stable per-attachment MACs and
  explicit MTU.
- Repeatable `--network`, named per-attachment `--ip` and `--mac`, ordered QEMU
  devices and calculated inherited file descriptors, multi-TAP lifecycle and
  reconciliation, and clone-safe attachment identities.
- `--allow-egress` as a second QEMU userspace NIC, distinct from the private
  bridge.
- Durable, machine-owned TCP publication on `127.0.0.1` through that QEMU
  userspace NIC, including live QMP add/remove, restart replay, list/inspect,
  strict stack YAML, host-port collision checks, and forced-destroy cleanup.
- Host-routed `--allow-egress` without binding to a named interface, so wired,
  Wi-Fi, VPN, DNS, and route failover follow the host routing policy. QEMU runs
  in the host namespace while private L2 uses inherited TAP descriptors.
- Durable per-network namespace anchors shared only by consumers of the same
  network. Multi-NIC VMs persist a namespace PID per runtime NIC; machine stop,
  pair removal, export removal, and network deletion release only the selected
  network runtime. Running legacy shared-namespace machines fail with explicit
  stop-and-retry migration guidance. Concurrent namespace creators atomically
  publish one canonical PID; losing anchors are stopped, and stale cleanup
  cannot erase a newer namespace claim.
- Durable single-uplink network exports with stable veth names and MACs,
  explicit `network export`/`unexport` (`hide` compatibility alias),
  desired-versus-observed drift reporting, concise host `CAP_NET_ADMIN`
  guidance, and post-reboot stack-up repair warnings. Stock Multus host-device
  consumption requires no custom adapter. A typed network observation service
  owns runtime reconciliation, default-network materialization, saved
  network/export joins, lookup, bounded runtime inspection, and diagnostics for
  list, inspect, and reconcile; command adapters only render its results.
- Direct network export/unexport and network-pair operations own canonical
  identity, ordered effects, compensation, retry, and reconciliation without
  retaining generated private keys in intermediate state. Concurrent changes
  are rejected before external effects, cleanup failures remain related
  causes, and post-mutation observation remains distinct from committed intent.
- Direct machine lifecycle, publication, clone, stack, network, pairing, and
  image methods own their complete resource behavior. Machine publication
  keeps lookup, concurrent-state validation, QMP changes, SQLite updates,
  rollback, listing, and destruction-time clearing outside the CLI adapter.
  Machine destruction composes publication cleanup and kill transitions behind
  explicit force and stack-ownership policy, then owns row and storage removal
  with conflict and orphan diagnostics. Machine clone uses a secret-free source
  digest, rechecks the definition before storage I/O and inside registration,
  and cleans partial disk/config storage while retaining cleanup failures.
  Network create/destroy share one service across direct CLI and stack paths,
  with explicit ownership policy and row restoration after runtime cleanup
  failure. Stack teardown selects declared owned resources by default, reports
  omitted same-stack resources as retained orphans, and expands to a rechecked
  complete ownership set only with `--remove-orphans`. Stack methods recheck
  selected resource sets and dependencies before their first effect; package
  tests cover conflicts, compensation failures, retry-preserving removal, and
  incomplete post-mutation observation.
- Direct image deletion and prune own version/dependency resolution, forced
  machine destruction, transactional catalog checks, shared-artifact
  retention, filesystem deletion safety, and orphan diagnostics. Direct and
  bulk CLI deletion reuse that boundary; package tests cover dependency and
  catalog races, force policy, managed-path rejection, and artifact failure.
- Direct image build owns managed-identity preparation, builder invocation,
  and immutable catalog publication. Publication repeats the legacy-image
  dependency guard in its SQLite write transaction and removes a newly created
  managed artifact when that guard detects drift introduced during the build.
- Machine configuration is image-driven. `vm run` requires one image argument,
  stack VMs require `image`, and `vm create` retains image-less platform
  defaults of x86_64, two CPUs, and 2048 MiB. Effective machine configuration
  resolves through the single canonical specification described in
  `docs/machine-specification.md`.
- Offline, stack-independent `vm network pair` offer/accept/complete exchange
  between two networks selected by local name, with paste-safe v2 tokens,
  fingerprint confirmation, owner-only WireGuard keys, deterministic
  pair-private IPv6 addressing, explicit privileged reconciliation, and
  automatic listen-port selection for non-advertising responders.
- Pair references to the selected network's canonical namespace anchor,
  host-born WireGuard interfaces moved beside that network's bridge, and one
  owned VXLAN interface attached to the selected local network per pair.
- One automatically derived segment identity and VNI per network pair, strict
  local/remote MTU agreement, current runtime and handshake observations,
  ownership-safe removal, and network-deletion dependency protection. Pending
  offers are removed without nonexistent runtime teardown; configured removal
  refuses to discard state when runtime cleanup is unavailable. Retried
  exchange steps must match the saved endpoint and transport settings exactly.
  Read-only `network pair hint` classifies exchange, legacy, runtime, and
  handshake state and prints the corresponding operator repair command.
- Command-start reconciliation validates PID files against QEMU command lines,
  cleans stale TAP/egress resources, and atomically marks dead runtimes stopped.
- Per-machine network release tolerates namespace teardown races, making stop,
  reconciliation, and forced destruction idempotent when kernel state is gone.
  Cleanup continues after individual TAP or namespace failures, retains every
  cause in deterministic order, preserves a live saved namespace anchor for
  inspection, and converges on retry. Preparation cleanup follows the same
  contract when a later NIC fails.
- Managed Ed25519 identity, virtio-vsock SSH, known hosts, interactive
  `vm shell`, and quoted inline command execution with standard-stream and exit-
  status passthrough.
- Strict stack guest-environment maps persisted in SQLite and delivered through
  machine-owned, root-only NoCloud VFAT seeds, with immutable drift detection,
  clone-safe instance identity, an optional first-boot image hook, explicit
  literal `value` and process `valueFrom.env` sources, pre-mutation resolution,
  and reference-preserving normalized output.
- Versioned, pluggable SSH, QEMU Guest Agent, AF_VSOCK HTTP, and explicit
  cloud-init serial-marker probes. Image metadata and structured machine
  overrides resolve to a persisted effective registration; `--wait-ready`
  routes through it, and SSH network-boot readiness retains the installer
  reboot boundary.
- Explicit `vm health`, bounded boot-scoped observation caching, cached health
  age in `vm list`, and probe/default/override diagnostics in `vm inspect`.
- Active `vm stack ps --check` health inspection with an eight-probe concurrency
  bound, one overall deadline, deterministic complete output, aggregate status,
  and informational-only boot-scoped observations. Plain `stack ps` performs no
  probe I/O.
- Bash, zsh, and fish completion, including machine UUIDs, image tags, and
  network names.
- A local Level-1 behavioral DPU stack using ordinary private host-link and
  fabric networks, MAC-driven guest interface roles, real OVS forwarding, and
  vsock SSH readiness without claiming PF/VF, representor, or PCIe fidelity.
- Directory-scoped Packer targets across the simple-PXE, BMC/Redfish,
  Kubernetes, dual-plane, port-publish, behavioral-DPU, and network-service
  examples.
- Strict YAML stack parsing and normalized configuration for image-owned build
  directives, owned flat L2 networks, direct existing-network references,
  explicitly aliased external networks, and ordered multi-NIC VMs with optional
  explicit MACs, including
  relative paths, dependency ordering, idempotent `up`, stack-scoped
  `ps`/`stop`/`down`, and ownership safety.
- Structured diagnostic errors with stable classifications, ordered and
  multi-line context, optional hints, multi-cause inspection, and centralized
  CLI rendering. Command parsing, configuration, resource lookup, lifecycle,
  image/disk operations, QEMU, networking, shell/probes, and SQLite boundaries
  provide semantic messages while default output hides raw wrapped causes.
- Opt-in owner-only failed-subcommand artifacts through
  `VM_SUBCOMMAND_DEBUG_DIR`, covering Packer, `qemu-img`, QEMU launch, managed
  networking and host setup while
  excluding interactive shell and guest-payload commands.
- Declarative simple-PXE four-VM, BMC/Redfish six-VM, Kubernetes four-VM, and
  dual-plane two-VM and behavioral-DPU three-VM stack configurations.

## Verification completed

- `go test -race ./...`
- `go vet ./...`
- Production builds for `vm`.
- Local executable builds under `build/bin/` through `just build`.
- Development AppArmor template compilation without kernel loading, plus a
  `setup-dev` dry run from a repository subdirectory proving checkout-relative
  path resolution through `justfile_directory()`.
- Host dependency and setup CLI tests plus filesystem-isolated service tests
  proving read-only behavior, privilege refusal, package ordering,
  production/development installation, and dry AppArmor, udev, module, and ACL
  effects. Clean-host and reboot acceptance are not recorded.
- Builds of the ordinary DHCP, PXE, endpoint, and DPU image directories in
  `examples/network-services`.
- Live `examples/behavioral-dpu` acceptance with one endpoint on each of two
  isolated managed networks and the only path through guest OVS: ICMP passed
  initially, failed after removing the DPU's `fabric0` OVS port, and recovered
  after idempotent guest reconciliation, followed by complete CLI-managed
  teardown of all VMs, networks, and images.
- OpenSSH parsing of the generated managed private key.
- `sh -n` for the checked-in example run/verification scripts and validation
  of their YAML stack contracts.
- Deterministic acceptance of the three-node Kubernetes example contract: one
  private cluster network, a sole egress gateway, one K3s server, two agents,
  and host-independent verification through `vm shell`.
- Parser fixtures for strict fields, aliases, relative paths, references, and
  dependency cycles; fake-runtime lifecycle coverage for idempotent stack up
  and ownership-scoped down, including direct existing-network attachments,
  missing-reference preflight, and preservation of provider-owned networks.
- Clean live execution of `examples/simple-pxe/vm.yaml` through installed-workload SSH
  and of `examples/bmc-redfish/vm.yaml` through two inventory reports, two Redfish
  resets, and authenticated SSH to both installed nodes.
- Packer `fmt` and `validate -syntax-only` for the checked-in HCL entrypoints.
- Checksum verification for the temporary official Packer validation binary.
- `git diff --check` and a clean worktree after each logical commit.
- Probe schema, metadata, provider protocol, retry/deadline, multi-NIC QEMU
  argument and file-descriptor mapping, SQLite migration/round-trip,
  concurrency, observation invalidation, and CLI status unit tests.
- CLI harness tests covering generated nested help, aliases, repeatable typed
  options, global-option placement, empty option values, exact parser
  diagnostics, and preservation of shell's `--` payload boundary.
- Interactive and inline `vm shell` SSH construction, including literal
  argument quoting, required `--`, TTY selection, standard streams, and remote
  exit-status propagation, shared with command probes through one isolated SSH
  client and deterministic dry implementation.
- Guest-environment schema and coercion rejection, key/value and size limits,
  deterministic shell quoting, CIDATA contents and permissions, SQLite
  round-trips, QEMU attachment, stack drift, and configurable DHCP example
  contract tests.
- Live guest-environment boot through `vm stack up`, including the cloud-init
  success marker, exact `DHCP_CIDR='10.77.0.0/24'` guest file, and dnsmasq
  configuration derived from that CIDR, followed by cleanup through
  `vm stack down`.
- Network-export migration, stable identity, privilege rollback, live-safe
  command construction, hide/repair, drift classification, and stack warning
  unit tests.
- Port-publication migration and persistence, host-port uniqueness, QMP/HMP
  command construction, restart argument replay, stack validation, forced
  destruction, and Ubuntu/nginx example-contract tests.
- Version-5 image migration, immutable publication, monotonic rebuild versions,
  stable machine pinning, name-versus-hash deletion, non-force reference
  refusal, forced dependent cleanup, artifact drift detection, and tag rollback
  unit tests, plus race-tested concurrent machine-registration/image-deletion
  coverage.
- Image-artifact migration and round-trip tests covering name-independent
  hashes, identical rebuild sharing, strict manifests, compressed disk streams,
  truncation and digest rejection, local version allocation, idempotent import,
  and explicit replacement of an existing name.
- Repository-wide unit-test review mapping critical contracts to pure, state,
  orchestration, kernel/process, and live-acceptance layers. Targeted additions
  cover MAC identity, probe-duration serialization, hostile image envelopes,
  atomic import policy, backing-image corruption, pairing token and removal
  behavior, and QMP lifecycle errors; the accepted guidance is in
  `docs/testing.md`.
- Repository-wide large-file review with responsibility-based CLI, image-state,
  and test-suite splits. Every remaining file above the advisory 500-line
  signal has an explicit ownership decision in `docs/code-organization.md`,
  including the two cohesive test harnesses currently above 1,000 lines.
- Live repository-built CLI export/import between isolated state directories:
  the `.vmi` file was owner-only, the destination retained the exact source
  hash under local version 1, and a VM launched from the imported image before
  complete CLI-managed teardown.
- OCI registry unit and CLI round trips through an in-process Distribution
  registry; a disposable Docker `registry:2` accepted and returned an exact
  `.vmi` as a standard gzip-tar layer; and the repository-built CLI pushed,
  pulled, verified, and launched the Ubuntu worker image through authenticated
  NVCR storage while retaining its original `vm` hash.
- Live `examples/port-publish` build, boot, persisted restart replay, dynamic
  unpublish/republish, exact host-side nginx response assertion, and cleanup
  of all validation state through the installed rootless/AppArmor path.
- Live unprivileged export against a temporary running VM, including later
  per-network namespace re-entry, the exact CAP_NET_ADMIN retry guidance,
  clean intent rollback, and removal of the validation VM.
- Live NICo gateway and site-controller restart recovery across separate CLI
  invocations, proving per-network namespace re-entry preserves both private
  network planes,
  all three K3s nodes return Ready, and the reduced NICo Core verification
  passes after the documented Vault re-unseal workflow.
- Live tower-driven NICo Core deployment from a pinned source image using a
  `valueFrom.env` K3s credential, exactly three Ready controller nodes, tower
  vsock health, the `10.120.0.176` service VIP, host port publication, expected
  HTTP 401 authentication response, and forced stack cleanup.
- Live tower-driven NICo Core and REST deployment with a service-account FNN
  VPC and prefix, NICo-allocated VNI identity applied to two authenticated
  behavioral DPU adapters, real OVS VXLAN forwarding, bidirectional workload
  traffic, complete VPC/prefix/bridge deletion with fail-closed traffic, and
  successful VPC recreation with restored connectivity.
- Live stack-wide health inspection of the running NICo stack: the tower's
  vsock probe reported `healthy` with `HTTP 200: ready`, machines without health
  probes reported `unknown`, quiet output remained complete and ordered, the
  aggregate status was nonzero, and the tower observation was persisted.
- Exact structured-diagnostic rendering, empty-hint omission, primary and
  related-cause preservation, command/option validation, and fail-closed raw
  cause suppression, and stack-file classification tests, plus live
  repository-built CLI checks of the missing-default-stack message, pre-I/O
  unknown-command rejection, and `stack ls` against the running NICo stack.
- Debug-artifact directory ownership/type/symlink/permission checks, `0700`
  directory and `0600` file modes across restrictive umasks, unique concurrent
  allocation, exit/signal/start failure envelopes, invalid-UTF-8 base64
  preservation, bounded first/last output capture, stream teeing, environment
  redaction canaries, and interactive shell exclusion.
- Network-oriented v2 pair token, v1 state migration, persistence, namespace
  retention, WireGuard/VXLAN command, ownership-conflict, automatic responder
  port, privilege-warning, paired-network deletion guard, and structured-error
  tests. List/inspection tests keep configured exchange, observed runtime,
  handshake time, and counters separate.
- Live two-host `examples/cross-node-dhcp` acceptance using only repository-built
  `vm` lifecycle and guest-shell operations: the host-B VM acquired
  `10.88.0.144/24` from the host-A VM at `10.88.0.1`, reached the server across
  VXLAN-over-WireGuard, and appeared in the server's dnsmasq lease table without
  host VLANs, guest-subnet routes, exported veths, or a separate host bridge.
- Disposable user-namespace kernel validation of veth creation, stable host
  MAC and aliases, peer movement, bridge attachment, MTU, and link activation.
- Rootless four-VM runtime under AppArmor with KVM and vhost-vsock ACLs.
- DHCP lease issuance and complete iPXE kernel/initrd/ISO transfer over the
  private bridge.
- Ubuntu 26.04 unattended install to a sparse 20 GiB qcow2 target, followed by
  target reboot and repeated successful `vm shell workload` connections.

`vm doctor` confirms Linux, readable and writable KVM/vhost-vsock devices,
QEMU, SSH, `ip`, `unshare`, and `nsenter`. Packer becomes required when invoking
`vm build`; egress has no helper-process dependency beyond QEMU. A typed host
readiness service owns inspection, required/optional classification, and the
not-ready diagnostic; the CLI renders the returned report.

## Reproduce the accepted flow

After installing the missing host tools:

```sh
just install-system
vm doctor
./examples/simple-pxe/run.sh
vm shell workload
```

The Ubuntu 26.04 live ISO needs substantial initramfs headroom during HTTP
netboot, so the simple-PXE workload uses 12 GiB RAM while installing. Its 20 GiB qcow2
disk is sparse and does not allocate 20 GiB on creation.

## Current limitations

Agreed future work is indexed in [`TODO/README.md`](../TODO/README.md). The
following statements are current product or verification boundaries, not
roadmap commitments:

- Successful privileged host-veth publication with a stock Multus
  `host-device` consumer is not recorded as live acceptance. The unprivileged
  refusal, rollback, persistence, and repair boundaries are verified.
- `vm run --attach` is recognized but returns an unsupported diagnostic before
  mutation; detached execution is the supported runtime mode.
- Machine `--ip` values are validated and persisted intent. Arbitrary images
  must still consume that intent through their own configuration path.
- Architecture-specific firmware selection is explicit rather than discovered
  automatically.
- Graceful stop reports a timeout when a guest ignores ACPI powerdown; it does
  not automatically escalate to a forced stop.
- `qemu-img` and Packer remain external executables behind semantic tool
  clients.
