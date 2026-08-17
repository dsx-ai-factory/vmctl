# Getting started with `vm`

This guide creates a small private lab, opens a shell in an Ubuntu VM, and
exercises its lifecycle. The finished lab has this shape:

```text
host network
    |
    | host-provided egress
    |
network VM (DHCP, DNS, NAT; 10.78.0.1)
    |
    | lab (private flat L2 network)
    |
ubuntu VM (address from DHCP)
```

The `lab` network carries Ethernet frames only. `vm` does not implicitly add
DHCP, routing, DNS, or NAT to a managed network; the `network` VM provides those
services like an appliance on a physical lab network.

## 1. Prepare the host

The runtime requires Linux with KVM and vhost-vsock. The checked-in host setup
supports Debian and Ubuntu, and building `vm` requires `just` and Go 1.25 or
newer.

From the repository root, install the host dependencies and build `vm`:

```sh
just install-host
```

On Ubuntu 24.04 and newer, authorize the checkout-local executable's use of
unprivileged namespaces, then check the host:

```sh
just setup-dev
build/bin/vm --state-dir .state doctor
```

On another supported Linux host, run the `doctor` command directly after the
host installation.

`doctor` should report all required checks as `ok`. The commands below use the
repository-built binary and keep this checkout's state in `.state/`. Define a
short shell function for the rest of this guide:

```sh
vm() { build/bin/vm --state-dir .state "$@"; }
```

This function lasts only for the current shell and makes commands such as
`vm start` use the checkout-local executable and state.

## 2. Read the first stack

The runnable first stack is
[`examples/getting-started/stack.yaml`](examples/getting-started/stack.yaml):

```yaml
name: getting-started

images:
  getting-started/network:
    build: ../kubernetes-3-node/gateway
  getting-started/ubuntu:
    build: ../cross-node-dhcp/node

networks:
  lab: {}

vms:
  network:
    image: getting-started/network
    nics:
      - network: lab
        ip: 10.78.0.1/24
    allow_egress: true
    wait_ready: true
    ready_timeout: 10m

  ubuntu:
    image: getting-started/ubuntu
    nics:
      - network: lab
    env:
      DHCP_ROLE: client
    probes:
      readiness:
        provider: cloud-init
        success_marker: VM-CROSS-NODE-DHCP/1 READY client
        failure_marker: VM-CROSS-NODE-DHCP/1 ERROR
    wait_ready: true
    ready_timeout: 10m
    depends_on: [network]
```

The image build paths are relative to `stack.yaml`. This first stack reuses two
small Ubuntu-based image definitions from the existing examples: a DHCP/NAT
gateway and a DHCP client. `allow_egress` gives only the gateway a second,
host-provided egress NIC. `depends_on` starts the gateway before the Ubuntu
client, and the client's readiness marker confirms that DHCP completed.

Validate the file without creating anything:

```sh
vm stack validate -f examples/getting-started/stack.yaml
```

To see defaults and compatibility fields in their normalized form, run:

```sh
vm stack config -f examples/getting-started/stack.yaml
```

## 3. Build and start the stack

Bring up the stack:

```sh
vm stack up -f examples/getting-started/stack.yaml
```

On the first run, `stack up` builds the missing images before creating the
network and VMs. It downloads the pinned Ubuntu cloud image, so it can take
several minutes. Later runs reuse the versioned images and existing machines.

Inspect the result:

```sh
vm stack ps -f examples/getting-started/stack.yaml
vm network inspect lab
vm list
```

Open an interactive shell:

```sh
vm shell ubuntu
```

Or run individual checks without opening an interactive shell:

```sh
vm shell ubuntu -- ip -4 -o address show
vm shell ubuntu -- ip route
vm shell ubuntu -- ping -c 3 10.78.0.1
vm shell ubuntu -- getent ahostsv4 cloud-images.ubuntu.com
```

The Ubuntu VM should have an address between `10.78.0.100` and
`10.78.0.199`, a default route through `10.78.0.1`, and DNS through the
gateway.

## 4. Open a VM-hosted web page from the host

Port publishing maps a TCP port on host loopback to a port in a running VM.
The `network` VM already has the required `allow_egress: true` setting, so it
can host a small page for this example. Create the page and start a temporary
Python web server inside that VM:

```sh
vm shell network -- sh -c \
  'mkdir -p /tmp/getting-started-web && printf "%s\n" "Hello from the VM" > /tmp/getting-started-web/index.html'
vm shell network -- sudo systemd-run \
  --unit=getting-started-web \
  --property=WorkingDirectory=/tmp/getting-started-web \
  -- python3 -m http.server 8080
```

Publish guest port `8080` as port `8080` on the host, then verify the page:

```sh
vm publish 8080:network:8080
vm publish list network
curl http://127.0.0.1:8080/
```

