<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Repository guidance

## Local development

- Store repository-local `vm` state in `.state/` by passing
  `--state-dir .state` to the CLI.
- Build local binaries with `just build`. The recipe writes executables to
  `build/bin/`; use those binaries instead of installed copies when possible.
- Every bugfix must include a regression test that fails without the fix and
  passes with it.

## User-facing documentation

- Assume that `vm` is in `PATH` for all user-facing documentation and command
  examples. Invoke it as `vm`; do not expose checkout-specific executable paths
  such as `build/bin/vm`.
- This presentation rule does not change the local-development and VM-operation
  rules for agents working inside the repository.

## Go tests

- Go tests must test Go code and behavior. Do not use Go tests to inspect,
  execute, or assert the contents or behavior of the `Justfile` and its recipes.
- Tests outside `examples/` must not inspect, execute, or assert repository
  examples. Go packages owned by an example may test their own Go code.
- Keep required test fixtures local to the package that owns the test, using
  test-specific files under `testdata/` when file-backed inputs are necessary.
- Validate examples and development recipes through their own explicit
  workflows rather than making `go test ./...` depend on them.

## VM operations

- Perform all image builds, VM lifecycle operations, stack operations, and
  acceptance runs through the repository-built `vm` CLI in `build/bin/`.
- Never invoke Packer, QEMU, `qemu-img`, or another underlying image-builder or
  hypervisor tool directly. Do not create manual disks, overlays, config drives,
  or one-off VM launches to bypass the `vm` CLI, including for debugging or
  verification.
- If the `vm` CLI cannot perform a required workflow, stop and report the CLI
  limitation instead of working around it with lower-level tools.

## Client packages

- Reserve `internal/clients/` for adapters that directly invoke or communicate
  with third-party tools. Keep internal orchestration, discovery, validation,
  readiness, and domain logic outside `internal/clients/`, even when tests use
  mocks or dry-run implementations for that logic.

## Stack YAML schema

- Obtain explicit approval from the repository author before adding, removing,
  renaming, moving, or nesting any stack YAML field, or changing a field's type,
  default, required/optional status, validation, or meaning.
- Present the exact proposed YAML shape and identify where every affected field
  belongs before implementation. Include compatibility or migration behavior
  for existing stack files in the approval request.
- After approval, keep the parser, normalized output, validation, documentation,
  examples, and tests aligned with the approved schema.

## Version control

- Do not push commits or branches automatically. Run `git push` only when the
  user explicitly asks to push the current work; do not infer permission from
  an earlier request or from permission to commit.
- Cryptographically sign every commit intended for the `vmctl` remote by using
  `git commit -S` with the user's configured signing key. Before an authorized
  push to `vmctl`, verify that every outgoing commit has a valid signature and
  do not push if any commit is unsigned or has an invalid signature.
- Do not amend, rebase, or otherwise rewrite unsigned commits merely to add
  signatures. Report the affected commits and obtain explicit authorization
  for the required history-rewriting Git operations.

## Error handling

- Every function or method that calls another function which can return an
  error must either return an `error` as its final result or fully handle the
  error at that boundary. Handling means rendering it once at a command or
  process boundary, logging it as a recoverable warning before continuing, or
  sending it as a terminal asynchronous error before exiting. This requirement
  also applies when a language- or interface-mandated signature, such as
  `main()`, `Error() string`, a deferred callback, or a goroutine entry point,
  cannot return an error. Do not discard an error with `_` or convert it only
  into a status, boolean, empty value, log message, or user-facing string.
- Providers must classify every OS, third-party, transport, and protocol error
  into the repository's structured diagnostic error type at the provider
  boundary. Preserve the original cause with wrapping so `errors.Is` and
  `errors.As` continue to work; never return only a provider status or message.
- At probe provider boundaries, invalid configuration, unavailable dependency,
  and protocol-violation sentinels are terminal. Transport-unavailable
  sentinels are retryable. Cleanup-failed sentinels are recoverable only when
  the owning runner logs the failure as a warning immediately before retrying.
- Asynchronous runners own retry policy. For each error, decide whether it is
  terminal or recoverable: send a terminal error on the runner's error channel
  and exit, or log a recoverable error as a warning and continue. Never log an
  error that will also be sent or returned as terminal.
- Treat user-facing errors as product output. Write a short plain-language
  summary followed by indented, labeled context and an actionable `hint:` when
  one exists. Omit `hint:` entirely when the hint is empty.
- Use precise labels that explain the value, such as `expected path:` rather
  than a generic `path:` when reporting a missing expected file.
- Return errors from lower layers instead of printing or logging them. Render
  each terminal error exactly once at the command boundary; do not log an error
  and also return or send it as terminal.
- Classify OS and third-party failures at the nearest semantic boundary and
  wrap the original cause so `errors.Is` and `errors.As` continue to work.
- Use the repository's structured diagnostic error type for user-facing
  failures. Its `Error()` method is the default human renderer. When a failure
  has an actionable hint, render the hint and keep the wrapped cause available
  for inspection. When no actionable hint exists, render the wrapped cause as
  labeled `system error:` context instead of hiding it.
- Keep messages deterministic, preserve approved wording, and add exact-output
  tests for new or changed diagnostics. Never include secrets or resolved
  credential values in errors, hints, or debug context.
- Route short-lived managed batch commands through `internal/subprocess` so an
  opted-in failed invocation can produce an owner-only debug artifact. Do not
  use that capture path for interactive sessions, guest payload commands,
  stdin, or long-lived background processes.
- Treat `VM_SUBCOMMAND_DEBUG_DIR` artifacts as potentially sensitive literal
  subprocess records. Never add the child environment to them, and attach a
  log path to a diagnostic only after the file was durably written.

## Planned work

- Keep work that is agreed but not yet implemented in `TODO/`.
- Keep `TODO/README.md` as the authoritative roadmap index. Every active TODO
  must appear exactly once with its status, priority, dependencies or overlap,
  and next decision.
- Use one kebab-case Markdown file per independently deliverable feature or
  project, for example `TODO/multi-nic-support.md`.
- Do not combine unrelated roadmap items in one TODO file merely because they
  may land in the same release.
- Use only `proposed`, `planned`, `in progress`, or `blocked` for TODO status,
  and `HIGH`, `MEDIUM`, or `LOW` for priority. A blocked plan must name the
  decision, authorization, environment, or external dependency preventing
  progress.
- Every TODO plan must state its status, motivation, scope, non-goals, proposed
  CLI and data model, implementation phases, verification strategy, acceptance
  criteria, risks, and unresolved decisions.
- Update `TODO/README.md` in the same logical change whenever a TODO is added,
  removed, renamed, reprioritized, changes status, changes dependencies or
  overlap, or reaches a new next decision. A plan change is incomplete if the
  index disagrees with it.
- Plans describe intended behavior, not completed behavior. Durable contracts
  belong in `docs/` after implementation and acceptance.
- Update an existing TODO file when its design changes instead of creating a
  second plan for the same feature.
- When a plan is completed, transfer lasting design decisions and verification
  requirements to the relevant durable contract in `docs/`, remove the
  completed TODO file, and remove its roadmap-index row in the same logical
  change. Completed work must not remain in `TODO/README.md`.
