<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# mlx5 stack development tool

Three- and five-node ARM64 fixtures for studying native mlx5 forwarding, two DPU uplinks,
ToR routing, and contention between two independent device instances. It uses
the installed `vm` and builds the device packages from this checkout.

```text
host1 ─ native device ─ DPU1 SF router ─ uplink A/B ─┐
                                                  ToR
host2 ─ native device ─ DPU2 SF router ─ uplink A/B ─┘
```

Each DPU has three native SF endpoints in a Linux network namespace: host,
uplink A, and uplink B. Three kernel OVS bridges connect their representors to
the host representor and two native uplinks. Packets enter and leave the
emulated device around software OVS forwarding. Hardware offload is disabled.
The ToR is a Linux router with four independent fabric interfaces.

This is a controlled forwarding model, **not a full HBN/Kubernetes deployment**.
It does not reproduce HBN's controller-managed OpenFlow rules, EVPN/VXLAN,
background services or station's kernel. Additional SFs are active but idle.
A throughput difference is evidence about this fixture, not proof of a
particular driver, device function or host bottleneck.

## Requirements

Use an explicitly designated ARM64 KVM test host with a matching installed
`vm` client/daemon, native device network bindings, AAVMF at
`/usr/share/AAVMF/AAVMF_CODE.fd`, and the Ubuntu ARM64 library image available.
The default full profile allocates 24 guest vCPUs and 24 GiB guest RAM.
The simple profile allocates 14 guest vCPUs and 14 GiB guest RAM. Guest package
installation requires egress. Python 3.11 or newer is required on the host.

The tool checks that the installed client binary matches the running systemd
user daemon. Inspect the service before use:

```sh
systemctl --user show vm-daemon.service -p MainPID -p ExecStart
command -v vm
```

The hash check uses noninteractive `sudo` to read the daemon executable; it
stops on unavailable access or a mismatch. It never upgrades the runtime.
Use the repository's disposable outer-VM workflow when testing runtime changes.

## Lifecycle

From the checkout root:

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py up
python3 devices/mlx5/stack-dev/mlx5-stack.py status
python3 devices/mlx5/stack-dev/mlx5-stack.py test --output results/mlx5-001
python3 devices/mlx5/stack-dev/mlx5-stack.py down
```

`up` refuses existing fixture VM names, creates two logical native devices and
five guests, installs test dependencies, configures the SF/OVS/routed paths,
and verifies unfragmented 9,000-byte IP packets. Failed setup attempts tear down
the newly acquired stack. Successful setup deliberately remains available until
`down`; teardown removes its disks and device state. Existing labs use different
names and are outside this stack's cleanup scope. Run only one instance per VM
catalog; `VM_STATE_DIR` selects the catalog using normal `vm` behavior.

Use `up --sf-count 63` to activate all 63 SFs per DPU. Three carry the test
traffic; the others allow resource-pool scaling experiments. Recreate with
`down`/`up` to change the SF count. The fixture is configured once per creation;
guest reboot recovery is not implemented. Recreate after a guest reboot.

## Simple profile: retain the SF router, remove the second host/DPU pair

The simple profile has its own stack and VM names (`mlx5-simple-*`), so it can
coexist with the full profile. It retains the same host/DPU/ToR resources,
MTUs and dual uplinks, but contains only one host, one DPU and one ToR.

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple up
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --modes symmetric --output results/simple-router
```

To isolate the SF router, compare a bypass on those same VMs:

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --path bypass --modes symmetric --output results/simple-bypass
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --modes symmetric --output results/simple-router-repeat
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple down
```

Router mode keeps `host -> OVS -> SF router -> OVS -> uplink -> ToR`.
Bypass mode moves the host representor onto the uplink-A bridge and detaches
its SF representor, preventing SF-side ARP replies or accidental forwarding.
The ToR temporarily owns the host's gateway address on A. Host and ToR test
endpoint addresses, interface MTUs, device instances and iperf server remain
the same. Bypass is supported only for the simple profile with symmetric
routing. Every test restores the SF router and symmetric return path, including
on failure. The simple matrix omits concurrent and cross-host tests because
there is no second host. Both native uplinks remain allocated in both paths.

## Throughput matrix

The default test runs one TCP stream for 10 measured seconds after two seconds
of warmup, at MSS 1460 and 8960, forward and reverse. For each routing mode it
measures:

- Each host to the ToR separately.
- Both hosts to independent ToR listeners concurrently.
- Host1 to host2, traversing both DPUs and the ToR.

Symmetric mode sends DPU traffic and ToR return traffic over A. Asymmetric mode
keeps DPU traffic on A and moves ToR routes back to the hosts onto B. Both ports
remain present in both modes: this compares route asymmetry, not device-port
presence. `test` restores symmetric routes when it exits, including on failure.
Manual inspection is available with:

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py route asymmetric
vm shell mlx5-dev-dpu1 -- sudo ip netns exec mlx5-dev ip route
vm shell mlx5-dev-tor -- ip route
python3 devices/mlx5/stack-dev/mlx5-stack.py route symmetric
```

A shorter acceptance run:

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py test \
  --output results/mlx5-smoke --seconds 3 --warmup 1
