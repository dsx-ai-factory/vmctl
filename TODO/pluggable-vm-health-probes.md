# Pluggable VM readiness and health probes

Status: in progress. The imperative image, machine, provider, QEMU transport,
and CLI portions are implemented. Stack overrides, dependency gates, legacy
`ready_command` translation, and `vm stack ps --check` remain blocked on the
planned stack configuration subsystem.

## Motivation

`vm run --wait-ready` currently treats an SSH banner on the managed AF_VSOCK
channel as guest readiness. Stack `ready_command` adds an SSH command after
that banner appears. This makes SSH part of the lifecycle contract even for
appliances, minimal images, firmware, and other guests that do not provide
`sshd`.

QEMU process state is also not guest health. A running QEMU can contain a guest
that is still booting, failed initialization, or has an unavailable workload.
Conversely, core `vm` cannot infer arbitrary in-guest health without an
observable contract chosen by the image or VM author.

Add a pluggable probe framework. An image may declare default readiness and
health probes in its Packer manifest metadata. A stack or imperative run may
override or disable those defaults. No guest binary, operating system, init
system, or network service becomes mandatory for every VM.

## Terminology and behavior

- **Runtime state** is QEMU state: stopped, running, or frozen.
- **Readiness** is a bounded startup gate. A dependent VM may start only after
  the dependency's readiness probe succeeds.
- **Health** is the result of an explicit observation after startup. Health is
  not continuously monitored by the daemonless CLI.
- **Unavailable** means the selected provider or its transport cannot be used,
  such as a missing guest agent. It is distinct from an executed probe that
  reports unhealthy.
- **Unknown** means no health observation has been made, no health probe is
  registered, or a saved observation is no longer valid for the current boot.

Readiness and health may use different providers. A readiness-only image, such
as one that emits a cloud-init completion event, has unknown ongoing health
unless it registers a separate health probe.

## Scope

- Define a versioned, provider-neutral readiness and health probe model.
- Read image probe defaults from Packer manifest `custom_data`.
- Resolve image defaults with stack or imperative overrides at machine
  creation and persist the effective registration on the machine.
- Implement initial `ssh`, `guest-agent`, `http`, and `cloud-init` providers.
- Preserve the current network-boot installer/reboot readiness boundary.
- Use readiness to gate `vm run --wait-ready` and stack dependency startup.
- Add explicit single-machine and stack health checks.
- Expose the effective registration, its source, and timestamped observations
  for diagnostics.
- Migrate the existing examples and legacy stack readiness fields without
  silently changing their accepted behavior.
- Bound probe duration, attempts, captured output, and persisted diagnostics.

## Non-goals

- Requiring SSH, QEMU Guest Agent, cloud-init, systemd, a shell, or a particular
  guest operating system in every image.
- Guessing a provider by scanning the guest or opportunistically trying every
  transport.
- Continuous background monitoring in the daemonless CLI.
- Automatic restart, fencing, failover, or other liveness policy.
- Treating QEMU process state, an open port, or completed cloud-init as proof
  that every application in a VM is healthy.
- General service discovery or allocation of application ports.
- Adding a host IP, router, DHCP service, or other implicit L3 behavior to a
  managed flat-L2 network solely to support probes.
- Storing HTTP credentials or other probe secrets directly in image metadata
  or machine state in the first implementation.
- Arbitrary terminal automation through a serial login prompt.

## Image-declared defaults

Packer manifest `custom_data` is already the image runtime-metadata boundary
and is a `map[string]string`. Add one `vm.probes` value containing versioned
JSON so the declaration is atomic and can evolve without a growing set of
loosely related string keys:

```hcl
post-processor "manifest" {
  output = "packer-manifest.json"
  custom_data = {
    "vm.disk_path" = "output/appliance.qcow2"
    "vm.probes" = jsonencode({
      version = 1
      readiness = {
        provider = "http"
        transport = "vsock"
        port = 8080
        path = "/readyz"
      }
      health = {
        provider = "http"
        transport = "vsock"
        port = 8080
        path = "/healthz"
      }
    })
  }
}
```

The declaration says what the image supports; it does not cause Packer
metadata to appear inside the guest and is not runtime negotiation. The image
author remains responsible for installing or configuring the selected guest
capability.

`vm build` must parse and validate `vm.probes`. Invalid JSON, unsupported
versions, unknown providers, provider-incompatible fields, invalid durations,
and invalid ports fail image registration with a field-specific error. The raw
JSON is not copied blindly into commands.

Images without `vm.probes` have no implicit probe. In particular, the parser
must stop defaulting an absent `vm.ssh_user` into an assumption that SSH is
available. Existing registered images and checked-in examples receive an
explicit compatibility migration described below.

