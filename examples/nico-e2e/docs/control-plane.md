# Control-plane bring-up

Requirements: Linux/KVM, QEMU, Packer 1.14+, at least 40 GiB RAM, and enough
disk for three sparse controller disks.

```sh
just build
export NICO_E2E_TOWER_TOKEN="$(openssl rand -hex 32)"
export NICO_E2E_DPU_TOKEN="$(openssl rand -hex 32)"
./examples/nico-e2e/run-control-plane.sh
```

`run-control-plane.sh` builds and starts the declarative stack through `vm`.
Guest first-boot services form K3s; no host-side guest shell orchestration is
part of the workflow.

NICo DHCP advertises live lab services: an Unbound resolver at `10.121.0.161`,
NTP at `10.121.0.162`, and PXE at `10.121.0.163`. Unbound serves the
production compatibility records under `.forge` that the real DPU agent
requires after enrollment. NICo's authoritative DNS remains available inside
the cluster. The lab-only 60-second lease
(30-second renewal, 45-second rebinding) ensures BMC DHCP discovery is refreshed
after asynchronous site registration. Tower requires Kea to remain Ready
without restarting before BMC discovery can proceed. The base deployment
consumes PXE cloud-init and its bootstrap CA for DPU-agent identity. PXE
operating-system artifacts and host scout are prerequisites of the separate
VPC lifecycle stage, not part of control-plane bring-up.

In NICo's site model, `10.121.0.0/24` is an underlay OOB segment so Site
Explorer can scan its Redfish endpoints. The separate `10.124.0.0/24` admin
network is attached to the gateway and both DPU guests. The gateway relays its
DHCP requests to NICo, and each DPU uses its assigned address to fetch
source-bound PXE cloud-init and authenticate `DiscoverMachine`. Controllers
route replies for that admin subnet back through the gateway's OOB address so
PXE preserves the DPU source end to end.

Verify independently with:

```sh
./examples/nico-e2e/verify-control-plane.sh
```

All persistent state is kept in `.state/`.
