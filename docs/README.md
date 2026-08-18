# Documentation

This directory contains accepted product and engineering contracts. Runnable
example-specific instructions stay beside their examples, current verification
evidence is recorded in [implementation status](implementation-status.md), and
work not yet implemented and accepted belongs in the
[roadmap](../TODO/README.md).

## Product model

- [Design contract](design.md): product shape, networking, images, process
  boundaries, and mutation rules.
- [Canonical machine specification](machine-specification.md): effective
  machine inputs, precedence, persistence, and drift comparison.
- [YAML stacks](yaml-stacks.md): strict stack schema and lifecycle behavior.
- [Project configuration](project-config.md): repository-local state defaults.
- [State migrations](state-migrations.md): internal SQLite upgrade contract.

## Host and runtime capabilities

- [Host setup](host-setup.md) and [development AppArmor](development-apparmor.md)
  cover supported installation and privilege boundaries.
- [Guest environment](guest-environment.md) covers first-boot runtime values.
- [Readiness and health](health-probes.md) covers probe registration,
  transports, and observations.
- [Port publishing](port-publishing.md), [network exports](network-exports.md),
  and [cross-node networks](cross-node-networks.md) cover host and multi-host
  connectivity.
- [Image transfer](image-transfer.md) covers local `.vmi` artifacts and OCI
  registries.

## Reliability and development

- [Operations and recovery](operations.md) defines validation, effect,
  compensation, retry, and observation rules.
- [Error handling](error-handling.md) and
  [subcommand debug logs](subcommand-debug-logs.md) define user-facing
  diagnostics and sensitive failure artifacts.
- [Testing](testing.md) defines test layers and required verification.
- [Code organization](code-organization.md) records package ownership and the
  current large-file review.
- [Rootless network prototype](rootless-network-prototype.md) documents the
  historical kernel substrate test and its relationship to the shipped CLI.

## Accepted examples

- [Simple PXE acceptance](simple-pxe-acceptance.md)
- [Three-node Kubernetes example](kubernetes-3-node-example.md)
- [Behavioral DPU and NICo acceptance](dpu-and-nico.md)

The root [README](../README.md) gives the product overview and
[Getting Started](../GETTING_STARTED.md) is the primary hands-on walkthrough.
