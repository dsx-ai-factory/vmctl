# Tower deployment

The tower waits for exactly three Ready Kubernetes nodes, applies lab-only
Vault/Postgres values, and invokes the pinned upstream NICo prerequisite and
Core setup from inside the tower VM.

The stack supplies disposable tower and DPU bootstrap tokens through
`valueFrom.env`. They are lab credentials stored as VM configuration, not a
production secret-management solution.

Run after control-plane bring-up:

```sh
./examples/nico-e2e/deploy-nico.sh
```

Tower health reports its current stage and last output. Setup failures include
non-ready workloads, warning events, and bounded pod logs. The local deployment
copy also bounds the upstream `nico-roots` External Secrets hook so a missing
secret becomes an actionable failure rather than an unbounded Helm wait.
It waits for the REST Postgres entrypoint to finish initialization before the
Keycloak reconciliation script issues SQL, avoiding a race with the chart's
database initialization script.

The tower also deploys NICo's recommended Unbound compatibility resolver,
waits for both DNS transports on the DHCP-advertised VIP, and resolves the
required `.forge` API, PXE, and NTP records before DPU enrollment begins. The
PXE load balancer preserves each DPU guest's source address so Core can resolve
the BMC-discovered interface that owns a bootstrap request.

Before Core starts, the tower seeds the disposable site-wide BMC credential and
site-default UEFI credentials through the prerequisite chart's Vault KV values.
That lets Site Explorer consume BMC DHCP discoveries emitted during bootstrap,
instead of waiting until REST setup has already made those candidates stale.

Tower does not send interface UUIDs or CA material to the agents. It observes
the DPU status endpoints while each guest completes NICo DHCP, PXE cloud-init,
and `DiscoverMachine` itself. The ordinary REST inventory intentionally omits
pre-scout predicted hosts, so tower verifies Site Explorer's bidirectional
host/DPU relationships through Core's authenticated operator machine endpoint.
It reads the generated Basic credential from the Kubernetes Secret inside the
cluster and never exports that credential to the host.

The host observes tower health and published APIs only. It does not run Helm,
edit NICo state, or use `vm shell`.

This base workflow ends after enrollment and host/DPU association. It does not
automatically advance hosts through PXE/scout or run the separately accepted
VPC create/delete/recreate stage.
