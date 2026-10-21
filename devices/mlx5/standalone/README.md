<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Standalone host and DPU acceptance

The separate native [bridge fixture](bridge.yaml) uses two ARM64 Ubuntu 26.04
VMs, a host VF, and both DPU physical ports in switchdev mode. Build
`library/ubuntu-26.04-arm64:latest` and the host ARM64 ROM first, then run:

```sh
bash devices/mlx5/standalone/bridge-test.sh /path/to/artifacts
```

This checks Linux-bridge attachment, learned FDB offload, bidirectional IPv4/IPv6
forwarding, and receive checksum diagnostics. The script collects logs and
removes the stack, including after failure. Use a disposable test host with
ARM64 KVM and the matching `vm` client and daemon.

All mlx5 guest acceptance belongs in this stack, independently of the DPF
framework example. It has one host VM, one DPU VM, and one logical device:

| Guest | Attachment | PCI function | Control BAR |
|---|---|---|---|
| `mlx5-host` | `host` | `15b3:a2dc` | BAR1 |
| `mlx5-dpu` | `dpu` | `15b3:a2dc` | BAR1 |
| `mlx5-dpu` | `server` | `1234:11f2` | BAR0 |

The separate [native SF acceptance](SF.md) uses this same triple attachment to
verify stock-driver SF allocation, representors and software OVS forwarding.

Both clients access the same persistent mode authority and expose its single
persisted serial through standard PCI VPD. The DPU runs
`mlx5-backend@nic.service`, which queries device-owned firmware state outside
the VM disks and reconciles software OVS bridges and effective TAPs. Attachment
identities and connections are managed by vmctl. The server authenticates each
client's role through that membership; guest request bytes cannot choose it.

The supplied [vm.yaml](vm.yaml) uses Arm KVM and the Ubuntu 26.04 Arm library
image, as used on Spark. The host needs the native vmctl QEMU frontend and a
matching vm daemon/client with stack 0.5 triple-attachment, PCI VPD, and device
event support. The DPU kernel must provide `uio_pci_generic`; the service loads
it and binds the server attachment for blocking interrupt waits. For x86_64,
set `MLX5_STACK` to the absolute path of [vm-amd64.yaml](vm-amd64.yaml); it
uses Ubuntu 26.04 amd64 and q35 with the same three attachments. Guest binaries must match guest Linux
architecture and include cgo MMIO support.

Build the `mlx5-control` and `mlx5-backend` guest binaries from the mlx5 module,
which is separate from vmctl's own build. With the matching test `vm` in PATH:

```sh
go -C devices/mlx5 build -o "$PWD/build/mlx5/" ./cmd/mlx5-control ./cmd/mlx5-backend
./devices/mlx5/standalone/test.sh build/mlx5/mlx5-control build/mlx5/mlx5-backend
```

The same `MLX5_STACK` override applies to `mft-test.sh`. That workflow requires
Python 3 with PyYAML on the runner. It creates a temporary stack beside the
selected stack, changes the shared boot parameters, and runs `vm stack up` to
restart all attachments. It verifies trusted-host mode, disabled SR-IOV, and
32-VF capacity without firmware writes overriding those settings.

Run this in a disposable test catalog: the workflow owns the
`mlx5-standalone` stack and tears it down on success or failure. It provisions
the guest binaries and systemd unit, enables the server PCI function at every
service start. Device parameters default to zero-trust mode and two VFs. It checks:

- One client in the host and separate client/server PCI functions in the DPU.
  Probes discover the PF by vendor/device identity; the amd64 fixture also
  covers PCI placement beyond bus 01.
- Shared queries and rejection of contradictory privilege writes from both guests.
- Persistent mode across backend restart and complete host/DPU VM stop/start.
- Matching client serials read from the kernel's real `vpd` files and the
  server snapshot, unchanged after complete host/DPU VM stop/start.
- Firmware queries and management commands continue while the OS service is stopped.
- Host boot and correct VF capacity while the DPU VM is stopped, followed by
  automatic backend recovery when the DPU restarts.

Packet acceptance then verifies the PF and two VFs with stock `mlx5_core`:

- Bidirectional ping and 1 MiB TCP echo integrity, with connections initiated
  from each side and packet counters observed at the namespace endpoints.
- PF forwarding at MTU 9216, including unfragmented IP packets and TCP through
  the device's host/DPU transport and native representor queues.
- Bridge removal stops traffic and bridge restoration recovers it.
- Two real VF PCI functions, stock driver binding, and `virtfn`/`physfn` links.
- Separate namespaces and DPU bridges deliberately reuse the same IP addresses.
  Removing VF1 forwarding must leave the PF and VF2 operational.
