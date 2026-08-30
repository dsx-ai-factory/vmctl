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
  contradictory stopped machine. On a 2026-08-29 build-input run, issuing the
  separate list while `stack up` owned this window coincided with the pending
  runtime being reconciled away after the guest reached its login prompt; the
  owning stack command then waited indefinitely for readiness on the stopped
  record. An immediate retry with no concurrent client passed. Make launch
  publication and reconciliation mutually safe, and add a concurrent-list
  recovery test before treating this as observation-only behavior.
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
- A later clean teardown removed every machine record and `vm list` became
  empty, but three ARM DPU runtimes and the 16 GiB `nico-lab-build-input`
  runtime remained alive. They were children of the managed daemon and still
  referenced machine directories below the selected state directory, yet no
  public CLI operation could name or reclaim them after their saved records
  disappeared. This consumes enough CPU and memory to make another software-
  emulated acceptance run unreliable. Stack removal must stop each owned
  runtime before deleting its record, and the CLI needs an identity-safe
  forgotten-runtime collector for already-orphaned processes.

## NICo image compatibility rewrites

- The clean NICo chain is a normal single-parent library graph, but the fourth
  `library/nico-lab` layer also embeds an exported `library/dpu` artifact. The
  recursive library planner currently models only a qcow parent. The temporary
  build-input hook resolves the DPU fingerprint tag, pulls that image, builds
  the behavioral child, and exports its VMI. A narrow CI bridge now folds the
  `library/dpu` fingerprint and the external BMC mock source/patch inputs into
  the `library/nico-lab` fingerprint, but the dependency is still absent from
  scheduling and forced-run manifest receipts. Add the generic non-parent
  artifact contract tracked by vmctl issue 61, then remove both NICo-specific
  bridges.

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
- Retrying only when `qemu-img convert` returns an error is not a sufficient
  PXE integrity boundary. In the 2026-08-29 clean end-to-end run, the rebuilt
  `library/nico-lab` image used the complete exported DPU layer chain and all
  three targets reached their installed disks, but two later panicked in
  `initrd-switch-root` with `Attempted to kill init! exitcode=0x00007f00`.
  The third target crossed the same switch-root boundary after a Redfish
  restart, so the outer test cannot reliably distinguish a damaged write from
  a transient boot failure under three-way ARM software emulation. Verify the
  logical installed disk against its source after conversion, publish an
  explicit install result, and exercise one target at a time until that result
  is trustworthy. The local acceptance path now defaults to one selected
  system and requires an explicit `NICO_LOCAL_DPU_NUMBERS="1 2 3"` to exercise
  concurrent installs. A later single-target run passed the logical
  `qemu-img compare`, then the installed root remounted read-only with an ext4
  `bad block bitmap checksum`, preventing cloud-final, Scout, and dpu-agent
  from starting. An attempted workaround repaired the unmounted root with
  `e2fsck` and required a second read-only check before rebooting, but that
  repair ran in NICo's Ubuntu 24.04 `noble` qcow-imager against the Ubuntu
  26.04 `resolute` payload. After the flattened payload passed both its full
  artifact checksum and logical-disk comparison, the write-capable older
  `e2fsck` still mutated it into a disk whose native initramfs root check
  failed. The lab no longer repairs a byte-identical transfer with older
  filesystem tooling; the installed OS owns its native filesystem check on
  boot. NICo's supported imager should declare its filesystem-tool
  compatibility and make both logical-image and filesystem integrity explicit
  install-success conditions. A later single-target run booted the
  source DPU image and an isolated export/import round trip with valid ARM64
  Open vSwitch binaries, but the PXE-installed disk retained their file sizes
  and modes while losing the ELF header bytes. The PXE path checksummed only
  the top QCOW layer, then converted and compared through the same unchecked
  HTTP backing chain. Until `vm image export --flatten` is available through
  vmctl issue 66, the lab build uses `qemu-img convert` inside the control-plane
  image to publish one standalone sparse QCOW2 and checksum its entire byte
  stream. Packer's staged VMI and temporary parent leave too little host-backed
  guest space to expand that chain beside another archive copy, so the temporary
  workaround reads the VMI in place, expands its chain in the build guest's
  tmpfs, and consumes the staged input after extraction. Packer also defers the
  VMI upload until finalization so it does not compete with the unrelated BMC
  container build. Remove those image-build space hacks with the in-CLI
  flattened export. The first flattened-image acceptance run proved that byte
  integrity alone is not filesystem integrity: the served QCOW2 and installed
  raw disk compared equal, but the payload's native initramfs rejected
  `cloudimg-rootfs`. The flattened source then compared equal to its exported
  chain and passed two full Ubuntu 26.04 `e2fsck` scans, proving that the source
  was healthy and localizing the initial failure to the NICo-served install
  run. The temporary build step now bundles the payload's own ARM64 `e2fsck`,
  loader, and libraries into the Noble EFI imager; after verifying the
  installed bytes, that matching tool repairs and rechecks the target before
  reboot. The durable install path should expose filesystem integrity as an
  explicit success condition. The 2026-08-30
  single-target acceptance run then passed the payload repair, the native
  `systemd-fsck-root.service`, and the `/sysroot` mount on three consecutive
  boots, but every boot panicked in `initrd-switch-root` with exit code
  `0x00007f00`. Immediately before the panic, dracut reported a failed `ln` on
  a read-only filesystem and recommended `rd.driver.export=force` for the
  payload's kernel modules. A direct boot of the exact flattened QCOW2, SHA-256
  `b81103aa9033c5745b87805eae41373acd7c22159a1a9df67ef25653646551f6`,
  then crossed switch-root with the same `cortex-a72` CPU, firmware, TCG, and
  dracut warning. A plain-PXE bisection subsequently served the exact
  `scout.efi` and flattened QCOW2 through dnsmasq TFTP and nginx HTTP, installed
  the 8 GiB payload onto the same 12 GiB blank target, crossed switch-root, and
  reached the behavioral-DPU readiness marker over SSH. That clears the
  flattened artifact, CPU model, target geometry, dracut warning, and generic
  PXE conversion/repair sequence. A follow-up bisection established that NICo
  does not use nginx for these files: `nico-pxe` runs NICo's Rust binary with
  tower-http 0.7 `ServeDir` and a 10 MiB buffer. The exact QCOW2 in the live
  pod retained the expected full-file checksum. Single byte ranges, ranges
  crossing the 10 MiB boundary, tail ranges, and 96 deterministic concurrent
  ranges at concurrency 16 all matched the pod file byte-for-byte. `ServeDir`
  returns HTTP 416 for a multipart range that nginx accepts, but qemu-img's
  observed traffic used no multipart ranges; making nginx reject them still
  produced a successful installed DPU. Finally, the known-good dnsmasq/TFTP
  setup was kept while all QCOW reads were routed through the real NICo PXE pod
  over its Multus address. NICo served two HTTP 200 responses and 1,650 HTTP
  206 responses without an error, and the installed target passed fsck,
  crossed switch-root, emitted its readiness marker, and accepted SSH. This
  clears both NICo's static-file implementation and the Multus HTTP path. The
  remaining full-example boundary was the removed NICo DHCP/relay and BMC/API
  lifecycle activity. A subsequent single-target full-lifecycle run reproduced
  the panic and isolated the missing interlock. The blank DPU successfully PXE
  booted Scout through NICo DHCP/relay, while NICo independently onboarded the
  two BMCs. After machine discovery, the controller advanced through
  `DPUDiscovering/SetUefiHttpBoot` to `DPUDiscovering/RebootAllDPUS` and logged
  `DPU restart triggered` at 17:57:21. The target then booted the newly populated
  disk, passed its native root filesystem check and `/sysroot` mount, and
  panicked at `initrd-switch-root` with the same `0x00007f00` exit code. The
  exact installed disk reproduced the panic at 37.56 seconds after a separate
  CLI force-stop/start, proving persistent installed-disk damage rather than a
  transient reset or firmware failure. The
  identical artifact and target had already passed when the lifecycle actors
  were absent. NICo therefore must not reboot or otherwise power-cycle a DPU
  until the one-shot imager has durably reported conversion, comparison,
  payload-compatible filesystem repair, and sync completion. The example also
  needs an explicit install-completion interlock before exposing the target to
  workflow-driven power operations; timing-based discovery delays are not a
  correctness boundary.
  The protected follow-up run crossed switch-root and completed real Scout
  discovery, but NICo's subsequent expected DPU power cycles interrupted the
  first Podman pull of `forge-dpu-agent`. The next boot repeatedly failed with
  `readlink /var/lib/containers/storage/overlay/l: invalid argument`; `podman
  system check --quick` identified two incomplete overlay layers. Its repair
  mode removed the reported damage but did not make later pulls reliable. A
  full `podman system reset --force` followed by fresh pulls restored both the
  DHCP server and DPU agent, and the agent fetched its NICo configuration and
  machine certificate. The behavioral DPU image now treats its locally cached
  container store as disposable and resets it once per boot before either NICo
  container service. Production NICo lifecycle should either wait for pulls to
  reach a durable boundary or make interrupted container storage recovery an
  explicit platform contract instead of depending on this lab-only reset. With
  the reset applied, the full agent verifier passed and a NICo-facing Redfish
  `ForceRestart` produced a new DPU boot ID and restored the hardware shim.
  The bisection also exposed three portability assumptions in the lab artifact:
  its imager network unit matches only the three example admin MAC addresses,
  and a DHCP lease without a router leaves `network-online.target` waiting for
  its full timeout before imaging starts. Parameterize the accepted admin MACs
  and ensure the standalone PXE contract supplies enough routing information
  for immediate readiness. Finally, the blank DPU target's three-second SSH
  readiness timeout is shorter than observed successful ARM TCG shell
  round-trips (roughly 3.6 to 4.1 seconds), so `stack up` can keep reporting a
  readiness wait after the guest has emitted its ready marker. Use a timeout
  that preserves software-emulation acceptance.
