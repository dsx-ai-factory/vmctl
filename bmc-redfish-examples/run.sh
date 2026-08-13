#!/bin/sh
set -eu

wait_for_guest() {
  machine=$1
  shift
  until vm shell "$machine" "$@" >/dev/null 2>&1; do
    sleep 2
  done
}

vm build -t bmc-redfish/pxe-server -f bmc-redfish-examples/PXEServer.pkr.hcl bmc-redfish-examples
vm build -t bmc-redfish/bmc -f bmc-redfish-examples/BMC.pkr.hcl bmc-redfish-examples
vm build -t bmc-redfish/node -f v0/Workload.pkr.hcl v0

vm network create bmc-redfish

vm run --name bmc-pxe --network bmc-redfish --mac 02:00:00:00:00:02 --wait-ready bmc-redfish/pxe-server
wait_for_guest bmc-pxe systemctl is-active --quiet bmc-pxe.service
wait_for_guest bmc-pxe systemctl is-active --quiet dnsmasq.service

vm run --name bmc-bmc-1 --network bmc-redfish --mac 02:00:00:00:00:11 --wait-ready bmc-redfish/bmc
vm run --name bmc-bmc-2 --network bmc-redfish --mac 02:00:00:00:00:12 --wait-ready bmc-redfish/bmc
wait_for_guest bmc-pxe curl -ksfu admin:redfish https://10.90.0.11/redfish/v1/Systems/1
wait_for_guest bmc-pxe curl -ksfu admin:redfish https://10.90.0.12/redfish/v1/Systems/1

vm run --name bmc-node-1 --network bmc-redfish --mac 02:00:00:00:00:21 --allow-egress bmc-redfish/node
vm run --name bmc-node-2 --network bmc-redfish --mac 02:00:00:00:00:22 --allow-egress bmc-redfish/node
