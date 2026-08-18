# DPU discovery and host association

Each DPU guest runs the pinned real `forge-dpu-agent` with
`is-fake-dpu=false`. Site Explorer first creates each DPU interface from the
BMC's real DHCP and Redfish observations. Each DPU also has an admin NIC whose
MAC matches the Redfish-discovered DPU `oob_net0` interface. This is distinct
from the base/factory MAC representing the DPU's host-facing PF. The gateway
relays the admin NIC's DHCP request to NICo. From its Core-owned
`10.124.0.0/24` address, the DPU
fetches NICo PXE cloud-init and the bootstrap CA; the generated configuration
contains the matching interface UUID. The agent then self-registers through
Core's `DiscoverMachine` flow, Core authenticates the request source against
that interface, verifies the hardware report, and returns the machine
certificate. `allow_insecure_discovery` remains disabled.

After enrollment, the production agent resolves `carbide-api.forge`,
`carbide-pxe.forge`, and `carbide-ntp.forge`. The tower deploys NICo's Unbound
subchart on the DNS VIP advertised by DHCP and verifies those records before it
waits for agent activation. Missing compatibility DNS is therefore a failed
control-plane deployment, not an agent restart loop discovered later.

The containerized agent also expects its production init container to copy the
DPU host's resolver addresses into the shared `/data/nameservers` file. The VM
DPU platform boundary derives that file from `admin0`'s DHCP-provided resolver
state before starting the unmodified main agent container. Tower does not seed
or repair it.

Tower learns each enrolled DPU's opaque NICo machine ID from the machine
certificate's SPIFFE SAN. It treats the final `/machine/<id>` path segment as
an opaque lowercase identifier; NICo IDs such as `fm100...` are not UUIDs.

The NVUE simulation reports its build as `HBN 3.2.0`, preserving NVUE's
production `HBN <version>` response contract. The real agent uses that value to
select representor naming and enforce its minimum supported HBN version.

The tower declares Expected Machines through NICo REST and never supplies a DPU
interface UUID or reads Core's bootstrap CA. The PXE VIP preserves source
addresses, allowing Core to match each request to the interface Site Explorer
learned from BMC DHCP and Redfish observations.

Before scout runs, NICo's general REST machine inventory intentionally omits
predicted hosts and Expected Machine responses do not expose their machine
links. Core's authenticated `/admin/machine.json` operator endpoint does include
them. Tower reads the generated Basic credential from its Kubernetes Secret,
calls that supported HTTPS endpoint, and verifies the complete association: the
host has the expected BMC MAC and IP and names the enrolled DPU ID, while that
DPU names the same host and reports the agent's discovered product serial. Site
Explorer, not tower, creates the machines and both directions of the link.

Site Explorer requires a site-wide BMC credential plus non-empty site-default
host and DPU UEFI credentials before it will scan any Redfish endpoint. The
tower supplies them through the upstream prerequisite chart's Vault KV seed
configuration before Core starts. This ordering matters because the BMC guests
can obtain DHCP leases during cluster bootstrap; creating the credential later
would discard those fresh discovery candidates before Site Explorer could use
them. The BMC password is derived from the disposable DPU bootstrap token and
the UEFI passwords are lab literals. They are not production credentials, and
the mock BMC does not validate the UEFI values.

The lab's Kea lease is 60 seconds, with renewal at 30 seconds and broadcast
rebinding at 45 seconds. Site registration and Expected Machine declaration can
finish after the initial lease, so these short lab timers let the real BMC DHCP
clients produce a fresh discovery event. Tower does not restart guest
networking or create machine/interface records as a substitute.

NICo models the physical `10.121.0.0/24` OOB subnet as an `underlay` network
segment. Site Explorer intentionally excludes `admin` segments from Redfish
scans; that segment represents the managed host OS network instead. The
`10.124.0.0/24` admin segment is separate from OOB and is used by the DPU
operating-system NICs for DHCP/PXE and source-address-authenticated discovery.

The Generic AMI host BMC intentionally sends no DHCP vendor class, matching
NICo's hardware profile. Each DPU BMC sends option 60 as `NVIDIA/BF/BMC`, which
is the production NICo identifier for a BlueField BMC DHCP requester.
The BMC guest disk is 8 GiB so Podman can unpack the pinned NICo `bmc-mock`
runtime alongside the base operating system.

The DPU adapter exposes PXE bootstrap state, service state, restart counters,
and filtered agent logs while enrollment is incomplete. Its hardware cache
contains the complete DiscoveryInfo shape expected by the upstream agent.

The PXE cloud-init identity path is real. The base deployment deliberately does
not fake PXE OS installation, host scout, or the transition to `Ready`; those
are external prerequisites of the separate tower-operated VPC acceptance
stage.
