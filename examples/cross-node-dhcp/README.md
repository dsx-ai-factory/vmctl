# Cross-node DHCP acceptance

This two-host acceptance proves that a DHCP broadcast from a VM on site B is
served by the only DHCP server, a VM on site A, across VXLAN over the managed
WireGuard pair. Both hosts build the same `node` image through `vm`; stack
environment selects the server or client role at boot.

Neither stack exports its network to the host. The host underlay only needs
routed UDP reachability for the WireGuard endpoint; the guest subnet and flat
Ethernet segment exist exclusively inside the retained `vm` namespaces.

After `stack up` on each host, pair the two ordinary `fabric` networks by name:

```sh
# host A
vm network pair offer --advertise HOST_A_IP:51820 fabric

# host B
vm network pair accept --persistent-keepalive 25s fabric 'vmp2o:...'

# host A
vm network pair complete fabric 'vmp2r:...'
```

Follow the emitted reconcile hint on both hosts, then run the guest-side DHCP
and ping checks in [`docs/cross-node-networks.md`](../../docs/cross-node-networks.md).
