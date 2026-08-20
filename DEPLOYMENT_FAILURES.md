# Deployment failures

This file records environmental failures found while validating the examples.
It is not a list of product limitations in `vm`.

## 2026-08-20: Dante mock data blocked NICo Site reconciliation

### Symptom

The `examples/nico-local` VPC and its `10.123.0.8/29` prefix were accepted by
NICo REST, but the prefix remained in `Provisioning`. The NICo Site Agent logs
repeatedly reported that it could not decode Core `tenants` and `vpcs` rows
whose configuration version was `V1-MOCK`.

### Environmental mismatch

The running cluster contained data from Dante's `large-ai-factory` mock
scenario in the live `nico_system_nico` database:

- 12 tenants named `large-ai-factory-tenant-org-*`;
- 48 VPCs labeled `{"scenario":"large-ai-factory"}`; and
- `V1-MOCK` in the version field of both resource types.

`V1-MOCK` is not a configuration version understood by this NICo build. The
Site Agent reads the complete tenant and VPC collections while reconciling an
unrelated real prefix, so invalid mock rows prevented reconciliation of the
otherwise valid `nico-local` resources.

This was cluster seed-data contamination, not a failure in the VM topology,
Multus attachments, bridge exports, or `configure-vpc.sh`.

### Recovery used for this dev cluster

The 48 mock VPCs and 12 mock tenants had no foreign-key dependents and no
instances. They were removed in a guarded database transaction that required
the exact expected counts and exact scenario/name filters. The real
`nico-local-two-hosts` VPC and its Site IP block, Allocation, and prefix were
left intact.

For a reusable Dante mock deployment, use a NICo-supported initial config
version in its seed data or isolate the mock database from clusters used for
live NICo reconciliation. The VM example must not patch Dante to compensate
for incompatible cluster seed data.

### Next failure exposed

Once the invalid records were removed, prefix reconciliation completed and
instance creation reached the machine readiness gate. The three hosts were
still `Initializing` because the behavioral DPU inventory identified itself
with a descriptive QEMU string instead of the `BlueField-3 DPU` identity
accepted by NICo's machine controller, while the DPU BMC mock reported empty
BMC, CEC, NIC, and UEFI firmware versions. That separate emulator-contract
issue is fixed in the Go `nico-hardware-shim` and the `nico-local` BMC overlay
rather than in Dante.
