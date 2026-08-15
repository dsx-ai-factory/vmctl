# Cross-node networks

`vm` can join one managed Ethernet network across two Linux hosts. The hosts
exchange a paste-safe pairing offer and response, establish a WireGuard
underlay, and carry the selected bridge traffic over VXLAN. Guests see an
ordinary flat L2 segment: DHCP, ARP, broadcast, and unicast do not require host
VLANs, guest-subnet routes, exported veth devices, or another host bridge.

The first implementation supports exactly two stack deployments per pair. It
is daemonless and does not contact or configure the peer automatically.

## Stack configuration

Both stacks declare the same segment UUID, VNI, UDP port, and MTU. Local
network names may differ.

```yaml
name: site-a

networks:
  fabric:
    mtu: 1300
    cross_node:
      segment: 9a8f5d98-7f87-4a75-9f67-dbe3113e2687
      vni: 7700
      port: 4789
```

`segment` must be a canonical UUID. VNI values must be unique within a stack
and fit VXLAN's 24-bit range. `port` defaults to `4789`. A cross-node network
cannot also be `external`. Pair acceptance fails before runtime changes when
the two manifests disagree.

The network MTU is the inner Ethernet MTU. It must leave room inside the
WireGuard MTU for VXLAN and IPv6 overhead; the current pair runtime rejects a
segment when `network MTU + 70` exceeds the WireGuard MTU.

## Pair two stacks

At least one host needs a numeric UDP endpoint reachable from the other. That
host creates the offer:

```sh
vm network pair offer \
  -f site-a.vm.yaml \
  --advertise 203.0.113.10:51820
```

The command prints a fingerprint and a single `vmp1o:` token containing public
pairing material. Move the token to the second host, verify the fingerprint
out of band, and accept it:

```sh
vm network pair accept \
  -f site-b.vm.yaml \
  --persistent-keepalive 25s \
  'vmp1o:...'
```

Acceptance prints a `vmp1r:` response token. Move that token back to the first
host and complete the exchange:

```sh
vm network pair complete -f site-a.vm.yaml 'vmp1r:...'
```

`--quiet` makes the token the only stdout record for clipboard or shell
capture. Non-interactive acceptance requires `--yes`; interactive acceptance
asks the operator to confirm the fingerprint. Tokens are base64url-encoded for
copying, not encrypted, and contain topology metadata and public keys but no
private keys.

The offerer's advertised endpoint has a fixed listen port. A responder without
its own `--advertise` endpoint configures WireGuard listen port zero, allowing
the kernel to choose a free local port. This avoids port allocation work and
still supports initiation and endpoint roaming toward the offerer. An explicitly
advertising responder binds the port in its advertised endpoint.

Use `vm network pair endpoints` to list local numeric endpoint candidates, or
pass `--advertise` to skip interactive selection. Private candidates require
routing or an operator-managed UDP port forward. The v1 workflow does not
provide STUN, hole punching, relay service, or DNS endpoint refresh.

## Privileged realization

Offer, accept, complete, decode, list, and inspect operate on local state as the
invoking user. Accept and complete try runtime reconciliation, but preserve the
completed exchange when host-network privilege is unavailable. Apply the
runtime explicitly on each host when prompted:

```sh
sudo vm --state-dir /path/to/state network pair reconcile PAIR_ID
```

Reconciliation creates an owned WireGuard interface in the host network
namespace and moves it into `vm`'s retained network namespace. It then creates
one owned VXLAN interface per shared segment and attaches it to that segment's
managed bridge. The encrypted WireGuard UDP socket retains ordinary host L3
routing while decrypted pair and VXLAN traffic remain beside the VM bridges.

When no VM is running, reconciliation retains a pair-owned namespace. Later VM
startup reuses it. If a VM becomes the active namespace first, `vm stack up`
warns with the exact reconcile command instead of elevating implicitly.

Pair runtime commands are local and idempotent:

```sh
vm network pair list
vm network pair inspect PAIR_ID
sudo vm network pair reconcile PAIR_ID
sudo vm network pair remove PAIR_ID
```

`remove` deletes only interfaces bearing the expected ownership aliases and
then removes local pair state. It never contacts the peer; removal is bilateral.
`vm stack down` refuses while its cross-node segments remain bound to a pair.

Inspection currently reports durable pair configuration and operation state.
Observed handshake age, traffic counters, learned endpoint, bridge membership,
FDB entries, and runtime drift remain planned work.

## Example and accepted topology

[`examples/cross-node-dhcp`](../examples/cross-node-dhcp) uses the same generic
image on both hosts. Stack environment selects either a DHCP-server role at
`10.88.0.1/24` or an unconfigured DHCP-client role. Build, lifecycle, pairing,
and guest verification all run through `vm`.

The accepted two-host test used no host VLAN, guest-subnet route, exported
network, or separate host bridge. The VM on host B acquired `10.88.0.144/24`
from the VM on host A, reached `10.88.0.1` over VXLAN-over-WireGuard, and
appeared in the server's dnsmasq lease table.

Useful guest-side checks are:

```sh
vm shell l2-dhcp-client -- ip -4 -o address show
vm shell l2-dhcp-client -- ping -c 3 10.88.0.1
vm shell l2-dhcp-server -- cat /var/lib/misc/dnsmasq.leases
```

See `TODO/stack-pairing.md` and `TODO/cross-node-l2-networks.md` for remaining
runtime observation, interruption, reboot, MTU, and teardown-hardening work.