You can also open <http://127.0.0.1:8080/> in a browser on the host. The
listener is bound to host loopback, so it is not exposed to other computers.
The service in the guest must listen on a wildcard address or the VM's egress
interface; Python's server does so by default.

Publishing uses the target VM's QEMU egress NIC, independently of the private
`lab` network. A target VM must therefore have `allow_egress: true`, and only
TCP ports are supported. The publication is retained when the VM stops and is
restored when it starts again. Remove it explicitly when it is no longer
needed:

```sh
vm unpublish 8080/tcp
```

For a declarative stack configuration and an nginx example, see
[`docs/port-publishing.md`](docs/port-publishing.md) and
[`examples/port-publish`](examples/port-publish).

## 5. Start and stop a machine

Stack machines also support the ordinary per-machine lifecycle commands. Stop
only the Ubuntu VM, inspect its state, and start it again:

```sh
vm stop ubuntu
vm list
vm start ubuntu
vm shell ubuntu -- uptime
```

`vm stop` preserves the machine definition and writable disk. `vm start`
restarts that same machine; it does not create a replacement.

To stop or restart every machine in the stack instead:

```sh
vm stack stop -f examples/getting-started/stack.yaml
vm stack up -f examples/getting-started/stack.yaml
```

## 6. Create a network

The `networks` entry in `stack.yaml` is the declarative way to create `lab`.
`stack up` owns that network and `stack down` removes it. Do not create `lab`
imperatively first: a stack will not adopt an existing unmanaged network.

You can also create an independent network directly:

```sh
vm network create sandbox
vm network inspect sandbox
vm network list
```

Creating a network saves its identity and MTU. Its bridge is realized in the
private `vm` network namespace when a running machine uses it. An empty
imperative network can be removed with:

```sh
vm network destroy sandbox
```

## 7. Join another VM to the same network

Every VM whose `nics` list names `lab` joins the same Ethernet segment. To add
a second Ubuntu node, add this sibling under `vms` in the getting-started
stack:

```yaml
  ubuntu-2:
    image: getting-started/ubuntu
    nics:
      - network: lab
    env:
      DHCP_ROLE: client
    probes:
      readiness:
        provider: cloud-init
        success_marker: VM-CROSS-NODE-DHCP/1 READY client
        failure_marker: VM-CROSS-NODE-DHCP/1 ERROR
    wait_ready: true
    ready_timeout: 10m
    depends_on: [network]
```

Run `stack validate`, then repeat `stack up`. The new VM joins the existing
`lab` network and receives another lease from the same gateway. No host bridge,
guest-subnet route, or second NAT configuration is needed.

## 8. Join a network across two hosts

`vm` can extend one stack network across exactly two Linux hosts using a
WireGuard pair and VXLAN. Both stack files must declare the same cross-node
segment UUID, VNI, UDP port, and MTU. At least one host must advertise a
numeric UDP endpoint reachable from the other.

The smallest checked-in manifest for this workflow is
[`examples/stack-pairing/vm.yaml`](examples/stack-pairing/vm.yaml). First run
the network-only stack on both hosts so each has its local `fabric` network:

```sh
vm stack up -f examples/stack-pairing/vm.yaml
```

On host A, create an offer. Replace the documentation address with host A's
reachable address:

```sh
vm network pair offer \
  -f examples/stack-pairing/vm.yaml \
  --advertise 192.0.2.10:51820
```

Copy the printed `vmp1o:` token to host B. Verify the displayed fingerprint
out of band, then accept it:

```sh
vm network pair accept \
  -f examples/stack-pairing/vm.yaml \
  --persistent-keepalive 25s \
  'vmp1o:...'
```

Copy host B's `vmp1r:` response to host A and complete the exchange:

```sh
vm network pair complete \
  -f examples/stack-pairing/vm.yaml \
  'vmp1r:...'
```

Accept and complete save the pair even when the current process cannot apply
the privileged host-network changes. Follow the emitted hint on each host to
reconcile the pair. Use absolute paths with `sudo` so it opens the same binary
and state directory, for example:

```sh
sudo /absolute/path/to/vm/build/bin/vm \
  --state-dir /absolute/path/to/vm/.state \
  network pair reconcile PAIR_ID
```

The two `fabric` networks are now one flat L2 segment. Inspect the durable pair
with `vm network pair list` and `vm network pair inspect PAIR_ID`. For a full
two-host DHCP proof, continue with
[`examples/cross-node-dhcp`](examples/cross-node-dhcp) and read
[`docs/cross-node-networks.md`](docs/cross-node-networks.md) for endpoint,
privilege, MTU, and cleanup details.

## 9. Remove the first stack

Remove the getting-started machines and its owned `lab` network while keeping
the built image versions for later use:

```sh
vm stack down -f examples/getting-started/stack.yaml
```

If a disposable VM will not stop gracefully, add `--force` to `stack down`.
Image versions remain visible through `vm image list` and can be managed
separately.
