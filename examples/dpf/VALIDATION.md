<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Fresh-deployment validation

Validated on 2026-10-11 with native ARM64 KVM, host CPU passthrough, and the
installed vmctl client matching its daemon. The build used repository baseline
`cf9b142f4a367b3385db0455e3125330f6f1db63` with this example's sources,
DPF `v26.4.0`, and Kubernetes `v1.34.12`.

## Verified scope

| Check | Result |
|---|---|
| Complete image/device build | Five role images, shared BMC and DPU recipes, Scout, ARM firmware, mlx5 and board-power packages built successfully |
| Role image smoke tests | Infrastructure, management, control-plane, host, and probe passed in separate native-KVM VMs |
| Provisioning artifacts | Repository OS BFB, installer virtual media, and BMC proxy built and checksummed |
| Fresh topology | Twelve VMs created from built images; no running VM was captured as an image |
| Bootstrap | Four BMC identities/services verified; management and both host nodes Ready; DPU control-plane API healthy |
| Redfish provisioning | Both DPUs installed the BFB; paired hosts reset through their BMCs; changed host boot IDs verified before reboot acknowledgment |
| DPU health | Both DPUs Ready and Operational; both DPU Kubernetes nodes Ready |
| Upstream admission smoke | 3 passed, 0 failed; 187 other registered cases excluded from this focused run |

The admission checks cover invalid DPUServiceIPAM rejection, invalid
NodeSRIOVDevicePluginConfig rejection, and valid NodeSRIOVDevicePluginConfig
creation/deletion. They use the unmodified upstream test binary built from the
pinned release. JSON results are written to
`/var/lib/dpf/reports/core-smoke.json` in the management VM.

Reproduce these checks with the build and provisioning sequence in the
[README](README.md), followed by `tests/bootstrap-smoke.sh`,
`tests/provisioning-smoke.sh`, and `test-configs/run-core-smoke.sh`.

## Coverage boundaries

The [190-case inventory](test-configs/RESULTS.md) aggregates separate focused
runs and profiles. The three admission passes above are the upstream cases
rerun for this fresh-deployment validation; the complete historical matrix was
not rerun. RDMA traffic, hardware throughput, RShim/HostAgent, multi-cluster,
and optional logging/VPC profiles are outside this baseline check.

The shared DPU image includes NICo Scout discovery; the standalone topology
does not deploy the NICo API and does not validate Scout discovery. The DPU OS
and device implementation were not modified for this validation. DPF's
provisioning, node readiness, and operational health checks passed with those
shared implementations.
