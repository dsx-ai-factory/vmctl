<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Wait for machine readiness

Status: planned

Priority: MEDIUM

## Motivation

`vm run --wait-ready` and stack `wait_ready: true` can block while starting a
machine, but there is no equivalent command for a machine that already exists.
The existing foreground readiness runner and persisted same-boot observations
can support most of the command, but late attachment to cloud-init serial
markers still needs a reliable design.
Scripts currently have to repeat `vm shell`, inspect `vm list`, rerun stack
reconciliation, or implement their own polling.

Add `vm wait <machine>` as the direct imperative counterpart to stack
readiness waiting. The command should be useful after `vm start`, for a machine
started by another command, and when a caller wants to separate lifecycle from
readiness without introducing a background readiness monitor. Like other
stateful commands, it runs through the accepted per-user daemon while the
foreground client remains attached to the request.

## Scope

- Add a foreground `vm wait <machine>` command that blocks until the machine's
  effective readiness probe succeeds or the operation fails or times out.
- Reuse the same resolved probe registration, providers, retry behavior, boot
  identity, observation persistence, and structured diagnostics used by
  `vm run --wait-ready` and stack readiness.
- Resolve the machine from SQLite, reconcile its runtime state, and require it
  to be running before probing.
- Return immediately when SQLite contains a healthy readiness observation for
  the machine's current runtime boot ID.
- Re-evaluate readiness in the current process when no current-boot success is
  stored; SQLite is a cache and configuration source, not a live readiness
  monitor.
- Persist the final observation with the current boot ID and reject a result if
  the runtime changes while waiting.
- Define reliable behavior for every existing readiness provider, including a
  cloud-init marker emitted before `vm wait` attaches.
- Keep human and automation output deterministic and consistent with existing
  command boundaries.

## Non-goals

- Adding a background monitor, watcher, or periodic database updater to vmd.
- Starting a stopped machine implicitly or waiting for another process to
  start it.
- Treating health and readiness as the same signal; `vm health --wait` remains
  the health command.
- Restarting, recreating, or repairing a machine whose readiness probe fails.
- Waiting for multiple machines, a whole stack, or dependency ordering in the
  initial version.
- Inferring readiness when a machine has no effective readiness probe.
- Making cached observations valid across stop, start, reboot, or runtime boot
  ID changes.

## Proposed CLI and data model

The initial command surface is:

```text
vm wait [--timeout <duration>] <machine>
```

`--timeout` defaults to 30 minutes, matching the existing imperative and stack
readiness default. The command accepts exactly one machine name or ID. Success
prints a concise readiness result and exits zero. Missing machines, stopped or
frozen state, absent probes, unavailable providers, explicit failure markers,
runtime changes, and timeout use the repository's structured diagnostics and
nonzero command-boundary exit behavior.

No new durable schema should be required initially. Existing machine records
already contain:

- the effective readiness probe registration;
- current runtime state and boot ID; and
- the last readiness observation with its observed boot ID and timestamp.

The command first reconciles runtime state and loads the machine. A healthy
cached observation is reusable only when its boot ID exactly matches the
current runtime boot ID. Otherwise the command creates a timeout context, calls
the shared probe runner's readiness wait, and saves the returned observation
through the same stale-result guard used by run and stack operations.

Cloud-init readiness currently consumes exact markers from a live dedicated
serial socket and does not replay old bytes. The design must either retain a
bounded current-boot marker transcript, persist the successful observation at
the time the marker is emitted, or establish another race-free attachment
mechanism. Merely trusting an old SQLite value or silently treating a missed
marker as readiness is not acceptable.

## Implementation phases

1. Extract or reuse one command-independent readiness-wait helper shared by
   `vm run --wait-ready`, stack readiness, and the new command.
2. Add command parsing, help text, machine resolution, runtime reconciliation,
   running-state validation, timeout handling, and exact diagnostic tests.
3. Add the current-boot cached-success fast path and verify lifecycle
   transitions continue clearing stale observations.
