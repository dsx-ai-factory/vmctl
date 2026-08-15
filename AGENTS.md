# Repository guidance

## Local development

- Store repository-local `vm` state in `.state/` by passing
  `--state-dir .state` to the CLI.
- Build local binaries with `just build`. The recipe writes executables to
  `build/bin/`; use those binaries instead of installed copies when possible.

## VM operations

- Perform all image builds, VM lifecycle operations, stack operations, and
  acceptance runs through the repository-built `vm` CLI in `build/bin/`.
- Never invoke Packer, QEMU, `qemu-img`, or another underlying image-builder or
  hypervisor tool directly. Do not create manual disks, overlays, config drives,
  or one-off VM launches to bypass the `vm` CLI, including for debugging or
  verification.
- If the `vm` CLI cannot perform a required workflow, stop and report the CLI
  limitation instead of working around it with lower-level tools.

## Version control

- Do not push commits or branches automatically. Run `git push` only when the
  user explicitly asks to push the current work; do not infer permission from
  an earlier request or from permission to commit.

## Planned work

- Keep work that is agreed but not yet implemented in `TODO/`.
- Use one kebab-case Markdown file per independently deliverable feature or
  project, for example `TODO/multi-nic-support.md`.
- Do not combine unrelated roadmap items in one TODO file merely because they
  may land in the same release.
- Every TODO plan must state its status, motivation, scope, non-goals, proposed
  CLI and data model, implementation phases, verification strategy, acceptance
  criteria, risks, and unresolved decisions.
- Plans describe intended behavior, not completed behavior. Durable contracts
  belong in `docs/` after implementation and acceptance.
- Update an existing TODO file when its design changes instead of creating a
  second plan for the same feature.
- When a plan is completed, transfer lasting design decisions to `docs/`, add
  the relevant verification to `docs/implementation-status.md`, and remove the
  completed TODO file in the same logical change.
