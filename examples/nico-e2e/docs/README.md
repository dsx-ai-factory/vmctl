# NICo end-to-end lab

This directory breaks the example into independently runnable stages. The
top-level [README](../README.md) remains the quick-start overview.

- [Architecture and fidelity](architecture.md)
- [Control-plane bring-up](control-plane.md)
- [Tower deployment](tower-deployment.md)
- [DPU discovery and host association](dpu-discovery.md)
- [VPC lifecycle](vpc-lifecycle.md)
- [Troubleshooting and current limits](troubleshooting.md)

All stages use the repository-built `vm` CLI. The host may build images and
manage the declarative stack; tower performs NICo deployment and verification.
