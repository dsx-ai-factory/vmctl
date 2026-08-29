<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Integration papercuts

This file records concrete friction discovered while exercising the reusable
images and examples. These are not durable product contracts. Resolve an item
in the owning project, move any lasting behavior to `docs/`, and remove the
item when the workaround is no longer required.

## NICo local control plane

- MicroK8s can report ready before its embedded registry accepts connections.
  The image currently carries a bounded registry retry helper and add-on retry
  handling. Prefer an upstream or MicroK8s-native readiness boundary if one
  becomes reliable enough to remove those helpers. On the 2026-08-29 rebuild,
  the helper needed 17 attempts before succeeding, after which NICo's own
  preflight still warned that `localhost:32000` was unreachable even though
  the retained local images were subsequently usable; align those checks so a
  successful readiness boundary does not immediately produce a false warning.
- Starting the five-layer thin control-plane image performs enough integrity
  work that the stack transaction may continue for several minutes. During
  that transaction, a separate `vm list` still reports the pre-transaction
  `stopped` state even though QEMU and cloud-init are running. Expose pending
  lifecycle state or progress so a slow verified start does not look like a
  contradictory stopped machine.
- Interrupting that slow stack transaction left QEMU alive while the machine
  carried a pending stopped-state runtime. Reconciliation later cleared the
  saved runtime without stopping PID 2779110, leaving the public CLI unable to
  shell into, stop, or kill the owned process. A subsequent `vm start` began
  verifying the image and could have attempted a second launch against the
  same disk. Runtime reconciliation must not clear the last trusted process
  identity until it has conclusively observed process exit, and the CLI needs
  an explicit, identity-safe recovery path when an owned runtime outlives its
  saved locator. After the orphaned QEMU process was terminated and the saved
  stack was removed, the deleted `bmc-admin` and `fabric` network anchors also
  remained alive as PIDs 2779059 and 2779084 even though their records were no
  longer visible to `vm network list`; forgotten-runtime recovery must clean
  the associated owned network processes as well.
- A clean NICo-local acceptance run reproduced the same ownership gap through
  normal guest BMC control, without interrupting stack creation. Three DPUs
  completed PXE imaging and the power broker launched their installed disks,
  but each machine record retained its pre-PXE process identity. Reconciliation
  then rejected the first stale DPU record and blocked every CLI operation in
  the state directory, including `vm shell` for unrelated healthy machines and
  the example's normal cleanup. Track the core fix in vmctl issue 55. BMC power
  operations must durably publish their replacement runtime identity before
  reporting success, and one ambiguous machine must not prevent inspecting or
  recovering unrelated machines.

## NICo image compatibility rewrites

- The clean NICo chain is a normal single-parent library graph, but the fourth
  `library/nico-lab` layer also embeds an exported `library/dpu` artifact. The
  recursive library planner currently models only a qcow parent. The temporary
  build-input hook resolves the DPU fingerprint tag, pulls that image, builds
  the behavioral child, and exports its VMI without exposing the dependency to
  scheduling, fingerprints, or forced-run manifest receipts. Add the generic
  non-parent artifact contract tracked by vmctl issue 61, then remove this
  NICo-specific handoff.

- `library/nico/control-plane/prepare-prereqs-values.py` rewrites NICo's production
  prerequisite inputs for a single-node lab, including Vault/PostgreSQL
  replica and quorum settings plus their preflight/unseal scripts. NICo should
  expose a supported single-node profile so the VM image does not patch
  NICo-owned deployment logic.
- `library/nico/control-plane/prepare-core-values.py` rewrites the embedded registry,
  service addresses, DNS, MetalLB, and local-lab site configuration directly
  into NICo values. Prefer documented NICo values or a supported lab overlay
  owned by NICo.
- `library/nico/control-plane/prepare-keycloak.py` rewrites the Keycloak image reference and
  removes registry-secret requirements for the embedded registry. NICo should
  make the Keycloak registry/pull-secret policy configurable without source
  transformation.
- `library/nico/images/provision.sh` creates a second tag for the Core image
  because the build output and deployed chart expect different repository
  names. Align those names in NICo and remove the compatibility tag.
- `library/nico/images` carries custom ARM64 Scout, DPU-agent, and DHCP-server
  build wrappers alongside an architecture-specific services Dockerfile.
  Prefer a single NICo-owned, reproducible artifact build that emits every
  architecture required by the lab.
- MicroK8s certificate portability currently depends on replacing its dynamic
  `#MOREIPS` template entry with the stable `nico-control-plane` DNS identity,
  then refreshing certificates in each derived image and again at first real
  boot. Prefer an upstream-supported portable certificate identity that does
  not require template mutation.
- Until NICo supplies a single-node Vault readiness contract, the reusable
  image explicitly restarts and waits for `vm-nico-vault-unseal.service`
  after its first-boot certificate refresh, before checking the API
  deployments, and sends the unit's output to both the journal and serial
  console. A plain `systemctl start` was insufficient because the enabled
  oneshot unit had already unsealed Vault before certificate refresh restarted
  MicroK8s, and `RemainAfterExit=yes` made the later start a no-op while the
  replacement Vault pod was sealed. Remove this image-owned sequencing once
  NICo's deployment reports readiness only after its required Vault is usable.
- The NICo bootstrap did not observe the site-agent's expected
  `NicoClient: successfully connected to server` log during its full 24-attempt
  window on the 2026-08-29 image build. It restarted all three site-agent pods
  but then reported setup complete without verifying that the retry connected.
  The site-agent should retry the Core connection internally, expose a real
  readiness signal for it, and make bootstrap fail when that signal remains
  absent after recovery.
