# YAML stack configuration

Status: planned

## Motivation

The eight-command v0 demonstration is intentionally explicit, but larger labs
need a repeatable declarative description. The desired experience is similar
to Docker Compose: one YAML file describes image builds, VMs, networks,
storage, dependencies, and project lifecycle while continuing to use the same
underlying `vm` objects and commands.

The file is an orchestration layer, not a second runtime. `vm` remains
daemonless, rootless, and directly responsible for canonical machine and
network state.

## Scope

- Load a strict YAML stack file, conventionally `vm.yaml`.
- Resolve relative build contexts and files from the YAML file's directory.
- Describe reusable image builds.
- Describe VM instances and their runtime settings.
- Describe managed L2 and point-to-point networks.
- Describe named block volumes and bind mounts after storage support lands.
- Express startup dependencies without turning them into hidden guest service
  discovery.
- Build, validate, start, inspect, stop, and destroy one named stack.
- Track stack ownership in canonical state so unrelated resources are safe.
- Produce deterministic plans and useful validation errors before mutation.

## Non-goals for the first implementation

- Implementing the Docker Compose specification.
- Supporting Swarm, containers, OCI images, or Compose extensions verbatim.
- Applying arbitrary environment variables or shell interpolation by default.
- Storing secrets directly in committed YAML.
- Converging continuously through a daemon.
- Automatically configuring application services inside guests.
- Replacing the imperative CLI for individual machines and networks.
- Transactionally rolling back external image downloads or completed builds.

## Proposed CLI

Use `stack` to describe the product concept rather than claiming Compose-file
compatibility:

```sh
vm stack validate [-f vm.yaml]
vm stack config   [-f vm.yaml]
vm stack build    [-f vm.yaml] [build...]
vm stack up       [-f vm.yaml] [--build] [vm...]
vm stack ps       [-f vm.yaml]
vm stack stop     [-f vm.yaml] [vm...]
vm stack down     [-f vm.yaml] [--volumes]
```

Rules:

- `-f` defaults to `vm.yaml` in the current directory.
- The project name defaults to the top-level `name`, then the YAML directory
  basename. A later `--project-name` may override it.
- `validate` performs schema, reference, path, and semantic checks without
  changing state.
- `config` prints normalized configuration with defaults, but redacts any
  resolved secrets.
- `build` invokes existing `vm build` behavior for selected or all build
  entries.
- `up` builds only missing images unless `--build` is passed, creates missing
  networks/volumes, and starts VMs in dependency order.
- `down` stops and destroys stack-owned machines and non-external networks.
  Named volumes survive unless `--volumes` is explicit.
- A resource not owned by the selected stack is never destroyed by `down`.

## Proposed YAML

No schema-version key is required initially. Schema evolution is handled by
strict decoding, documented migrations, and an internal current version.

```yaml
name: kube-lab

builds:
  gateway:
    context: ./build/gateway
    file: VM.pkr.hcl
    tag: kube-lab/gateway
  node:
    context: ./build/node
    file: VM.pkr.hcl
    tag: kube-lab/node

networks:
  admin:
    mtu: 1500
  dataplane:
    mtu: 1450
  node1-dpu:
    type: point-to-point

volumes:
  node1-data:
    size: 40GiB
    format: qcow2

vms:
  gateway:
    build: gateway
    cpus: 2
    memory: 2GiB
    allow_egress: true
    networks:
      admin:
        ip: 10.80.0.1/24

  node1:
    build: node
    cpus: 4
    memory: 8GiB
    depends_on: [gateway]
    networks:
      admin:
        ip: 10.80.0.11/24
      dataplane:
        ip: 10.81.0.11/24
    storage:
      - type: volume
        source: node1-data
        device: data
      - type: bind
        source: ./config/node1
        target: /mnt/config
        read_only: true
```

The example addresses document topology only and are not production defaults
or test fixtures tied to a workstation.

### Build entries

Each build entry supports:

```yaml
builds:
  pxe:
    context: ./build/pxe
    file: PXEServer.pkr.hcl
    tag: lab/pxe
```

- `context` is required and may be a relative directory.
- `file` is relative to the stack file or context; one rule must be selected
  and documented consistently. Prefer the stack file directory for all paths.
- `tag` is required in the first version to keep resulting image identity
  explicit.
- Paths are cleaned and made absolute only in the normalized in-memory plan;
  persisted stack source remains portable.
- A VM uses exactly one of `build` or `image`.
- `build` references a top-level build key; `image` references an existing
  image tag.

### VM entries

VM keys become stable project-local names. The actual canonical name defaults
to `<project>-<vm-key>` to prevent collisions, while display commands retain
the project-local name.

VM blocks may include:

- `build` or `image`;
- profile, architecture, CPU, memory, and firmware overrides;
- ordered named network attachments and IP intent;
- `allow_egress`;
- storage attachments;
- BMC relationship references when that feature exists;
- `depends_on`; and
- readiness policy and timeout.

Unknown fields are errors. YAML aliases and merge keys should be rejected in
the first version if they make normalized behavior or diagnostics ambiguous.

### Network entries

Network blocks describe stack-owned network intent:

```yaml
networks:
  admin:
    mtu: 1500
  existing-fabric:
    external: true
    name: fabric
```

- Omitted `type` means flat `l2`.
- `point-to-point` carries its attachment limit from the DPU plan.
- `external: true` resolves an existing network and never creates or destroys
  it.
- Stack-local names and canonical network names are separate.
- Network changes that would disrupt running VMs require an explicit recreate
  operation; `up` must not silently mutate them.

## Data model

YAML decoding uses configuration-only types separate from durable domain
objects:

```go
type StackConfig struct {
    Name     string
    Builds   map[string]BuildConfig
    Networks map[string]NetworkConfig
    Volumes  map[string]VolumeConfig
    VMs      map[string]VMConfig
}
```

