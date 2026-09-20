<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Upstream HBN tests on modeled hardware

Runs unchanged upstream v26.4.0 HBN traffic/recovery cases in a standalone
fixture inside the NICo lab. This reprovisions DPUs; it is not the normal NICo
owner journey. Native DPF owns allocation/service chains and HBN owns routing.

## Prerequisites

Prepare these before starting a case, never as assistance during the run:

- Pause NICo API reconciliation. Use the intended management kubeconfig and
  two management workers with native OVN/Multus.
- Rebuild the [DPU OS and dependent images](../README.md#images-and-configuration)
  with the hardware shims/units. Runtime changes are lost on reprovisioning.
- Publish/select the shared [HBN chart](../src/hbn-chart/README.md) and
  [hardware-consumer chart](../src/dpu-hardware-chart/README.md).
- Configure host VF3 units for both PFs under `/etc/nico-local/vfs/`, using
  the actual host–DPU wire. [vf-flavor.jq](vf-flavor.jq) adds matching DPU
  configuration to a new input DPUFlavor; existing flavors are immutable.
- Ensure both workers can pull or already cache the unchanged ARM64
  `mirror.gcr.io/nicolaka/netshoot:v0.13`. The cases hardcode this reference;
  `NETUTILS_IMAGE` does not override it.
- Supply the unchanged upstream source tree/prebuilt binary, its digest in
  `HBN_E2E_SHA256`, `KUBECONFIG`, fixture config and required registry/artifact inputs.

The driver does not install/migrate the management cluster, build binaries
or perform Git operations. Native NVUE still uses Git internally.

## Reset and discovery

Run on the management control plane with `kubectl` in PATH:

```sh
bash examples/nico-local-dpf/hbn-upstream/fixture.sh snapshot
```

Review the snapshot before approving/running
`fixture.sh reset SNAPSHOT_DIRECTORY`. Reset uses DPF's ordered uninstall:
service interfaces must finish finalization while DPU nodes/SFC are alive.
It restores the operator configuration and checks the unprovisioned baseline.
Snapshots record resources, not disks/databases. Do not force-delete finalizers,
DPUSets or individual services to satisfy the preflight's service count.

For management pod egress through this lab's directly connected OOB route:

```sh
bash examples/nico-local-dpf/hbn-upstream/configure-management-ovn.sh
```

The helper selects native local gateway mode and rejects accelerated
`dpu-host` deployments. Run after installation/upgrades that restore defaults.
Verify BMC reachability from a provisioning-controller pod, plus cross-worker
pod/Service/DNS connectivity; host-only checks do not exercise OVN egress.

The current Redfish proxy depends on BMC IPv4 neighbor entries. Before discovery,
make direct management-host Redfish health requests to the BMC addresses in
`DISCOVERY.json`, then verify the proxy from the controller pod. This is a
known non-durable preparation requirement, not a fix for endpoint discovery.

After each reset:

```sh
bash examples/nico-local-dpf/hbn-upstream/fixture.sh discover DISCOVERY.json
```

This waits for two native DPUDevices/DPUNodes through real Redfish discovery.
It does not fabricate inventory.

## Run and interpret results

```sh
bash examples/nico-local-dpf/hbn-upstream/run.sh \
  traffic UPSTREAM_TEST_E2E_DIRECTORY UPSTREAM_BINARY FIXTURE_CONFIG NEW_RESULTS_DIRECTORY
```

Monitor the command with durable logs. Run `recovery` separately, only after
the prior process exits and the fixture is reset. The shared lock rejects
overlapping fixture operations. The recovery case's own pod deletion is part
of the test; any external assistance makes the run failed.

Results contain exit status, input digests, console logs, JSON and JUnit.
Native assertions require more than 10 Gbit/s in both directions; connectivity
below that threshold is a failure. No unassisted HBN traffic/recovery pass is
claimed. Previous runs exposed FRR watcher startup/shutdown failures despite
HBN Ready, and BMC neighbor-cache misses; readiness alone is insufficient.

## Hardware-level checks

The OS-owned `host-link`/`vf-link` shims separate PF/VF reception over the
shared wire; the [OVSDB adapter](../src/ovsdb-proxy/README.md) handles SFC's VF
port creation. Do not substitute precreated ports, tenant routes or repair loops.

Use [VF guest checks](../tests/vf-link/guest.sh) for packet/channel/MTU checks,
[userspace OVS checks](../tests/vf-link/userspace-ovs.sh) for PF/VF leakage, and
[cross-VM checks](../tests/vf-link/cross-vm.sh) for both PFs on both host/DPU pairs.
These mutate test endpoints and belong between upstream runs.
Local regressions: `tests/native-hbn/test.sh` and `tests/hbn-upstream/test.sh`,
relative to this example. Hardware checks are not upstream-suite passes.
