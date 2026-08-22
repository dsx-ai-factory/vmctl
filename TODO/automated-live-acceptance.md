# Automated live acceptance

Status: in progress

Priority: HIGH

## Motivation

The repository records substantial live acceptance, but most accepted flows
are manually initiated and their evidence is summarized in documentation.
Kernel namespaces, QEMU, PXE, AF_VSOCK, AppArmor, and cross-host networking
need repeatable automation so regressions are found before release.

An ordinary container is useful for packaging dependencies, but it shares the
physical host's kernel and cannot faithfully test host installation, systemd,
AppArmor, or reboot behavior. The first privileged acceptance environment will
therefore use a non-root launcher container to start a disposable Ubuntu L1 VM.
The repository-built `vm` binary runs inside that L1 VM and starts the L2 VMs
owned by each test case.

## Scope

- Add an `integration/` tree containing the launcher image, Ubuntu L1 image
  definitions, test cases, scripts, and Just recipes.
- Build Ubuntu 22.04, 24.04, and 26.04 LTS L1 images and publish them to a
  configured repository under `nvcr.io`.
- Pull every configured L1 image from NVCR and run selected test cases inside
  each supported L1 OS.
- Begin with a `simple-pxe` test case that owns its stack, image definitions,
  setup, validation, and destruction behavior.
- Run all L1 and L2 VM image and lifecycle operations through the
  repository-built `build/bin/vm` CLI.
- Define fast, privileged single-host, nightly, and multi-host acceptance tiers.
- Automate disposable state, bounded deadlines, diagnostics, and cleanup.
- Exercise native KVM where available, native fallback without `/dev/kvm`, and
  cross-ISA TCG.
- Retain machine-readable results and redacted failure artifacts.
- Add migration, interruption, restart, and stale-runtime scenarios.
- Link durable acceptance claims to accepted run identities.

## Non-goals

- Running every expensive guest installation on every commit.
- Making `go test ./...` depend on KVM, root privileges, external downloads, or
  files under `integration/`.
- Invoking QEMU, Packer, `qemu-img`, or networking helpers directly to bypass
  `vm` at either virtualization level.
- Testing systemd, AppArmor, or host reboots directly against the launcher
  container's shared host kernel.
- Treating one hosted runner configuration as the complete support matrix.
- Storing NVCR passwords or generated Docker configuration in the repository,
  an L1 image, or a result artifact.
- Running test cases concurrently until their network, port, and state
  isolation contracts have been proven.

## Proposed CLI and data model

### Repository layout

The initial implementation will use this layout:

```text
integration/
├── Dockerfile
├── Justfile
├── bases/
│   ├── ubuntu-22.04/
│   │   └── Image.pkr.hcl
│   ├── ubuntu-24.04/
│   │   └── Image.pkr.hcl
│   └── ubuntu-26.04/
│       └── Image.pkr.hcl
├── scripts/
│   ├── build.sh
│   └── run.sh
└── tests/
    └── simple-pxe/
        ├── vm.yaml
        ├── setup.sh
        ├── validate.sh
        ├── destroy.sh
        └── images/
            └── ...
```

`integration/Dockerfile` is the root of the launcher-container build context.
Its final process runs as a named, unprivileged user. Runtime access to KVM,
TUN, and any other required host device is granted explicitly by the launcher;
the image does not rely on UID 0 as its normal execution identity.

Each directory under `bases/` defines one Ubuntu LTS L1 image. L1 images are
hosts under test, not test cases: they contain the dependencies needed to
install and run the repository-built `vm`, expose nested KVM when the physical
runner supports it, and boot with systemd and AppArmor. Stable guest behavior
belongs in these image definitions rather than repeated environment overrides.

Each directory under `tests/` is self-contained. `simple-pxe` initially copies
the behavior and required image definitions from the maintained example, but
owns its acceptance fixtures so the suite does not mutate or inspect
`examples/simple-pxe` at runtime. The four executable test hooks have these
contracts:

- `setup.sh` prepares the L1 and starts the test stack using only the
  repository-built `vm` CLI.
- `validate.sh` checks the externally observable acceptance contract.
- `destroy.sh` removes only resources owned by that run and is idempotent after
  complete, partial, or failed setup.