Normalize maps into a deterministic `StackPlan` with sorted resource creation
order and explicit ordered NIC/storage slices. The plan records source
locations for diagnostics but not as resource identity.

Canonical resources gain ownership metadata such as:

```go
type OwnerReference struct {
    Kind string `json:"kind"` // stack
    ID   string `json:"id"`
    Name string `json:"name"`
}
```

The store also records a stack instance with its UUID, source path for display,
normalized content digest, and owned resource UUIDs. Resource UUIDs—not YAML
map keys—remain authoritative after creation.

## Reconciliation and lifecycle

`stack up` is a finite reconciliation pass:

1. Parse and strictly validate the complete file.
2. Resolve paths and references.
3. Calculate a deterministic plan and show all fatal conflicts.
4. Build required images.
5. Create networks and volumes.
6. Create or update stopped machine definitions.
7. Start VMs in topological dependency order.
8. Wait according to each VM's readiness policy.
9. Atomically persist stack ownership after each durable resource mutation so
   interrupted runs can reconcile safely.

Dependency cycles are errors. `depends_on` controls orchestration order only;
it does not imply network reachability or permanent health monitoring.

Changes are classified:

- in-place metadata changes;
- stop-and-recreate changes;
- destructive storage changes requiring explicit approval; and
- unsupported changes with corrective instructions.

The first implementation may reject changes rather than implement every update
path, but it must never silently destroy data.

## Relative paths and portability

- All relative paths resolve from the directory containing the selected YAML
  file, not the caller's current working directory.
- Symlinks are resolved for security validation but the original path remains
  available for diagnostics.
- `..` is allowed only after normalization and must not bypass bind-mount
  allow/deny policy.
- Moving a stack directory should not change project identity when `name` is
  explicit.
- Normalized config output uses paths relative to the stack directory where
  practical.

## Secrets and interpolation

Do not clone Docker Compose interpolation wholesale. First-version options:

- literal scalar values;
- an explicit future `env_file` or `${NAME}` feature with a documented allow
  list; and
- secret references to protected external files/state rather than secret
  values embedded in canonical JSON.

Missing interpolation inputs must fail validation before mutation. `stack
config` must redact secrets.

## Implementation phases

1. Select a YAML parser and strict-decoding policy; document the dependency.
2. Add schema types, source-aware validation, normalization, and digesting.
3. Add `stack validate` and `stack config` with fixture tests.
4. Add stack/build/image/network ownership and conflict detection.
5. Implement `stack build` and `stack up` for builds, networks, and single-NIC
   VMs using existing services.
6. Integrate multi-NIC, storage, point-to-point links, and BMC references as
   their generic capabilities land.
7. Add stop/down semantics and interruption reconciliation.
8. Convert the v0 four-VM demonstration into an additional YAML example while
   retaining the eight-command acceptance script.
9. Promote accepted behavior into durable documentation and remove this TODO.

## Verification strategy

- Strict parser fixtures for valid files, unknown fields, duplicate keys,
  aliases, scalar types, and malformed quantities.
- Relative-path tests run from a directory different from the stack file.
- Deterministic normalization and digest tests independent of YAML map order.
- Reference tests for builds, images, networks, volumes, VMs, BMCs, and
  dependencies.
- Cycle detection and stable topological-order tests.
- Ownership tests proving one stack cannot mutate or destroy another stack's
  resources.
- Interrupted-up and interrupted-down reconciliation tests.
- Golden normalized-config output with secret redaction.
- Live rootless integration using a temporary stack with two VMs and two
  networks.
- End-to-end v0-equivalent stack build, PXE install, and `vm shell` probe.
- Race tests, vet, and whitespace checks.

## Acceptance criteria

- A checked-in `vm.yaml` describes builds, VMs, and networks without wrapper
  shell commands.
- `./build` paths resolve relative to the YAML file from any caller directory.
- `vm stack validate` reports all actionable configuration errors without
  mutating state.
- `vm stack up` creates and starts the declared resources in dependency order.
- Re-running unchanged `stack up` is idempotent and performs no rebuild or VM
  replacement.
- `stack down` removes only stack-owned machines and networks and retains named
  volumes by default.
- Existing imperative commands continue to operate on stack-created resources
  while respecting ownership safety.
- Unknown fields, dependency cycles, missing references, and unsafe destructive
  changes fail clearly.
- The four-VM PXE stack can be represented and accepted through YAML.

## Risks

- Accidentally creating a second, divergent implementation of machine
  lifecycle instead of orchestrating existing services.
- YAML type coercion and duplicate keys causing surprising configuration.
- Map iteration making plans nondeterministic.
- Partial failures leaving resources without ownership metadata.
- Rename detection confusing replacement with mutation.
- Relative paths and symlinks escaping expected bind-mount boundaries.
- Destructive convergence of persistent disks.
- Scope creep toward full Docker Compose compatibility.

## Unresolved decisions

- Whether the command is `vm stack` or the shorter `vm up/down` at top level.
- Whether build `file` paths resolve from the stack directory or build context.
- Which YAML library is acceptable given the goal of keeping dependencies
  small.
- Whether YAML aliases and merge keys are prohibited permanently.
- How project-local VM names appear in `vm list` and UUID completion.
- Whether `up` updates stopped machine definitions or requires `--recreate`.
- What minimum secret-reference mechanism is required for BMC credentials.
- Whether a declarative stack becomes the eventual preferred DPU-system format.

## Related plans

- `TODO/multi-nic-support.md`
- `TODO/storage-and-bind-mounts.md`
- `TODO/bmc-support.md`
- `TODO/dpu-emulation.md`
- `TODO/kubernetes-3-node-example.md`