```

Each result directory must be new. It contains the stack manifest, runtime
version, VM inventory, parameters, guest kernels, routes, interface and OVS counters,
DPU channel/offload settings,
softnet/pressure snapshots, raw iperf JSON/stderr, and `summary.json` with receiver
throughput and retransmissions. A zero-payload result is a failure, not a valid
zero-throughput benchmark. Separate ToR listener ports avoid iperf's
single-client server limit during concurrent runs. Test traffic binds to its
fabric source address; management/egress interfaces are not benchmark paths.

The DPU and ToR use MTU 9100 throughout the test path. Do not compare these
results with an unqualified 9216-byte station run: station previously had a
9100-byte uplink behind a 9216-byte SF interface.

## Tool validation

```sh
python3 -m unittest discover -s devices/mlx5/stack-dev -p 'test_*.py' -v
```

These host-safe tests cover return-path selection, result validation and
collision safety. Actual packet forwarding and concurrency require `up` and
`test` on the designated test host. Retain result artifacts, then use `down`
when the development environment is no longer needed.

## Drop and backpressure investigation

Before creating the fixture, add `parameters.profiling: "true"` to each device
declaration in the selected manifest (`stack-simple-arm64.yaml` for the simple
profile, `stack-arm64.yaml` for the full profile):

```yaml
devices:
  nic1:
    build: ../cmd/mlx5-direct
    parameters:
      profiling: "true"
```

For an existing fixture, apply the edited manifest with `vm stack up -f <path>`;
changing the parameter uses the normal guest restart confirmation flow.
Environment variables do not enable profiling. The harness's legacy suggestion
to set `VM_MLX5_PPROF` is obsolete; use the shared parameter instead.

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple up
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --counters --modes symmetric --output results/router-counters
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --counters --path bypass --modes symmetric --output results/bypass-counters
```

`--counters` requires live statistics for every native device attachment. Missing
instrumentation, changed attachment identities, and decreasing monotonic counters
fail the collection instead of producing a misleading zero. Each MSS/direction
window saves device before/after snapshots and `*-device-delta.json`. In the full
profile a window includes both solo tests, concurrent tests and the host-to-host
test; use the simple profile to attribute deltas to one flow. Warmup and connection
setup are included in counter windows; iperf throughput excludes warmup.

Guest snapshots include all three OVS bridges, root and SF-namespace interface
counters, mlx5 `ethtool -S`, qdisc statistics, TCP/IP counters and softnet counters.
The collector also saves channel/offload configuration and devlink port mappings.
`*-counter-delta.json` contains guest counter changes; `*-fabric-delta.json`
contains TAP/interface and qdisc changes in the fixture's managed fabric namespaces.
Signed guest changes are retained so a reset or asynchronous driver refresh is
not mistaken for a huge unsigned loss count. Device endpoints are read
inside their process network namespace through noninteractive sudo; they remain
loopback-only. Counters are optional to preserve uninstrumented comparisons.

Interpret each layer independently; do not sum overlapping counters:

- `rx_no_buffer_drops` and `rx_completion_full_drops` identify receive starvation.
  Both also feed the bound firmware Q counter exposed as `rx_out_of_buffer`.
- `queue_full_drops`, switch drops and link-down drops identify consumed loss.
- `tx_*_waits` and `queue_full_rejections` count attempts, including retries,
  rather than lost packets.
- `queue_depth` is a gauge; `queue_peak` is a lifetime maximum, not a per-test
  maximum. Both are reported as before/after values rather than subtracted.
- Parent device groups identify PF/SF/transport ownership. Hardware queue
  subgroups, when supplied by additional device instrumentation, identify individual RX/TX queues. Linux
  representor names still require the forwarding and devlink mappings. Representor `ethtool -S` may omit receive-starvation
  counters even when the parent PF device group reports drops. Keep the device
  endpoint snapshots; zero guest-interface drops alone do not establish no loss.
  Use devlink/interface mappings and guest driver counters for additional context. Offloads also mean packet totals
  from different layers need not match one-for-one.

Low throughput alone does not prove loss: processing or retained backpressure
can limit the rate with no drop counter increasing. Native transport/backend
loss outside the device's instrumented queues still needs OS-level evidence.

## Poll queue telemetry during traffic

With `parameters.profiling: "true"` applied to every fixture device, record a time series while
running each test window:

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --poll-ms 250 --modes symmetric --output results/router-queues
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple test \
  --poll-ms 250 --path bypass --modes symmetric --output results/bypass-queues
```

`--poll-ms` implies `--counters`. The loop runs only around measured traffic
(including iperf warmup), stops on success or failure, and has an additional
bounded deadline. Each `*-device-series.jsonl` line contains a wall-clock
nanosecond timestamp, elapsed time, collection duration, overrun flag, and raw
per-attachment counters. Endpoints are resolved once per loop. Late samples skip
missed ticks; they never run a burst of catch-up requests. A failed poll fails
the test after cleanup, preserving collected samples. Output files are never
overwritten.

To observe independently while generating your own traffic:

```sh
python3 devices/mlx5/stack-dev/mlx5-stack.py --profile simple watch \
  --seconds 30 --poll-ms 250 --output queue-series.jsonl
```

The interval range is 100–5000 ms and standalone duration is 1–300 seconds.
Polling launches bounded localhost HTTP reads inside the VM process network
namespaces; it does not run guest commands or copy guest memory. Slower polling
reduces collection overhead. Compare a test without `--poll-ms` on the same
instrumented build when assessing observer cost; disabling polling does not
disable the device's atomic telemetry updates.

The collector works with main's existing per-function software queue depth,
peak and packet/drop counters. It records only fields supplied by the device;
missing hardware-ring gauges do not mean empty rings. Hardware RQ/SQ/CQ depth,
receive-pressure events and refill timing require separate device instrumentation
and are not supplied by this harness. If present in a newer device build,
`ring_*` gauges are preserved as before/after values (except the monotonic
`ring_observations` counter); queue-generation changes reject a comparison.
