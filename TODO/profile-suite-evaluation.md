# Evaluate VM profile suites with more consumers

Status: in progress; the initial DHCP, PXE, and DPU suite is implemented and
accepted, and a configurable endpoint plus OVS behavioral-DPU stack now
exercise runtime MAC/role mapping. Additional materially different consumers
remain required before the configuration surface or protocol expands.

## Motivation

The current Go-authored profile-suite model successfully packages reusable VM
defaults with embedded image-build directories. Three related network-service
roles demonstrate the basic workflow, but they share similar image and runtime
needs. More varied consumers are needed to show whether profiles remain simpler
than an explicit image plus stack configuration, and whether the current fields
are the right durable boundary.

## Scope

- Select additional materially different repository consumers, such as a
  Kubernetes node, BMC/Redfish appliance, PXE client, or NICo component.
- Express each selected role through the existing public suite API and YAML
  schema before adding new protocol fields.
- Compare the profile-backed workflow with its explicit image and stack form.
- Record repeated defaults, awkward overrides, missing concepts, and fields
  that belong in image metadata or deployment configuration instead.
- Decide whether to retain, simplify, extend, or deprecate the current model.
- If retained, identify independently deliverable follow-up changes as separate
  TODO plans.

## Non-goals

- Adding profile inheritance, mixins, dependency resolution, or implicit image
  builds during this evaluation.
- Embedding completed disk images in suite executables.
- Moving deployment-specific networks, addresses, secrets, or VM names into
  reusable profiles.
- Changing the version-1 plugin protocol before concrete consumer evidence
  demonstrates that a change is necessary.
- Building a remote profile or image registry.

## Proposed CLI and data model

The evaluation uses the existing commands and qualified references unchanged:

```text
vm profile list
vm profile inspect <suite/profile>
vm profile build <suite/profile>
vm run --name <name> --profile <suite/profile>
vm stack build
vm stack up
```

The existing suite, profile definition, image provenance, and resolved-machine
records remain the baseline data model. Candidate additions must be written
down with their ownership, precedence, persistence, compatibility, and protocol
impact before implementation. Evaluation fixtures may add profiles and build
contexts, but must not silently establish new public fields.

## Implementation phases

1. Choose at least two roles with meaningfully different image, hardware, NIC,
   environment, and readiness requirements from the initial network-services
   suite.
2. Capture the equivalent explicit image and stack configurations and identify
   which inputs are genuinely reusable across deployments.
3. Implement evaluation profiles using only the current version-1 API and note
   every workaround or duplicated declaration.
4. Build and boot each role through the repository-built `vm` CLI, including
   image rebuild/version behavior and stack drift handling.
5. Compare user-supplied configuration, diagnostics, authoring complexity,
   binary size, build-context size, and compatibility behavior.
6. Document the decision to retain, simplify, extend, or deprecate profiles;
   create focused TODOs only for accepted follow-up work.

## Verification strategy

- Add schema and process-boundary tests for every new fixture without weakening
  strict YAML, catalog, digest, or archive validation.
- Use `build/bin/vm --state-dir .state` for all image builds, VM lifecycle, and
  stack acceptance.
- Verify each profile builds explicitly, publishes normal image versions, boots
  without an explicit image argument, persists resolved values, and remains
  startable without rediscovering its suite.
- Verify explicit image/stack equivalents for the same roles so the comparison
  is based on working configurations.
- Run `go test -race ./...`, `go vet ./...`, `just build`, and
  `git diff --check` before recording the final decision.

## Acceptance criteria

- At least two additional, materially different roles are exercised end to end.
- The comparison identifies which configuration belongs to the image, profile,
  VM, and stack with concrete examples.
- Any proposed protocol or schema addition is justified by more than one
  consumer and has explicit precedence and migration behavior.
- The final decision states whether the profile abstraction reduces repeated
  configuration enough to justify its discovery and build indirection.
- Durable conclusions move to `docs/`, verification evidence is added to
  `docs/implementation-status.md`, and this TODO is removed in the same change.

## Risks

- Adding fields while evaluating can bias the result toward preserving the
  abstraction rather than testing it honestly.
- Closely related consumers may appear to validate the model without covering
  different ownership or lifecycle needs.
- Checked-in image recipes can increase repository maintenance and acceptance
  time even when the profile itself adds little value.
- Compatibility promises may accumulate before the public surface has enough
  real consumers.

## Unresolved decisions

- Which two additional roles provide the strongest contrast with DHCP, PXE,
  and DPU appliances?
- Should Kubernetes control-plane and worker roles share one suite or remain
  ordinary stack configuration over a shared image?
- Does a PXE client need a profile-owned image recipe, or only reusable hardware
  and boot defaults?
- Which current defaults should be removable or moved into image metadata?
- How much reduction in explicit configuration is enough to retain the feature?
