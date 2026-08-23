<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Project configuration

`vm` searches the current directory and each parent directory for the nearest
`.vm.cfg` file. The file is strict YAML and supplies project-wide defaults for
global CLI behavior.

A project selects one host-local state directory; it is not a global lab
identity. A cross-host lab uses independently managed project configuration or
explicit state selection on each host. Network pairing joins selected network
runtime, but does not merge the projects, databases, image catalogs, or stack
ownership. See [lab-model.md](lab-model.md).

```yaml
state-dir: .state
```

Relative `state-dir` values are resolved from the directory containing
`.vm.cfg`, not from the caller's current subdirectory. This lets every command
within a project share one state database while still allowing commands to run
from nested directories.

State-directory precedence, from highest to lowest, is:

1. `--state-dir` on the current invocation.
2. `state-dir` in the nearest `.vm.cfg`.
3. `VM_STATE_DIR` in the process environment.
4. The platform user configuration directory.

The CLI resolves this precedence before constructing the state store, managed
network runtimes, or state-bound probe providers. No state-dependent service is
first constructed against a lower-precedence path and then rebound.

An explicit `--state-dir` bypasses project-config loading, providing a recovery
path if a project file is invalid. Unknown keys, empty values, malformed YAML,
and multiple YAML documents fail closed. Paths are not subject to shell or
environment-variable expansion.

`state-dir` is currently the only global setting. New global options can be
added to this strict schema as the CLI grows.
