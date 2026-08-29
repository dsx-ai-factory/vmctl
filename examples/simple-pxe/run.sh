#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

vm image build -t library/ubuntu-26.04-amd64 \
  library/roots/ubuntu-26.04-amd64/build &&
  vm stack up --build -f examples/simple-pxe/vm.yaml &&
  vm shell workload -- true &&
  echo "four-VM PXE stack and installed workload verified"
