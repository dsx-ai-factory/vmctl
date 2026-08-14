# YAML stacks

`vm stack` is a finite, daemonless orchestration layer over the same image,
network, and machine state used by the imperative commands. A strict YAML file
describes builds, flat L2 networks, and ordered multi-NIC VMs.

```sh
vm stack validate -f path/to/vm.yaml
vm stack config -f path/to/vm.yaml
vm stack build -f path/to/vm.yaml
vm stack up -f path/to/vm.yaml
vm stack ps -f path/to/vm.yaml
vm stack stop -f path/to/vm.yaml
vm stack down -f path/to/vm.yaml
```

`-f` defaults to `vm.yaml`. Relative build directories resolve from the
directory containing that file, independent of the caller's current directory.
Each directory must contain `Image.pkr.hcl`. Unknown fields, duplicate YAML
keys, aliases/anchors, invalid
references, and dependency cycles are rejected before mutation. VM startup is
topologically ordered by `depends_on`, with alphabetical ordering among ready
peers.

Builds require `directory` and `tag`. A VM requires exactly one of
`build` or `image`; it may also set `profile`, `cpus`, `memory_mib`,
`allow_egress`, `wait_ready`, `ready_timeout`, `probes`, and `depends_on`.
Networking may use the legacy singular `network`, `ip`, and `mac` fields, or
an ordered `networks` collection:

```yaml
networks:
  - network: dataplane
    ip: 10.91.0.1/24
  - network: admin
    ip: 10.90.0.1/24
```

The two forms cannot be combined. Attachment order is guest NIC order, and a
network may occur only once per VM. `probes` uses the structured override model documented in
[health-probes.md](health-probes.md); an SSH readiness probe may set `reboots` to require a
specific number of availability transitions before dependent VMs start.
Networks accept `mtu`, or `external: true` with the canonical `name` of an
existing network.

`stack up` builds missing images, creates missing owned networks, and creates
or starts machines. Repeating an unchanged `up` does not rebuild or replace
resources. A conflicting resource or a changed immutable definition fails
with instructions to run `down`; convergence never silently replaces a disk.
`stack down` stops and deletes only resources carrying the selected stack's
ownership marker. Images are retained. Imperative lifecycle and shell commands
work on stack VMs, while imperative destruction of owned machines or networks
is rejected so cleanup stays stack-scoped.

The checked-in [simple PXE stack](../examples/simple-pxe/vm.yaml) and
[BMC/Redfish stack](../examples/bmc-redfish/vm.yaml) are executable examples.
Point-to-point networks, storage, BMC bindings, secret inputs, source-spanned
diagnostics, and automatic update/recreate reconciliation are separate planned
features in `TODO/`.
