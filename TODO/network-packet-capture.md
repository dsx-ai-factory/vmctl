# Managed-network packet capture

Status: planned

## Motivation

PXE, DHCP, Redfish, overlays, and behavioral DPU failures are often best
diagnosed at Ethernet level. Users should be able to capture a managed segment
through `vm` without manually discovering private namespaces and bridges.

## Scope

- Capture packets from a managed network or one machine attachment.
- Write standard pcap or pcapng with bounded duration, packet count, or size.
- Resolve the correct retained namespace and runtime interface safely.
- Report capture metadata and termination reason.
- Support foreground cancellation and deterministic cleanup.
- Integrate capture references with diagnostic bundles and acceptance runs.
- Keep capture an explicit privileged or capability-scoped operation.

## Non-goals

- Deep packet inspection, protocol decoding, or a graphical analyzer.
- Continuous background capture without explicit limits.
- Capturing host interfaces unrelated to `vm` ownership.
- Automatically uploading traces or claiming traces contain no secrets.
- Modifying traffic or combining capture with impairment in the first phase.

## Proposed CLI and data model

```sh
vm network capture fabric --output fabric.pcap --duration 30s
vm network capture fabric --machine dpu1 --output dpu1-fabric.pcap
```

A capture result records network and optional attachment UUIDs, interface
identity, binary version, start/end times, limits, packets, bytes, truncation,
termination reason, and output digest. Capture state is ephemeral unless a
future asynchronous mode requires a runtime record.

## Implementation phases

1. Select and capability-check the capture backend.
2. Resolve owned namespace, bridge, and attachment interfaces without exposing
   their names as durable API.
3. Implement bounded foreground capture with cancellation and atomic output.
4. Add structured result output and redaction/security guidance.
5. Integrate optional traces into acceptance and diagnostic bundles.

## Verification strategy

- Exact backend command/protocol construction and capability diagnostics.
- Cancellation, timeout, size, packet-count, missing namespace, disappearing
  interface, partial write, and output collision tests.
- Disposable namespace traffic proving correct segment selection.
- Live DHCP/ARP capture with expected frames and unrelated-network exclusion.
- Verify all VM lifecycle operations still go through the repository-built CLI.

## Acceptance criteria

- A bounded capture contains frames from the selected managed segment.
- Capture never silently selects a host-global or similarly named interface.
- Interruption leaves no capture process and does not disturb VM networking.
- Output is atomically published with owner-only permissions and useful metadata.
- Documentation warns that packet payloads may contain credentials and user data.

## Risks

- Packet capture can expose highly sensitive plaintext traffic.
- Namespace privilege requirements may differ across supported distributions.
- High-rate capture can consume disk, CPU, or packet-processing capacity.
- Interface churn can make attachment-scoped observation ambiguous.

## Unresolved decisions

- `tcpdump`, libpcap bindings, or another narrow backend.
- pcap versus pcapng as the default format.
- Whether capture requires `sudo`, file capabilities, or a constrained helper.
- Whether safe BPF filters are accepted and how their syntax is exposed.
- Whether asynchronous captures are ever needed.
