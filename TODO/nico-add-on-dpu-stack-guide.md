# NICo add-on DPU stack guide

Status: planned; the high-level topology is documented, but the runnable guide
must follow the data-driven enrollment implementation

## Motivation

The NICo example currently live-accepts two composed systems in one stack. An
operator needs a concrete guide for adding more host/DPU/BMC systems without
copying identifiers incorrectly, confusing local two-endpoint networks with
cross-host network pairing, or letting an add-on stack adopt base-owned
networks. The guide must distinguish the current same-stack source edit from
the intended independently managed add-on stack.

## Scope

- Document the base stack and add-on stack lifecycle in dependency order.
- Provide a complete, checked-in add-on example containing two composed
  systems, because the current behavioral HBN dataplane uses direct DPU peers.
- Show how the add-on references `site-controller`, `oob`, and `admin` as
  external networks and owns one local workload network per host/DPU system.
- Define deterministic, non-overlapping names, MAC addresses, fabric IPs, BMC
  identities, DPU serials, and host chassis serials.
- Explain the pair-local enrollment VM, its readiness polling, its credentials,
  and the production-feasible NICo APIs it may use.
- Include build, validation, bring-up, health, failure-diagnostic, teardown,
  and recreate commands using `build/bin/vm --state-dir .state`.
- Explain base-first bring-up and add-on-first teardown.
- Link every step to the relevant architecture and DPU-discovery contract.

## Non-goals

- Implementing data-driven enrollment or shared-network reference counting.
- Describing the proposed add-on stack as runnable before it is live-accepted.
- Adding a new network backend for a local two-endpoint Ethernet segment.
- Treating `vm network pair` as a local point-to-point network feature; that
  command remains the two-host WireGuard/VXLAN workflow.
- Generalizing the behavioral HBN boundary into EVPN or a multi-peer fabric.
- Documenting production credentials or production NICo capacity planning.

## Proposed CLI and data model

The guide will use existing stack syntax for shared control networks:

```yaml
networks:
  site-controller: {name: site-controller, external: true}
  oob: {name: oob, external: true}
  admin: {name: admin, external: true}
  workload-3: {mtu: 1500}
  workload-4: {mtu: 1500}
```

The checked-in example will use a unique stack name such as
`nico-e2e-pair-3-4`. Its identity inventory will be a strict data file consumed
by the pair-local enrollment service rather than shell arrays. Each system
record will contain at least:

```yaml
systems:
  - number: 3
    dpu_fabric_ip: 10.120.0.23
    dpu_fabric_peer_ip: 10.120.0.24
    dpu_serial: MT020000030003
    host_chassis_serial: "020000030004"
    dpu_bmc_mac: 02:00:00:03:00:01
    dpu_factory_mac: 02:00:00:03:00:02
    dpu_admin_mac: 02:00:00:03:00:03
    host_bmc_mac: 02:00:00:03:00:04
```

The final command sequence should be directly executable:

```sh
build/bin/vm --state-dir .state stack validate -f examples/nico-e2e-pair/vm.yaml
build/bin/vm --state-dir .state stack build -f examples/nico-e2e-pair/vm.yaml
build/bin/vm --state-dir .state stack up -f examples/nico-e2e-pair/vm.yaml
build/bin/vm --state-dir .state health --wait --timeout 30m nico-pair-3-4-enroller
build/bin/vm --state-dir .state stack down --force -f examples/nico-e2e-pair/vm.yaml
```

The guide must explain that cross-stack `depends_on` is unsupported. The
enrollment VM depends only on add-on VMs and polls the base Kubernetes and NICo
health endpoints before declaring Expected Machines.

## Implementation phases

1. Finalize and live-accept the data-driven add-on enrollment contract in the
   main NICo TODO.
2. Add a complete two-system add-on stack and strict identity inventory.
3. Add concise architecture, identity-allocation, and lifecycle diagrams only
   where they materially clarify ownership or ordering.
4. Write the base-first bring-up, enrollment verification, add-on-first
   teardown, and independent recreate walkthrough.
5. Add failure examples for missing external networks, duplicate identities,
   unhealthy base NICo services, and attempted base teardown while consumers
   remain.
6. Run the guide verbatim from a clean repository state and record its accepted
   behavior in `docs/implementation-status.md`.

## Verification strategy

- Run every documented command using the repository-built CLI and `.state/`.
- Validate that the add-on stack cannot start before its external networks
  exist and that the resulting error identifies the missing network.
- Prove both new DPU agents self-enroll and both predicted hosts have correct
  bidirectional associations and BMC identities.
- Verify each workload network has exactly its intended workload and DPU
  attachments.
- Tear down and recreate the add-on without restarting or mutating the base
  stack, then repeat enrollment verification.
- Confirm add-on teardown retains all base VMs and shared networks.
- Run link checks, shell syntax checks, targeted acceptance tests, and
  `git diff --check`.

## Acceptance criteria

- A new operator can follow the guide without editing the base stack or using
  host-side `vm shell` orchestration.
- The checked-in add-on stack passes strict stack validation and live
  acceptance with two new composed systems.
- All identity values are explained, deterministic, and collision-free.
- The guide accurately distinguishes owned, external, local-pair, and
  cross-host-paired networks.
- Bring-up and teardown ordering is explicit, and independently recreating the
  add-on leaves the base deployment healthy.
- The enrollment VM uses NICo REST, DHCP/PXE, agent status, and Core operator
  inventory without synthesizing controller state or programming dataplanes.
- The guide labels every unimplemented or simulated boundary and contains no
  aspirational command presented as currently supported.

## Risks

- Documentation can drift from the large identity matrix in the stack and
  enrollment inventory.
- A copied MAC, serial, name, or fabric IP can create misleading association
  failures far from the configuration error.
- Base and add-on teardown commands are structurally similar, making an
  ordering mistake easy without prominent warnings.
- The two-peer behavioral HBN topology may be mistaken for a general NICo
  fabric scaling model.
- A guide written before shared-reference semantics settle may need lifecycle
  updates after that feature lands.

## Unresolved decisions

- Whether the guide lives under `examples/nico-e2e/docs/` or beside a dedicated
  `examples/nico-e2e-pair/` runnable stack.
- Whether identity inventory is YAML, JSON, or generated normalized stack data.
- Whether the example adds exactly two systems or supports a generator with a
  constrained, reviewable output.
- Whether add-on enrollment uses a dedicated small image or a mode of the
  existing tower image.
- Whether the guide should wait for shared-network reference counting or
  document the current ordered teardown contract first.