- the harness always schedules `destroy.sh`, including after setup or
  validation failure, while preserving redacted failure evidence.

The first shell entrypoints are:

```sh
cd integration
just run
just build
just push
just build-push
```

`just run` invokes `scripts/run.sh`. By default it pulls each of the three L1
images from `nvcr.io` through `vm image pull`, starts each L1 in sequence, runs
every selected test hook, records a result, destroys the L1, and proceeds to
the next OS. Filters may select one base or test without changing the default
full matrix.

`just build` and `just push` invoke `scripts/build.sh` in build-only or
push-only mode. `just build-push` performs both operations. Image building,
pulling, pushing, and VM lifecycle must use `build/bin/vm`; the scripts must not
invoke Packer, QEMU, or registry transfer tools directly.

The NVCR repository prefix and immutable run tag are explicit inputs. A
representative interface is:

```sh
NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
  just --justfile integration/Justfile build-push

NVCR_REPOSITORY=nvcr.io/<organization>/vm-integration \
  just --justfile integration/Justfile run
```

The final repository name remains a required implementation decision. Registry
authentication comes from the caller's existing Docker credential store or
credential helper. Scripts never accept a plaintext password flag, print
resolved credentials, or copy long-lived registry credentials into an L1.

### Virtualization boundary

The first topology is:

```text
dedicated Linux runner
└── non-root integration launcher container
    └── disposable Ubuntu L1 host VM
        ├── systemd and AppArmor under test
        ├── repository-built vm CLI and isolated state directory
        └── L2 VMs owned by tests/simple-pxe
```

The launcher container may require a dedicated privileged runner plus explicit
access to `/dev/kvm` and `/dev/net/tun`. Before starting the matrix, `run.sh`
must prove that nested virtualization is available inside the L1. A missing
required capability produces a clear skip only for a tier that permits skips;
release-gating tiers fail rather than silently falling back. Cross-ISA TCG is a
separate, explicitly selected matrix entry because it has a much larger time
and resource budget.

Each run receives a unique ID, L1 name, state path, stack name, network names,
and artifact directory. It must never use or destroy the developer's default
`.state`, existing VMs, or existing networks. The L1 should contain the NICo
cluster when a future NICo case is added so control-plane and nested dataplane
networking stay on the same disposable host boundary.

### Shell-first harness and Go migration boundary

The first vertical slice remains shell-driven because the test protocol is
only three lifecycle hooks and the scripts primarily compose public `vm`
commands. Shell scripts must use strict mode, bounded commands, explicit
ownership labels, and one shared cleanup path.

The harness should become a dedicated Go command under `integration/` when one
of these conditions is met:

- cancellation, retry, or parallel scheduling cannot remain deterministic in
  shell;
- result manifests require typed evolution or compatibility handling;
- test selection and capability matching become declarative models; or
- cleanup ownership spans enough resources that shell traps are no longer
  auditable.

That Go command would model bases and test cases and invoke their equivalent
`Setup`, `Validate`, and `Destroy` methods. It remains an explicit integration
entrypoint, is excluded from ordinary unit-test discovery, and continues to
execute the public repository-built binary rather than importing internal VM
implementation packages.

### Acceptance tiers and evidence

The wider project will expose repository-level entrypoints after the first
nested slice is reliable:

```sh
just acceptance-fast
just acceptance-host
just acceptance-nightly
just acceptance-multihost
```

Each run writes an owner-only result manifest containing suite, base image
digest, VM binary version, source revision supplied by the caller, host and L1
capabilities, start/end times, result, scenario steps, and artifact paths.
Secret values and resolved credentials are never recorded.

## Implementation phases

1. Add the `integration/` skeleton, non-root launcher Dockerfile, strict shell
   protocol, Just recipes, ownership rules, and harness self-checks.
2. Build and push the three Ubuntu LTS L1 images to the selected NVCR
   repository using the repository-built `vm` CLI.
3. Prove the nested KVM vertical slice: launcher container to one Ubuntu 24.04
   L1 to one minimal L2 VM, including systemd and AppArmor observations.
