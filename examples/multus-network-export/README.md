# Attach a Multus pod to a VM network

This example uses Multus' stock `host-device` plugin. It does not install a
custom `vm` CNI binary.

Start a stack that uses the selected network, publish its host veth, and read
the stable interface name:

```sh
vm stack up -f ../simple-pxe/vm.yaml
sudo vm network export --format json default > /tmp/vm-default-export.json
export VM_EXPORT_INTERFACE="$(jq -r .host_interface /tmp/vm-default-export.json)"
envsubst < host-device.nad.yaml.in | kubectl apply -f -
kubectl apply -f pod.yaml
```

The pod retains its primary `eth0`; Multus moves the export into the pod as
`net1`. The pod must be scheduled on the node where `vm` and the exported
interface run. The direct export can serve only this pod until it is deleted
and the host-device plugin returns the interface.

After deleting the pod, withdraw host access without changing the VM bridge:

```sh
kubectl delete -f pod.yaml
sudo vm network unexport default
```

The image is intentionally a simple diagnostic workload. Supplying DHCP, PXE,
DNS, or routing service configuration is consumer-specific.