## Initial providers

### SSH

The `ssh` provider preserves the current AF_VSOCK SSH implementation for
images that explicitly opt into it.

```json
{
  "provider": "ssh",
  "user": "vm",
  "command": ["systemctl", "is-active", "--quiet", "dnsmasq.service"]
}
```

- With no command, success means a valid SSH banner is received.
- With a command, success requires connection, authentication, execution, and
  exit status zero.
- `command` is an argument vector, not a shell string. Shell evaluation is
  explicit, for example `["sh", "-c", "..."]`, and therefore an image-level
  dependency declared by the image author.
- The existing managed key and ephemeral guest-host-key behavior remain.

### QEMU Guest Agent

The `guest-agent` provider executes an argument vector through QEMU Guest
Agent's `guest-exec` and polls `guest-exec-status` for completion.

```json
{
  "provider": "guest-agent",
  "command": ["/usr/bin/systemctl", "is-active", "--quiet", "example.service"]
}
```

- QEMU exposes a per-machine Unix chardev socket and
  `org.qemu.guest_agent.0` virtio-serial port.
- The client synchronizes the stream before requests, uses `guest-info` to
  verify required RPCs are enabled, and distinguishes an absent/disabled agent
  from a non-zero command result.
- There is no implicit shell. Absolute executable paths are recommended.
- Stdout and stderr are decoded but capped; full unbounded guest output is not
  retained in state.
- A host timeout stops waiting. The implementation must document and test what
  happens to an in-guest process that outlives that timeout; it must not claim
  cancellation unless the process is actually terminated.
- The QEMU device may be exposed whenever a registered probe needs it. Merely
  exposing the device does not make the agent mandatory for other machines.

### HTTP

The `http` provider sends an HTTP request from the host and treats configured
status codes as success.

```json
{
  "provider": "http",
  "transport": "vsock",
  "port": 8080,
  "path": "/healthz",
  "method": "GET",
  "success_statuses": [200, 204]
}
```

- The first implementation supports HTTP over AF_VSOCK. The guest workload
  listens on its VM's local vsock port; no SSH or guest agent is involved.
- The host uses the machine's stable CID and the declared port. Redirects are
  disabled by default, response bodies are capped, and the default successful
  range is 200 through 299.
- Plain HTTP is sufficient on the host-private vsock transport. TLS,
  authentication, request bodies, and secret references are deferred until
  their trust and configuration model is designed.
- HTTP over a guest IP is reserved but not implemented until `vm` has an
  explicit host-originated probe path into managed L2 networks. The current
  rootless bridge deliberately has no implicit host L3 address. Configuration
  requesting `transport: network` must fail validation rather than time out
  mysteriously.

### Cloud-init

Cloud-init is an initialization lifecycle, not a transport and not an ongoing
health service. The initial `cloud-init` provider is therefore readiness-only
and passively observes an explicit completion event on a QEMU serial channel.

```json
{
  "provider": "cloud-init",
  "transport": "serial",
  "success_marker": "VM-CLOUD-INIT/1 READY",
  "failure_marker": "VM-CLOUD-INIT/1 ERROR"
}
```

- QEMU exposes a per-machine serial socket separate from its debug log.
- The image author configures cloud-init's final stage, `final_message`, output
  routing, or a unit ordered after `cloud-init.target` to emit the exact framed
  marker to that serial device.
- Core `vm` does not scrape distribution-specific default boot text such as a
  human-readable “finished” line.
- Only bytes observed for the current runtime/boot are eligible. Old log
  contents never satisfy readiness.
- A failure marker fails immediately; otherwise absence of the success marker
  remains pending until the readiness deadline.
- For images that also provide QEMU Guest Agent, authors may instead register
  a `guest-agent` command using `cloud-init status --wait` or machine-readable
  status output. That path can preserve cloud-init exit status, including the
  distinction between success, crash, and recoverable errors supported by the
  installed cloud-init version.
- A cloud-init probe is rejected in the `health` slot because completion is a
  one-time boot property, not continuing application health.

## Configuration resolution

Probe selection has deterministic precedence:

1. An explicit stack or imperative VM override.
2. The image's validated Packer metadata default.
3. No registered probe.

There is no runtime auto-detection. An explicit `disabled` value suppresses an
image default. Partial provider-specific merges are not allowed: an override
replaces one entire readiness or health probe so fields from different
providers cannot accidentally combine.

Example stack override:

```yaml
vms:
  appliance:
    image: lab/appliance
    wait_ready: true
    probes:
      readiness:
        provider: http
        transport: vsock
        port: 8080
        path: /readyz
        timeout: 2s
        interval: 1s
      health: disabled
```

