# Modeled VF OVSDB adapter

The native SFC controller inserts VF interfaces with `type=dpdk`. Our kernel
veth representors require `type=system` on userspace OVS. This Go shim changes
that single field on `Open_vSwitch` / `Interface` insertions only when the
current kernel link is a veth with canonical `pf[01]vf[0..127]` naming and a
matching `nico-vf-link:dpu:WIRE:PF:VF` ownership alias. It reads netlink, not
the modeled sysfs view. Missing or foreign hardware is left to native OVS;
identity lookup failures terminate the request, never fabricate success.

All other transactions, UUID updates, deletes, options, MTU requests, RPC IDs,
native errors and monitor notifications remain native. The shim creates no
ports of its own, caches no ownership and runs no reconciliation loop. This
allows SFC's normal stale cleanup and subsequent recreation to work. The
existing CNI adapter cannot cover this path: SFC talks to libovsdb directly.

## OS-owned deployment

The example DPU image installs this binary and
`dpu/nico-local-ovsdb-proxy.service`. `prepare.sh` builds the ARM64 binary.
The service exposes a private socket directory; it never replaces the host's
OVSDB socket. A service-local read-only bind exposes native OVS at the same
path used by the SFC chart. The [hardware chart](../dpu-hardware-chart/README.md)
mounts these two directories into the **unchanged native SFC container**.
Its OpenFlow socket is a pathname symlink directly to native OVS, not another
protocol proxy. `RuntimeDirectoryPreserve=yes` keeps the bind-mounted directory
valid when the service restarts; no Unix-socket-file `subPath` mount is used.

For a retained DPU, installing the exact binary/unit and selecting the new
chart between tests is an experiment, not proof that the BFB contains the
fix. Rebuild the DPU OS and explicitly refresh dependent artifacts before a
fresh unassisted run. Do not put binary downloads or port repair commands in
test preparation to compensate for an old OS image.

## Checks

```sh
go test -buildvcs=false -race ./examples/nico-local-dpf/src/ovsdb-proxy
```

Run `tests/ovsdb-proxy/guest.sh PATH_TO_ARM_BINARY` as root in a lab DPU guest.
It creates a private network namespace and native userspace OVS instance,
proves the original DPDK request fails without translation, then checks valid
port creation/deletion/recreation, adapter crash, native DB restart, direct
OpenFlow and rejection of foreign VF ownership. Its own processes and
namespace are removed, while logs remain. It never edits the deployed OVS
database. This is hardware-adapter validation, **not** an upstream HBN pass.
