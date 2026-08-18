# Canonical machine specification

Machine creation resolves all effective desired configuration into one
`ResolvedMachineSpec` before it constructs a durable `domain.Machine` or a
creation plan. The specification is an ephemeral application value, not a
second state record and not a public API.

The resolver is pure: callers resolve image, profile, and network references
before invoking it. It applies defaults and precedence, validates cross-field
constraints, deep-copies mutable inputs, and records source provenance. A
resolved specification can contain guest environment values because the
creation application needs them. Its provenance contains only field names,
environment variable names, and source labels; it never contains environment
values.

## Current input inventory and precedence

Sources are listed from lowest to highest precedence. An absent higher source
does not erase a lower value unless stated otherwise.

| Effective field | Sources and precedence | Validation and normalization | Durable field and stack drift behavior |
| --- | --- | --- | --- |
| machine identity and owner | generated UUID; CLI or stack machine name; stack ownership when applicable | command and stack adapters require a non-empty name; catalog registration rechecks UUID, name, and ownership conflicts | `ID`, `Name`, `Stack`; stack adoption checks ownership before reuse |
| image identity | explicit CLI/stack selection or profile image default | the catalog resolves tag, UUID, or hash before canonical resolution; profile/image architecture and profile build freshness are checked at lookup | `Image`, `BackingImageID`, `BackingImageHash`; current stack drift checks an explicitly declared image name, while profile image freshness is represented by profile and image identity |
| profile identity | platform-selected built-in default for `create`; explicit CLI/stack profile; suite-qualified profile definition | the profile resolver validates protocol, names, architecture, resources, NIC roles, environment defaults, and image compatibility | `Profile`, `ProfileProtocol`, `ProfileDefinitionDigest`; stack drift checks explicit profile identity and definition digest |
| architecture | platform empty; image metadata; profile; `create --arch` | the final resource specification retains the normalized string supplied by the selected source | `Arch`; stack relies on profile digest or image identity unless an explicit field is later added |
| machine type, CPU model, NIC model, firmware | platform empty; profile | selecting a profile replaces each field, including an empty optional profile value | matching `domain.Machine` fields; stack relies on profile definition digest |
| CPU count and memory | platform zero; image metadata; positive profile defaults; non-zero stack/CLI override | both resolved values must be greater than zero; zero profile or explicit override means inherit, while a negative explicit value reaches the same resolved-resource diagnostic | `CPUs`, `MemoryMiB`; stack drift currently compares only explicit stack overrides and relies on profile/image identity for inherited values |
| NIC attachments | CLI or normalized stack NIC order after every network reference is canonicalized | CIDRs and MACs normalize at the adapter; networks cannot repeat; profile required and trailing-optional NIC counts are checked by the canonical resolver; catalog registration rechecks MAC conflicts | ordered `NICs`; stack drift compares count, network name, IP, and explicitly supplied MAC |
| egress and publications | platform disabled; profile can enable egress; stack/CLI can enable egress; publications come from stack/CLI | publications require effective egress; the current stack schema additionally requires explicit `allow_egress: true` when `publish` is declared; publication endpoints and catalog conflicts are validated before registration and transactionally rechecked | `AllowEgress`, `Publications`; stack drift compares effective egress and ordered normalized publications |
| guest environment | profile defaults; stack values override by variable name | names, values, count, and encoded size are validated after merge; values stay out of plan and provenance data | `Env`; stack drift compares effective values but diagnostics reveal only that the environment changed |
| readiness and health | image registration; stack or `--probes-file` override | probe files and image metadata normalize before resolution; the canonical resolver composes the effective registration; waiting for a disabled readiness probe fails before creation | `ImageProbes`, `ProbeOverride`, `Probes`; stack drift compares the override and image/profile identity covers inherited defaults |
| boot-once-network and SSH user | platform `vm` SSH user when no image exists; image metadata replaces it and supplies boot-once-network | no later profile or command override currently exists | `BootOnceNetwork`, `SSHUser`; stack relies on image identity |
| vsock CID | deterministic derivation from the generated machine UUID | catalog registration rechecks uniqueness | `VsockCID`; not a declared stack drift field |

Project configuration currently selects the state directory but contributes no
machine fields. Profile suites contribute through their validated profile and
image definitions; there is no separate suite-level precedence layer today.
Runtime state, disk paths, config-drive paths, QEMU locators, and probe
observations are deliberately excluded from the canonical desired
specification.

## Application boundary

`internal/machinespec` owns the dependency-neutral input, resolved value,
precedence, provenance, and cross-field validation. It depends only on domain
values and the established guest-environment and probe normalization helpers;
it does not depend on CLI, stack, profile-resolution, lifecycle, or state
packages.

The imperative CLI adapter resolves references and network attachments,
converts a profile definition into canonical defaults, invokes the resolver,
and maps the result once into the durable machine registration consumed by the
typed creation plan. Stack creation currently reaches the same resolver through
the imperative adapter. Direct stack resolution and canonical drift comparison
remain migration work so stack validation no longer needs to reconstruct CLI
arguments.
