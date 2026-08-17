# First-class host dependency and setup commands

Status: in progress; implementation on `feature/stack-pairing`, pending clean-host acceptance

## Motivation

Preparing a Linux host currently requires discovering `just` recipes, copying
packaging assets, installing packages, loading AppArmor policy, configuring
device ACLs, and installing the correct binary. That is too much hand-written
bootstrap for a tool intended to bring new VM hosts online, and it makes
two-host acceptance unnecessarily fragile.

The single `vm` executable should describe and, after explicit authorization,
apply its supported host prerequisites idempotently.

## Scope

- Add `vm host deps` to report the supported package manager, required runtime
  packages, and optional build dependencies without changing the host.
- Add `--build-tools` to include system packages such as `xorriso` that are
  needed only when `vm build` runs on that host.
- Add `sudo vm host deps --install` for explicit dependency installation on
  supported Debian/Ubuntu amd64 hosts, including Packer from HashiCorp's signed
  APT repository.
- Add `vm host setup` to print the exact binary, AppArmor, udev, module, device,
  user, and dependency plan without mutation.
- Add `sudo vm host setup --apply` to install the currently running executable
  as `/usr/local/bin/vm`, install dependencies, load executable-specific
  AppArmor policy, install a persistent invoking-user device ACL rule, load
  `vhost_vsock`, and apply immediate device ACLs.
- Add `--development` to authorize the exact current executable path without
  replacing `/usr/local/bin/vm`.
- Add `--skip-deps` for already-provisioned or externally managed hosts.
- Derive the device ACL user from `SUDO_UID`, with an explicit `--user-id`
  escape hatch for direct root automation.
- Treat Packer as a standard host dependency because image builds are a core
  CLI workflow, while keeping ancillary ISO tooling behind `--build-tools`.
- Keep setup within the one `vm` binary and preserve the rule that `vm` never
  invokes `sudo` or elevates itself.

## Non-goals

- Supporting every distribution or package manager in the first delivery.
- Supporting non-APT Packer repositories or unmanaged binary downloads.
- Managing BIOS, IOMMU, Secure Boot, kernel command lines, nested
  virtualization, firewall policy, or UDP port forwarding.
- Storing or prompting for sudo credentials.
- Automatically applying changes when the user only requests a plan.
- Replacing general configuration management, immutable-node images, or
  Kubernetes node provisioning.
- Removing operator-created system policy without a separate ownership-aware
  uninstall design.

## Proposed CLI

Read-only dependency and setup plans:

```sh
vm host deps
vm host setup
vm host setup --development
```

Explicit mutation:

```sh
sudo vm host deps --install
sudo vm host deps --install --build-tools
sudo vm host setup --apply
sudo build/bin/vm host setup --apply --development
sudo vm host setup --apply --skip-deps --user-id 1000
```

`--install` and `--apply` are required mutation signals. The commands require
an already-root process for mutation and return concise `sudo` guidance when
unprivileged. They never start an interactive privilege prompt themselves.

## Data model

Host setup has no SQLite desired-state record. Its durable outputs are
ordinary administrator-visible system artifacts:

```text
/usr/local/bin/vm                              production binary
/etc/apparmor.d/usr.local.bin.vm              production policy
/etc/apparmor.d/vm-dev                        exact-path development policy
/etc/udev/rules.d/70-vm-uaccess-<uid>.rules   persistent device ACL policy
/usr/share/keyrings/hashicorp-archive-keyring.gpg
/etc/apt/sources.list.d/hashicorp.list
```

Package-manager state, loaded kernel modules, current ACLs, and policy loading
are observed external state. Re-running setup reconciles the exact owned files
and operations. The generated udev filename includes the intended UID; profile
attachments contain the exact executable path.

## Implementation phases

1. Add host subcommand dispatch, dry-run dependency reporting, explicit apt
   installation, platform validation, completion, and CLI help.
2. Add atomic binary and policy installation, AppArmor reload, udev reload,
   module loading, invoking-user identification, and immediate device ACLs.
3. Add production/development modes, dependency composition, skip controls,
   fakeable command execution, filesystem-root test isolation, and tests.
4. Run the production flow on a clean backup host and development flow on a
   checkout host, then verify `vm doctor`, reboot persistence, and idempotency.
5. Transfer accepted behavior to `docs/`, update implementation status, remove
   this TODO, and simplify `just install-host`/`setup-dev` to delegate without
   creating a second contract.

## Verification strategy

- Unit tests prove reporting executes no commands and installation invokes the
  exact supported package plan, signed HashiCorp repository setup, and Packer
  installation only after `--install`.
- Privilege tests prove mutation refuses non-root execution and never invokes
  `sudo`.
- Filesystem-isolated tests verify production binary bytes/mode, exact-path
  development attachment, AppArmor content, UID substitution, atomic
  replacement, and stable filenames.
- Fake-runner tests verify apt, AppArmor, udev, module, and ACL command order and
  errors without mutating the test host.
- CLI tests verify subcommand/flag dispatch, invalid arguments, help, and
  completion.
- Clean-host acceptance installs from one staged `vm` executable, passes
  `vm doctor`, launches a diskless VM exclusively through `vm`, and repeats
  setup without changing the outcome.
- Reboot acceptance verifies the installed binary/profile remain usable and
  udev restores invoking-user access to KVM and vhost-vsock.
- Development acceptance authorizes `build/bin/vm` without installing or
  overwriting the production executable.

## Acceptance criteria

- A supported clean host can become runtime-ready with one staged `vm` binary
  and one explicit `sudo vm host setup --apply` invocation.
- Read-only commands make no package, filesystem, policy, module, ACL, or
  database changes.
- Repeated dependency and setup application is idempotent.
- Production setup installs the exact invoking executable; development setup
  authorizes its exact absolute path and leaves `/usr/local/bin/vm` untouched.
- `vm doctor` passes as the invoking non-root user after setup.
- KVM and vhost-vsock access survives reboot through the installed udev rule.
- No additional `vm` helper binary, daemon, setuid program, or stored sudo
  credential is introduced.

## Risks

- Package names and AppArmor behavior vary across distributions and releases.
- Installing the currently running development build into `/usr/local/bin` can
  replace a stable binary if the operator selects production mode carelessly.
- A wrong invoking UID grants device access to the wrong local account.
- Atomic file replacement can overwrite administrator modifications at an
  owned filename unless ownership and customization hooks are explicit.
- KVM/vhost-vsock ACLs grant meaningful host capability and must not be applied
  to an inferred or untrusted UID.
- Package installation is network-dependent, slow, and outside SQLite
  transaction guarantees.
- HashiCorp signing-key rotation or repository support changes can break clean
  host bootstrap, and the owned APT filenames can conflict with an
  administrator's existing HashiCorp repository configuration.

## Unresolved decisions

- Should the production command require an additional confirmation beyond the
  explicit `--apply` flag?
- Should dependency installation detect and skip `apt-get update` when every
  required package is already installed?
- Should supported aarch64 package selection land before declaring the command
  stable?
- Should AppArmor installation be conditional when the LSM is disabled, or is
  installing/loading the harmless policy preferable for consistent images?
- How should administrator-local AppArmor additions be preserved and named?
- Should a future ownership-aware `vm host teardown` remove only artifacts
  whose content still matches `vm`'s generated identity?