The effective registration is copied to machine state at creation. Rebuilding
the same image tag with different metadata must not mutate existing machines.
Stack reconciliation treats a changed effective probe as a configuration
change and delegates in-place versus recreate policy to the stack
reconciliation plan.

## Proposed CLI

Keep `--wait-ready`, but change it to use the effective registered readiness
probe:

```sh
vm run --name appliance --wait-ready lab/appliance
vm health appliance
vm health --wait --timeout 2m appliance
vm stack ps -f vm.yaml --check
```

Behavior:

- `--wait-ready` fails before launch when no readiness probe can be resolved.
- `vm health <machine...>` performs one active observation per target and exits
  non-zero if any target is unhealthy, unavailable, not running, or has no
  health probe. Output distinguishes each case.
- `vm health --wait` retries according to the registered interval until
  healthy or the command deadline.
- `vm stack ps --check` actively checks registered health probes. Plain
  `vm stack ps` remains fast and displays runtime state plus any cached result
  with its age; it performs no hidden I/O.
- Machine inspection displays image defaults, any override, the effective
  registration, and the last bounded diagnostic.
- Imperative overrides use a structured JSON/YAML probe file in the first
  version, for example `--probes-file probes.yaml`, instead of a large family
  of provider-specific flags. A later shorthand may be added for common
  providers.

Probe output has a stable quiet form suitable for scripts. Human output may
include bounded failure detail, but command output must never be interpreted as
configuration or executed by the host.

## Data model

Use a tagged union in configuration and normalized state. The exact Go split
may use provider-specific structs, but impossible field combinations must be
rejected during normalization.

```go
type ProbeRegistration struct {
    Version   int        `json:"version"`
    Readiness *ProbeSpec `json:"readiness,omitempty"`
    Health    *ProbeSpec `json:"health,omitempty"`
}

type ProbeSpec struct {
    Provider string        `json:"provider"`
    Timeout  time.Duration `json:"timeout"`
    Interval time.Duration `json:"interval"`
    Attempts int           `json:"attempts"`

    SSH        *SSHProbe        `json:"ssh,omitempty"`
    GuestAgent *GuestAgentProbe `json:"guest_agent,omitempty"`
    HTTP       *HTTPProbe       `json:"http,omitempty"`
    CloudInit  *CloudInitProbe  `json:"cloud_init,omitempty"`
}

type ProbeObservation struct {
    Kind       string    `json:"kind"`
    Status     string    `json:"status"`
    ObservedAt time.Time `json:"observed_at"`
    BootID     string    `json:"boot_id,omitempty"`
    ExitCode   *int      `json:"exit_code,omitempty"`
    Detail     string    `json:"detail,omitempty"`
}
```

Durations need a JSON representation that round-trips without relying on
`time.Duration`'s integer encoding. Persist normalized provider fields rather
than the original opaque JSON. Add the effective registration to both `Image`
and `Machine`; add only disposable serial and guest-agent socket paths to
`Runtime`.

An observation is diagnostic cache, not desired state. Cap `Detail`, exclude
credentials and arbitrary response bodies, invalidate it when the runtime or
boot identity changes, and label its timestamp wherever displayed.

## Compatibility and migration

- Existing state created before probe metadata gains a schema-versioned
  migration. Machines whose historical behavior explicitly used SSH readiness
  retain a normalized `ssh` registration; unrelated machines gain no probe.
- Update all checked-in Packer manifests that support the managed SSH channel
  to declare it explicitly in `vm.probes`.
- Translate legacy stack `ready_command` to a complete SSH readiness override
  during a deprecation window. Reject combinations of `ready_command` and new
  `probes.readiness`.
- Keep `wait_ready` as orchestration policy: metadata declares how a guest can
  be checked, while the caller decides whether startup must block on it.
- After examples and durable state migrate, remove the implicit SSH fallback
  and eventually remove `ready_command` in a separately announced breaking
  change.

## Implementation phases

1. Define the versioned probe schema, provider registry interface, validation,
   metadata decoding, precedence rules, state migration, and inspection
   output. Convert current SSH readiness into the first registered provider.
2. Route `--wait-ready`, stack dependency gates, `vm health`, and
   `vm stack ps --check` through the provider-neutral runner. Add observation
   invalidation and bounded diagnostics.
3. Add QEMU Guest Agent chardev/runtime state and a protocol client with stream
   synchronization, capability discovery, `guest-exec`, and status polling.
4. Add host-side HTTP over AF_VSOCK with bounded requests and responses.
5. Add the serial socket/event reader and cloud-init framed-marker provider,
   including reboot and network-install boundaries.
