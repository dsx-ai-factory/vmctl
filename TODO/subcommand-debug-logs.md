# Failed subcommand debug logs

Status: planned; the directory-valued environment contract is accepted, but no
subprocess capture or debug-log rendering is implemented.

## Motivation

Normal `vm` errors should be concise and user-oriented, so raw Packer,
`qemu-img`, QEMU, networking-tool, and other subprocess failures should not be
flattened into the default error message. Developers and operators still need
the exact command and literal subprocess output when a managed command fails.

An explicit debug directory provides durable failure artifacts without making
normal output noisy or creating logs during successful commands. Because
third-party output may echo sensitive data, capture must be opt-in and
owner-only.

## Scope

- Read `VM_SUBCOMMAND_DEBUG_DIR` as a directory path.
- Create no debug directory or log when the variable is unset or empty.
- On a failed managed, non-interactive subprocess, write one owner-only log
  containing the exact executable/argument vector, working directory, start and
  end timestamps, exit status or signal, and literal combined stdout/stderr.
- Add `debug log: <path>` to the associated structured user-facing error only
  after the log is durably written.
- Preserve streamed subprocess output where an existing workflow intentionally
  streams it, while also capturing it when debug logging is enabled.
- Use unique, collision-safe, deterministic-purpose filenames that contain no
  secrets or raw user arguments.
- Report a debug-log write failure as secondary structured context without
  replacing or obscuring the primary subprocess error.
- Document the logs as potentially sensitive and outside normal redaction
  guarantees because third-party output is recorded literally.

## Non-goals

- Enabling logs with a boolean value such as `true`; the variable value is the
  destination directory.
- Creating logs for successful subprocesses.
- Recording the child environment or environment-variable values.
- Capturing interactive sessions, terminal streams, or user payload commands
  such as `vm shell`.
- Background log rotation, upload, telemetry, or automatic deletion.
- Treating debug logs as safe to publish or attach without review.
- Replacing structured normal errors with a direction to inspect a log.

## Proposed CLI and data model

The opt-in interface is:

```sh
VM_SUBCOMMAND_DEBUG_DIR=.state/debug/subcommands \
  build/bin/vm --state-dir .state build -t demo/base ./base
```

When the managed subprocess fails and the log is written, the normal error adds:

```text
  debug log: .state/debug/subcommands/20260815T183012-packer-build-abc123.log
```

The filename format contains a UTC timestamp, a controlled operation name, and
random collision-resistant suffix. It never contains image names, machine
names, commands supplied to `vm shell`, secrets, or arbitrary arguments.

The log is a stable text envelope around literal output:

```text
operation: packer build
executable: packer
arguments: ["build", "-force", "Image.pkr.hcl"]
working directory: /work/images/base
started: 2026-08-15T18:30:12.123456Z
finished: 2026-08-15T18:30:15.654321Z
exit status: 1
--- combined output ---
<literal stdout and stderr bytes>
```

Argument encoding must be unambiguous and non-shell-evaluating. The child
environment is deliberately absent. If literal output is not valid UTF-8, the
format must preserve the bytes through an explicit encoding rather than corrupt
or discard them.

No persistent database records are added. The structured diagnostic carries
the successfully written path for that invocation only.

## Implementation phases

1. Inventory subprocess runners and classify them as managed batch commands,
   intentionally streamed commands, detached processes, or interactive/user
   payloads.
2. Add a debug-log configuration parser and secure directory/file creator with
   owner and symlink checks.
3. Add a shared subprocess result containing executable, arguments, working
   directory, timestamps, exit information, and captured output.
4. Integrate short-lived Packer and `qemu-img` commands first, including teeing
   existing streamed output.
5. Integrate eligible network helpers, QMP-related helper processes, and other
   managed batch subprocesses without capturing interactive SSH or guest
   commands.
6. Attach a successfully written path to structured errors and represent log
   write failure as secondary context.
7. Add security documentation, live failure acceptance, implementation-status
   evidence, and remove this TODO.

## Verification strategy

- Configuration tests for unset, empty, relative, absolute, missing,
  unwritable, symlinked, and non-directory values.
- Permission tests proving directories use `0700` and logs use `0600` regardless
  of caller umask.
- Failure tests for exit status, signal termination, timeout, missing
  executable, invalid UTF-8 output, and concurrent filename allocation.
- Exact-content tests for argv encoding, working directory, timestamps, status,
  and literal combined output.
- Canary tests proving environment variables and resolved VM credentials are
  never written by the logger itself.
- Exclusion tests proving `vm shell`, interactive SSH, stdin, and successful
  subprocesses create no logs.
- Tee tests proving debug capture does not remove intentionally streamed Packer
  output.
- Secondary-failure tests proving an unwritable debug directory does not replace
  the primary failure.
- Live failures invoked only through `build/bin/vm --state-dir .state`, without
  directly invoking Packer, QEMU, `qemu-img`, or networking tools.

## Acceptance criteria

- Unset or empty `VM_SUBCOMMAND_DEBUG_DIR` creates no directory and no log.
- Every integrated failed managed subprocess writes one unique owner-only log
  when the configured directory is safe and writable.
- The structured error includes `debug log:` only when that file was written
  successfully.
- Logs contain the exact argv, working directory, timestamps, exit result, and
  literal subprocess output but never the child environment.
- Interactive and user-payload commands are never captured.
- Successful subprocesses create no debug artifacts.
- Directory and file creation reject unsafe ownership, symlinks, and unexpected
  file types without following them.
- Debug-log failure is visible as secondary context while the original command
  failure remains primary.
- Documentation clearly warns that literal third-party output may contain
  sensitive values and must be reviewed before sharing.

## Risks

- Packer or another subprocess may print secrets even though `vm` never writes
  the child environment explicitly.
- Capturing output while also streaming it can deadlock if pipes are drained
  incorrectly or can change ordering between stdout and stderr.
- Large failure output can consume substantial disk space.
- A user-controlled debug directory introduces symlink, ownership, and special
  file hazards.
- Exact command arguments can themselves be sensitive for future integrations;
  every runner must be classified before capture.
- A write failure during error handling can obscure the primary failure if the
  diagnostic model does not support secondary context cleanly.

## Unresolved decisions

- Maximum captured bytes and whether truncation keeps the beginning, end, or
  both while recording the original byte count.
- Whether literal stdout and stderr remain combined or are stored as separately
  ordered streams when the runner can preserve both.
- Encoding for non-UTF-8 output.
- Whether paths shown in logs should remain absolute for reproducibility or be
  relativized for portability.
- Retention guidance and whether a later explicit cleanup command is warranted.
- Which detached QEMU launch failures can be captured without turning normal
  runtime logs into this feature.

## Known consumers

- Packer image initialization and builds.
- `qemu-img` overlay creation and machine disk copying.
- Managed networking and namespace helper subprocesses after individual review.
- Structured error rendering through `TODO/structured-errors-and-diagnostics.md`.
