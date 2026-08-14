#!/bin/sh
set -eu

vm stack up -f examples/simple-pxe/vm.yaml &&
  vm shell workload -- true &&
  echo "four-VM PXE stack and installed workload verified"
