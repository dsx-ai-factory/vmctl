#!/bin/sh
set -eu

wait_for_guest() {
  machine=$1
  shift
  until vm shell "$machine" "$@" >/dev/null 2>&1; do
    sleep 2
  done
}

vm stack up --build -f examples/bmc-redfish/vm.yaml &&
  wait_for_guest bmc-pxe systemctl is-active --quiet bmc-pxe.service &&
  wait_for_guest bmc-pxe systemctl is-active --quiet dnsmasq.service &&
  wait_for_guest bmc-pxe curl -ksfu admin:redfish https://10.90.0.11/redfish/v1/Systems/1 &&
  wait_for_guest bmc-pxe curl -ksfu admin:redfish https://10.90.0.12/redfish/v1/Systems/1 &&
  ./examples/bmc-redfish/verify.sh