- During a control-plane image build, NICo's mkosi tools-image bootstrap stopped
  while downloading Debian packages even though QEMU's host-side user-network
  socket held roughly 6.7 MiB of unread response data. The guest produced no
  further disk I/O or build output until the build was stopped. Give this
  package-fetch boundary explicit timeouts and bounded retries, and preserve
  enough diagnostics to distinguish a mirror failure from a wedged guest-side
  network or package-manager process.
- Ubuntu 26.04's ARM64 `linux-image-virtual` packages `vmlinuz` as a vendor UKI
  containing its own `.linux` payload and base-relocation directory. NICo's
  `qcow-imager-aarch64` postinstall hook only unwraps gzip-compressed kernels,
  so mkosi 25 nested that vendor UKI inside `scout.efi`; systemd-stub then
  rejected PXE boot with `Inner kernel image contains base relocations, which
  we do not support.` The lab currently adds a bounded PE parser as a final
  mkosi postinstall hook, unwraps vendor `.linux` sections, and verifies that
  the kernel embedded into Scout is ARM64 and relocation-free. NICo's profile
  should normalize current Ubuntu kernel packaging itself or move to a mkosi
  and systemd-stub combination with an explicit supported nested-kernel
  contract.
- Overriding NICo's `qcow-imager-aarch64` profile from its supported `noble`
  default to Ubuntu 26.04 `resolute` avoids using an older `e2fsck` against the
  26.04 DPU payload, but the resulting ARM64 EFI image booted Linux
  `7.0.0-30-generic` under TCG and then stopped during
  `systemd-sysusers.service` before networking or disk imaging. The QEMU
  process remained running and the target qcow overlay retained its original
  size and modification time until the acceptance timeout. The lab therefore
  keeps NICo's Noble imager default while retaining an explicit release
  override. NICo should publish a current ARM64 imager whose boot and
  filesystem-repair compatibility with Resolute payloads is tested as one
  contract.
