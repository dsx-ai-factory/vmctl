<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: MIT
-->

# Package a QEMU runtime for your mirror

Run [the packaging script](../scripts/package-vmm.sh) on your team's build
worker. It produces a `.tar.gz` archive and a JSON report for your publishing
pipeline. The script leaves the active runtime and mirror unchanged.
Both modes require Bash and Python 3. Choose a new output file outside the
runtime directory.

## Build from a vmctl revision

The `vm` executable on `PATH` contains the QEMU recipe, frontend and patches.
For a default build, have CI install `vm` from the head of vmctl's `main`
branch. Use a Linux worker with the [build dependencies](host-setup.md#native-pci-device-runtime)
for the destination host distribution and CPU architecture. Run from the
repository root and check the revision before packaging.

```sh
vm version --format json
bash scripts/package-vmm.sh build "$HOME/qemu-builds" qemu-ubuntu24.04-amd64.tar.gz > runtime.json
```

The script calls `vm host qemu-build` with the cache directory. An existing
verified build can be reused. Keep separate caches for each host platform.
Build logs go to standard error. Any configured [source mirrors](project-config.md#native-qemu-download-sources)
apply during this build.

For a historical build, install the requested revision's `vm` in a separate
tool directory on the worker. Put that directory first on `PATH` and check
the revision again. The packaging script can come from a newer checkout.

```sh
export PATH="/opt/vmctl-previous/bin:$PATH"
vm version --format json
bash scripts/package-vmm.sh build "$HOME/qemu-builds" previous.tar.gz > previous.json
```

The selected binary must support `vm host qemu-build`. If you already have
a completed runtime with `vmctl-runtime.json`, package it directly.

```sh
bash scripts/package-vmm.sh pack /srv/runtimes/previous previous-runtime.tar.gz > previous-runtime.json
```

The `pack` mode requires no compiler or `vm` executable. It preserves the
recorded build ID, including architecture-specific IDs from earlier releases.

## Publish the archive

The script checks the manifest inventory while writing files and preserves
relative links inside the runtime. The manifest, `bin/` and runtime data
sit at the archive root. Normalized timestamps, ownership, permissions and
entry order allow repeated packaging of the same runtime with the same
toolchain to produce identical bytes.

The JSON report contains `archive`, `build_id`, `version` (QEMU release),
`host_architecture` and `sha256`. The `build_id` identifies the QEMU source
and build recipe. Different toolchains or system libraries can produce
different binaries under the same ID, even on the same architecture.
The `sha256` identifies the exact bytes of the compressed archive.

Publishing a new checksum under an existing ID does not force a reinstall.
`vm vmm install` can reuse a locally verified installation for that ID
without comparing it with the new archive checksum.

Publish one archive per host distribution and architecture under its build ID.
Record the distribution and vmctl revision alongside the report and distribute
the checksum through a trusted channel. Only update your mirror's default
after publishing a successful build of `main`.

Use the matching artifact's URL and `sha256` for [per-user installation](project-config.md#pin-a-native-device-qemu-build).
Use its `build_id` for a [project pin](project-config.md#pin-a-native-device-qemu-build)
or [stack pin](stack-file-specification.md#pin-a-vmm-build).
