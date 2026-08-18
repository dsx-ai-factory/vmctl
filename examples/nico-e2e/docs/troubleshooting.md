# Troubleshooting and current limits

Use the repository-built CLI:

```sh
build/bin/vm --state-dir .state list
build/bin/vm --state-dir .state health nico-tower
build/bin/vm --state-dir .state inspect nico-tower
```

Upstream NICo prerequisite installation is the slowest stage. Vault
initialization, Helm waits, and External Secrets reconciliation can take many
minutes on this workstation-sized K3s cluster. Tower publishes progress and
bounded failure diagnostics instead of requiring guest shell access.

The automated base workflow ends after successful DPU machine identity and
host/DPU association. PXE/scout readiness and VPC lifecycle are a separate
tower-operated stage. Preserve tower health output and workload diagnostics
before destroying a failed stack, and do not interpret base health alone as
proof that the VPC stage ran.

Cleanup is declarative:

```sh
build/bin/vm --state-dir .state stack down --force -f examples/nico-e2e/vm.yaml
```

Do not stop or destroy unrelated VMs such as `l2-dhcp-server`.
