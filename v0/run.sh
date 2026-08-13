#!/bin/sh
set -eu

vm build -t v0/nat-gateway -f v0/NatGateway.pkr.hcl v0
vm build -t v0/pxe-server -f v0/PXEServer.pkr.hcl v0
vm build -t v0/dhcp-server -f v0/DHCPServer.pkr.hcl v0
vm build -t v0/workload -f v0/Workload.pkr.hcl v0

vm run --name nat-gateway --ip 10.77.0.1/24 --allow-egress --wait-ready v0/nat-gateway
vm run --name pxe-server --ip 10.77.0.2/24 --wait-ready v0/pxe-server
vm run --name dhcp-server --ip 10.77.0.3/24 --wait-ready v0/dhcp-server
vm run --name workload --wait-ready v0/workload
