# Go-authored VM profile suites

Status: planned; direction accepted for an experimental first implementation.
The feature remains intentionally removable if real PXE, DHCP, DPU, and similar
consumers do not become simpler after acceptance.

## Motivation

`vm` currently treats a profile as a hardware preset supplied by either a
built-in definition or one `vm-profile-<name>` executable. That model can set
architecture, QEMU machine and CPU models, firmware, CPU and memory defaults,
and the NIC model, but it does not package the guest image or explain why a
profile is preferable to ordinary flags.

The intended user problem is broader and more concrete: authors should be able
to distribute a suite of ready-to-build VM roles such as PXE client, PXE
server, DHCP server, DPU, Kubernetes worker, or NICo component. A suite should
be a normal Go program. It embeds declarative YAML defaults and complete Packer
build directories with `go:embed`, then serves them through a small versioned
protocol. Users explicitly build each profile before creating VMs from it.

This keeps large disk artifacts in the image catalog rather than inside Go
binaries, while allowing complex, multi-file image recipes and instance
defaults to travel as one installable plugin.

## Scope

- Replace the one-executable-per-hardware-profile concept with one Go
  executable per profile suite, named `vm-profile-<suite>`.
- Address profiles by qualified name, for example
  `network-services/dhcp-server` or `nico/dpu`.
- Provide a public Go helper that serves an embedded suite from an `embed.FS`.
- Load one YAML definition and one embedded image build directory per profile.
- Support shared suite metadata and shared defaults without a general
  inheritance graph.
- Define a versioned, bounded plugin protocol for catalog, description, and
  build-context streaming.
- Add profile discovery, listing, inspection, completion, and explicit build.
- Materialize embedded build contexts safely and invoke the existing `vm`
  image-builder boundary; profile executables never invoke Packer, QEMU, or
  other lifecycle tools themselves.
- Register profile-built images under stable names with normal immutable
  hashes, monotonic versions, timestamps, and source provenance.
- Apply profile defaults during VM creation while allowing explicit stack or
  CLI values to override fields intended to be configurable.
- Persist the fully resolved VM configuration so existing machines never
  depend on the suite executable remaining installed.
- Migrate the current built-ins, executable protocol, stack field, public
  helper, example, completion, and documentation deliberately.
- Evaluate the feature against real PXE, DHCP, and DPU consumers and remove it
  cleanly if it adds indirection without meaningful reuse.

## Non-goals

- Embedding completed raw or qcow2 disks in profile executables.
- Running image builds implicitly during profile discovery, listing,
  inspection, completion, VM start, or ordinary VM creation.
- Allowing plugin code to mutate `vm` state or create VMs, networks, images,
  disks, or helper processes.
- Allowing profile build files to escape their extracted temporary directory.
- Loading Go shared objects or requiring plugins to share the `vm` process.
- Adding arbitrary profile inheritance, mixins, or dependency resolution in
  the first version.
- Putting deployment-specific VM names, network names, addresses, stack
  ownership, or secrets into reusable profiles.
- Making remote image distribution part of the first profile delivery.
- Preserving the existing profile API solely because it already exists.

## Proposed CLI

Use a singular command family and qualified profile references:

```text
vm profile list
vm profile inspect <suite/profile>
vm profile build <suite/profile>
vm run --name <name> --profile <suite/profile> [IMAGE]
vm create --name <name> --profile <suite/profile> [IMAGE]
```

`vm profiles` may remain as a temporary compatibility alias for
`vm profile list`, but new output and documentation use the singular command
family.

`profile list` reports the qualified name, suite source, description,
configured image name, current local image version, and whether the embedded
recipe has been built at its current digest. It must not run a build.
`profile inspect` shows the normalized defaults, image name, recipe digest,
required caller inputs, and plugin protocol version.

`profile build` is always explicit. It requests the selected embedded build
context, validates and extracts it into temporary state, and sends the
directory through the same builder used by `vm build`. A successful explicit
rebuild creates the next image version and advances the stable image name to
the new hash, even when the recipe digest has not changed.

`run` and `create` use the profile image when `IMAGE` is omitted. If the
current embedded recipe has not been built, they fail before mutation with the
exact `vm profile build <suite/profile>` command. An explicit `IMAGE`
overrides the profile image but must satisfy accepted architecture and guest
contract checks. VM creation resolves the selected image name to its latest
local version and pins the resulting version and hash.

Stack YAML uses the same qualified reference:

```yaml
vms:
  dhcp:
    profile: network-services/dhcp-server
    network: provisioning
    env:
      DHCP_CIDR: 10.88.0.0/24
```

Stack `build` builds referenced profiles explicitly as part of that command.
Stack `up` does not conceal a missing or stale profile build; it reports the
required profile-build command before mutating stack resources. Automatic
profile building can be reconsidered only after the explicit workflow is
accepted.

## Proposed suite layout

A suite is an ordinary Go module or command:

```text
cmd/vm-profile-network-services/main.go
profiles/
  defaults.yaml
  dhcp-server/
    profile.yaml
    image/
      Image.pkr.hcl
      scripts/
      files/
  pxe-server/
    profile.yaml
    image/
      Image.pkr.hcl
      http/
```

The entrypoint is intentionally small:

```go
//go:embed profiles
var profiles embed.FS

func main() {
    profile.ServeEmbedded(profiles, "profiles")
}
```

`defaults.yaml` is optional and supplies suite-wide defaults. Every
`profile.yaml` supplies the profile name, description, stable image name,
relative build-directory path, and VM defaults. Profile values override suite
defaults. Explicit stack or CLI values then override profile values.

The initial YAML schema may cover:

- image name and embedded build directory;
- architecture, QEMU machine and CPU model, firmware, CPU count, memory, and
  NIC model;
- NIC quantity and logical role labels, without deployment network names;
- network-boot and egress defaults;
- health and readiness probe defaults;
- non-secret guest-environment defaults and declarations of required caller
  inputs.

Secret literals and host environment values are supplied by stack or CLI
configuration, never compiled into reusable profile YAML.

## Proposed data model

The public protocol uses versioned declarations conceptually equivalent to:

```text
Suite {
  ProtocolVersion
  Name
  Description
  Defaults
  Profiles[]
}

Profile {
  Name
  Description
  ImageName
  BuildRoot
  Defaults
  RequiredInputs[]
  DefinitionDigest
  BuildDigest
}
```

The Go helper validates embedded paths and YAML before serving a catalog. The
suite executable supports read-only operations equivalent to:

```text
catalog
describe <profile>
build-context <profile>
```

Catalog and descriptions use strict JSON envelopes. Build context uses a
versioned archive stream with declared compressed and expanded sizes, a file
count limit, normalized relative paths, regular files and directories only,
and a digest covering every path, mode, and byte. The CLI rejects absolute
paths, traversal, links, devices, duplicate entries, unexpected trailing data,
and limit violations before invoking the builder.

Profile-built image versions record source provenance:

```text
ProfileImageSource {
  Suite
  Profile
  ProtocolVersion
  DefinitionDigest
  BuildDigest
}
```

The image name remains mutable in the existing Docker-style sense: each build
advances the name to a new immutable version and hash. Existing machines stay
pinned. A newly selected profile requires a current local image version whose
provenance matches the installed definition and build digest.

Machines persist the qualified profile reference, definition digest, selected
image version/hash, and all resolved hardware, network-device, environment,
and probe values. Starting an existing machine uses only persisted values and
does not execute or rediscover a profile plugin.

## Precedence and ownership

Defaults resolve in this order:

```text
platform defaults
  -> suite defaults
  -> selected profile defaults
  -> explicit stack or CLI values
```

Image metadata remains authoritative for the immutable artifact identity and
declared guest architecture. Profile and explicit hardware settings must be
compatible with that metadata. A profile owns no deployment resource and does
not imply a network name, address, secret, or stack. The created machine or
stack owns the resulting resources under the existing lifecycle rules.

## Implementation phases

1. Inventory the current profile resolver, built-ins, persistence, stack
   schema, CLI behavior, completion, public helper, example, documentation, and
   process/debug-error contracts.
2. Specify the suite directory layout, strict YAML schema, merge semantics,
   qualified naming, protocol envelopes, archive limits, digests, and exact
   user-facing diagnostics.
3. Extend or replace `pkg/profile` with `ServeEmbedded`; add fixture suites
   covering shared defaults, multiple profiles, malformed YAML, missing build
   files, and deterministic digests.
4. Implement safe suite discovery and read-only catalog/inspect operations,
   including source reporting, collision handling, completion, protocol
   compatibility, and subprocess debug artifacts.
5. Implement strict build-context streaming and extraction through the existing
   builder interface. Publish the result through normal image versioning with
   profile provenance.
6. Add `profile build`, profile-image status, explicit missing/stale-build
   diagnostics, image override validation, and resolved machine persistence.
7. Integrate stack validation and `stack build`, including dependency-free
   preflight, deterministic drift classification, and no implicit build during
   `stack up`.
8. Convert the current SmartNIC example into a multi-profile embedded suite and
   add representative PXE and DHCP profiles using checked-in build contexts.
9. Migrate existing persisted machines and stack files without changing their
   resolved QEMU hardware. Remove or alias the obsolete single-definition
   executable protocol and built-in profile command behavior.
10. Run repository-built live acceptance, compare the suite workflow with the
    equivalent explicit image/stack configuration, and decide whether to keep,
    simplify, or remove the feature.
11. If accepted, transfer the durable protocol and authoring contract to
    `docs/`, update implementation status, and remove this TODO. If rejected,
    preserve resolved machines while removing discovery, build, public helper,
    examples, and new configuration surface.

## Verification strategy

- Unit-test suite YAML strictness, default merging, qualified names, duplicate
  definitions, required inputs, normalized output, and deterministic digests.