- The pinned `bmc-mock` power path invokes the expected `domstate` and `reset`
  commands, then invokes `dumpxml --inactive power-target`. The bounded
  `vm-bmc-virsh` adapter intentionally rejects that inventory command, causing
  upstream to log `could not reconcile libvirt domain with BMC mock state`
  even after the reset command itself succeeded. Either provide the minimal
  deterministic XML contract that `bmc-mock` requires or change the simulator
  to keep power control independent of libvirt inventory; do not broaden the
  guest adapter to arbitrary virsh access.
- `NICO_LOCAL_REUSE_IMAGES` is currently all-or-nothing. After an interrupted
  run it can skip missing downstream BMC/DPU images, while disabling it repeats
  the complete Ubuntu and NICo library chain. Add an image-aware resume mode
  that verifies each required tag and rebuilds only the missing or explicitly
  invalidated suffix of the dependency graph.
- Deleting two superseded `library/nico-lab` hashes while a replacement build
  was already running allowed the guest build to finish but rejected final
  publication with `saved state cannot be updated`, `operation: apply
  transaction`, and `reason: database is corrupt`. The catalog remained
  readable and contained no partial replacement. Image builds should claim
  their parent/tag transaction dependencies up front or return a precise
  concurrent-change diagnostic instead of classifying the expected conflict
  as database corruption after discarding an expensive successful artifact.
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
  user daemon. The later full-lifecycle acceptance reproduced the same late
  stop, but restarting the daemon twice and retrying the start three times did
  not recover it: each write waited roughly one minute before returning the
  same diagnostic, while read-only list and inspect operations remained usable
  and no process held `state.db` or `state.lock` open. The control-plane record
  remained safely stopped. Reconcile a just-late guest stop without poisoning
  later machine transactions, add a supported CLI recovery for an unavailable
  write database, and make daemon restart complete within its service timeout.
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
- After the same portable boot, all three `nico-rest-site-agent` pods became
  ready before Temporal accepted connections. Each logged a one-shot `Failed
  to create Temporal client` and remained ready without a workflow consumer.
  `POST /expected-machine` then queued `CreateExpectedMachine` in the per-site
  Temporal namespace and hung until the client's 30-second timeout canceled
  the request. The fourth-layer lab preparation now waits for Temporal, then
  restarts and waits for the site-agent StatefulSet before registering
  Expected Machines. The site agent should retry Temporal initialization and
  remain unready while its required workflow subscription is unavailable.
