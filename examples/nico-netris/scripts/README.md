# Ordered demo setup

Run these scripts on the VM host from the checkout that built the lab. They use
installed `vm` and verify it matches the running user daemon. No Spark hostname,
checkout location, credentials or controller-assigned IDs are embedded. Each
script accepts `--help`; VM names default to the root example topology.

Start with the deployed, enrolled lab from `run-demo.py`. These are explicit
runtime setup operations; they do not rebuild images, launch or remove VMs.
Run each step separately and retain its output with the demo logs:

```sh
python3 examples/nico-netris/scripts/00_recursive_dns.py
python3 examples/nico-netris/scripts/00_service_uplink.py
python3 examples/nico-netris/scripts/00_dpu_image_cache.py
python3 examples/nico-netris/scripts/01_register_storage.py
python3 examples/nico-netris/scripts/02_prepare_storage.py
python3 examples/nico-netris/scripts/02_boot_fabric.py
python3 examples/nico-netris/scripts/02_evpn_gateway.py
python3 examples/nico-netris/scripts/02_admin_routes.py
python3 examples/nico-netris/scripts/02_netboot_hosts.py
python3 examples/nico-netris/scripts/02_tenant_plan.py /path/to/tenant-plan.json
python3 examples/nico-netris/scripts/02_tenant_routes.py /path/to/tenant-plan.json
python3 examples/nico-netris/scripts/03_tenant_allocations.py /path/to/tenant-plan.json
```

| Step | Changes | Rerun behavior |
| --- | --- | --- |
| `00_service_uplink.py` | Discovers ToR1 ASN, MetalLB pools and controller hostname; reconciles the filtered Netris external peer, MetalLB resources and persistent `10.125.0.2/30` fabric address. | Reuses matching owned peer; rejects conflicting peer/network configuration. BGP forwarding still needs qualification. |
| `01_register_storage.py` | Creates the storage server, links `eth1` to ToR2 `swp2`/`Ethernet2`, and creates the `nico-netris-nfs` Server Cluster template. | Existing inventory stops the normal run. Inspect and clean up a failed step before rerunning; do not adopt partial state with `--resume`. |
| `02_prepare_storage.py` | Formats blank `/dev/vdb` as ext4, applies the maintained storage network helper, invokes image-owned `vm-nfs-configure`, and provisions the qualification directory. | Reuses only an ext4 volume labeled `nico-netris-nfs`; never reformats an initialized disk. |
| `03_tenant_allocations.py` | Calls the existing tenant flow: two VPCs, allocations, route policy, instances, storage attachment and NFS isolation checks. | Existing names/allocations stop the maintained flow; failures retain resources for inspection. |

**Step 02 formats the root topology's blank 32 GiB data disk.** It rejects
partitions, other filesystem types, unknown signatures, or unrelated mounts.
It assigns `198.18.250.10/24` via storage MAC `52:54:00:6e:01:01`, gateway
`198.18.250.1`, MTU 9000, and exports `/srv/nfs/vpc` to `10.123.0.0/24`.
The `qualification` directory uses UID/GID 1000 and mode 0770. These defaults
match `vm.yaml`; they are not intended for arbitrary storage VMs.

Before step 03, follow [the tenant prerequisites and plan format](../tenant-flow.md#prerequisites-and-invocation):
both machines must be Ready. The tenant script grows the NICo VNI pool for each
VNI read back from the newly created Netris VPC, through a temporary authenticated
admin Job; it removes that Job and its temporary credentials afterward.
The boot-fabric script waits for both HBN containers, discovers their ASNs and
the ToR service VNI, writes the example-owned NVUE boot-policy snippet, and waits
for all four DPU BGP links plus route-target policy. The admin-routes script discovers both host /32 addresses from HBN, persists their controller return routes through the fabric, and verifies the selected routes. Run it before host netboot. Use live IDs in the plan. Steps 00–02 do not create tenant
allocations and their completion is not an end-to-end pass.

Only temporary Netris GET failures (502/503/504) are retried, bounded by five
minutes. Writes are never blindly retried. Authentication remains in the existing
guest API helper. The recursive DNS step applies the maintained startup fix on retained images, forwarding Unbound through cluster DNS. It restarts Unbound only when its forwarder changes. New controller builds include the same fix.

The DPU cache step requires host `skopeo`, discovered DPU workloads, and an unused
loopback port (23200 by default). It temporarily publishes the controller registry,
copies the public images referenced by DPU workloads plus the sandbox image,
and configures mirrors on both DPUs. It removes its port publication afterward.
Reruns reuse registry blobs. This is runtime cache population, not an image rebuild.

The shared standalone Postgres limits (2 CPUs / 1 GiB), ten-second readiness and
liveness timeouts, and startup probe are configured in the Kustomize source during
the control-plane image build, before NICo's setup applies it. This database has
no Helm chart values. Rebuild the control-plane parent and its descendant images
to include changes; no database patch is applied by startup or these scripts.

The host netboot step waits for both DPU DHCP services, then sets and verifies a one-time `Once/Pxe/UEFI` Redfish boot override before
requesting `ForceRestart` for compute VMs whose latest serial output ends at the UEFI shell. It leaves hosts
that are booting or running alone. Run it after the fabric step succeeds.

The ARM switch image includes the NICo EVPN gateway reconciler and a five-second
systemd timer. It discovers remote admin and tenant VNIs and imports service
return routes through matching Linux forwarding contexts, preserving tenant-specific
route targets. `02_evpn_gateway.py` installs the same files on existing ARM ToRs
without rebuilding. A switch without the service VRF waits without changing routes.
Run this step after `02_boot_fabric.py` and before retrying host boot. The gateway
uses the switch's BGP identity and service bridge router MAC; it does not hardcode
the DPU VNI. Ambiguous overlapping prefixes are rejected before changes.
The service VRF exports only service VIPs, preventing learned host routes from
being advertised back under the service VNI. The reconciler disables reverse-path
filtering on the shared service VRF path and the global override so Linux permits
the intentional cross-VRF return path; other interfaces retain their own settings.

`02_tenant_plan.py` waits for both expected chassis serials to become Ready and
unallocated, then reads the current site, tenant, OS, provider IP block and ToR2
ASN. It writes the runtime plan without credentials and refuses to overwrite a
different existing plan. Both VPCs use the current demo tenant, testing network
isolation rather than cross-customer API authorization.

`02_tenant_routes.py` reads the plan's provider IP blocks and persists controller
return routes through the fabric gateway. It verifies the selected route and
rejects conflicting saved configuration. The allocation script invokes this
same helper before creating resources, so tenant PXE and API replies do not use
the controller's management default route.

For an explicitly requested clean rollout, run:

```sh
python3 examples/nico-netris/scripts/fresh_rollout.py \
  --arm-payload /absolute/path/to/prepared-payload \
  --license-from-vm nico-netris-demo-netris
```

This deletes the existing demo stack and NFS data volume after building the ToR
image through the normal cache. It deploys fresh VMs, runs all ordered steps,
and retains the new lab on success or failure. It uses the image-installed EVPN
gateway, without a live switch patch. The optional license source is read into
process memory before teardown; the license is neither printed nor saved by the
driver. Alternatively export `NETRIS_LICENSE_KEY`. Each run generates a new plan;
no prior tenant state is resumed.