- Disabling and recreating VFs clears their hardware state and restores traffic,
  while the PF remains usable.
- Driver receive queues start without timeout recovery.

The workflow installs software OVS before starting the backend and verifies
PF/VF forwarding and service-restart recovery. Hardware offload is disabled;
`native-prepare` selects firmware-managed steering (`dmfs`) explicitly before
enabling switchdev. This workflow does not qualify the newer kernel default
`hmfs` steering path or its additional HWS actions.
For a guest without package-server access, set `MLX5_OVS_DEB_DIR` to a host
directory containing `openvswitch-switch` and all missing dependency `.deb`
packages for the guest's architecture and Ubuntu release. The workflow copies
them into the guest and installs with downloading disabled.

The workflow selects the Ethernet-only DPU profile and enables switchdev through
native `devlink`. It discovers host representors by their kernel
`phys_port_name` (`c1pf0` and `c1pf0vfN`), then attaches them to the service-created
software OVS bridges. It repeats discovery and attachment after
VF recreation. Namespace uplinks and IP configuration belong to this test's OS
setup. The service's legacy host TAPs remain unused; its `mlx5d0` TAP is the
external uplink backend. Hardware representor counters are not implemented, so
packet assertions use actual delivery, TCP integrity and namespace endpoint
counters. Native DPU SF representors are covered by `sf-test.sh`.

Native representors cannot currently attach directly to Linux bridges. The
stock driver requires eswitch metadata offload for that operation, which the
device does not advertise or implement. The older TAP-based Linux-bridge
verification below does not qualify this native representor path.

Success prints `MLX5_VPD_PASSED` for each client, `MLX5_TRIPLE_ATTACHMENT_PASSED`,
`MLX5_PF_JUMBO_FORWARDING_PASSED`, `MLX5_PF_DPU_FORWARDING_PASSED`,
`MLX5_DRIVER_QUEUE_HEALTH_PASSED`, and
`MLX5_VF_DPU_FORWARDING_PASSED` before teardown. Teardown explicitly removes the
logical device and its firmware state. Core tests cover retention when a VM's
attachment is removed. Unit and native ABI
tests additionally cover malformed requests, source spoofing, queue pressure,
storage failures, and independent function reset.