- Test catalog, describe, and build-context operations across the real process
  boundary, including malformed JSON, unsupported versions, nonzero exits,
  signals, timeouts, oversized output, and configured debug artifacts.
- Reuse hostile archive tests for traversal, links, devices, duplicate paths,
  truncation, digest mismatch, decompression limits, file counts, and trailing
  bytes.
- Verify the CLI never invokes a builder during list, inspect, completion,
  create/run preflight, VM start, or stack up.
- Verify every explicit profile build publishes exactly one new image version,
  advances the stable name, and records matching definition/build provenance.
- Verify missing and stale profile images fail before mutation with the exact
  build command, while an accepted explicit image override remains pinned.
- Add fresh and upgraded SQLite fixtures proving existing machines retain
  identical resolved QEMU arguments without installed plugins.
- Add stack fixtures for precedence, required values, profile collisions,
  changed definitions, recipe staleness, image compatibility, and stable
  normalized output.
- Build and install an example suite with `go install`, then use only
  repository-built `vm --state-dir .state` commands to build and boot at least
  one PXE role, one DHCP role, and one DPU-shaped role.
- Compare the number of user-supplied fields and failure quality against the
  equivalent explicit image and stack definitions before accepting the
  abstraction.

## Acceptance criteria

- A suite author can add a profile using YAML and an image directory plus the
  shared minimal Go entrypoint; no `vm` internal package is imported.
- One installed Go executable exposes multiple discoverable, inspectable,
  qualified profiles with shared defaults.
- Complex Packer HCL, scripts, and static files are embedded in the executable,
  reproduced byte-for-byte, and built only through an explicit `vm` command.
- Discovery and inspection are read-only, bounded, deterministic, and never
  build an image or mutate state.
- Each profile build creates a normal immutable image version; rebuilding
  increments the version and moves only the stable image name.
- Creating a VM from a profile uses the latest matching built image version and
  pins its hash. Starting that VM later does not require the plugin.
- Missing or stale profile builds fail before mutation and identify the exact
  command needed to proceed.
- Explicit values have deterministic precedence, incompatible image/hardware
  combinations fail clearly, and no profile contains deployment secrets.
- Existing persisted machines retain their resolved hardware and remain
  startable through the migration.
- PXE, DHCP, and DPU examples demonstrate materially less repeated
  configuration than their explicit equivalents.
- If the examples, implementation, or diagnostics do not meet that usefulness
  threshold, the experimental feature can be removed without changing image or
  machine artifact formats.

## Risks

- Executing discovered programs from `PATH` is a trust boundary even when the
  documented protocol is read-only.
- Embedded suites can make plugin binaries large, though build contexts should
  remain far smaller than completed disks.
- Packer recipes and provisioners are executable build inputs; archive
  validation prevents filesystem escape but does not make an untrusted recipe
  safe.
- Suite and profile names can collide across installed executables or change
  when a provider is renamed.
- Default merging can become another configuration language if too many fields
  or inheritance features are added.
- Requiring a recipe digest match can make plugin upgrades block new VM
  creation until an intentionally expensive rebuild completes.
- Image metadata, profile defaults, and explicit overrides can disagree about
  architecture, firmware, probes, or boot behavior.
- A profile abstraction may obscure an image plus a short stack fragment rather
  than making common roles easier.

## Unresolved decisions

- Whether installed suite discovery scans `PATH`, configured directories, or
  both, and how duplicate suite names are rejected.
- Whether the profile archive reuses the image-transfer envelope machinery or
  defines a smaller build-context-specific envelope.
- The maximum compressed size, expanded size, file count, and individual file
  size for embedded build contexts.
- Whether a profile build accepts declared build variables and how non-secret
  versus secret values are passed without entering provenance or logs.
- Which defaults are safe to override and which form a compatibility contract
  with the embedded image.
- Whether an explicit image override may bypass recipe-digest freshness while
  still using the remaining profile defaults.
- How logical NIC roles are displayed and mapped onto ordered CLI or stack
  attachments in the first version.
- Whether `stack build` builds every referenced profile or accepts selected
  profile/VM targets.
- Whether built-in platform defaults appear as a suite or cease to be user-
  visible profiles.
- How long the legacy `vm profiles`, unqualified names, and single-definition
  executable protocol remain compatible.
- What concrete simplicity threshold determines that the experiment should be
  removed rather than expanded.

## Known consumers

- PXE client/server and DHCP roles in the repository examples.
- DPU-shaped machines and composed systems planned by
  `TODO/dpu-emulation.md` and `TODO/nico-e2e-lab.md`.
- Kubernetes control-plane and worker roles in
  `TODO/kubernetes-3-node-example.md`.
- Existing `vm create`, `vm run`, stack VM configuration, persistence,
  completion, help, and inspection.
- The current `examples/vm-profile-smartnic` executable and public
  `pkg/profile` helper.
