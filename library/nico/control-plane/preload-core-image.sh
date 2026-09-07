#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

[ "$#" -eq 3 ] || {
  echo "usage: $0 REGISTRY IMAGE_TAG ARCHITECTURE" >&2
  exit 2
}

registry=$1
image_tag=$2
architecture=$3
microk8s=${VM_NICO_MICROK8S_COMMAND:-/snap/bin/microk8s}

case "$architecture" in
  amd64|arm64) ;;
  *)
    echo "unsupported NICo core image architecture: $architecture" >&2
    exit 2
    ;;
esac

# Pull the large shared NICo image before DPF and the prerequisite charts make
# the single-node control plane busy. A direct containerd pull is independent
# of kubelite, so its layer extraction survives a kubelite restart caused by
# temporary virtual-disk pressure.
"$microk8s" ctr images pull \
  --plain-http \
  --platform "linux/$architecture" \
  "$registry/nvmetal-carbide:$image_tag"
"$microk8s" status --wait-ready
