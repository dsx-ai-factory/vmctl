# Dual-plane networking

This example launches two VMs with ordered `admin` and `dataplane` NICs. Each
attachment has an explicit stable MAC so the shared image can match interfaces
reliably and apply the corresponding static address. The dataplane uses MTU
1400 to demonstrate an underlay that leaves room for an overlay header.

Build the repository-local binary and run the stack with repository-local
state:

```sh
just build
./examples/dual-plane/run.sh
```

The verification checks both named guest interfaces, sends traffic over each
plane explicitly, and confirms their different MTUs. Neither managed network
provides DHCP, routing, DNS, NAT, or host-LAN access.

Remove the example with:

```sh
build/bin/vm --state-dir .state stack down -force \
  -f examples/dual-plane/vm.yaml
```
