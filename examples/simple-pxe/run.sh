#!/bin/sh
set -eu

vm image build -t library/ubuntu-26.04-amd64 library/roots/ubuntu-26.04-amd64 &&
  vm stack up --build -f examples/simple-pxe/vm.yaml &&
  vm shell workload -- true &&
  echo "four-VM PXE stack and installed workload verified"
