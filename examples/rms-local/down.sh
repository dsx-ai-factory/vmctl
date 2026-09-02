#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
VM_BIN=${VM_BIN:-vm}

VM_BIN="$VM_BIN" "$example_dir/unexport-networks.sh"
"$VM_BIN" stack down --force --remove-orphans -f "$example_dir/vm.yaml"
