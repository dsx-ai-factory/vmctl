<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Installation and host setup

Prepare a Linux host and the per-user runtime before starting a VM. The initial
single-VM tutorial targets an amd64 Debian or Ubuntu host with usable KVM,
a systemd user session, and QEMU 8.0 or newer. See the
[host setup reference](../host-setup.md) for arm64 and other host details.

## Install the command

If `vm` is already installed, proceed to host setup. To build from source,
install Git and Go 1.26 or newer, then run:

```sh
git clone https://github.com/NVIDIA-dev/vmctl.git
cd vmctl
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/vm" ./cmd/vm
sudo install -m 0755 "$HOME/.local/bin/vm" /usr/local/bin/vm
export PATH="/usr/local/bin:$PATH"
```

For an existing source checkout, use that checkout rather than cloning another.
Keep its root directory open for the following tutorials.

## Prepare the host

These commands install dependencies and configure host access for the invoking
user. They require sudo and can install packages and host security rules:

```sh
sudo vm host deps --install --build-tools
sudo vm host setup --apply --skip-deps
```

Here `--skip-deps` avoids repeating the dependency installation that just
completed. It is not a way to bypass missing dependencies. Inspect the proposed
host configuration with `vm host deps` and `vm host setup` if needed.

## Start the user runtime

Run these commands as your normal user:

```sh
vm setup
vm doctor
```

`vm setup` registers and starts the per-user daemon. Resolve any required
checks reported by `vm doctor` before continuing. KVM can be optional for some
runtime operations, but the image builds used in these tutorials require
usable `/dev/kvm`.

After upgrading the installed command, follow the
[host setup reference](../host-setup.md) and rerun `vm setup` so the client and
daemon use the intended installation.

Continue with [Your first VM](first-vm.md).
