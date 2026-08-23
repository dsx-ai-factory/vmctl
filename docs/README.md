# Documentation

This directory contains accepted product and engineering contracts. Runnable
example-specific instructions stay beside their examples, and work not yet
implemented and accepted belongs in the [roadmap](../TODO/README.md).

## Product model

- [Design contract](design.md): product shape, networking, images, process
  boundaries, and mutation rules.
- [Canonical machine specification](machine-specification.md): effective
  machine inputs, precedence, persistence, and drift comparison.
- [Stack file specification](stack-file-specification.md): normative format
  0.1 fields, defaults, validation, and compatibility.
- [YAML stacks](yaml-stacks.md): stack lifecycle and operator workflows.
- [Project configuration](project-config.md): repository-local state defaults.
- [State migrations](state-migrations.md): internal SQLite upgrade contract.

## Host and runtime capabilities

- [Host setup](host-setup.md) and [development AppArmor](development-apparmor.md)
  cover supported installation and privilege boundaries.
- [User runtime daemon](runtime-daemon.md) covers service registration,
  command transport, local authorization, process lifetime, and recovery.
- [Guest environment](guest-environment.md) covers first-boot runtime values.
- [Readiness and health](health-probes.md) covers probe registration,
  transports, and observations.
- [Port publishing](port-publishing.md), [network exports](network-exports.md),
  [dynamic network attachments](dynamic-network-attachments.md), and
  [cross-node networks](cross-node-networks.md) cover machine, host, and
  multi-host connectivity.
- [Image transfer](image-transfer.md) covers local `.vmi` artifacts and OCI
  registries.

## Reliability and development

- [Operations and recovery](operations.md) defines validation, effect,
  compensation, retry, and observation rules.
- [Error handling](error-handling.md) and
  [subcommand debug logs](subcommand-debug-logs.md) define user-facing
  diagnostics and sensitive failure artifacts.
- [Testing](testing.md) defines test layers and required verification.

## Accepted examples

- [Simple PXE acceptance](simple-pxe-acceptance.md)
- [Behavioral DPU and NICo acceptance](dpu-and-nico.md)

The root [README](../README.md) gives the product overview and
[Getting Started](../GETTING_STARTED.md) is the primary hands-on walkthrough.
