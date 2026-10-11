# Upstream DPF test coverage

The inventory covers 190 registered DPF 26.4.0 cases, assessed through
2026-10-11 against native ARM64 KVM VMs, the mock mlx5 device, and the
repository DPU OS. It aggregates focused runs with different configuration
profiles and device revisions; it is not a single full-suite run or validation
of a fresh deployment of `examples/dpf`.

| Classification | Cases | Meaning |
|---|---:|---|
| Passed | 170 | Passing evidence recorded for the individual case |
| Failed | 13 | One observed RDMA failure and twelve excluded throughput cases |
| Requires RShim | 5 | HostAgent provisioning or host-drain prerequisites unavailable in the Redfish profile |
| Not applicable | 2 | KWOK cleanup and the external-script harness |
| Total | 190 | No cases remain unclassified |

The twelve throughput cases were **not executed**. Their failed classification
records unsupported hardware-performance coverage, not measured failures.
The RDMA case failed during queue-pair creation. Ethernet/DPDK functionality
and exclusive RDMA namespace configuration do not provide the missing general
RDMA queue-pair data path.

## Environment and evidence

[coverage.csv](coverage.csv) records each test's configuration, classification,
and evidence report identifier. Reports are external validation artifacts;
they are not generated or installed by the example bootstrap. A report name
identifies evidence, not a path required to deploy the example.

The repository DPU OS used for this assessment has digest
`sha256:4cec308e0934dbb46e5a1b3453b3feca1756aa7c6dfa6f511780544a04b3a422`.
Device requirements include the UMR queue-collision and firmware replication
RX fixes. Individual rows retain the profile of their recorded run, including
non-RDMA attachments and earlier device builds. The aggregate therefore does
not establish that every case passed on one identical device/configuration
snapshot. Customized-OS results are not included in the pass count.

The [configuration guide](README.md) describes the supported setup requirements:
exclusive RDMA namespaces for the upstream chained CNI, a configured SFC
physical uplink, 16 VFs for VPC tests, observability services, and Redfish reboot
ordering with board power control. Multi-cluster cases require an additional
control plane beyond the checked-in base topology.

## Functional coverage and limits

Passing cases cover core APIs and metrics, logging, service configuration and
rollout, Ethernet/DPDK service chains, VPC connectivity and isolation,
provisioning, Redfish lifecycle handling, and multi-cluster IPAM. SFC coverage
includes same-DPU and bidirectional cross-DPU traffic at MTUs 1500 and 1300,
with oversized-packet rejection.

The following qualifications apply to the recorded passes:

- Configuration changes and some environment interventions were required.
  Provisioning included removal of orphaned credential ServiceAccounts;
  multi-cluster execution included stale-resource cleanup, a corrected Flannel
  CIDR, and native service-image staging. These are observed passes, not
  evidence of unattended execution from a fresh stack.
- Native upstream dummy-service images were imported into DPU runtimes for
  provisioning tests. A reproducible deployment needs a reachable registry
  that remains available after DPU reinstallation.
- Lifecycle tests reused the repository BFB. They establish reprovisioning and
  service lifecycle behavior, not an OS version upgrade.
- Upgrade setup uses the DPF 26.4 CRDs with `OnDelete` and Redfish `noEffect`.
  Setup and validation cases do not establish a cross-version DPF upgrade.
- Redfish `noEffect` and ZeroTrust hold profiles do not establish host drain.
- The upstream provisioning deletion case excludes DPUCluster deletion.
- Logging uses ephemeral Loki storage and debug metrics export; it does not
  validate durable log retention or Prometheus remote write.

## Cases requiring RShim

DPF 26.4 HostAgent skips Redfish-provisioned DPUs before configuring host
networking. The current device-backed environment does not provide its RShim
provisioning path. Five cases therefore require a different capability profile:

| Case | Missing prerequisite |
|---|---|
| Host SR-IOV device-plugin management | HostAgent-produced `HostNetworkReady`; the recorded attempt timed out before plugin assertions |
| Kubernetes API variable propagation | DMS / HostAgent pods |
| Bad-configuration standard-service disruptive upgrade | Host drain, rejected by the Redfish install interface |
| Bad-configuration service-chain disruptive upgrade | Host drain, rejected by the Redfish install interface |
| DMS pod upgrade validation | HostAgent / DMS deployment |

This category identifies a prerequisite, not a guarantee that implementing
RShim alone will make all five tests pass.

## Not applicable

The operator-cleanup scale case uses KWOK fake nodes and mock DMS rather than
the device-backed topology. The external-script entry point has no supplied
`externalTestScript`, so it defines no workload to assess.