4. Add the self-contained `tests/simple-pxe` fixtures and run its setup,
   validation, and idempotent destruction on Ubuntu 24.04.
5. Expand `simple-pxe` to the default 22.04, 24.04, and 26.04 L1 matrix and add
   explicit TCG coverage.
6. Add result manifests, deadlines, retained redacted diagnostics, interruption
   injection, and cleanup verification.
7. Decide from measured harness complexity whether to retain the shell runner
   or replace its orchestration with the dedicated Go model.
8. Add scheduled NICo and two-host WireGuard/VXLAN suites on appropriately
   sized dedicated runners.
9. Integrate accepted run references with release verification.

## Verification strategy

- Build the launcher image and assert its configured user and normal process
  identity are non-root.
- On every base, assert the L1 OS release, systemd state, AppArmor availability,
  KVM capability, TUN access, and installed `vm` binary before running a case.
- Prove that each requested L1 image was pulled by digest from the configured
  NVCR repository and record only its non-secret reference and digest.
- Run `simple-pxe` through setup, validation, and destruction on each supported
  L1 release without invoking lower-level virtualization tools.
- Harness self-tests cover timeout, cancellation, partial failure, redaction,
  double destruction, and cleanup after simulated command failures.
- Deliberately fail each lifecycle hook and prove useful artifacts survive.
- Kill the harness and CLI at selected mutation boundaries, then rerun cleanup.
- Run on clean dedicated hosts rather than relying only on the development
  workstation.
- Periodically audit that integration scripts contain no lower-level VM
  bypasses and that test fixtures do not depend on repository examples.

## Acceptance criteria

- `integration/` has the planned launcher, bases, scripts, and test layout.
- The launcher container's normal user is non-root and the required host
  capabilities are explicit and preflighted.
- One command pulls and tests all three L1 images; filters can select a single
  base and case for diagnosis.
- One command builds and pushes all three L1 images to the configured NVCR
  repository without accepting, exposing, or persisting plaintext credentials.
- `simple-pxe` owns all of its stack and image fixtures and passes on Ubuntu
  22.04, 24.04, and 26.04 L1 hosts.
- Destruction is bounded, idempotent, and limited to resources bearing the
  current run identity.
- Every documented live contract maps to a named automated or explicitly
  manual scenario.
- Required release suites produce durable pass/fail manifests.
- Failed runs preserve bounded, redacted diagnostics and leave no owned VMs,
  namespaces, links, or state unless retention was requested.
- At least one KVM and one TCG-capable environment exercise real QEMU startup.
- The cross-host suite detects peer loss, MTU disagreement, and cleanup drift.

## Risks

- Nested KVM may be unavailable or disabled on hosted runners even when the
  physical machine exposes `/dev/kvm` to the launcher container.
- Granting the launcher enough device and network access is equivalent to
  trusting it with substantial control of a dedicated runner despite its
  non-root process identity.
- Ubuntu 26.04, nested virtualization, and cross-ISA cases may make the full
  matrix too slow for per-change execution.
- Guest builds and upstream downloads can make results slow or flaky.
- Privileged runners can retain unsafe host mutations after harness failure.
- Large artifacts can leak credentials or overwhelm storage.
- Mutable NVCR tags can make a run irreproducible unless the harness resolves
  and records immutable digests.
- A green narrow matrix can create false confidence about other hosts.

## Unresolved decisions

- The exact NVCR organization, repository prefix, retention policy, and tag
  convention for the three L1 images.
- Whether `integration/Dockerfile` embeds the repository-built binary or
  receives an immutable build artifact at runtime.
- How source and binaries cross from the launcher into the L1 without adding a
  bind-mount dependency to `vm` before persistent storage is implemented.
- The exact CPU, memory, disk, timeout, and nested-KVM requirements for each L1
  and test case.
- Whether non-root device access is implemented with host group mapping,
  explicit capabilities, or a narrowly scoped privileged launcher on the
  dedicated runner.
- Which CI or self-hosted runner system owns privileged, NICo, and multi-host
  capacity.
- Which flows gate every commit, merge, prerelease, and final release.
- How long result manifests and large logs are retained.
- When measured complexity justifies replacing shell orchestration with Go.
- How durable feature documentation references external run evidence.