The main-based native representor profile passed a fresh Spark run, including
16-VF capacity, PF jumbo traffic, VF isolation/recreation and OVS service
recovery; see the [verification record](MFT.md#native-representor-merge-qualification-2026-09-23).
Earlier amd64 and Linux-bridge results cover the legacy TAP implementation.

The [official MFT workflow](MFT.md) installs pinned NVIDIA management tools
in both guests, checks shared state and permissions through their native PCI
gateway, and runs the same PF/VF packet workflows before teardown.

The extended MFT workflow additionally applies shared device parameters for
one-VF and SR-IOV-disabled PCI enumeration. It then configures 32 VFs through
those parameters and `vm stack up`, checks stock-driver binding on all 32,
and tests bidirectional traffic and isolation on VF0 and VF31. A subsequent
parameter update restores the default capacity and removes the extra DPU TAPs.
This stage prints `MLX5_THIRTY_TWO_VF_CAPACITY_FORWARDING_PASSED`. DPU OS
replacement is currently blocked: `vm rm` refuses a stack-owned
VM, while stack teardown removes the logical device too. The replacement
acceptance runs only with `MLX5_TEST_DPU_REPLACEMENT=1` and currently fails at
that CLI boundary. The default run prints an explicit replacement-skip marker;
core storage retention is covered by host-safe tests.

## DPU multifunction topology

`vm-multifunction.yaml` boots the vendor DPU OS with `dpu` at
`0000:01:00.0` and `dpu-b` at `0000:01:00.1`. Both PFs share one PCI
slot, matching DPF's discovery grouping. The controller port belongs to the
same logical device. This rig uses the existing `library/dpu:latest` image.

```sh
vm stack up -f devices/mlx5/standalone/vm-multifunction.yaml
vm shell mlx5-multifunction -- lspci -Dnnk -d 15b3:
vm shell mlx5-multifunction -- sudo mst start
vm shell mlx5-multifunction -- sudo mst status -v
vm stack down -f devices/mlx5/standalone/vm-multifunction.yaml --force
```

Expect two BlueField PFs at the addresses above, both bound to `mlx5_core`.
This topology check does not enable switchdev or alter the DPU OS image.

## Interrupt-driven DPDK benchmark

`dpdk-forward.c` is a diagnostic forwarder for an isolated guest, with one
mlx5 DPDK port and a raw `dpdkirq0` TAP. It requires the DPDK development
package, rdma-core, and a working mlx5 userspace queue implementation. Build
inside the guest:

```sh
cc -O2 -Wall -Wextra -Werror dpdk-forward.c -o dpdk-forward \
  $(pkg-config --cflags --libs libdpdk)
sudo ./dpdk-forward -l 0 -n 1 --no-huge -m 256 --no-telemetry \
  --file-prefix=mlx5-irq -a 0000:01:00.0 -- interrupt
```

The program prints `READY` after creating its TAP. Configure that TAP in an
isolated network namespace with MTU 1500 and no checksum/segmentation offloads.
Interrupt mode drains work, arms RX, rechecks for arrivals, and waits for RX,
TAP, or shutdown readiness without a timer. It submits each TX burst once and
counts/frees rejected packets; it never retries a full TX queue. Accepted TX
buffers remain owned by the PMD until completion. SIGINT or SIGTERM wakes the
program and prints packet, drop, allocation-failure, and wakeup counters.
The `poll` argument selects a busy-polling control for matched comparisons.

`dpdk-benchmark.py` targets the existing `mlx5-dpu-b` performance fixture. It
expects `/root/mlx5-perf/dpdk-forward`, the `mlx5-perf-backend.service`, an empty
`mlx5-perf` namespace, the server-side TAP at `198.18.55.1/30`, and routed/NAT
access to an iperf3 server at `10.0.2.2:15201`. It assigns `198.18.55.2/30` to
the temporary TAP and removes that TAP by stopping the forwarder on exit.
The fixture owner must remove the namespace, NAT rule, and backend service
and restore IP forwarding after all runs. The runner does not create or
remove the VM or configure the server-side fixture.

```sh
sudo python3 dpdk-benchmark.py interrupt /root/mlx5-perf/irq-results
sudo python3 dpdk-benchmark.py poll /root/mlx5-perf/poll-results
# Add a five-second UDP overload and post-overload recovery check:
sudo env MLX5_OVERLOAD=1 python3 dpdk-benchmark.py interrupt \
  /root/mlx5-perf/irq-overload-results
```

Each destination must be new. Results include spaced pings, idle and loaded
process CPU, bidirectional TCP iperf JSON, and final forwarding counters.
These compare DPDK-to-TAP forwarding modes, not vendor HBN/OVS datapaths.

## DOCA representor discovery benchmark

`doca-discovery-benchmark.py` calls the real vendor
`doca_devinfo_rep_create_list()` API independently of OVS and DPF. Run it inside
an existing DPU guest with native representors and a matching DOCA shared
library exporting the device API. It opens the selected PF once, creates and
frees a fresh list on every iteration, then closes the PF. It does not create
SFs, change networking, install flows, or restart OVS.

```sh
python3 devices/mlx5/standalone/doca-discovery-benchmark.py \
  --library /path/to/matching/libdoca_common.so \
  --pci 0000:03:00.0 --iterations 95 --min-representors 64 \
  > discovery.json
```

The library path is explicit: use the DOCA release matching the vendor OVS
build. Some OVS packages embed DOCA and supply no loadable standalone library;
the OVS executable cannot be passed as a shared library. Install the matching
vendor runtime in the test guest before running this benchmark in that case.
No SDK headers or Python dependencies are required.

The default workload mirrors the observed lab scale: at least 64 representors
and 95 serial list builds. The benchmark rejects an undersized topology or a
changing returned count. `--filter net` selects network representors;
`--filter all` measures the broader DOCA filter. Match the filter to the caller
being compared; the previous OVS trace did not record its filter argument.
This measures list construction only, not DPDK probing or the entire OVS
representor-open operation.

JSON records every iteration, first-call latency, nearest-rank p50/p95/max,
total wall time, and process user/system CPU time. Construction and destruction
are measured separately; initial device discovery/open and JSON rendering are
outside the samples. There is no discarded warmup, cache flush, or synthetic
sysfs tree. Repeated calls measure the naturally warmed kernel/DOCA state.
Run several uninstrumented passes before adding strace/BPF; traced syscall
latencies are not an uninstrumented performance baseline. Record the installed
DOCA package version alongside the output.

For scale comparisons, prepare real 1/16/64-representor standalone topologies
and set `--min-representors` accordingly. This option validates scale; it does
not allocate representors or cap how many DOCA enumerates. Compare the returned
counts in the samples. A local Python run on a machine without DOCA and native
mlx5 representors cannot provide a meaningful performance result.

Harness checks (these validate cleanup, scale checks, and statistics, not DOCA
performance):

```sh
python3 devices/mlx5/standalone/doca-discovery-benchmark-test.py
```
