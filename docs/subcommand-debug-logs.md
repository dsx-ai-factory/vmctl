<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Failed subcommand debug logs

`vm` normally reports concise structured diagnostics and does not print raw
subprocess arguments or output. Set `VM_SUBCOMMAND_DEBUG_DIR` to a private
directory when literal managed-subcommand details are needed:

```sh
VM_SUBCOMMAND_DEBUG_DIR=.state/debug/subcommands \
  vm --state-dir .state build -t demo/base ./base
```

The value is a directory path, not a boolean. An unset or empty value disables
capture. Successful commands do not validate or create the directory and do
not create logs.

When an eligible command fails, `vm` creates the directory as `0700` if needed
and writes one unique `0600` log. Existing configured directories must be
owned by the current user, have exactly `0700` permissions, be directories,
and contain no symbolic-link path component. A successfully written artifact
is shown in the ordinary structured diagnostic:

```text
vm: image build failed
  build directory: /work/images/base
  builder: packer
  debug log: .state/debug/subcommands/20260815T183012.123456789Z-packer-build-a1b2c3d4e5f6.log
```

If the subprocess fails but the directory or log is unsafe or unwritable, the
primary failure remains primary and the diagnostic instead includes a
controlled `debug log failure:` field. Partial log files are removed.

## Contents and sensitivity

Each artifact records:

- the controlled operation name;
- the exact executable and JSON-encoded argument vector;
- the absolute working directory;
- UTC start and finish timestamps;
- exit status, signal, or start failure; and
- literal combined stdout/stderr bytes.

Valid UTF-8 output is stored directly. Other byte sequences are stored as
base64 with the original byte count. Argument vectors use non-shell-evaluating
JSON; if any argument is not valid UTF-8, every argument is base64-encoded in a
`base64-json` vector so the original bytes remain recoverable. The child
environment is never recorded by the logger itself. However, a subprocess may
print credentials from its own environment or inputs, and arguments or host
paths may also be sensitive. Treat every debug log as sensitive and review it
before sharing.

Capture combines stdout and stderr in observed write order. Output up to 16 MiB
is retained exactly. For larger output, the artifact retains the first 8 MiB
and final 8 MiB and records the original, captured-prefix, captured-suffix, and
omitted byte counts. This bounds memory use during long streamed Packer builds
while preserving startup context and the final failure. Operators remain
responsible for retention and deletion; `vm` does not rotate, upload, or
automatically remove these files.

## Eligible and excluded commands

The capture boundary covers short-lived managed batch commands:

- Packer initialization and builds, while preserving their normal streamed
  stdout and stderr;
- `qemu-img` overlay creation and disk conversion;
- the QEMU launcher process;
- managed networking and TAP-helper commands; and
- host-setup helper commands.

It deliberately excludes:

- interactive `vm shell` SSH sessions;
- SSH and QEMU guest-agent probe commands, because they are guest payloads;
- stdin and remote commands supplied by the user; and
- detached or long-lived namespace-holder processes.

QEMU's ordinary runtime log remains separate. The debug artifact covers only
the managed launcher invocation when it fails.
