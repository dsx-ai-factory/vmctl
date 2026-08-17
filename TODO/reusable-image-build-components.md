# Reusable guest-image build components

Status: planned; investigate a reusable, explicit mechanism before changing
the image-build contract or moving existing scripts.

## Motivation

Many checked-in Packer definitions independently install the same guest-side
support. The clearest example is `vm-vsock-ssh.service`, which installs `socat`
and forwards guest vsock port 22 to SSH on `127.0.0.1:22` so `vm shell` and SSH
readiness probes do not depend on a guest network address. At least 22 current
image definitions repeat some form of this setup.

This duplication makes a small runtime contract look like unexplained image
magic, invites implementations to drift, and makes new examples copy service
units and install commands from unrelated examples. We need to determine
whether these fragments should become named, reusable image-build components
and, if so, where their ownership boundary belongs.

## Scope

- Inventory repeated guest-image files, packages, scripts, services, metadata,
  and cleanup steps across examples and profile-owned images.
- Start with vsock-backed SSH access and identify other candidates only when
  they have multiple real consumers.
- Define what makes a component portable across distributions, architectures,
  image builders, and standalone build contexts.
- Compare repository-owned component assets, staged build-context fragments,
  Packer-native composition, profile-suite assets, and a small `vm build`
  component mechanism.
- Make component selection explicit and visible in image source rather than
  injecting behavior into every image implicitly.
- Define versioning, compatibility, ownership, diagnostics, and provenance for
  any selected component model.
- Migrate repeated implementations only after the component contract is
  accepted and verified.

## Non-goals

- Making every image SSH-capable by default.
- Treating vsock, SSH, or `socat` as interchangeable; the transport and guest
  bridge remain separate concerns.
- Hiding guest packages, enabled services, or security-sensitive listeners
  from image authors.
- Creating inheritance between example stacks or allowing one example to
  import another example's image directory.
- Replacing general-purpose configuration management or supporting arbitrary
  third-party component registries in the first version.
- Changing `vm shell`, probe, vsock CID, or QEMU lifecycle behavior as part of
  the initial investigation.

## Proposed CLI and data model

No public CLI or persisted schema is accepted yet. The investigation should
evaluate an explicit component declaration with semantics similar to:

```text
vm build -t example/worker --component vsock-ssh <directory>
```

One candidate repository layout is:

```text
image-components/
  vsock-ssh/
    component.yaml
    files/
      vm-vsock-ssh.service
    scripts/
      install.sh
```

A component manifest would need a stable name and version, supported guest
operating systems and architectures, declared packages and files, build-time
inputs, installation entry point, image metadata contribution, and conflicts.
The resolved image version should record component identity for inspection and
reproducibility if component selection affects the published artifact.

The evaluation must also consider a no-new-CLI result in which shared assets
are staged explicitly by repository tooling or packaged by profile suites. A
plain shared directory is insufficient if it makes build contexts depend on a
particular repository layout or silently recreates cross-example imports.

## Implementation phases

1. Inventory duplicated fragments and document their exact runtime contracts,
   package dependencies, distribution assumptions, and security effects.
2. Extract the vsock-to-SSH behavior into a reference component prototype
   without migrating existing images.
3. Exercise the prototype in at least one ordinary Packer directory and one
   profile-owned embedded build, including builds outside the repository
   checkout.
4. Compare the candidate mechanisms for source clarity, portability, builder
   coupling, diagnostics, cache behavior, provenance, and upgrade handling.
5. Select and document a component contract, or record why explicit local
   duplication remains safer and simpler.
6. If accepted, implement the smallest public surface and exact validation
   errors, then migrate vsock-backed SSH consumers in reviewable groups.
7. Move lasting contracts to `docs/`, add accepted verification evidence to
   `docs/implementation-status.md`, and remove this TODO.

## Verification strategy

- Unit-test component parsing, resolution, versioning, conflicts, unsupported
  guests, missing assets, and deterministic staging if a manifest model is
  selected.
- Add exact-output tests for user-facing component diagnostics.
- Build equivalent images with and without the prototype and compare installed
  files, ownership, permissions, enabled units, registered image metadata, and
  published provenance.
- Run a VM through the repository-built `vm` CLI and verify `vm shell` plus an
  SSH readiness probe over vsock without guest network reachability.
- Verify images that do not select the component receive no SSH bridge, package,
  listener, service, or metadata implicitly.
- Verify component-backed builds remain self-contained when copied outside the
  repository and do not import assets from another example directory.
- Run the normal Go tests, static analysis, Packer syntax checks, stack
  validation, and `git diff --check` for the selected implementation.

## Acceptance criteria

- The repeated vsock-to-SSH contract is documented and has one clearly owned
  source when selected by image authors.
- Component use is explicit in each consuming image and inspectable from the
  resulting image provenance.
- A consuming build does not depend on another example directory or the
  repository's absolute location.
- Unsupported platforms and missing component inputs fail before an image is
  published, with actionable diagnostics.
- `vm shell` and SSH readiness behave identically for migrated images, while
  images that omit the component gain no listener or service.
- At least two materially different consumers validate the abstraction before
  additional components are introduced.
- Durable behavior is documented, accepted verification is recorded, and this
  TODO is removed in the completing change.

## Risks

- A component framework may add more indirection than the repeated service unit
  warrants.
- Guest distribution package names, init systems, and security policy can make
  apparently common scripts non-portable.
- Implicit merging of files or image metadata could make builds difficult to
  audit and reproduce.
- Component versioning can create a second dependency system alongside Packer
  plugins and base-image pins.
- Centralizing SSH access may amplify a security mistake across every consuming
  image.
- Builder-specific composition could prevent future image backends from using
  the same component contract.

## Unresolved decisions

- Should reusable components be a `vm build` feature, Packer-level assets,
  profile-suite assets, or repository authoring helpers with no runtime API?
- Should the first component own only the vsock-to-TCP bridge, or also install
  and configure the guest SSH server and readiness metadata?
- How should components declare and install distribution-specific packages?
- Must component versions be content-addressed and persisted with image
  provenance, or is the final image hash sufficient?
- How can a standalone Packer directory consume a repository component without
  depending on the repository layout?
- Should component assets be embedded in the `vm` binary, shipped beside it,
  or resolved from an explicit local directory?
- How are file collisions, service-name collisions, metadata conflicts, and
  component ordering represented and diagnosed?
- Which repeated fragment, if any, is sufficiently different from vsock-backed
  SSH to prove that the abstraction generalizes?
