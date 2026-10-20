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
python3 examples/nico-netris/scripts/02_netboot_hosts.py
python3 examples/nico-netris/scripts/03_tenant_allocations.py /path/to/tenant-plan.json
```

| Step | Changes | Rerun behavior |
| --- | --- | --- |
| `00_service_uplink.py` | Discovers ToR1 ASN, MetalLB pools and controller hostname; reconciles the filtered Netris external peer, MetalLB resources and persistent `10.125.0.2/30` fabric address. | Reuses matching owned peer; rejects conflicting peer/network configuration. BGP forwarding still needs qualification. |
| `01_register_storage.py` | Creates the storage server, links `eth1` to ToR2 `swp2`/`Ethernet2`, and creates the `nico-netris-nfs` Server Cluster template. | Use `--resume` on a retained lab to verify and reuse matching demo-owned inventory and fill missing resources. Conflicting ownership, template contents or physical links stop the run. |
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
for all four DPU BGP links plus route-target policy. Controller return routes for discovered compute admin addresses still need to be configured. Use live IDs in the plan. Steps 00–02 do not create tenant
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

The host netboot step waits for both DPU DHCP services, then force-restarts only
compute VMs whose latest serial output ends at the UEFI shell. It leaves hosts
that are booting or running alone. Run it after the fabric step succeeds.
