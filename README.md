<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

<img src="docs/images/vmctl-logo.png" alt="vmctl logo" width="180">

# vm

Build and run local VM labs from YAML.

Start with one Ubuntu VM running nginx. This example needs an amd64 Debian or
Ubuntu host with KVM, a systemd user session, Git, and Go 1.26 or newer.

```sh
git clone https://github.com/nvidia-dev/vmctl.git
cd vmctl
mkdir -p "$HOME/.local/bin"
go build -o "$HOME/.local/bin/vm" ./cmd/vm
export PATH="$HOME/.local/bin:$PATH"

# First-time host setup (installs dependencies and configures VM access).
sudo vm host deps --install --build-tools
sudo vm host setup --apply --skip-deps
export PATH="/usr/local/bin:$PATH"
vm setup
vm doctor

# Build the image and start the stack.
vm stack build -f examples/port-publish/vm.yaml
vm stack up -f examples/port-publish/vm.yaml
```

Open [localhost:8888](http://localhost:8888) to see
`vm port publishing reached nginx`. The first build downloads Ubuntu and
installs nginx; later builds reuse the cache.

Remove the example when you're done:

```sh
vm stack down -f examples/port-publish/vm.yaml
```

![vmctl architecture: the CLI and daemon manage VM images, QEMU guests, devices, and local state.](docs/images/vmctl-architecture.png)

[Getting started](GETTING_STARTED.md) ·
[Examples](examples/) ·
[NICo/Netris lab](examples/nico-netris/) ·
[Image library](library/) ·
[Documentation](docs/README.md) ·
[Host setup](docs/host-setup.md)

Pre-release software. See the [compatibility policy](docs/compatibility.md).
Licensed under [Apache 2.0](LICENSE). Report vulnerabilities through
[SECURITY.md](SECURITY.md).
