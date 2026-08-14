# Stack health checks

Status: planned

## Motivation

Stacks can override and persist readiness and health probes, but `stack ps`
only reports runtime state. Operators need one bounded command that actively
checks every registered stack health probe without implying a background
monitor.

## Scope

- Add active health checks to stack inspection.
- Preserve the existing provider, timeout, observation, and exit-code rules.
- Define deterministic output and aggregate failure behavior.
- Define how future reconciliation consumes, invalidates, or ignores health
  observations.

## Non-goals

- Background monitoring or automatic restart.
- New probe providers.
- Treating runtime state as guest health.

## Proposed CLI

Add `vm stack ps -f vm.yaml --check`, with a quiet form suitable for scripts.

## Data model

Reuse each machine's effective `ProbeRegistration` and boot-scoped
`HealthObservation`; add no stack-specific probe schema.

## Implementation phases

1. Specify stable human and quiet aggregate output.
2. Run registered health probes with bounded concurrency and deadlines.
3. Persist observations using the existing boot identity rules.
4. Integrate observation policy with stack planning and reconciliation.

## Verification strategy

Use fake healthy, unhealthy, unavailable, unknown, and timed-out providers;
mixed-stack fixtures; boot-ID invalidation tests; and a live multi-VM stack.

## Acceptance criteria

- Plain `stack ps` performs no probe I/O.
- `stack ps --check` checks only machines owned by the selected stack.
- Output and exit status distinguish every health state.
- Observations remain bounded and cannot survive a boot change.

## Risks

Sequential checks can be slow, while unbounded concurrency can overload the
host or guest services. Cached observations can mislead reconciliation if boot
identity invalidation is incomplete.

## Unresolved decisions

- The concurrency limit and ordering of results.
- Whether quiet output includes machines without health probes.
- Whether unhealthy observations ever influence `stack up` automatically.
