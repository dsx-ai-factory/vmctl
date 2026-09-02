---
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
name: deploy-vmctl-vm
description: Deploy and clean up the disposable library/vmctl-dev outer VM used to test this vmctl checkout with real nested KVM. Use for agent-run image builds, VM lifecycle tests, stack tests, library acceptance, or any other validation that must exercise build/bin/vm inside a VM launched by the host daemon. The library image has a doctor-verified current vm build, Go, just, ripgrep, complete image-build dependencies, and at least 200 GiB of root space.
---

# Deploy a vmctl test VM

Use `library/vmctl-dev:latest` for a disposable outer test host. Its installed
`vm` is bootstrap infrastructure; after transferring the checkout, the
checkout-built `build/bin/vm` inside it is the product under test.

## Resolve the host client

1. Read the repository `AGENTS.md` before running this workflow.
2. Inspect the already-running user daemon without changing it:

   ```sh
   systemctl --user show vm-daemon.service -p MainPID -p ExecStart
   ```

3. Select the exact `vm` executable matching that daemon. Do not substitute an
   installed or checkout-built client when its state schema or protocol differs.
4. Pass that executable and the daemon's absolute state directory explicitly to
   `scripts/deploy.sh`. The launcher deliberately has no implicit client or
   state-directory fallback.

## Launch the outer VM

Run from this skill directory, or use absolute paths:

```sh
scripts/deploy.sh up \
  --client /absolute/path/to/matching/vm \
  --state-dir /absolute/path/to/host-daemon-state \
  --name agent-vmctl-nested
```

The launcher requires `library/vmctl-dev:latest` in the host daemon's image
catalog. If it is absent, stop and report that the image must be built or pulled;
never build the repository recipe on the development host. The image uses a
220 GiB virtual disk so the root filesystem reliably has at least 200 GiB. The
launcher starts it with KVM, host CPU passthrough, 8 vCPUs, 16 GiB RAM, egress,
and readiness waiting enabled. Never change `wait_ready` to false to bypass a
failure. Inspect the config drive, cloud-init datasource, and readiness service
instead.

The launcher verifies Ubuntu 26.04, at least 200 GiB in the root filesystem,
the installed Go, `just`, `ripgrep`, and `vm` tools, the baked doctor-success
marker, a fresh successful `vm doctor`, `/dev/kvm`, `/dev/vhost-vsock`, and
nested-virtualization CPU flags. Stop if those checks fail; do not fall back to
TCG.

## Put the checkout inside the VM

Stream a clean working-tree snapshot without repository state, build output, or
Git metadata. Preserve the user's uncommitted source edits:

```sh
tar -C /absolute/path/to/vmctl \
  --exclude='./.git' \
  --exclude='./.state' \
  --exclude='./build' \
  --exclude='./integration/.work' \
  --exclude='*/build/output' \
  -czf - . \
| /absolute/path/to/matching/vm \
    --state-dir /absolute/path/to/host-daemon-state \
    shell agent-vmctl-nested -- \
    sh -ceu 'install -d -m 0755 "$HOME/src/vmctl"; tar -xzf - -C "$HOME/src/vmctl"'
```

All subsequent commands in this section run through host-client `vm shell`, but
operate on the checkout inside the outer VM:

```sh
cd "$HOME/src/vmctl"
just build
sudo build/bin/vm host setup --apply --development --skip-deps --user-id "$(id -u)"
build/bin/vm --state-dir .state setup
test -r /dev/kvm && test -w /dev/kvm
build/bin/vm doctor
```

The image's installed `vm` passed doctor when the image was built, but repeat
host setup and doctor with the newly built checkout executable so uncommitted
changes are the code under test. Require the nested KVM and vsock checks to
pass. The image already contains the full runtime and image-build dependency
set; do not reinstall host packages during ordinary deployment.

## Run real tests

Use only the checkout-built inner CLI for image builds and VM operations:

```sh
build/bin/vm --state-dir .state image list
build/bin/vm --state-dir .state stack up -f path/to/vm.yaml
bash library/run-test.sh roots/ubuntu-26.04-amd64/boots
```

When an inner test needs an image already held by the host daemon, stream it
through the supported CLIs. Do not access either catalog's QCOW files directly:

```sh
/absolute/path/to/matching/vm \
  --state-dir /absolute/path/to/host-daemon-state \
  image export --output - library/ubuntu-26.04-amd64:latest \
| /absolute/path/to/matching/vm \
    --state-dir /absolute/path/to/host-daemon-state \
    shell agent-vmctl-nested -- \
    "$HOME/src/vmctl/build/bin/vm" --state-dir "$HOME/src/vmctl/.state" \
    image import --tag library/ubuntu-26.04-amd64 -
```

Never invoke Packer, QEMU, `qemu-img`, or another underlying tool directly.
If `vm` cannot perform the operation, report that limitation.

## Clean up

Always remove the disposable outer VM after the test, including after a failed
acceptance run:

```sh
scripts/deploy.sh down \
  --client /absolute/path/to/matching/vm \
  --state-dir /absolute/path/to/host-daemon-state \
  --name agent-vmctl-nested
```

The launcher retains its small stack YAML under the host state directory for
repeatable cleanup. It does not delete images or repository files.