- A `nico-rest-api` rollout can report success before the replacement service
  endpoints are reachable through the one-node MicroK8s service proxy. The
  first Expected Machine lookup then fails immediately with a refused
  connection even though the REST service becomes usable moments later. A
  bounded authenticated readiness loop was added after the rollout, but two
  consecutive 2026-08-30 runs proved that one successful request is not a
  stable boundary: the immediately following Expected Machine lookup was
  refused. The local gate needs consecutive successes or equivalent endpoint
  generation/stability verification. NICo's rollout or service readiness
  contract should cover the client-visible endpoint so callers do not need a
  second application-specific gate.
- Restarting the Recreate-strategy `nico-api` deployment can spend its full
  240-second termination grace with the old pod still marked ready and the new
  pod not yet created. During that drain, every site-agent inventory request
  reached the terminating API but failed with gRPC `ResourceExhausted` and
  `API admission capacity exhausted`. The API should fail readiness before it
  stops admitting work, complete graceful shutdown promptly, and let the
  replacement become available without a four-minute control-plane blackout.
- Detaching the example's Multus annotations performs an eight-minute healthy
  rollout wait for every NICo deployment immediately before destroying the
  control-plane stack. On the one-node lab, the replacement `nico-api` pod was
  unschedulable for CPU and memory while its old pod terminated, so cleanup
  appeared hung and could have skipped `stack down` entirely if that bounded
  wait expired under `set -e`. Detach should use deletion-oriented convergence
  or make rollout health best-effort during teardown; releasing VM resources
  must not depend on scheduling a replacement application pod.