6. Migrate the v0 and BMC/Redfish example manifests and stack files, then run
   end-to-end mixed-provider stacks.
7. Transfer accepted contracts to `docs/`, update
   `docs/implementation-status.md`, and remove this TODO file.

## Verification strategy

- Table-driven schema tests for every provider, unknown versions and fields,
  invalid provider/slot combinations, disabled overrides, and precedence.
- Packer manifest fixtures proving `vm.probes` JSON is decoded, normalized, and
  rejected atomically when malformed.
- State migration fixtures covering legacy SSH users, readiness commands,
  machines without probes, and repeated idempotent loads.
- Fake-provider tests proving readiness gates dependencies, health does not
  mutate runtime state, and unavailable differs from unhealthy.
- Deadline tests using a fake clock for attempt timeout, interval, overall
  timeout, and cancellation.
- QEMU argument tests for exact per-machine guest-agent and serial sockets,
  permissions, stale-socket cleanup, and device collisions across
  architectures/profiles.
- Guest-agent protocol fixtures for stream resynchronization, disabled RPCs,
  delayed exit, non-zero exit, capped output, disconnects, and commands that
  outlive the host timeout.
- AF_VSOCK HTTP servers covering status ranges, malformed responses, redirects,
  slow headers/bodies, disconnects, and response caps.
- Serial fixtures with fragmented/interleaved boot output, marker-like text,
  explicit failure, stale prior-runtime output, reboot, and PXE installer to
  installed-disk transition.
- CLI tests for stable exit codes and human/quiet output across healthy,
  unhealthy, unavailable, unknown, stopped, and frozen machines.
- An end-to-end stack containing at least one SSH probe, one guest-agent probe,
  one vsock HTTP probe, and one cloud-init serial readiness probe.
- `go test -race ./...`, `go vet ./...`, Packer syntax validation, and
  `git diff --check`.

## Acceptance criteria

- A VM without `sshd` can satisfy readiness using any implemented non-SSH
  provider.
- An image author can declare defaults entirely through Packer manifest
  metadata, and stack/CLI configuration can replace or disable each probe.
- Existing accepted SSH-based examples continue to work after receiving
  explicit registrations; newly built images never acquire SSH implicitly.
- Effective probe registrations survive CLI restarts and image-tag rebuilds
  without changing existing machines.
- Stack dependencies start only after the selected readiness provider succeeds
  and stop deterministically on unavailable, unhealthy, or timeout results.
- `vm health` distinguishes runtime state, unknown, unavailable, unhealthy, and
  healthy with stable exit behavior.
- QEMU Guest Agent command execution requires an explicitly registered
  provider and correctly reports capability and exit-status failures.
- HTTP readiness/health works over AF_VSOCK without assigning a guest IP or
  adding host L3 behavior to a managed network.
- Cloud-init readiness consumes only an explicit current-boot serial marker
  and is never presented as continuing application health.
- No probe stores unbounded output, secrets, or stale observations from a prior
  runtime as current health.

## Risks

- Executing guest-agent commands broadens the management surface and may run as
  a privileged guest account. Provider use must be explicit and socket access
  must remain scoped to the owning host user.
- Guest-agent command timeout does not necessarily terminate the guest process,
  which can leak work or overlap retries.
- Static serial text is spoofable by any guest process and can be ambiguous
  across reboot boundaries unless observations are tied to the current stream
  and boot identity.
- AF_VSOCK HTTP is not supported by every application framework even when the
  guest kernel supports vsock.
- Cached health becomes misleading quickly. Every display must include age and
  must not imply continuous monitoring.
- Provider metadata is coupled to image contents; a bad declaration can make
  otherwise bootable machines fail readiness.
- The stack reconciliation plan must define whether changing probe registration
  is an in-place metadata update or requires machine recreation.

## Unresolved decisions

- Whether readiness and health share retry defaults or require distinct policy
  objects.
- Whether a guest-agent probe may request a shell convenience field or must
  always spell the shell executable in its argument vector.
- How to identify and terminate a guest-agent process after a host-side probe
  timeout.
- Whether cloud-init's passive provider needs a required boot identifier in its
  frame before network-boot images may use it.
- Whether recoverable cloud-init exit status 2 is unhealthy, degraded, or
  configurable when status is obtained through QEMU Guest Agent.
- The future host-originated L3 design for HTTP probes against guest IPs,
  especially with multiple managed NICs.
- Whether observation cache belongs in canonical machine state or a separate
  disposable diagnostics file to avoid frequent state rewrites.
- Stable numeric exit codes and quiet-output schema for multi-machine health
  checks.
- Whether custom host-side provider executables should follow the existing
  profile executable protocol after the four built-in providers are accepted.
