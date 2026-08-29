#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

just library-local-build ubuntu-26.04-amd64 &&
  just library-local-build nat &&
  just library-local-build pxe &&
  just library-local-build dhcp &&
  vm stack up --build -f examples/simple-pxe/vm.yaml &&
  vm shell workload -- true &&
  echo "four-VM PXE stack and installed workload verified"
