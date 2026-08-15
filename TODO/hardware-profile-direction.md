# Hardware profile direction

Status: planned; the current built-in and executable profile system exists, but
its purpose, terminology, discoverability, and long-term ownership are not yet
accepted.

## Motivation

`vm` currently has built-in hardware profiles plus executable extensions named
`vm-profile-<name>`. They can select architecture, QEMU machine and CPU models,
firmware, CPU and memory defaults, and the NIC model. The CLI exposes
`--profile`, `vm profiles`, stack `profile`, a public Go helper package, and a
SmartNIC example, but does not explain when a user should choose a profile
instead of an image, stack definition, or ordinary hardware flags.

The term also conflicts with AppArmor profiles elsewhere in the repository.
Before improving errors or adding more consumers, the project needs to decide
whether hardware profiles remain a real extension point, become a simpler
declarative preset, move into image metadata, or are removed.

## Scope

- Inventory every current profile field, call site, persisted value, example,
  completion result, and documented promise.
- Define the user problem that profiles solve separately from images, stack VM
  definitions, and direct CLI hardware overrides.
- Evaluate retaining executable profiles, replacing them with declarative
  presets, keeping only internal architecture defaults, or removing the feature.
- Resolve terminology so hardware presets and security/AppArmor profiles cannot
  be confused.
- Define discovery, inspection, precedence, portability, compatibility, and
  failure behavior for the selected direction.
- Provide a migration path for persisted machines and existing stack files.

## Non-goals

- Adding new profile fields before the direction is accepted.
- Treating guest software provisioning as virtual hardware configuration.
- Loading Go shared-object plugins.
- Allowing profile executables to mutate host or VM state during discovery.
- Preserving the current public helper package solely because it already exists.
- Changing AppArmor policy behavior as part of this decision.

## Proposed CLI and data model

No replacement CLI is accepted yet. The evaluation must compare at least these
directions:

1. Remove external profiles and keep a small set of internal architecture
   defaults selected automatically or through ordinary flags.
2. Replace executable profiles with declarative, inspectable hardware presets
   stored in repository or user configuration.
3. Retain executable profiles but make their purpose, trust boundary,
   installation, discovery, inspection, and version compatibility explicit.
4. Move appropriate defaults into versioned image metadata and leave only
   per-machine overrides in stack YAML and CLI flags.

The review must specify the fate of:

```text
vm profiles
vm create --profile <name>
vm run --profile <name>
vms.<name>.profile
vm-profile-<name> describe
pkg/profile
```

Machines currently persist both the selected profile name and fully resolved
hardware fields. Any retained model should continue persisting resolved
hardware so starting an existing machine does not depend on rediscovering an
external definition. If profiles are removed, migration must preserve those
resolved values and safely clear or retain the historical name as metadata.

## Implementation phases

1. Inventory the implementation, persistence, documentation, example, and
   actual repository consumers.
2. Write concrete user stories and compare the four candidate directions,
   including why direct flags, image metadata, and stack YAML are insufficient
   where applicable.
3. Select terminology, ownership, precedence, discovery, trust, and versioning
   contracts, or explicitly decide to remove the feature.
4. Design persisted-state and stack-file compatibility for the selected path.
5. Implement the smallest accepted model and remove superseded commands,
   packages, completion, examples, and documentation.
6. Live-accept x86_64 and any retained aarch64/firmware workflow, transfer the
   durable contract to docs, update implementation status, and remove this TODO.

## Verification strategy

- Inventory tests or static checks covering every public and persisted profile
  reference before removal or migration.
- Unit tests for precedence between defaults, image metadata, profile/preset
  values, stack values, and CLI overrides if more than one source remains.
- Fresh and upgraded SQLite fixtures proving existing machines retain identical
  resolved QEMU hardware.
- Stack normalization and drift fixtures for any retained declarative field.
- Process-boundary and malformed-output tests only if executable profiles remain.
- Completion and help-output tests matching the selected discovery model.
- Repository-built live boots for each retained architecture/firmware path.

## Acceptance criteria

- Documentation can explain in one paragraph what a hardware profile is, when a
  user needs one, and why another existing configuration mechanism is not enough;
  otherwise the feature is removed.
- `profile` is not confused with AppArmor/security policy in CLI help or docs.
- Users can discover and inspect every selectable built-in or installed option,
  including its source and resolved hardware values.
- Selection and override precedence are deterministic and visible before VM
  creation.
- Existing persisted machines start with unchanged resolved hardware after the
  migration.
- Stack validation identifies unsupported or migrated profile configuration
  before mutation.
- No obsolete executable protocol, public helper, example, completion path, or
  documentation remains after a removal decision.

## Risks

- Removing the feature may break unrecorded external `vm-profile-*` programs.
- Retaining executable discovery expands the trusted code and PATH boundary for
  what may only need static data.
- Moving defaults into images can couple reusable images to host-specific
  firmware paths or QEMU capabilities.
- Declarative presets can duplicate stack YAML and create another precedence
  layer without solving a distinct user problem.
- Renaming the feature may require persisted and YAML compatibility aliases that
  prolong the old terminology.

## Unresolved decisions

- Whether any current user or automation consumes an external hardware profile.
- Whether `default` and `aarch64-nic` are meaningful products or merely internal
  backend defaults.
- Whether architecture and firmware belong to image metadata, host capability
  selection, or an explicit machine hardware object.
- Whether profiles should be automatically selected from image architecture.
- Whether the public `pkg/profile` API has a compatibility commitment.
- Whether a retained declarative preset is repository-local, user-global,
  embedded, or some combination.
- What term replaces `profile` if the concept remains.

## Known consumers

- `vm create`, `vm run`, and stack VM configuration.
- Persisted `Machine.Profile` and resolved QEMU hardware fields.
- Built-ins `default` and `aarch64-nic`.
- `examples/vm-profile-smartnic` and the public `pkg/profile` helper.
- Shell completion, README guidance, design documentation, and implementation
  status claims.