- NICo's `qcow-imager-aarch64` mkosi profile executes ARM64 package maintainer
  scripts while building on an x86_64 host, but its builder setup does not
  establish the required binfmt registration. The NICo-local control-plane
  image currently installs Ubuntu's `qemu-user-binfmt` package and the PXE
  helper checks the `qemu-aarch64` registration before starting mkosi. Prefer
  a self-contained NICo builder that declares and verifies its own
  cross-architecture execution dependency.
- The lab PXE image must inherit NICo Core while adding a generated EFI imager
  and DPU image. The available Docker buildx driver eagerly materializes the
  roughly 17 GiB Core filesystem even though the base blobs already exist in
  the in-guest registry, exhausting thin-image build space. The fourth library
  layer currently uses a small, tested registry client to publish a second tag
  in the Core repository, reusing those existing blobs and appending only the
  generated layer. The embedded registry rejected the attempted
  cross-repository mount, so a separate artifact repository is not viable
  without copying Core. Its Distribution implementation also requires the
  canonical trailing slash on the blob-upload endpoint. Prefer a NICo-owned
  PXE artifact tag or build backend that publishes this derived image without
  an image-local OCI composition helper.
- The BMC-only `192.168.50.0/24` segment has no routed path to the embedded
  registry on `192.168.49.250`. The example's DHCP-relay pod currently runs a
  small user-space TCP proxy on `192.168.50.1:32000` so first-boot BMCs can
  pull the retained mock image without enabling privileged pod forwarding.
  Give the lab topology a supported routing or registry-endpoint contract so
  this proxy can be removed.
- Simultaneous ARM64 PXE installs can lose their remote qcow range streams
  after writing only part of the target disk. The resulting disk may be
  recognizable enough for firmware to boot but fail its root-filesystem check
  in the initramfs, preventing another network-boot attempt. The lab imager now
  retries the complete non-sparse conversion up to three times before touching
  the partition table, so each attempt overwrites the entire target. NICo's
  imager should own this recovery and expose success or terminal failure
  through a machine-readable PXE status boundary rather than leaving the
  surrounding acceptance test to infer progress from SSH.
- `NICO_LOCAL_REUSE_IMAGES` is currently all-or-nothing. After an interrupted
  run it can skip missing downstream BMC/DPU images, while disabling it repeats
  the complete Ubuntu and NICo library chain. Add an image-aware resume mode
  that verifies each required tag and rebuilds only the missing or explicitly
  invalidated suffix of the dependency graph.
- `vm setup` can return after starting `vm-daemon.service` but before its Unix
  socket accepts requests. The 2026-08-29 end-to-end run failed its immediately
  following `stack up` with `vm daemon is unavailable` even though the service
  was already active. The example now waits for a harmless state-directory
  `list` after setup; `vm setup` should own that readiness boundary so callers
  do not each need a retry loop.
- After the portable control-plane image restarted, an existing `nico-api` pod
  remained terminating long enough for its replacement to be rejected with
  `OutOfcpu`, despite the deployment having been switched to `Recreate` before
  its rollout. The failed pod was image-build residue, so the example now
  removes failed API pods before applying its Recreate rollout. NICo's
  single-node profile should make restart reconciliation deterministic without
  requiring example-owned cleanup of pod state inherited from image capture.
  Even without a failed pod, the chart's 240-second termination grace period
  makes the required Recreate rollout pause for roughly four minutes on this
  single-node lab; expose a supported lab override or make API termination
  complete promptly. A subsequent `vm restart` also timed out just before the
  guest reached `stopped`; the daemon then rejected two `vm start` retries with
  `begin transaction: database is unavailable` until `vm setup` restarted the
  user daemon. Reconcile a just-late guest stop without poisoning later machine
  transactions, and make daemon restart complete within its service timeout.
- The source-integrity acceptance tests walk into nested Git worktrees placed
  under the checkout root. They skip a `.git` entry only after they have already
  entered its parent checkout, so `just check-ci` currently reports false
  process-boundary failures from the retained `qemu-repro-main` worktree. Limit
  these walkers to the current Go module or skip any nested directory that owns
  a `.git` file or directory.
- The NICo control-plane runtime bridges were originally created only by the
  cloud-init per-instance hook. A stop/start of the same VM correctly skipped
  that hook, so MicroK8s recovered without `nico-vm-admin` or `nico-vm-fabric`
  and the readiness probe returned a false positive. The reusable NICo layer
  now installs a boot-time networking service and requires both bridges in its
  readiness probe. Keep future runtime-only host state out of per-instance
  initialization, and add an explicit second-boot check when introducing it.
- The fourth-layer PXE artifact composer originally added the local TFTP
  executable at the container image root even though the patched NICo pod runs
  `/usr/local/bin/nico-local-tftpd`. Image construction succeeded because it
  validated only the EFI and DPU payloads; the end-to-end pod then failed with
  `RunContainerError`. The lab now writes the binary at its runtime command
  path and checks that composition contract statically. Prefer a NICo-owned PXE
  artifact image whose build includes a runnable-container smoke test before
  the control-plane image is captured.
- After a portable control-plane boot, all three `nico-rest-api` pods became
  ready before Keycloak accepted connections. Their one-time JWKS fetch failed,
  they permanently skipped the Keycloak JWT issuer, and subsequently rejected
  a valid client-credentials token with HTTP 401 and `No processor found for
  token issuer`. The fourth-layer lab preparation now treats successfully
  minting a token as the Keycloak readiness boundary, then restarts and waits
  for the REST API before using that token. NICo REST should retry the JWKS
  fetch or keep the pod unready until every configured issuer is usable.