4. Invoke the shared foreground probe wait when no reusable success exists,
   then persist its final observation with boot-ID race protection.
5. Make cloud-init readiness reliable when its marker precedes invocation of
   `vm wait`; document any bounded transcript or persistence contract added to
   accomplish this.
6. Exercise SSH, guest-agent, HTTP, cloud-init, reboot-transition, timeout,
   interruption, and concurrent lifecycle cases.
7. Document the lasting command, observation behavior, and verification
   requirements in the readiness contract, and remove this TODO.

## Verification strategy

- Add CLI tests for missing arguments, extra arguments, invalid durations,
  missing machines, non-running machines, disabled readiness, unavailable
  providers, explicit probe failure, timeout, and successful completion.
- Prove a healthy current-boot SQLite observation returns immediately without
  calling a provider.
- Prove absent, unhealthy, unknown, unavailable, stale-boot, and cleared
  observations cause re-evaluation or the appropriate failure rather than a
  false success.
- Prove a stop/start, force-stop/start, and detected runtime replacement clear
  or invalidate the cached result.
- Verify the command uses the same effective image-plus-override registration
  and retry semantics as `vm run --wait-ready` and stack readiness.
- Race `vm stop` or runtime replacement against an active wait and assert the
  observation is not saved for the new boot.
- Run live repository-built CLI acceptance for `vm start <machine>` followed by
  `vm wait <machine>` with SSH and cloud-init readiness providers.
- For cloud-init, test both attachment before the marker and invocation after
  the marker has already been emitted in the same boot.
- Verify Ctrl-C cancels the foreground wait without leaving a background
  process or writing a false successful observation.
- Run the normal Go tests, race tests, static analysis, and `git diff --check`.

## Acceptance criteria

- `vm wait <machine>` blocks in the foreground and exits zero only after the
  effective readiness probe succeeds for the current boot.
- The command shares readiness evaluation behavior with `vm run --wait-ready`
  and stack waiting rather than implementing a parallel polling model.
- A same-boot cached success returns immediately, while stale observations
  never produce success.
- The command remains useful after a separate `vm start`, including when a
  cloud-init success marker was emitted shortly before `vm wait` began.
- Machines without a readiness probe and machines that are not running fail
  with concise context and an actionable hint where one exists.
- Timeout, explicit failure, provider unavailability, interruption, and runtime
  replacement are distinguishable and persist no misleading success.
- No daemon or background readiness process is introduced.
- Durable behavior is documented, accepted verification is recorded, and this
  TODO is removed in the completing change.

## Risks

- Reading SQLite alone can return a stale status if boot identity checks are
  omitted or lifecycle invalidation regresses.
- Reimplementing the stack wait path could cause provider behavior and
  diagnostics to diverge across commands.
- Cloud-init's live serial stream can lose a one-time marker before a later
  process attaches.
- A durable serial transcript may contain sensitive guest output and would need
  strict bounds, ownership, lifecycle, and disclosure rules.
- SSH reboot-transition probes carry in-memory transition state during a wait;
  a late invocation may not be able to reconstruct transitions that already
  occurred.
- Long foreground waits can race manual stop, force-stop, or external QEMU
  failure and must not save an observation against a replacement runtime.

## Unresolved decisions

- Should successful output be silent, print `<machine> ready`, or support a
  quiet flag for scripts?
- Should the timeout option be named `--timeout` or `--ready-timeout` for
  consistency with `vm run` and stack YAML?
- Should a frozen machine fail immediately or permit providers that can still
  observe it?
- What durable or runtime mechanism makes cloud-init markers available to a
  wait command that attaches late without retaining unrestricted console data?
- Can SSH reboot-transition readiness be reconstructed after the required
  transitions already happened, or must those images have a persisted success
  from the original startup waiter?
- Should an unhealthy cached observation be displayed before re-evaluation or
  remain visible only through `vm inspect`?
- What exit status should Ctrl-C use, and should the final interrupted
  observation be persisted?
- Should a later version accept multiple machines or a stack selector, and how
  would ordered output and aggregate failure work?
